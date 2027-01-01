package serv

import (
	"context"
	"database/sql"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type workspaceStandingReview struct {
	Usage         []standingUsage `json:"usage,omitempty"`
	UsageDays     int             `json:"usage_days"`
	UsageCoverage string          `json:"usage_coverage"`

	Revision      string                   `json:"revision"`
	NextAfterUser string                   `json:"next_after_user,omitempty"`
	Similar       [][]string               `json:"similar_profiles,omitempty"`
	TeamRights    []workspaceStandingRight `json:"team_rights,omitempty"`
}

type workspaceStandingRight struct {
	User          int64  `json:"user_id,string"`
	Membership    string `json:"membership_id"`
	Team          string `json:"team"`
	Profile       string `json:"profile,omitempty"`
	ProfileChange string `json:"profile_change_event,omitempty"`
	teamID        string
	workspaceTeamRights
}

func reviewWorkspaceStandingAccess(policy workspacePolicy, active []workspaceMember, compareProfiles bool) workspaceStandingReview {
	var out workspaceStandingReview
	profiles := workspaceProfilesByID(policy)
	if compareProfiles {
		// Equal configured rules are only a comparison candidate. The label
		// can still carry a separate audience, knowledge and memory scope.
		checked := make(map[string]bool, len(profiles))
		ids := slices.Sorted(maps.Keys(profiles))
		for i, id := range ids {
			if checked[id] {
				continue
			}
			label := profiles[id]
			group := []string{label.Name}
			for _, other := range ids[i+1:] {
				candidate := profiles[other]
				if !checked[other] && candidate.Role == label.Role && maps.Equal(candidate.Sources, label.Sources) {
					checked[other] = true
					group = append(group, candidate.Name)
				}
			}
			if len(group) > 1 {
				out.Similar = append(out.Similar, group)
			}
		}
	}
	for _, member := range active {
		profile := profiles[policy.Assignments[member.ID]]
		for _, team := range policy.Teams {
			right := team.Members[member.ID]
			if !team.Archived && (right.Review || right.Publish) {
				out.TeamRights = append(out.TeamRights, workspaceStandingRight{
					User: member.UserID, Membership: member.ID, Team: team.Name, teamID: team.ID,
					Profile: profile.Name, workspaceTeamRights: right,
				})
			}
		}
	}
	return out
}

// An unchanged team grant predating a recorded profile assignment is evidence
// that the authority survived that change. Missing history proves nothing.
func (d *workspaceDirectory) standingReviewHistory(ctx context.Context, account int64, rights []workspaceStandingRight) error {
	profiles, teams := map[string]int64{}, map[string]int64{}
	for _, right := range rights {
		profiles[right.Membership] = 0
		teams[right.teamID+"/"+right.Membership] = 0
	}
	if err := d.latestStandingChanges(ctx, account, colWSLabelAssignmentsSection.resource, profiles); err != nil {
		return err
	}
	if err := d.latestStandingChanges(ctx, account, colWSTeamGrantsSection.resource, teams); err != nil {
		return err
	}
	for i := range rights {
		right := &rights[i]
		profile, team := profiles[right.Membership], teams[right.teamID+"/"+right.Membership]
		if team > 0 && profile > team {
			right.ProfileChange = strconv.FormatInt(profile, 10)
		}
	}
	return nil
}

func (d *workspaceDirectory) latestStandingChanges(ctx context.Context, account int64, resource string, results map[string]int64) error {
	changes, events := colWSAccessEventChanges, colWSAccessEvents
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(results)), 100) {
		var filters []gql.Argument
		args := []any{account, resource}
		for _, key := range batch {
			args = append(args, key)
			filters = append(filters, gql.Match(changes.ResourceKey, "eq", gql.Param("v"+strconv.Itoa(len(args)))))
		}
		doc, err := gql.Rows(changes).As("c").Join("inner", events, "e",
			gql.At("e", gql.Match(events.ID, "eq", gql.Ref("c", changes.EventID)))).
			Where(gql.At("e", gql.Match(events.AccountID, "eq", gql.Param("v1"))),
				gql.At("c", gql.Match(changes.Resource, "eq", gql.Param("v2")), gql.AnyOf(filters...))).
			GroupBy("c.resource_key").Select(rowField("c", changes.ResourceKey),
			rowExpression("latest", gql.Object(gql.Arg("max", "c.event_id")))).Build()
		if err != nil {
			return err
		}
		_, err = accessRows(ctx, d.db, d.statement(doc), func(row *sql.Rows) (struct{}, error) {
			var key string
			var event int64
			err := row.Scan(&key, &event)
			results[key] = event
			return struct{}{}, err
		}, args...)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *graphjinService) workspaceStandingReviewPage(w http.ResponseWriter, r *http.Request, admin workspaceAdministration, policy workspacePolicy, members []workspaceMember, next string) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "private, no-store")
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		return
	}
	revision := hashString("standing\x00" + config + "\x00" + strconv.FormatInt(admin.account, 10) + "\x00" +
		strconv.FormatInt(admin.user, 10) + "\x00" + strconv.FormatInt(admin.membership, 10) + "\x00" + policy.Version)
	values := r.URL.Query()
	first := values.Get("after_user") == ""
	if !first && values.Get("revision") != revision {
		workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		return
	}
	out := reviewWorkspaceStandingAccess(policy, members, first)
	if err := s.workspaceDirectory.standingReviewHistory(ctx, admin.account, out.TeamRights); err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "access review history could not be verified")
		return
	}
	s.addStandingUsage(ctx, admin.account, policy, members, &out)
	out.Revision, out.NextAfterUser = revision, next
	header, err := s.workspaceDirectory.accessHeader(ctx, s.workspaceDirectory.db, admin.account)
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "account access could not be verified")
		return
	}
	if header.version != policy.Version || !admin.installation && !core.SourceAccessStillCurrent(ctx) {
		workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		return
	}
	writeJSONStatus(w, http.StatusOK, out)
}

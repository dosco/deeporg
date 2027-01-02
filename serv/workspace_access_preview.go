package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
)

type workspaceAccessPreview struct {
	Permissions     permissionImpact               `json:"permissions_stopped"`
	Review          string                         `json:"review"`
	AffectedMembers int                            `json:"affected_members"`
	Members         []workspaceAccessPreviewMember `json:"members"`
	RetiredProfiles []string                       `json:"retired_profiles"`
	ChangedProfiles []string                       `json:"changed_profiles"`
	DefaultChanged  bool                           `json:"default_changed"`
	LimitsChanged   bool                           `json:"limits_changed"`
	TeamsChanged    bool                           `json:"teams_changed"`
	DetailsChanged  bool                           `json:"details_changed"`
	InvitesLost     int                            `json:"invites_lost,omitempty"`
	InvitesRestored int                            `json:"invites_restored,omitempty"`
	LostReviewTeams []string                       `json:"teams_without_reviewers,omitempty"`
}

type workspaceAccessPreviewMember struct {
	User             int64                 `json:"user_id,string"`
	RoleBefore       string                `json:"role_before,omitempty"`
	RoleAfter        string                `json:"role_after,omitempty"`
	ProfileBefore    string                `json:"profile_before,omitempty"`
	ProfileAfter     string                `json:"profile_after,omitempty"`
	SourcesLost      []string              `json:"sources_lost,omitempty"`
	SourcesGained    []string              `json:"sources_gained,omitempty"`
	WritesLost       []string              `json:"writes_lost,omitempty"`
	WritesGained     []string              `json:"writes_gained,omitempty"`
	TeamChanged      bool                  `json:"team_changed,omitempty"`
	RetainedTeams    []effectiveTeamAccess `json:"retained_team_rights,omitempty"`
	TeamRightsGained []effectiveTeamAccess `json:"team_rights_gained,omitempty"`
	TeamRightsLost   []effectiveTeamAccess `json:"team_rights_lost,omitempty"`
	DataRoleBefore   string                `json:"data_role_before,omitempty"`
	DataRoleAfter    string                `json:"data_role_after,omitempty"`
	IdentityChanged  bool                  `json:"identity_roles_changed,omitempty"`
}

func accessReviewToken(account int64, actor accessAuditActor, config string, patch workspaceAccessPatch, invites workspaceInviteImpact, impact permissionImpact) (string, error) {
	patch.Review = ""
	payload, err := json.Marshal(struct {
		Account, User, Membership int64
		Config                    string
		Patch                     workspaceAccessPatch
		Invites                   workspaceInviteImpact
		Impact                    string
	}{account, actor.userID, actor.membershipID, config, patch, invites, impact.digest})
	if err != nil {
		return "", err
	}
	return hashString(string(payload)), nil
}

func (s *graphjinService) workspaceAccessConfigRevision(ctx context.Context) (string, error) {
	version := s.conf().storeVersion
	if store := s.configStore(); store != nil {
		current, err := storedConfigVersion(ctx, store)
		if err != nil {
			return "", err
		}
		if current != version {
			return "", errWorkspacePolicyConflict
		}
	}
	return version, nil
}

func (s *graphjinService) verifyAccessReview(ctx context.Context, tx *sql.Tx, account int64, actor accessAuditActor, patch workspaceAccessPatch, before, after workspacePolicy, active []workspaceMember, members []workspaceMembershipChange) error {
	if patch.FirstGrant {
		if patch.Review == "" {
			return errWorkspacePolicyConflict
		}
		if err := s.verifyFirstGrant(ctx, tx, account, actor, before, active, patch); err != nil {
			return err
		}
	}
	if patch.Review == "" {
		return nil
	}
	ctx = withAccessTx(ctx, s.workspaceDirectory.db, tx)
	version, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return err
	}
	invites, err := s.workspaceAccessInviteImpact(ctx, tx, account, before, after, active, members)
	if err != nil {
		return err
	}
	impact, err := s.workspaceDirectory.permissionImpact(ctx, tx, account, before, after, members, nil)
	if err != nil {
		return err
	}
	expected, err := accessReviewToken(account, actor, version, patch, invites, impact)
	if err == nil && expected != patch.Review {
		return errWorkspacePolicyConflict
	}
	return err
}

func (s *graphjinService) previewWorkspaceAccess(ctx context.Context, account int64, actor accessAuditActor, patch workspaceAccessPatch) (workspaceAccessPreview, error) {
	d := s.workspaceDirectory
	return storeWithBusyRetry(ctx, d.dbType, func() (workspaceAccessPreview, error) {
		var out workspaceAccessPreview
		version, err := s.workspaceAccessConfigRevision(ctx)
		if err != nil {
			return out, err
		}
		current, err := d.loadPolicy(ctx, d.db, account)
		if err != nil {
			return out, err
		}
		if current.Version != patch.Version {
			return out, errWorkspacePolicyConflict
		}
		active, err := d.members(ctx, account)
		if err != nil {
			return out, err
		}
		if actor.membershipID != 0 && !slices.ContainsFunc(active, func(m workspaceMember) bool {
			return m.ID == strconv.FormatInt(actor.membershipID, 10) && m.Role == "admin"
		}) {
			return out, errWorkspaceAdmin
		}
		if err := s.verifyFirstGrant(ctx, d.db, account, actor, current, active, patch); err != nil {
			return out, err
		}
		next, changes, after, err := s.planWorkspaceAccess(ctx, d.db, current, active, actor, patch)
		if err != nil {
			return out, err
		}
		out = describeWorkspaceAccessPreview(current, next, active, after)
		invites, err := s.workspaceAccessInviteImpact(ctx, d.db, account, current, next, active, changes)
		if err != nil {
			return out, err
		}
		out.Permissions, err = d.permissionImpact(ctx, d.db, account, current, next, changes, nil)
		if err != nil {
			return out, err
		}
		out.InvitesLost, out.InvitesRestored = len(invites.Lost), len(invites.Restored)
		header, err := d.accessHeader(ctx, d.db, account)
		if err != nil {
			return out, err
		}
		config, err := s.workspaceAccessConfigRevision(ctx)
		if err != nil {
			return out, err
		}
		if header.version != current.Version || config != version {
			return out, errWorkspacePolicyConflict
		}
		out.Review, err = accessReviewToken(account, actor, version, patch, invites, out.Permissions)
		return out, err
	})
}

func describeWorkspaceAccessPreview(before, after workspacePolicy, oldMembers, newMembers []workspaceMember) workspaceAccessPreview {
	out := workspaceAccessPreview{
		Members: []workspaceAccessPreviewMember{}, RetiredProfiles: []string{}, ChangedProfiles: []string{},
		DefaultChanged: before.DefaultLabel != after.DefaultLabel, DetailsChanged: before.Description != after.Description,
		LimitsChanged: !maps.Equal(before.SourceCeiling, after.SourceCeiling) || !slices.Equal(before.LabelRoles, after.LabelRoles),
	}
	oldProfiles, newProfiles := workspaceProfilesByID(before), workspaceProfilesByID(after)
	for _, id := range slices.Sorted(maps.Keys(oldProfiles)) {
		if _, exists := newProfiles[id]; !exists {
			out.RetiredProfiles = append(out.RetiredProfiles, oldProfiles[id].Name)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(newProfiles)) {
		old, next := oldProfiles[id], newProfiles[id]
		if old.ID == "" || old.Role != next.Role || !maps.Equal(old.Sources, next.Sources) || old.Name != next.Name || old.Description != next.Description {
			out.ChangedProfiles = append(out.ChangedProfiles, next.Name)
		}
	}
	oldTeams, newTeams := workspaceMemberTeams(before), workspaceMemberTeams(after)
	out.LostReviewTeams = teamReviewCoverageLoss(before, after, oldMembers, newMembers)
	identityRolesChanged := !slices.Equal(identityRoleChoices(before.LabelRoles), identityRoleChoices(after.LabelRoles))
	out.TeamsChanged = workspaceTeamsChanged(before.Teams, after.Teams)
	type memberPair struct{ old, next workspaceMember }
	members := make(map[int64]memberPair)
	for _, member := range oldMembers {
		members[member.UserID] = memberPair{old: member}
	}
	for _, member := range newMembers {
		pair := members[member.UserID]
		pair.next = member
		members[member.UserID] = pair
	}
	for _, user := range slices.Sorted(maps.Keys(members)) {
		pair := members[user]
		old, next := oldProfiles[before.Assignments[pair.old.ID]], newProfiles[after.Assignments[pair.next.ID]]
		teamChanged := !maps.Equal(oldTeams[pair.old.ID], newTeams[pair.next.ID])
		identityChanged := identityRolesChanged && (old.Role == workspaceIdentityRole || next.Role == workspaceIdentityRole)
		if old.ID == next.ID && old.Role == next.Role && maps.Equal(old.Sources, next.Sources) && pair.old.Role == pair.next.Role && !teamChanged && !identityChanged {
			continue
		}
		out.AffectedMembers++
		if len(out.Members) == 50 {
			continue
		}
		row := workspaceAccessPreviewMember{
			User: user, RoleBefore: pair.old.Role, RoleAfter: pair.next.Role,
			ProfileBefore: old.Name, ProfileAfter: next.Name, TeamChanged: teamChanged,
			DataRoleBefore: old.Role, DataRoleAfter: next.Role, IdentityChanged: identityChanged,
		}
		row.RetainedTeams = describeTeamRights(after.Teams, func(id string) workspaceTeamRights {
			prior, current := oldTeams[pair.old.ID][id], newTeams[pair.next.ID][id]
			return workspaceTeamRights{Review: prior.Review && current.Review, Publish: prior.Publish && current.Publish}
		})
		row.TeamRightsGained = describeTeamRights(after.Teams, func(id string) workspaceTeamRights {
			prior, current := oldTeams[pair.old.ID][id], newTeams[pair.next.ID][id]
			return workspaceTeamRights{Review: !prior.Review && current.Review, Publish: !prior.Publish && current.Publish}
		})
		row.TeamRightsLost = describeTeamRights(before.Teams, func(id string) workspaceTeamRights {
			prior, current := oldTeams[pair.old.ID][id], newTeams[pair.next.ID][id]
			return workspaceTeamRights{Review: prior.Review && !current.Review, Publish: prior.Publish && !current.Publish}
		})
		for _, source := range slices.Sorted(maps.Keys(old.Sources)) {
			if _, ok := next.Sources[source]; !ok {
				row.SourcesLost = append(row.SourcesLost, source)
			}
			if old.Sources[source] && !next.Sources[source] {
				row.WritesLost = append(row.WritesLost, source)
			}
		}
		for _, source := range slices.Sorted(maps.Keys(next.Sources)) {
			if _, ok := old.Sources[source]; !ok {
				row.SourcesGained = append(row.SourcesGained, source)
			}
			if next.Sources[source] && !old.Sources[source] {
				row.WritesGained = append(row.WritesGained, source)
			}
		}
		out.Members = append(out.Members, row)
	}
	return out
}

// Count assigned team review rights on active memberships. A roster can
// establish that nobody remains assigned. It cannot establish access to any
// particular review or its underlying evidence.
func teamReviewCoverageLoss(before, after workspacePolicy, oldMembers, newMembers []workspaceMember) []string {
	members := func(list []workspaceMember) map[string]bool {
		active := make(map[string]bool, len(list))
		for _, m := range list {
			active[m.ID] = true
		}
		return active
	}
	hasReviewer := func(team workspaceTeam, active map[string]bool) bool {
		for id, rights := range team.Members {
			if rights.Review && active[id] {
				return true
			}
		}
		return false
	}
	oldActive, newActive := members(oldMembers), members(newMembers)
	prior := make(map[string]bool, len(before.Teams))
	for _, team := range before.Teams {
		prior[team.ID] = !team.Archived && hasReviewer(team, oldActive)
	}
	var names []string
	for _, team := range after.Teams {
		if !team.Archived && prior[team.ID] && !hasReviewer(team, newActive) {
			names = append(names, team.Name)
		}
	}
	slices.Sort(names)
	return names
}

func describeTeamRights(teams []workspaceTeam, rights func(id string) workspaceTeamRights) []effectiveTeamAccess {
	var out []effectiveTeamAccess
	for _, team := range teams {
		r := rights(team.ID)
		if r.Review || r.Publish {
			out = append(out, effectiveTeamAccess{team.Name, r})
		}
	}
	return out
}

func identityRoleChoices(roles []string) []string {
	out := slices.DeleteFunc(slices.Clone(roles), func(role string) bool { return role == workspaceIdentityRole })
	slices.Sort(out)
	return out
}

func workspaceProfilesByID(policy workspacePolicy) map[string]workspaceAccessLabel {
	labels := make(map[string]workspaceAccessLabel, len(policy.Labels))
	for _, label := range policy.Labels {
		labels[label.ID] = label
	}
	return labels
}

func workspaceMemberTeams(policy workspacePolicy) map[string]map[string]workspaceTeamRights {
	out := make(map[string]map[string]workspaceTeamRights)
	for _, team := range policy.Teams {
		if team.Archived {
			continue
		}
		for member, rights := range team.Members {
			if out[member] == nil {
				out[member] = make(map[string]workspaceTeamRights)
			}
			out[member][team.ID] = rights
		}
	}
	return out
}

func workspaceTeamsChanged(before, after []workspaceTeam) bool {
	old := make(map[string]workspaceTeam, len(before))
	for _, team := range before {
		old[team.ID] = team
	}
	return len(before) != len(after) || slices.ContainsFunc(after, func(t workspaceTeam) bool {
		a := old[t.ID]
		return a.ID != t.ID || a.Name != t.Name || a.Description != t.Description || a.Archived != t.Archived ||
			!slices.Equal(a.Subjects, t.Subjects) || !maps.Equal(a.Members, t.Members)
	})
}

func workspaceAccessErrorStatus(err error) int {
	var invalid *workspacePatchError
	switch {
	case errors.As(err, &invalid):
		return 400
	case errors.Is(err, errWorkspacePolicyConflict), errors.Is(err, errWorkspaceTeamArchived):
		return 409
	case errors.Is(err, errWorkspaceAdmin), errors.Is(err, errWorkspacePolicyCeiling), errors.Is(err, errWorkspaceLabelCeiling):
		return 403
	default:
		return 503
	}
}

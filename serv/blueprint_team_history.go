package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const blueprintAdoptionKind = "blueprint_adoption"

var blueprintRowsAfter = mustStoreDocument(authRead.Where(authCols.LookupKey.EqParam("v2"),
	gql.Gt(authCols.ID.ColumnName(), gql.Param("v3"))).OrderBy(authCols.ID.Asc()).Limit(51))

type blueprintAdopter struct {
	Member string    `json:"membership"`
	Email  string    `json:"email,omitempty"`
	Active bool      `json:"active,omitempty"`
	Mine   bool      `json:"mine,omitempty"`
	At     time.Time `json:"at"`
}

type blueprintTeamHistoryView struct {
	Versions []blueprintRevision `json:"versions"`
	Adopters []blueprintAdopter  `json:"adopters"`
	Next     string              `json:"next,omitempty"`
}

type blueprintFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (r blueprintTeamRelease) revision(change string) blueprintRevision {
	return blueprintRevision{TeamOrigin: &r.blueprintTeamOrigin, Digest: r.Digest, Maximum: r.File.Maximum,
		Template: r.File.Template, Standing: r.Standing, Workflow: r.Workflow, Change: change, Replaced: time.Now().UTC()}
}

func nextBlueprintTeamRelease(old, next blueprintTeamRelease, digest, change string) blueprintTeamRelease {
	next.blueprintTeamOrigin = blueprintTeamOrigin{ID: old.ID, Digest: digest, Version: taskRandomHex()}
	next.History = append(old.History, old.revision(change))
	next.Published = time.Now().UTC()
	return next
}

func blueprintAdoptionKey(ctx context.Context, ns string, ref blueprintTeamOrigin) string {
	return documentHash(blueprintTeamKey(ctx, ns), ref)
}

// Called inside the same installation transaction as the copy or start.
// A retry, or a second assignment under the same grant, is one adoption.
func recordBlueprintAdoption(ctx context.Context, st *sqlAuthStore, ns string, ref *blueprintTeamOrigin) error {
	if ref == nil {
		return nil
	}
	owner, ok := artifactUserID(ctx)
	if !ok || st == nil {
		return errBlueprintTeam
	}
	if st.tx == nil {
		tx, ok := accessConnection(ctx, st.db).(*sql.Tx)
		if !ok {
			return errBlueprintTeam
		}
		local := *st
		local.tx = tx
		st = &local
	}
	lookup := blueprintAdoptionKey(ctx, ns, *ref)
	_, err := st.insertAuthRow(ctx, authInsertIfAbsent, blueprintAdoptionKind, documentHash(lookup, owner), lookup,
		blueprintAdopter{Member: owner, At: time.Now().UTC()}, time.Time{})
	return err
}

func (s *graphjinService) blueprintTeamHistory(ctx context.Context, ns, id, version, after string) (blueprintTeamHistoryView, error) {
	var out blueprintTeamHistoryView
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok || !s.canManageBlueprint(ctx) {
		return out, errBlueprintTeam
	}
	lib, err := readBlueprintTeamLibrary(ctx, st, blueprintTeamKey(ctx, ns))
	if err != nil {
		return out, err
	}
	pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool { return r.ID == id })
	if pos < 0 || !lib.Releases[pos].canManage(ctx, member) {
		return out, errBlueprintTeam
	}
	head := lib.Releases[pos]
	current := head.revision("current")
	current.Replaced = head.Published
	out.Versions = append([]blueprintRevision{current}, head.History...)
	if version == "" {
		version = head.Version
	}
	i := slices.IndexFunc(out.Versions, func(v blueprintRevision) bool { return v.TeamOrigin != nil && v.TeamOrigin.Version == version })
	if i < 0 {
		return out, errBlueprintTeam
	}
	rows, err := st.statement(blueprintRowsAfter).Query(ctx, st.configConnection(ctx), blueprintAdoptionKind,
		blueprintAdoptionKey(ctx, ns, *out.Versions[i].TeamOrigin), after)
	if err != nil {
		return out, err
	}
	var last string
	for rows.Next() {
		if len(out.Adopters) == 50 {
			out.Next = last
			break
		}
		var data, state string
		var rev, expires int64
		if err := rows.Scan(&last, &state, &data, &rev, &expires); err != nil {
			rows.Close()
			return out, err
		}
		var item blueprintAdopter
		if err := json.Unmarshal([]byte(data), &item); err != nil {
			rows.Close()
			return out, err
		}
		out.Adopters = append(out.Adopters, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	for i := range out.Adopters {
		a := &out.Adopters[i]
		grant, err := s.workspaceDirectory.grant(ctx, a.Member, member.account())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		a.Active = err == nil
		a.Mine = a.Member == member.owner()
		if a.Active && member.Role == "admin" {
			person, err := s.grantLogin(ctx, grant)
			if err == nil && person != nil {
				a.Email = person.Email
			}
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return blueprintTeamHistoryView{}, errBlueprintTeam
	}
	return out, nil
}

func (s *graphjinService) rollbackBlueprintTeam(ctx context.Context, ns string, cmd blueprintCommand, st *sqlAuthStore, member workspaceMembership, key string, lib blueprintTeamLibrary) (blueprintTeamResponse, error) {
	var out blueprintTeamResponse
	input := *cmd.TeamShare
	i := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool { return r.ID == input.ID })
	if i < 0 || !s.canManageBlueprint(ctx) || !lib.Releases[i].canManage(ctx, member) {
		return out, errBlueprintTeam
	}
	head := lib.Releases[i]
	receipt := documentHash(cmd)
	if cmd.Action == "rollback_team" && head.RollbackReceipt == receipt {
		return blueprintTeamResponse{Saved: true}, nil
	}
	if head.Version != input.Version {
		return out, errBlueprintTeam
	}
	historical := head.revision("current")
	if cmd.Expected != head.Version {
		j := slices.IndexFunc(head.History, func(v blueprintRevision) bool { return v.TeamOrigin != nil && v.TeamOrigin.Version == cmd.Expected })
		if j < 0 {
			return out, errBlueprintTeam
		}
		historical = head.History[j]
	} else if !head.Withdrawn {
		return out, errBlueprintTeam
	}
	next := blueprintTeamRelease{blueprintAudience: head.blueprintAudience, Publisher: head.Publisher}
	switch {
	case historical.Standing != nil:
		if !historical.Standing.valid() || historical.Standing.Digest != historical.Digest || !s.standingAllowed(ctx) {
			return out, errBlueprintTeam
		}
		next.Standing = historical.Standing
	case historical.Workflow != nil:
		if !historical.Workflow.valid() || historical.Workflow.digest() != historical.Digest || !s.protocolsAllowed(ctx) ||
			historical.Workflow.Outcome != "report" && !s.blueprintWriteAllowed(ctx) {
			return out, errBlueprintTeam
		}
		next.Workflow = historical.Workflow
	default:
		file, err := makeBlueprintFile(historical.Template, head.File.Blueprint.Name, historical.Maximum)
		if err != nil || file.Digest != historical.Digest || file.rehearse() != nil {
			return out, errBlueprintTeam
		}
		next.File = file
	}
	if head.Recipient != "" {
		if _, err := s.workspaceDirectory.grant(ctx, head.Recipient, member.account()); err != nil {
			return out, errBlueprintTeam
		}
	}
	out.Changes = compareBlueprintTeamDefinitions(head, next)
	out.Review = s.blueprintProof(ctx, ns, "team-rollback", head.blueprintTeamOrigin, historical.TeamOrigin, lib.version, head.Withdrawn)
	if cmd.Action == "review_team_rollback" {
		return out, nil
	}
	if out.Review != cmd.Review {
		return out, errBlueprintTeam
	}
	next.RollbackReceipt = receipt
	lib.Releases[i] = nextBlueprintTeamRelease(head, next, historical.Digest, "rollback")
	return blueprintTeamResponse{Saved: true}, writeBlueprintTeamLibrary(ctx, st, key, lib)
}

func compareBlueprintTeamDefinitions(before, after blueprintTeamRelease) []blueprintFieldChange {
	var changes []blueprintFieldChange
	add := func(field, from, to string) {
		if from != to {
			changes = append(changes, blueprintFieldChange{Field: field, Before: from, After: to})
		}
	}
	switch {
	case before.Standing != nil && after.Standing != nil:
		if before.Standing.Workflow == ticketSLARelease && after.Standing.Workflow == ticketSLARelease {
			add("Minimum breached tickets", strconv.Itoa(before.Standing.Minimum), strconv.Itoa(after.Standing.Minimum))
		}
		add("Overdue age in days", strconv.Itoa(before.Standing.Days), strconv.Itoa(after.Standing.Days))
		add("Target percentage", strconv.Itoa(before.Standing.Percent), strconv.Itoa(after.Standing.Percent))
	case before.Workflow != nil && after.Workflow != nil:
		add("Team check", workflowCheckLabel(before.Workflow.Check), workflowCheckLabel(after.Workflow.Check))
		add("Outcome", workflowOutcomeLabel(before.Workflow.Outcome), workflowOutcomeLabel(after.Workflow.Outcome))
	case before.Standing == nil && after.Standing == nil && before.Workflow == nil && after.Workflow == nil:
		a, b := before.File, after.File
		add("Role", a.Blueprint.Role.ID, b.Blueprint.Role.ID)
		add("Skill", a.Blueprint.Role.Skill, b.Blueprint.Role.Skill)
		add("Count", a.Blueprint.Metric.ID, b.Blueprint.Metric.ID)
		add("Time window", a.Blueprint.Metric.Window, b.Blueprint.Metric.Window)
		add("Operation", a.Blueprint.Result.Operation, b.Blueprint.Result.Operation)
		add("Suggested maximum", strconv.Itoa(a.Maximum), strconv.Itoa(b.Maximum))
	}
	return changes
}

func workflowCheckLabel(check string) string {
	if d, ok := protocolDefinition(check); ok {
		return d.Question
	}
	return "Start with a ticket goal"
}

func workflowOutcomeLabel(outcome string) string {
	return map[string]string{"report": "Report the verdict", "hold": "Review a dispatch hold", "escalate": "Review ticket escalation"}[outcome]
}

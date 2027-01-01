package serv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Only local definitions can select tables, columns and predicates. Each
// provider is a terminal read. A question cannot itself ask another question.
type blueprintProtocol struct {
	Name, Role, Question, Topic          string
	Table, Field, Yes, No, Link, Blocked string
}

var blueprintProtocols = []blueprintProtocol{
	{"payment", "Finance", "Has payment cleared", "invoice payment, settlement and financial release", "invoices", "status", "paid", "unpaid", "dispatch_id", "Wait for payment clearance."},
	{"packing", "Warehouse", "Is packing complete", "warehouse packing readiness", "dispatches", "packing", "packed", "pending", "", "Wait for packing to finish."},
}

func validProtocolCatalog(defs []blueprintProtocol) bool {
	seen := map[string]bool{}
	for _, d := range defs {
		if !blueprintID.MatchString(d.Name) || seen[d.Name] || d.Role == "" || strings.EqualFold(d.Role, "Shipping") || d.Yes == d.No || d.Yes == "" || d.No == "" || !roleNamePattern.MatchString(d.Table) || !roleNamePattern.MatchString(d.Field) ||
			(d.Link == "" && d.Table != "dispatches") || (d.Link != "" && !roleNamePattern.MatchString(d.Link)) {
			return false
		}
		seen[d.Name] = true
	}
	return true
}
func protocolDefinition(name string) (blueprintProtocol, bool) {
	if validProtocolCatalog(blueprintProtocols) {
		for _, d := range blueprintProtocols {
			if d.Name == name {
				return d, true
			}
		}
	}
	return blueprintProtocol{}, false
}

type protocolActor struct {
	Profile string `json:"profile"`
	Skill   string `json:"skill"`
}
type protocolRequest struct {
	protocolActor
	Source  string `json:"source"`
	Subject string `json:"subject"`
	Check   string `json:"check"`
	Team    string `json:"team"`
}
type protocolInput struct {
	Grants []blueprintGrant `json:"grants,omitempty"`
	Task   string           `json:"task,omitempty"`
	protocolRequest
	Question  string `json:"question,omitempty"`
	ID        string `json:"id,omitempty"`
	Version   string `json:"version,omitempty"`
	Reference string `json:"reference,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
}
type protocolResult struct {
	Workflow *workflowBlueprintView `json:"workflow,omitempty"`
	Decision string                 `json:"decision"`
	Summary  string                 `json:"summary"`
	Review   string                 `json:"review,omitempty"`
	ID       string                 `json:"id,omitempty"`
	Check    string                 `json:"check,omitempty"`
}

// Private review payload. Never marshal into a task, a notice or a review view.
type protocolReview struct {
	Workflow                           *workflowBlueprintBinding `json:",omitempty"`
	Request                            protocolRequest
	Binding                            string
	Provider                           protocolActor
	Reference                          string
	Confirmed                          bool
	Child, ChildPin, Evidence, Verdict string
}

var errProtocol = errors.New("This check is unavailable or has changed. Refresh the Inbox and check the assignment and permissions.")

func (s *graphjinService) protocolsAllowed(ctx context.Context) bool {
	return !isAgentCaller(ctx) && s.workspaceDirectory != nil && workspaceScope(ctx).membership != "" && s.profilesEnabled() && s.skillsEnabled() && s.tasksEnabled() && s.canAskReview(ctx) && s.notificationsEnabled() &&
		s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionRead) && s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionInsert) && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) && core.SourceAccessStillCurrent(ctx)
}
func protocolNumber(id string) bool {
	n, e := strconv.ParseInt(id, 10, 64)
	return e == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func (s *graphjinService) protocolOptions(ctx context.Context) map[string]any {
	var teams, checks, sources []blueprintChoice
	for _, t := range workspaceTeams(ctx) {
		if r, ok := workspaceReviewRoute(t); ok {
			teams = append(teams, blueprintChoice{ID: r.Name, Name: t.Name})
		}
	}
	for _, d := range blueprintProtocols {
		checks = append(checks, blueprintChoice{ID: d.Name, Name: d.Role + " · " + d.Question + "?"})
	}
	for _, src := range s.conf().Core.Sources {
		if _, err := s.permissionTable(ctx, dispatchScope(src.Name, "1"), false); err == nil {
			sources = append(sources, blueprintChoice{ID: src.Name, Name: src.Name})
		}
	}
	return map[string]any{"teams": teams, "checks": checks, "sources": sources}
}

func dispatchScope(source, id string) recordScope {
	return recordScope{Source: source, Table: "dispatches", Record: id, Fields: []string{"region", "status"}}
}

func (s *graphjinService) protocolAuthority(ctx context.Context, ns string, actor protocolActor) string {
	if ctx.Err() != nil || !s.protocolsAllowed(ctx) {
		return ""
	}
	return s.pinnedProtocolActor(ctx, ns, actor)
}

func (s *graphjinService) pinnedProtocolActor(ctx context.Context, ns string, actor protocolActor) string {
	bot, br, sr := s.blueprintActor(ctx, actor.Profile, actor.Skill)
	if bot == nil {
		return ""
	}
	scope := workspaceScope(ctx)
	return documentHash(blueprintScope(ctx, ns), scope.version, scope.label, scope.role, s.conf().storeVersion, actor, bot, br, sr)
}

func (s *graphjinService) protocolBinding(ctx context.Context, ns string, r protocolRequest) string {
	if !s.protocolsAllowed(ctx) {
		return ""
	}
	return s.protocolBindingTx(ctx, ns, r, nil)
}

func (s *graphjinService) protocolBindingTx(ctx context.Context, ns string, r protocolRequest, tx *sql.Tx) string {
	d, ok := protocolDefinition(r.Check)
	route, available := s.reviewRouteFor(ctx, r.Team)
	if !ok || !available || !strings.HasPrefix(r.Team, workspaceTeamPrefix) || route.Group != r.Team || !protocolNumber(r.Subject) {
		return ""
	}
	pin := s.pinnedProtocolActor(ctx, ns, r.protocolActor)
	if pin == "" {
		return ""
	}
	row, err := s.permissionDataTx(ctx, permission{Scope: dispatchScope(r.Source, r.Subject)}, tx)
	if err != nil || row["region"] != "south" || row["status"] != "queued" {
		return ""
	}
	return documentHash(d, r, pin, row)
}

func (s *graphjinService) protocolRequester(ctx context.Context, q humanReview) bool {
	a := q.Blueprint
	return a != nil && q.owned(ctx) && q.Group == a.Request.Team && q.Route == q.Group && a.Binding != "" &&
		s.protocolBinding(ctx, q.Namespace, a.Request) == a.Binding && s.reviewWorkCurrent(ctx, q)
}
func (s *graphjinService) protocolReviewer(ctx context.Context, q humanReview) bool {
	user, ok := artifactUserID(ctx)
	return ok && user != q.Owner && q.Account == workAccountID(ctx) && s.protocolsAllowed(ctx) && reviewGroup(ctx, q.Group)
}

func protocolSummary(d blueprintProtocol, decision string) string {
	switch decision {
	case "missing_link":
		return "Ask for a verified link to this dispatch. Matching numbers alone do not establish a link."
	case "blocked":
		return d.Blocked
	case "cleared":
		return d.Role + " confirmed this check. No dispatch change has been authorized."
	default:
		return "The team could not verify the evidence. Wait for a fresh check."
	}
}

// A reviewer can attest an explicit mapping only where the local schema
// has no dispatch link. A hidden or contradictory stored link wins.
func (s *graphjinService) protocolEvidence(ctx context.Context, q humanReview) (string, string) {
	a := q.Blueprint
	d, ok := protocolDefinition(a.Request.Check)
	auth := s.protocolAuthority(ctx, q.Namespace, a.Provider)
	if !ok || auth == "" || !s.protocolReviewer(ctx, q) {
		return "", ""
	}
	return s.readProtocolEvidence(ctx, q, d, auth, nil)
}

func (s *graphjinService) readProtocolEvidence(ctx context.Context, q humanReview, d blueprintProtocol, auth string, tx *sql.Tx) (string, string) {
	a := q.Blueprint
	scope := recordScope{Source: a.Request.Source, Table: d.Table, Record: a.Request.Subject, Fields: []string{d.Field}}
	state := "unknown"
	var row map[string]any
	linked := false
	if d.Link != "" {
		if a.Reference != "" && !protocolNumber(a.Reference) {
			return "", ""
		}
		scope.Record = a.Reference
		meta, err := s.gj().GetTableSchemaForDatabase(scope.Source, scope.Table)
		if err != nil || meta == nil {
			return "unknown", documentHash(q.ID, q.TaskID, q.WorkPin, a.Binding, auth, a.Reference, a.Confirmed, "unavailable")
		}
		linked = slices.ContainsFunc(meta.Columns, func(c core.ColumnInfo) bool { return c.Name == d.Link })
		if linked {
			scope.Fields = append(scope.Fields, d.Link)
		}
		if a.Reference == "" || (!linked && !a.Confirmed) {
			state = "missing_link"
		}
	} else if a.Reference != "" || a.Confirmed {
		return "", ""
	}
	if state != "missing_link" {
		var err error
		row, err = s.permissionDataTx(ctx, permission{Scope: scope}, tx)
		if err == nil {
			switch {
			case linked && fmt.Sprint(row[d.Link]) != a.Request.Subject:
				state = "missing_link"
			case row[d.Field] == d.Yes:
				state = "cleared"
			case row[d.Field] == d.No:
				state = "blocked"
			}
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return "", ""
	}
	return state, documentHash(q.ID, q.TaskID, q.WorkPin, a.Binding, auth, a.Reference, a.Confirmed, scope, row, state)
}

func (s *graphjinService) blueprintReviewView(ctx context.Context, q humanReview, now time.Time) map[string]any {
	mine := q.owned(ctx)
	if !s.protocolsAllowed(ctx) || (!mine && !s.protocolReviewer(ctx, q)) {
		return nil
	}
	d, ok := protocolDefinition(q.Blueprint.Request.Check)
	if !ok {
		return nil
	}
	user, _ := artifactUserID(ctx)
	actions := []string{}
	state := q.Status
	if !now.Before(q.Expires) && (state == reviewReady || state == reviewWaiting) {
		state = reviewExpired
	}
	detail := map[string]any{"role": d.Role, "subject": q.Blueprint.Request.Subject, "reference": d.Link != ""}
	direction := "incoming"
	if mine {
		direction = "outgoing"
		if state == reviewReady {
			actions = append(actions, "check")
			if q.Namespace == "" && q.Blueprint.Request.Source == s.gj().DefaultDatabase() && s.blueprintWriteAllowed(ctx) {
				workflow := q.Blueprint.Workflow
				if d.Name == "payment" && (workflow == nil || workflow.Definition.Outcome == "hold") {
					actions = append(actions, "propose_hold")
				}
				if workflow != nil && workflow.Definition.Outcome == "escalate" {
					actions = append(actions, "propose_escalation")
				}
			}
		}
		if state == reviewReady || state == reviewWaiting {
			actions = append(actions, "withdraw")
		}
		detail["task_id"] = q.TaskID
		detail["route_label"] = workspaceTeamNames(ctx)[q.Route]
	} else if state == reviewReady && user == q.Decider {
		detail["task_id"] = q.Blueprint.Child
		actions = append(actions, "withdraw")
	} else if state == reviewWaiting {
		actions = append(actions, "evaluate", "answer")
		owner := s.ownerContext(ctx, q.Owner, accountRoleUser, q.Account)
		if !s.protocolRequester(owner, q) {
			return nil
		}
	} else {
		return nil
	}
	return map[string]any{"id": q.ID, "kind": "blueprint", "title": q.Question, "version": q.Version, "status": state, "direction": direction, "detail": detail, "actions": actions, "created_at": notificationTime(q.Created), "expires_at": notificationTime(q.Expires)}
}

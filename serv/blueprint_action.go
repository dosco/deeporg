package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only the local service constructs these bindings. The approval digest
// covers the complete binding, independently of the mutable use counters.
type blueprintGrant struct {
	ID        string `json:"id"`
	Authority int64  `json:"authority"`
}
type blueprintAction struct {
	Grants   []blueprintGrant          `json:"grants"`
	Task     goalTaskBinding           `json:"task"`
	Actor    protocolActor             `json:"actor"`
	ActorPin string                    `json:"actor_pin"`
	Source   string                    `json:"source"`
	Schema   string                    `json:"schema"`
	Subject  string                    `json:"subject"`
	Review   string                    `json:"review,omitempty"`
	Version  string                    `json:"version,omitempty"`
	Workflow *workflowBlueprintBinding `json:"workflow,omitempty"`
	Handoff  *blueprintHandoff         `json:"handoff,omitempty"`
}

type blueprintHandoff struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Dispatch string `json:"dispatch"`
}

type blueprintTransition struct{ table, field, from, to, action string }

type blueprintPermissionRequirement struct {
	Table string `json:"table"`
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	Uses  int    `json:"uses"`
}

var dispatchHold = blueprintTransition{"dispatches", "status", "queued", "held", ""}
var ticketEscalation = []blueprintTransition{
	{"tickets", "priority", "normal", "high", "prioritizeTicket"},
	{"tickets", "status", "open", "escalated", "escalateTicket"},
}

func blueprintPermissionRequirements(hold bool) []blueprintTransition {
	if hold {
		return []blueprintTransition{dispatchHold}
	}
	return ticketEscalation
}

func (t blueprintTransition) matches(b recordScope) bool {
	return b.Table == t.table && len(b.Fields) == 1 && b.Fields[0] == t.field && b.From == t.from && b.To == t.to
}
func (b blueprintAction) permits(step core.GoalStep) int {
	if b.Review != "" || step.Source != b.Source || step.Schema != b.Schema || string(step.ID) != b.Subject || len(step.After) != 1 {
		return -1
	}
	for i, t := range ticketEscalation {
		if step.Table == t.table && step.Action == t.action && string(step.Before[t.field]) == strconv.Quote(t.from) && string(step.After[t.field]) == strconv.Quote(t.to) {
			if string(step.Before["status"]) != `"open"` || i == 1 && string(step.Before["priority"]) != `"high"` {
				return -1
			}
			return i
		}
	}
	return -1
}

// A repair may omit work already done, never repeat it or introduce a new
// transition. Core separately verifies the reviewed fingerprint and receipts.
func (b blueprintAction) allowsRoute(steps []core.GoalStep, initial bool) bool {
	if len(steps) == 0 || initial && len(steps) != len(ticketEscalation) {
		return false
	}
	previous := -1
	for _, step := range steps {
		i := b.permits(step)
		if i <= previous {
			return false
		}
		previous = i
	}
	return true
}

func (s *graphjinService) blueprintWriteAllowed(ctx context.Context) bool {
	db, _, _, ok := s.artifactDB()
	return ok && s.workspaceDirectory != nil && db == s.workspaceDirectory.db && s.approvalsEnabled() &&
		s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) && s.goalPermitted(ctx) == nil
}

func (s *graphjinService) actionGrants(ctx context.Context, b blueprintAction, claimed string) ([]permission, error) {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || m.owner() != workspaceScope(ctx).membership || m.account() != workAccountID(ctx) || b.Source != s.gj().DefaultDatabase() || !protocolNumber(b.Subject) {
		return nil, errPermissionEnded
	}
	expected := blueprintPermissionRequirements(b.Review != "")
	if len(expected) != len(b.Grants) {
		return nil, errPermissionEnded
	}
	d := s.workspaceDirectory
	db := accessConnection(ctx, d.db)
	var grants []permission
	for i, key := range b.Grants {
		p, err := d.permission(ctx, db, m.ID, key.ID)
		if err != nil || p.Authority != key.Authority || p.Kind != "record" || p.Issuer != m.MembershipID || p.Recipient != p.Issuer || p.Trigger != "" || p.Proposal != claimed ||
			p.Scope.Source != b.Source || p.Scope.Record != b.Subject || !expected[i].matches(p.Scope) || p.IdentityRole != "" && p.IdentityRole != s.gj().RequestRole(ctx) {
			return nil, errPermissionEnded
		}
		state := s.permissionActive(ctx, db, m.ID, p, s.conf().storeVersion, time.Now())
		if state != "active" && !(claimed != "" && state == "exhausted") {
			return nil, errPermissionEnded
		}
		grants = append(grants, p)
	}
	return grants, nil
}

func (s *graphjinService) checkBlueprintLease(ctx context.Context, row map[string]any, lease *approvalWatchLease) error {
	b := *lease.Blueprint
	owner, ok := artifactUserID(ctx)
	if !ok || s.workspaceDirectory == nil || !matchesThreadOwner(row, owner, workAccountID(ctx)) || ctx.Err() != nil || !time.Now().Before(lease.Expires) ||
		lease.EventID == "" || lease.Pin != documentHash(b) || goalTaskFromApproval(row) != b.Task || !core.SourceAccessStillCurrent(ctx) {
		return errPermissionEnded
	}
	if b.Review != "" {
		q, err := s.loadReview(ctx, b.Review)
		if err != nil || q == nil || q.Blueprint == nil || q.Version != b.Version || q.Status != reviewReady || q.TaskID != b.Task.ID || q.Owner != owner || q.Account != workAccountID(ctx) || !time.Now().Before(q.Expires) {
			return errPermissionEnded
		}
	}
	if b.Handoff != nil {
		if _, err := s.currentBlueprintHandoff(ctx, b); err != nil {
			return errPermissionEnded
		}
	}
	if _, err := s.actionGrants(ctx, b, lease.EventID); err != nil {
		return err
	}
	pin, err := s.currentGoalTask(ctx, owner, workAccountID(ctx), b.Task.ID)
	if err != nil || pin != b.Task.Pin || b.ActorPin == "" || s.pinnedProtocolActor(ctx, "", b.Actor) != b.ActorPin {
		return errPermissionEnded
	}
	return nil
}

// The reservation and approval share the installation transaction. Even a
// process failure after the last grant update cannot strand a spent grant.
func (s *graphjinService) storeBlueprintApproval(ctx context.Context, row map[string]any, l *approvalWatchLease) error {
	d := s.workspaceDirectory
	m := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	a := permissionMemberActor(m)
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return err
	}
	return s.permissionTx(ctx, a, workspaceScope(ctx).version, config, func(c context.Context, tx *sql.Tx) error {
		c = withStoreTx(c, tx)
		var grants []permission
		var err error
		if l.Count != nil {
			var p permission
			p, err = s.claimCountApproval(c, tx, l)
			grants = []permission{p}
		} else {
			if l.Blueprint.Handoff == nil && l.Blueprint.Review == "" && !s.workflowStartCurrent(c, "", l.Blueprint.Workflow) {
				return errBlueprintTeam
			}
			grants, err = s.actionGrants(c, *l.Blueprint, "")
		}
		if err != nil {
			return err
		}
		now := time.Now()
		for _, p := range grants {
			if p.Kind == recordPolicyGrant {
				if p.remainingToday(now) == 0 || now.Unix() >= p.Expires {
					return errPermissionEnded
				}
			} else {
				p.Proposal = l.EventID
			}
			p.claim(now)
			op := a.operation(documentHash(l.EventID, p.ID))
			if err = d.savePermission(c, tx, a, p, op, l.Pin, "propose", now); err != nil {
				return err
			}
		}
		if err = s.approvalStillPermitted(c, row); err != nil {
			return err
		}
		if l.Count != nil {
			l.Count.source.stamp(row)
		} else {
			b := l.Blueprint
			source := approvalSource{bot: participantBotID(c, b.Actor.Profile)}
			if w := b.Workflow; w != nil {
				source.blueprint, source.revision = w.Definition.Name, documentHash(w.Definition)
				if w.Origin != nil {
					source.blueprint, source.revision = w.Origin.ID, w.Origin.Digest
				}
			}
			source.stamp(row)
		}
		err = s.insertApproval(c, row)
		if err != nil || l.Blueprint == nil || l.Blueprint.Workflow == nil {
			return err
		}
		return recordBlueprintAdoption(c, s.blueprintStore(), "", l.Blueprint.Workflow.Origin)
	})
}

func (s *graphjinService) proposeBlueprintAction(ctx context.Context, ns, action string, in protocolInput) (protocolResult, error) {
	return s.proposeWorkflowAction(ctx, ns, action, in, nil)
}

func (s *graphjinService) proposeWorkflowAction(ctx context.Context, ns, action string, in protocolInput, workflow *workflowBlueprintBinding) (protocolResult, error) {
	var empty protocolResult
	if ns != "" || !s.protocolsAllowed(ctx) || !s.blueprintWriteAllowed(ctx) || !protocolNumber(in.Subject) {
		return empty, errProtocol
	}
	owner, _ := artifactUserID(ctx)
	b := blueprintAction{Source: s.gj().DefaultDatabase(), Subject: in.Subject, Actor: in.protocolActor, Grants: in.Grants, Task: goalTaskBinding{ID: in.Task}, Workflow: workflow}
	prefix := goalApprovalPrefix
	deadline := time.Now().Add(s.approvalTTL())
	if action == "propose_hold" {
		q, err := s.loadReview(ctx, in.ID)
		if err != nil || q == nil || q.Blueprint == nil || q.Blueprint.Request.Check != "payment" || q.Blueprint.Request.Source != b.Source ||
			q.Blueprint.Workflow != nil && q.Blueprint.Workflow.Definition.Outcome != "hold" {
			return empty, errProtocol
		}
		result, err := s.coordinateBlueprint(ctx, ns, "check", "", in)
		if err != nil || result.Decision != "cleared" {
			return empty, errProtocol
		}
		b.Actor, b.Task.ID, b.Review, b.Version = q.Blueprint.Request.protocolActor, q.TaskID, q.ID, q.Version
		b.Workflow = q.Blueprint.Workflow
		prefix = permissionApprovalPrefix
		if q.Expires.Before(deadline) {
			deadline = q.Expires
		}
		if high, err := s.dispatchQueueHigh(ctx, b, nil); err != nil || !high {
			return empty, errQueueRecovered
		}
	} else if action != "propose_escalation" {
		return empty, errProtocol
	} else if in.ID != "" {
		q, err := s.loadReview(ctx, in.ID)
		if err != nil || q == nil || q.Blueprint == nil || q.Blueprint.Workflow == nil ||
			q.Blueprint.Workflow.Definition.Outcome != "escalate" || q.Blueprint.Request.Source != b.Source {
			return empty, errProtocol
		}
		check := in
		check.Subject = q.Blueprint.Request.Subject
		result, err := s.coordinateBlueprint(ctx, ns, "check", "", check)
		if err != nil || result.Decision != "cleared" {
			return empty, errProtocol
		}
		b.Task.ID, b.Workflow = q.TaskID, q.Blueprint.Workflow
		b.Handoff = &blueprintHandoff{ID: q.ID, Version: q.Version, Dispatch: check.Subject}
		if !s.blueprintTicketLinked(ctx, b, nil) {
			return empty, errBlueprintTicketLink
		}
		if q.Expires.Before(deadline) {
			deadline = q.Expires
		}
	}
	b.ActorPin = s.protocolAuthority(ctx, ns, b.Actor)
	pin, err := s.currentGoalTask(ctx, owner, workAccountID(ctx), b.Task.ID)
	if err != nil || pin == "" || b.ActorPin == "" {
		return empty, errProtocol
	}
	b.Task.Pin = pin
	id := prefix + documentHash("blueprint", owner, workAccountID(ctx), b)[:32]
	existing := func() bool {
		row, e := s.approvalRow(ctx, id)
		if e != nil || row == nil || !matchesThreadOwner(row, owner, workAccountID(ctx)) {
			return false
		}
		lease := storedApprovalWatchLease(row)
		return lease != nil && lease.Blueprint != nil && lease.Pin == documentHash(*lease.Blueprint) && lease.EventID == id
	}
	result := protocolResult{Decision: "held", ID: id, Summary: "Open the request in Inbox to review the exact changes. No change has been applied."}
	if existing() {
		result.Summary = "This proposal is already recorded. Check its status in Inbox."
		return result, nil
	}
	grants, err := s.actionGrants(ctx, b, "")
	if err != nil {
		return empty, err
	}
	for _, p := range grants {
		// Core reads both ticket fields together and checks their exact guards
		// in allowsRoute. A separate From check would mask a satisfied goal.
		if b.Review == "" {
			err = s.checkPermissionTransition(ctx, p)
		} else {
			_, err = s.permissionData(ctx, p)
		}
		if err != nil {
			return empty, err
		}
		meta, e := s.permissionTable(ctx, p.Scope, false)
		if e != nil || meta.PrimaryKey != "id" {
			return empty, errProtocol
		}
		b.Schema = meta.Schema
		if end := time.Unix(p.Expires, 0).UTC(); end.Before(deadline) {
			deadline = end
		}
	}
	lease := approvalWatchLease{Permission: grants[0].ID, EventID: id, Pin: documentHash(b), Expires: deadline, Blueprint: &b}
	ctx = context.WithValue(withRunOrigin(withRunThread(ctx, "", ""), runOrigin{Origin: "blueprint"}), permissionProposalKey{}, lease)
	var args map[string]any
	if b.Review != "" {
		args, err = s.permissionUpdate(ctx, grants[0])
	} else {
		key, _ := strconv.ParseInt(b.Subject, 10, 64)
		doc, vars, e := gql.Goal(gql.From("tickets").Database(b.Source).Schema(b.Schema).ByID(gql.Bind(key)).Want(gql.Values{"priority": "high", "status": "escalated"})).Build()
		if e != nil {
			return empty, e
		}
		args = map[string]any{"query": doc.String(), "variables": json.RawMessage(vars), "propose_goal": true}
	}
	if err != nil {
		return empty, err
	}
	runtime, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		return empty, err
	}
	out, approval, err := runtime.(*serviceAgentRuntime).proposeBoundWrite(ctx, args, id, nil)
	if err != nil && existing() {
		return result, nil
	}
	if err != nil {
		return empty, err
	}
	if approval == nil {
		if data, ok := out.(map[string]any); ok {
			if plan, ok := mapFromAny(data["data"])["goal"].(core.GoalPlan); ok {
				switch plan.Status {
				case "found":
					return protocolResult{Decision: "satisfied", Summary: "The ticket is already escalated with high priority. No permission was used."}, nil
				case "impossible":
					return protocolResult{Decision: plan.Status, Summary: "No available action can reach this ticket state. No approval was created."}, nil
				case "limited":
					return protocolResult{Decision: plan.Status, Summary: "The planner reached its search limit. No approval was created."}, nil
				}
			}
		}
		return empty, errProtocol
	}
	return result, nil
}

var errQueueRecovered = errors.New("The queue has recovered or its current size could not be verified. No hold was proposed.")
var errBlueprintRoute = errors.New("The planned steps exceed these permissions. No approval was created.")
var errBlueprintTicketLink = errors.New("DeepORG could not verify this ticket’s dispatch link.")

func (s *graphjinService) blueprintTicketLinked(ctx context.Context, b blueprintAction, tx *sql.Tx) bool {
	row, err := s.permissionDataTx(ctx, permission{Scope: recordScope{Source: b.Source, Table: "tickets", Record: b.Subject, Fields: []string{"dispatch_id"}}}, tx)
	return err == nil && fmt.Sprint(row["dispatch_id"]) == b.Handoff.Dispatch
}

func (s *graphjinService) currentBlueprintHandoff(ctx context.Context, b blueprintAction) (*humanReview, error) {
	ref := b.Handoff
	q, err := s.loadReview(ctx, ref.ID)
	if err != nil || q == nil || q.Blueprint == nil || !q.owned(ctx) || q.Namespace != "" ||
		q.Version != ref.Version || q.Status != reviewReady || !time.Now().Before(q.Expires) || q.TaskID != b.Task.ID ||
		q.Blueprint.Request.Source != b.Source || q.Blueprint.Request.Subject != ref.Dispatch ||
		q.Blueprint.Verdict != "cleared" || !sameWorkflowBinding(q.Blueprint.Workflow, b.Workflow) {
		return nil, errProtocol
	}
	return q, nil
}

// The browser gets choices from the owner's existing record grants. Never
// return a different recipient's permission or an arbitrary action document.
func (s *graphjinService) blueprintActionOptions(ctx context.Context, work string) (map[string]any, error) {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || work != "ticket" && work != "hold" || !s.blueprintWriteAllowed(ctx) || m.owner() != workspaceScope(ctx).membership {
		return nil, errProtocol
	}
	d := s.workspaceDirectory
	actor := permissionMemberActor(m)
	required := blueprintPermissionRequirements(work == "hold")
	requirements := make([]blueprintPermissionRequirement, 0, len(required))
	for _, tr := range required {
		requirements = append(requirements, blueprintPermissionRequirement{tr.table, tr.field, tr.from, tr.to, 1})
	}
	var choices []map[string]any
	after := ""
	for {
		page, err := d.listPermissions(ctx, actor, after)
		if err != nil {
			return nil, err
		}
		for _, p := range page {
			after = p.ID
			if p.Issuer != m.MembershipID || p.Recipient != p.Issuer || p.Kind != "record" || p.Trigger != "" || p.Proposal != "" || p.Scope.Source != s.gj().DefaultDatabase() ||
				!protocolNumber(p.Scope.Record) || s.permissionActive(ctx, d.db, m.ID, p, s.conf().storeVersion, time.Now()) != "active" {
				continue
			}
			if slices.ContainsFunc(required, func(tr blueprintTransition) bool { return tr.matches(p.Scope) }) {
				choices = append(choices, map[string]any{"id": p.ID, "name": p.Name, "authority": p.Authority, "subject": p.Scope.Record, "field": p.Scope.Fields[0], "expires": p.Expires})
			}
		}
		if len(page) < 51 {
			break
		}
	}
	var tasks []blueprintChoice
	if work == "ticket" {
		rows, err := s.internalStoreAllRows(ctx, s.storeQuery("tasks", "id goal").Where(workOwnerScope(ctx, m.owner()), gql.Eq("status", "open")))
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			tasks = append(tasks, blueprintChoice{ID: stringMapValue(row, "id"), Name: stringMapValue(row, "goal")})
		}
	}
	return map[string]any{"grants": choices, "tasks": tasks, "requirements": requirements}, nil
}

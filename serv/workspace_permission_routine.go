package serv

import (
	"context"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

// A schedule supplies only a clock. Its prompt and event cannot choose the
// record, transition, role or destination. Nothing read here is appended to
// the routine's prompt, conversation, event, webhook or delivery payload.
type permissionTick struct{ watch, event string }

func permissionClock(row map[string]any) bool {
	if !watchRowRunnable(row) || watchLifecycle(stringMapValue(row, "lifecycle")) != "ephemeral" ||
		stringMapValue(row, "schedule_cron") == "" || watchPermissionRevision(row) == "" {
		return false
	}
	cfg, enabled, err := parseWatchDeliveryConfig(jsonMapString(row, "delivery_json"))
	return err == nil && (!enabled || cfg.Kind == "inbox" || cfg.Kind == "agent" && cfg.Agent.Profile == "" && !cfg.Agent.Once && cfg.Agent.Report == nil)
}

func (s *graphjinService) checkPermissionClock(ctx context.Context, p permission) (string, error) {
	if p.Trigger == "" {
		return "", nil
	}
	if !s.watchesEnabled() || p.Recipient != p.Issuer || p.Role == workspaceIdentityRole ||
		!s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionUpdate) {
		return "", errPermissionEnded
	}
	row, err := s.internalWatchStoreRow(ctx, p.Trigger)
	if err != nil || !matchesThreadOwner(row, p.issuer(), workAccountID(ctx)) || !permissionClock(row) {
		return "", errPermissionEnded
	}
	end, ok := parseWatchTime(stringMapValue(row, "lease_expires_at"))
	if !ok || p.Expires > end.Unix() {
		return "", errPermissionInput
	}
	pin := watchReviewPin(row, "")
	if p.TriggerPin != "" && pin != p.TriggerPin {
		return "", errPermissionEnded
	}
	return pin, nil
}

var permissionTasks = mustStoreRows(permissionList.Where(gql.Match(permCol.IssuerID, "eq", gql.Param("v3")),
	gql.Match(permCol.Kind, "eq", "record")))

func (s *graphjinService) runPermissionTasks(ctx context.Context, row map[string]any, event watchDeliveryEvent) error {
	d := s.workspaceDirectory
	if d == nil || !permissionClock(row) || !watchEventLeaseMatches(row, event.EvidenceJSON) {
		return nil
	}
	account, ok := positiveWorkspaceID(event.AccountID)
	member, valid := positiveWorkspaceID(event.OwnerID)
	created, dated := parseWatchTime(event.CreatedAt)
	if !ok || !valid || !dated || event.ID == "" || event.WatchID != stringMapValue(row, "id") || !matchesThreadOwner(row, event.OwnerID, event.AccountID) {
		return nil
	}
	a := permissionActor{workspaceAdministration: workspaceAdministration{account: account, membership: member}}
	pin := watchReviewPin(row, "")
	var after string
	for {
		rows, err := accessRows(ctx, d.db, d.statement(permissionTasks), scanPermission, account, after, member)
		if err != nil {
			return err
		}
		for _, p := range rows {
			after = p.ID
			if p.Trigger != event.WatchID || p.TriggerPin != pin || p.Issuer != member || p.Recipient != member ||
				p.Proposal != "" || p.state(time.Now()) != "active" || created.Unix() <= p.Starts {
				continue
			}
			owner := s.runOwnerContext(ctx, p.issuer(), p.Role, event.AccountID, "")
			owner = context.WithValue(owner, permissionTick{}, permissionTick{event.WatchID, event.ID})
			action := "open"
			if p.Scope.To != "" {
				action = "propose"
			}
			_, err := s.usePermission(owner, a, permissionUse{ID: p.ID, Authority: p.Authority, Request: documentHash(p.ID, event.ID), Action: action})
			if err != nil && ctx.Err() == nil {
				s.notify(ctx, notification{Kind: "permission_check", Severity: notificationSeverityWarning, OwnerID: p.issuer(), AccountID: event.AccountID,
					Title: "A delegated check stopped", Body: "Open My access to review the task, record and end time.", DedupeKey: "permission-check:" + p.ID})
			}
		}
		if len(rows) < 51 {
			return nil
		}
	}
}

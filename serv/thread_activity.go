package serv

import (
	"context"
	"encoding/json"
	"strconv"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Keep operational summaries behind the same live checks as the parent run.
// In particular, a successful turn may contain a failed delegation. Neither
// the turn status nor the delegation counts prove a business result.
type threadActivity struct {
	id, thread, finished, status, messageSeq string
	delegations                              *gjagent.DelegationCounts
}

func (s *graphjinService) canReadRunActivity(ctx context.Context) bool {
	return s.threadsEnabled() && s.canReadThreadSource(ctx) && s.nativeSystemRootAccess(ctx, threadRunsRootTable, systemActionRead)
}

// Both activity counts and detail pages require the current parent grants.
// The preview stops here, before loading any reply positions or audits.
func (s *graphjinService) ownerSettledTurns(ctx context.Context, window gql.Predicate, limit int) ([]threadActivity, bool, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || !s.canReadRunActivity(ctx) {
		return nil, false, nil
	}
	scope := workOwnerScope(ctx, owner)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id thread_id status finished_at").
		Where(scope, visibleLabelRows(ctx), window, gql.In("status", []string{runStatusDone, runStatusFailed, runStatusCancelled})).
		OrderBy(gql.Desc("finished_at"), gql.Asc("id")).Limit(limit+1))
	if err != nil || len(rows) == 0 {
		return nil, false, err
	}
	partial := len(rows) > limit
	rows = rows[:min(limit, len(rows))]
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, stringMapValue(row, "thread_id"))
	}
	parents, err := s.internalStoreRows(ctx, s.storeQuery("threads", "id channel channel_ref owner_role owner_id account_id").
		Where(scope, gql.In("id", ids)).Limit(len(ids)))
	if err != nil {
		return nil, false, err
	}
	allowed := map[string]bool{}
	check := s.threadSourceCheck(ctx)
	for _, parent := range parents {
		if s.threadMetadataAllowed(ctx, parent, owner, workAccountID(ctx)) && check(parent) {
			allowed[stringMapValue(parent, "id")] = true
		}
	}
	var turns []threadActivity
	for _, row := range rows {
		thread := stringMapValue(row, "thread_id")
		if !allowed[thread] {
			continue
		}
		a := threadActivity{id: stringMapValue(row, "id"), thread: thread, finished: stringMapValue(row, "finished_at"), status: stringMapValue(row, "status")}
		turns = append(turns, a)
	}
	return turns, partial, nil
}

func (s *graphjinService) ownerRunActivity(ctx context.Context, window gql.Predicate, limit int) ([]threadActivity, bool, error) {
	turns, partial, err := s.ownerSettledTurns(ctx, window, limit)
	if err != nil || len(turns) == 0 {
		return turns, partial, err
	}
	owner, _ := artifactUserID(ctx)
	scope := workOwnerScope(ctx, owner)
	ids, runIDs := make([]string, len(turns)), make([]string, len(turns))
	byID := map[string]int{}
	for i, t := range turns {
		ids[i], runIDs[i], byID[t.id] = t.thread, t.id, i
	}
	// Reuse the exact message position and final disposition that chat saved.
	// Never load titles, message bodies or response JSON for a summary.
	replies, err := s.internalStoreRows(ctx, s.storeQuery("messages", "thread_id run_id seq status").
		Where(scope, visibleLabelRows(ctx), gql.Eq("role", "assistant"), gql.In("thread_id", ids), gql.In("run_id", runIDs)).Limit(len(runIDs)))
	if err != nil {
		return nil, false, err
	}
	for _, reply := range replies {
		i, ok := byID[stringMapValue(reply, "run_id")]
		if !ok || turns[i].thread != stringMapValue(reply, "thread_id") {
			continue
		}
		t := &turns[i]
		if seq := int64MapValue(reply, "seq"); seq > 0 {
			t.messageSeq = strconv.FormatInt(seq, 10)
		}
		if t.status == runStatusDone {
			switch status := stringMapValue(reply, "status"); status {
			case gjagent.StatusAnswered, gjagent.StatusBlocked, gjagent.StatusNeedsApproval, gjagent.StatusNeedsClarification, gjagent.StatusError:
				t.status = status
			}
		}
	}
	if s.conf().Core.Threads.DisableExecutionAudit {
		return turns, partial, nil
	}
	audits, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id execution_audit").
		Where(scope, visibleLabelRows(ctx), gql.In("id", runIDs), gql.Eq("status", runStatusDone)).Limit(len(runIDs)))
	if err != nil {
		return nil, false, err
	}
	visible := s.gj().AuditVisibility(ctx)
	for _, row := range audits {
		raw := jsonMapString(row, "execution_audit")
		var a threadAudit
		if len(raw) > maxRunAuditBytes || json.Unmarshal([]byte(raw), &a) != nil || a.Version != 1 ||
			a.Delegations == nil || a.Coverage != "complete" || a.Queries == nil || a.Truncated ||
			a.Config != s.conf().storeVersion || a.Policy != workspaceScope(ctx).version || !labelMatches(ctx, a.Inputs.LabelKey) {
			continue
		}
		for _, q := range a.Queries {
			if !s.auditQueryVisible(ctx, visible, q) {
				a.Delegations = nil
				break
			}
		}
		if i, ok := byID[stringMapValue(row, "id")]; ok && turns[i].messageSeq != "" {
			turns[i].delegations = a.Delegations
		}
	}
	return turns, partial, nil
}

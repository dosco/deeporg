package agent

import (
	"strings"
	"testing"
)

// TestWorkerRecoveryStatusEvidence exercises the first-step final that skipped
// the second read in a live run. A proposal is a historical fact only.
func TestWorkerRecoveryStatusEvidence(t *testing.T) {
	const q = "query { gj_approval(where:{id:{eq:$id}}) { id status decision_history } }"
	read := func(s *discoveryState, rows ...any) {
		s.recordExecution(toolExecuteGraphQL, map[string]any{"query": q}, map[string]any{"data": map[string]any{systemRootApproval: rows}})
	}
	parent := map[string]any{"id": "apr_original", "status": "executed", "decision_history": map[string]any{
		"recovery_approval": "apr_linked", "recovery_status": "proposed",
		"events": []any{map[string]any{"kind": "miss", "reason": "private"}},
	}}
	for _, status := range []string{"pending", "rejected", "expired", "executed"} {
		t.Run(status, func(t *testing.T) {
			s := &discoveryState{approvalReadChecked: true}
			read(s, parent)
			code, notice := pendingFinalProtocol(s.gateFinalization())
			if code != "decision_read_check" || !strings.Contains(notice, "recovery_approval") || strings.Contains(notice, "apr_") || strings.Contains(notice, "private") {
				t.Fatal("a parent alone cannot answer the current status", code, notice)
			}
			if s.gateFinalization() != "" || len(s.executions) != 1 {
				t.Fatal("repeated reminder or automatic read")
			}
			if got := s.decisionReplyEvidence(); got["current_recovery_approval_status"] != "unknown" {
				t.Fatal("proposal should not establish current status", got)
			}
			read(s, map[string]any{"id": "apr_linked", "status": status})
			if msg := s.gateFinalization(); msg != "" {
				t.Fatal(msg)
			}
			if len(s.linkedDecisionEvents) != 1 {
				t.Fatal("lost parent evidence")
			}
			if got := s.decisionReplyEvidence(); got["current_recovery_approval_status"] != status || len(got) != 2 {
				t.Fatal("missing verified linked status", got)
			}
			s.selectCachedExecution(toolExecuteGraphQL, map[string]any{"query": q}, map[string]any{"data": map[string]any{systemRootApproval: []any{parent}}})
			if got := s.decisionReplyEvidence(); got["current_recovery_approval_status"] != "unknown" {
				t.Fatal("retained child status after selecting another result", got)
			}
		})
	}
	for _, mode := range []string{"multiple", "absent", "empty", "no_link", "already_read", "refused", "failed", "after_write", "unrelated"} {
		t.Run(mode, func(t *testing.T) {
			s := &discoveryState{}
			read(s, parent)
			switch mode {
			case "multiple":
				read(s, parent, parent)
			case "absent":
				read(s, map[string]any{"id": "apr_original"})
			case "empty":
				read(s)
			case "no_link":
				read(s, map[string]any{"decision_history": map[string]any{"recovery_status": "proposed"}})
			case "already_read":
				read(s, map[string]any{"id": "apr_linked", "status": "rejected"})
			case "refused":
				s.violations = []protocolViolation{{Blocking: true}}
			case "failed":
				s.pendingFailedQueryKey = "failure"
			case "after_write":
				s.mutationAttempted = true
			case "unrelated":
				s.recordExecution(toolExecuteGraphQL, map[string]any{"query": "query { gj_approval: orders { id } }"}, map[string]any{"data": map[string]any{systemRootApproval: []any{parent}}})
			}
			if code, _ := pendingFinalProtocol(s.gateFinalization()); code == "decision_read_check" {
				t.Fatal("unexpected redirect")
			}
		})
	}
}

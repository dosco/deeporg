package agent

import (
	"context"
	"strings"
	"testing"
)

type comparingRuntime struct {
	proposingRuntime
	comparisons int
}

func (r *comparingRuntime) ProposeWrite(ctx context.Context, args map[string]any) (any, *Approval, error) {
	scenario := mapValue(mapValue(args["expect"])["scenarios"])
	if scenario["select"] == nil {
		r.comparisons++
		return map[string]any{"scenarios": map[string]any{"best": "fix"}, "executed": false, "approval_created": false}, nil, nil
	}
	return r.proposingRuntime.ProposeWrite(ctx, args)
}

func TestWorkerScenarios(t *testing.T) {
	base := &comparingRuntime{}
	rt := writeReadyRuntime(base, true)
	options := map[string]any{"options": []any{map[string]any{"name": "fix", "variables": map[string]any{}}}}
	args := map[string]any{"query": closeTicket, "expect": map[string]any{"metric_id": "open", "op": "lte", "value": "2", "within_hours": 1, "scenarios": options}}
	for i := 1; i <= 2; i++ {
		out, err := rt.ExecuteGraphQL(t.Context(), args)
		if err != nil || !strings.Contains(dumpAXValue(out), "best") || base.comparisons != i || len(base.executed) > 0 || rt.state.pendingApproval != nil || rt.state.mutationAttempted || rt.state.mutationSucceeded {
			t.Fatal(out, err, base.comparisons)
		}
	}
	options["select"], options["rationale"] = "fix", "clears the queue"
	out, err := rt.ExecuteGraphQL(t.Context(), args)
	if err != nil || rt.state.pendingApproval == nil || !strings.Contains(dumpAXValue(out), "held_for_approval") || len(base.executed) != 0 || len(base.proposed) != 1 {
		t.Fatal(out, err)
	}
}

func TestScenarioCannotBypassApproval(t *testing.T) {
	for _, value := range []any{map[string]any{"scenarios": nil}, map[string]string{"scenarios": "malformed"}, `{"scenarios":{"options":[]}}`} {
		if !HasMetricExpectation(value) {
			t.Fatal("unchecked", value)
		}
		base := &comparingRuntime{}
		rt := writeReadyRuntime(base, false)
		out, err := rt.ExecuteGraphQL(t.Context(), map[string]any{"query": closeTicket, "expect": value})
		if len(base.executed) > 0 || base.comparisons > 0 || len(base.proposed) > 0 || err == nil && !executionFailed(out) {
			t.Fatal(out, err)
		}
	}
}

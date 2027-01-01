package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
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
	rt.state.instruction = "Which option minimizes the total count of open tickets?"
	data, ok := rt.state.lastExecutionData()
	if !ok || !strings.Contains(dumpAXValue(data), "fix") || !rt.state.answerReadyForCompletion() || len(rt.state.queriesRun()) != 0 {
		t.Fatalf("trial evidence unavailable or counted as an applied query: %+v", rt.state.lastExecution)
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

// The worker needs complete variable bindings and a reviewable filter even
// on the comparison-only call. Keep both examples executable as documented.
func TestWorkerScenarioExamples(t *testing.T) {
	result, err := GuideHelp(map[string]any{"id": "go:scenarios"})
	if err != nil || result.Guide == nil {
		t.Fatal(err)
	}
	help := strings.Join(result.Guide.Limits, " ")
	for _, required := range []string{`"monitor":{"checks":3,"recover":true}`, "owner approval", "measures", "recovery_approval", "unknown"} {
		if !strings.Contains(help, required) {
			t.Fatalf("missing monitoring guidance %q", required)
		}
	}
	seen := map[string]bool{}
	for _, example := range result.Guide.Limits {
		if !strings.HasPrefix(example, "{") {
			continue
		}
		var args struct {
			Query     string
			Variables map[string]any
			Expect    struct {
				ID        string `json:"metric_id"`
				Scenarios struct {
					Select      string
					Options     []core.ScenarioOption
					Constraints []struct {
						ID string `json:"metric_id"`
					}
					Search core.ScenarioSearch
				}
			}
		}
		if err := json.Unmarshal([]byte(example), &args); err != nil {
			t.Fatal(err)
		}
		doc, err := core.ParseDocument(args.Query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id", "status", "amount"}); err != nil {
			t.Fatal(err)
		}
		s := args.Expect.Scenarios
		if s.Select != "" || args.Expect.ID == "" || len(s.Options) != 2 || !s.Search.RequireBest {
			t.Fatal(example)
		}
		var vars map[string]any
		if json.Unmarshal(s.Options[0].Variables, &vars) != nil || !reflect.DeepEqual(vars, args.Variables) {
			t.Fatal("bad preflight bindings", example)
		}
		for _, c := range s.Constraints {
			if c.ID == "" || c.ID == args.Expect.ID {
				t.Fatal("invalid constraint", example)
			}
		}
		seen[s.Search.Combine] = true
	}
	if !seen[""] || !seen["ids"] {
		t.Fatal("expected single and combined examples")
	}
}

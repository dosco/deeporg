package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"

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
		next := stringFromMap(mapValue(out), "next")
		if !strings.Contains(next, "comparison only") || !strings.Contains(next, "again before final") ||
			!strings.Contains(next, "expect.scenarios.monitor") || !strings.Contains(next, "No approval") {
			t.Fatal("comparison must distinguish finishing from submitting", out)
		}
		// The same instructions travel with the result and the finalization
		// reminder. A time window alone must not suggest an extra schedule.
		for _, rule := range []string{"keep expect.within_hours and omit expect.scenarios.monitor", "only if asked to check all limits", "only if asked to propose recovery"} {
			if !strings.Contains(next, rule) {
				t.Fatalf("missing monitoring guidance %q in %q", rule, next)
			}
		}
	}
	rt.state.instruction = "Which option minimizes the total count of open tickets?"
	data, ok := rt.state.lastExecutionData()
	if !ok || !strings.Contains(dumpAXValue(data), "fix") || !strings.Contains(dumpAXValue(data), "expect.scenarios.monitor") || !rt.state.answerReadyForCompletion() || len(rt.state.queriesRun()) != 0 {
		t.Fatalf("trial evidence unavailable or counted as an applied query: %+v", rt.state.lastExecution)
	}
	options["select"], options["rationale"] = "fix", "clears the queue"
	options["monitor"] = map[string]any{"checks": 3, "recover": true}
	out, err := rt.ExecuteGraphQL(t.Context(), args)
	if err != nil || rt.state.pendingApproval == nil || rt.state.gateFinalization() != "" || !strings.Contains(dumpAXValue(out), "held_for_approval") || len(base.executed) != 0 || len(base.proposed) != 1 {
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

func TestWorkerScenarioBoundsAndRanking(t *testing.T) {
	guide, err := GuideHelp(map[string]any{"id": "go:scenarios"})
	if err != nil || guide.Guide == nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"op=gte, value=0, prefer=min", "op=lte, value=75, prefer=max"} {
		if !strings.Contains(guide.Guide.Markdown(), rule) {
			t.Errorf("missing independent constraint and preference %q", rule)
		}
	}
	for _, rule := range []string{"gte even when minimizing", "lte even when maximizing", "Never add a no-change option", "Include every candidate in the requested starting group", "largest_read_rows", "read the candidate keys", "even if you expect it to fail a bound"} {
		if !strings.Contains(comparisonOnlyNote, rule) {
			t.Errorf("comparison worker lacks %q", rule)
		}
	}
}

func TestWorkerScenarioComparisonHandoff(t *testing.T) {
	base := &comparingRuntime{}
	rt := writeReadyRuntime(base, true)
	args := map[string]any{"query": closeTicket, "expect": map[string]any{"metric_id": "open", "scenarios": map[string]any{"options": []any{map[string]any{"name": "fix"}}}}}
	if _, err := rt.ExecuteGraphQL(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	state := rt.state
	state.instruction = "Compare only. Do not submit anything."
	runtime := newGraphJinCodeRuntime(func() any { return state.lastExecution }, nil, state.gateFinalization)
	runtime.decisionReplyEvidence = state.decisionReplyEvidence
	session, err := runtime.CreateSession(map[string]ax.Value{
		"inputs": map[string]any{"instruction": state.instruction},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	session.Execute(`await final("distilled", {});`, nil)
	session.PatchGlobals(map[string]any{"version": 1, "bindings": map[string]any{}}, nil)
	const finish = `await final("answered", {result:graphjinLastExecution.result.data});`
	first := mapValue(session.Execute(finish, nil))
	if stringFromMap(mapValue(first["result"]), "graphjin_protocol") != "scenario_intent_check" || !strings.Contains(dumpAXValue(first["logs"]), "do not propose anything") || !strings.Contains(dumpAXValue(first["logs"]), "expect.scenarios.monitor") {
		t.Fatalf("missing visible scenario instruction: %+v", first)
	}
	got := session.Execute(`await final("answered", {scenario_comparison:null});`, nil)
	evidence := mapValue(runtimeFinalEvidenceValue(got))
	if len(evidence) != 1 || mapValue(evidence["scenario_comparison"])["best"] != "fix" {
		t.Fatal("expected only the verified projection without query or inputs", evidence)
	}
	if runtimeCompletionType(got) != "final" || base.comparisons != 1 || len(base.proposed) != 0 || len(base.executed) != 0 || state.pendingApproval != nil {
		t.Fatal("comparison must finish without a proposal or another trial", got)
	}
	state.scenarioIntentChecked = false
	state.pendingFailedQueryKey = "failed"
	if got := state.gateFinalization(); !strings.HasPrefix(got, "execution_repair_required:") || state.scenarioForReply() != nil {
		t.Fatal("scenario overrode a required repair", got)
	}
	state.pendingFailedQueryKey = ""
	state.mutationAttempted = true
	if got := state.gateFinalization(); got != "" || state.scenarioForReply() != nil {
		t.Fatal("prompted after a write attempt", got)
	}
}

func TestWorkerDecisionLookupReminder(t *testing.T) {
	const help = "help:gj_approval"
	for _, mode := range []string{"detail", "search", "refused", "write", "attempt", "repair"} {
		t.Run(mode, func(t *testing.T) {
			s := &discoveryState{catalogIDs: map[string]bool{help: true}}
			if mode != "search" {
				s.catalogDetails = []string{help}
			}
			switch mode {
			case "refused":
				s.violations = []protocolViolation{{Blocking: true}}
			case "write":
				s.mutationAttempted = true
			case "attempt":
				s.executions = []map[string]any{{"has_data": false}}
			case "repair":
				s.pendingFailedQueryKey = "failed"
			}
			code, message := pendingFinalProtocol(s.gateFinalization())
			if (code == "decision_read_check") != (mode == "detail") {
				t.Fatal(mode, code, message)
			}
			if mode == "detail" && (!strings.Contains(message, "recovery_approval") || !strings.Contains(message, "Never guess") || s.gateFinalization() != "" || len(s.executions) != 0) {
				t.Fatal("expected one read reminder with no automatic call", message)
			}
		})
	}
}

func TestWorkerLinkedDecisionEvidence(t *testing.T) {
	const query = "query { gj_approval(where:{id:{eq:$id}}) { id status decision_history } }"
	for _, mode := range []string{"linked", "different", "unrelated", "missing", "blocked", "multiple", "invalid", "later"} {
		t.Run(mode, func(t *testing.T) {
			s := &discoveryState{}
			read := func(q, root string, rows ...any) {
				s.recordExecution(toolExecuteGraphQL, map[string]any{"query": q}, map[string]any{"data": map[string]any{root: rows}})
			}
			last := "miss"
			if mode == "invalid" {
				last = "private"
			}
			history := map[string]any{"recovery_approval": "apr_child", "events": []any{
				map[string]any{"kind": "approved", "reason": "secret"},
				map[string]any{"kind": "committed", "receipt": "private"},
				map[string]any{"kind": last, "measures": "private"},
			}}
			read(query, systemRootApproval, map[string]any{"id": "apr_parent", "decision_history": history})
			if got := s.decisionReplyEvidence(); got != nil {
				t.Fatal("no child read", got)
			}
			child := map[string]any{"id": "apr_child", "status": "pending"}
			switch mode {
			case "unrelated":
				read("query { orders { id } }", "orders", child)
			case "missing":
				read(query, systemRootApproval)
			case "multiple":
				read(query, systemRootApproval, child, child)
			default:
				if mode == "different" {
					child["id"] = "apr_other"
				}
				read("query { gj_approval(where:{id:{eq:$id}}) { id status } }", systemRootApproval, child)
				if mode == "later" {
					read("query { orders {id} }", "orders", child)
				}
				if mode == "blocked" {
					s.violations = []protocolViolation{{Blocking: true}}
				}
			}
			got := s.decisionReplyEvidence()
			if mode == "linked" {
				b, _ := json.Marshal(got)
				if string(b) != `{"current_recovery_approval_status":"pending","original_decision_history_event_kinds":["approved","committed","miss"]}` {
					t.Fatal(string(b))
				}
			} else if got != nil {
				t.Fatal("carried unrelated decision history", got)
			}
		})
	}
}

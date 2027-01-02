package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

type jointTestRuntime struct {
	comparingRuntime
	calls int
}

func (r *jointTestRuntime) PlanObjectives(_ context.Context, input any) (any, error) {
	r.calls++
	return map[string]any{"data": map[string]any{"feasibility": map[string]any{"status": "infeasible", "answer": "Infeasible"}}}, nil
}

func TestFeasibilityWorker(t *testing.T) {
	r := &jointTestRuntime{}
	p := newProtocolRuntime(r, "joint search", "", 10, nil, nil, CatalogSearchFeatures{})
	args := map[string]any{"objectives": map[string]any{"measures": "private"}}
	if _, e := p.planObjectives(t.Context(), args); e == nil {
		t.Fatal("unbound write runtime")
	}
	p.readOnly = true
	for _, bad := range []map[string]any{{}, {"query": "mutation", "objectives": 1}, {"objectives": 1, "namespace": "another"}, {"objectives": 1, "propose_goal": true}} {
		if _, e := p.planObjectives(t.Context(), bad); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := p.planObjectives(t.Context(), args); e != nil || r.calls != 1 || p.state.pendingApproval != nil || p.state.mutationAttempted || len(p.state.executions) != 1 || p.state.executions[0]["objective_search"] != true || strings.Contains(dumpAXValue(p.state.actions), "private") {
		t.Fatal(e, p.state.actions)
	}
	var a Agent
	tools := a.tools(t.Context(), Request{FeasibilityOnly: true}, p)
	if len(tools) != 2 || len(tools[1].Args) != 1 || tools[1].Args["objectives"].Name != "objectives" {
		t.Fatal(tools)
	}
	ordinary := a.tools(t.Context(), Request{}, p)
	for _, tool := range ordinary {
		if _, ok := tool.Args["objectives"]; ok {
			t.Fatal("leaked scoped planner")
		}
	}
}

func TestFeasibilityDelegation(t *testing.T) {
	for _, status := range []string{StatusAnswered, StatusError} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			r := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
				if !d.Feasibility || !d.ReadOnly || d.Compare || d.Goal || d.Proposal || d.Objective || d.ReplyTo != nil {
					t.Errorf("bad mode %+v", d)
				}
				calls++
				return Response{Status: status, Answer: "verified", Data: map[string]any{"feasibility": "report"}}, nil
			}}}
			args := func(mode string) map[string]ax.Value {
				return map[string]ax.Value{"mode": mode, "questions": ax.Array("joint plan")}
			}
			if _, e := r.ask(t.Context(), args("feasibility")); e == nil {
				t.Fatal("disabled")
			}
			r.lead.Feasibility = true
			keep := args("feasibility")
			keep["keep_open"] = true
			if _, e := r.ask(t.Context(), keep); e == nil {
				t.Fatal("retained private planning worker")
			}
			for range 2 {
				if _, e := r.ask(t.Context(), args("feasibility")); e != nil {
					t.Fatal(e)
				}
			}
			if calls != 1 {
				t.Fatal("repeated search")
			}
			if _, e := r.ask(t.Context(), args("propose")); e == nil {
				t.Fatal("submission in planning turn")
			}
			result := r.finish(Response{Status: StatusAnswered, Answer: "model guess"}, nil)
			if status == StatusAnswered && result.Answer != "verified" {
				t.Fatal(result.Answer)
			}
			raw, _ := json.Marshal(result)
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			var replay Response
			if e := dec.Decode(&replay); e != nil {
				t.Fatal(e)
			}
			for _, response := range []Response{result, replay} {
				counts := response.DelegationCounts()
				if counts == nil || counts.Total != 1 || (counts.Errors == 1) != (status == StatusError) {
					t.Fatalf("bad delegation counts for %s: %+v", status, counts)
				}
				data := response.Data.(map[string]any)["delegations"].([]any)
				proof := response.Evidence.(map[string]any)["delegations"].([]any)
				if len(data) != 1 || len(proof) != 1 || data[0].(map[string]any)["status"] != status {
					t.Fatal(data, proof)
				}
			}
		})
	}
}

func TestFeasibilityGuide(t *testing.T) {
	for _, term := range []string{"coordinated objectives", "infeasible constraints", "capacity headroom", "joint plans"} {
		hits, e := GuideHelp(map[string]any{"search": term})
		if e != nil || len(hits.Matches) == 0 || hits.Matches[0].ID != "go:feasibility" {
			t.Error(term, hits, e)
		}
	}
	g, e := GuideHelp(map[string]any{"id": "go:feasibility"})
	if e != nil || g.Guide == nil {
		t.Fatal(e)
	}
	skill := strings.Join(g.Guide.Limits, "\n")
	if !strings.Contains(skill, "Omit reserve") || !strings.Contains(skill, "headroom") || strings.Contains(skill, `reserve:"`) {
		t.Fatal("teach the worker to measure spare capacity without pre-filling a reserve")
	}
	for _, term := range []string{"PlanObjectives", "metric_name", "reserve", "gap", "rollback", "infeasible"} {
		if !strings.Contains(g.Guide.Markdown(), term) {
			t.Error(term)
		}
	}
}

func TestFeasibilityWorkerHandoff(t *testing.T) {
	rt := &jointTestRuntime{}
	p := &fakeProgram{output: map[string]ax.Value{"status": StatusAnswered, "answer": "Infeasible"}}
	runner := newAgent(Config{ReadOnly: true, MaxSteps: 5}, rt,
		WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }),
		WithProgramFactory(func(_ string, options map[string]ax.Value) Program {
			p.options = options
			p.onForward = func(p *fakeProgram) {
				tools := toolsByName(t, p.options)
				if len(tools) != 2 || tools["execute_graphql"].Name == "" || tools["graphql_help"].Name == "" {
					t.Fatal(sortedKeys(tools))
				}
				if !strings.Contains(dumpAXValue(p.options["skills"]), skillFeasibility) || strings.Contains(dumpAXValue(p.options["instructionAddenda"]), "query_catalog") {
					t.Fatal("worker received conflicting instructions")
				}
				for _, key := range []string{"context", "catalog_facets"} {
					s := dumpAXValue(p.forwardValues[key])
					if !strings.Contains(s, "review minutes") || strings.Contains(s, protocolContextKey) {
						t.Fatalf("wrong scope in %s: %s", key, s)
					}
				}
				callProgramTool(t, p, "execute_graphql", map[string]ax.Value{"objectives": map[string]any{"measures": []any{map[string]string{"metric_name": "review minutes", "op": "lte", "value": "60"}}}})
			}
			return p
		}))
	resp, err := runner.Run(t.Context(), Request{FeasibilityOnly: true, Instruction: "Can we fit into 60 review minutes?", Context: map[string]any{"metrics_and_units": map[string]string{"review minutes": "minutes"}}})
	if err != nil || rt.calls != 1 || resp.Status != StatusAnswered || resp.Approval != nil {
		t.Fatal(rt.calls, resp, err)
	}
}

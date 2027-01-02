package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/dosco/graphjin/core/v4"
)

type analysisTestRuntime struct {
	comparingRuntime
	calls int
}

func (r *analysisTestRuntime) AnalyzeMetrics(context.Context, any) (any, error) {
	r.calls++
	return map[string]any{"data": map[string]any{"analysis": map[string]any{"answer": "verified"}}}, nil
}

func TestMetricAnalysisWorker(t *testing.T) {
	rt := &analysisTestRuntime{}
	a := new(Agent)
	p := newProtocolRuntime(rt, "which rows changed?", "", 10, nil, nil, CatalogSearchFeatures{})
	args := map[string]any{"analysis": map[string]string{"from": "private"}}
	if _, e := p.analyzeMetrics(t.Context(), args); e == nil {
		t.Fatal("unscoped execution")
	}
	p.readOnly = true
	for _, bad := range []map[string]any{{}, {"analysis": 1, "query": "mutation"}, {"analysis": 1, "namespace": "other"}, {"analysis": 1, "propose_goal": true}, {"objectives": 1}} {
		if _, e := p.analyzeMetrics(t.Context(), bad); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := p.analyzeMetrics(t.Context(), args); e != nil || rt.calls != 1 || len(p.state.executions) != 1 || p.state.executions[0]["metric_analysis"] != true || p.state.pendingApproval != nil || p.state.mutationAttempted || strings.Contains(dumpAXValue(p.state.actions), "private") {
		t.Fatal(e, p.state.actions)
	}
	for mode, guide := range map[string]string{"impact": "go:impact_analysis", "metric_history": "go:metric_history"} {
		tools := a.tools(t.Context(), Request{Analysis: mode}, p)
		if len(tools) != 2 || len(tools[1].Args) != 1 || tools[1].Args["analysis"].Name != "analysis" {
			t.Fatal(tools)
		}
		g, ok := core.LookupGuide(guide)
		if !ok || len(g.Questions) < 2 || !strings.Contains(strings.Join(g.Limits, " "), "execute_graphql({analysis:") {
			t.Fatal(g)
		}
	}
	for _, tool := range a.tools(t.Context(), Request{}, p) {
		if _, ok := tool.Args["analysis"]; ok {
			t.Fatal("analysis exposed to ordinary worker")
		}
	}
}

func TestMetricAnalysisDelegation(t *testing.T) {
	for _, mode := range []string{"impact", "metric_history"} {
		for _, status := range []string{StatusAnswered, StatusError} {
			t.Run(mode+"/"+status, func(t *testing.T) {
				calls := 0
				r := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
					if d.Analysis != mode || !d.ReadOnly || d.Compare || d.Feasibility || d.Objective || d.Goal || d.Proposal || d.ReplyTo != nil || d.KeepOpen {
						t.Errorf("unsafe delegation %+v", d)
					}
					calls++
					return Response{Status: status, Answer: "verified", Data: map[string]any{"analysis": "verified"}}, nil
				}}}
				args := func(m string) map[string]ax.Value {
					return map[string]ax.Value{"mode": m, "questions": ax.Array("change")}
				}
				if _, e := r.ask(t.Context(), args(mode)); e == nil {
					t.Fatal("disabled mode")
				}
				r.lead.Impact, r.lead.MetricHistory = true, true
				for _, bad := range []map[string]ax.Value{{"mode": mode, "questions": ax.Array("a", "b")}, {"mode": mode, "questions": ax.Array("a"), "keep_open": true}, {"mode": mode, "questions": ax.Array("a"), "reply_to": "private"}} {
					if _, e := r.ask(t.Context(), bad); e == nil {
						t.Fatal("retained or batched worker")
					}
				}
				for range 2 {
					if _, e := r.ask(t.Context(), args(mode)); e != nil {
						t.Fatal(e)
					}
				}
				if calls != 1 {
					t.Fatal(calls)
				}
				if _, e := r.ask(t.Context(), args("propose")); e == nil {
					t.Fatal("proposal from analysis")
				}
				result := Response{Status: StatusAnswered, Answer: "model guess"}
				r.checkComparison(&result)
				result = r.finish(result, nil)
				if status == StatusAnswered && result.Answer != "verified" || status == StatusError && result.Status == StatusAnswered {
					t.Fatal(result)
				}
				raw, _ := json.Marshal(result)
				var replay Response
				dec := json.NewDecoder(strings.NewReader(string(raw)))
				dec.UseNumber()
				if e := dec.Decode(&replay); e != nil {
					t.Fatal(e)
				}
				for _, v := range []Response{result, replay} {
					counts := v.DelegationCounts()
					if counts == nil || counts.Total != 1 || (counts.Errors == 1) != (status == StatusError) {
						t.Fatal(counts)
					}
				}
			})
		}
	}
}

package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestPlanEvidenceSkills(t *testing.T) {
	for term, id := range map[string]string{
		"Show the arithmetic behind this plan":              "go:plan_evidence",
		"Compare alternative limits":                        "go:explore_objectives",
		"Which lots are essential to keep a feasible plan?": "go:protect_objectives",
		"VerifyObjectives":                                  "go:plan_evidence",
		"ProjectObjectives":                                 "go:protect_objectives",
	} {
		hits, err := GuideHelp(map[string]any{"search": term})
		if err != nil || len(hits.Matches) == 0 || hits.Matches[0].ID != id {
			t.Fatal(term, hits, err)
		}
		guide, err := GuideHelp(map[string]any{"id": id})
		if err != nil || guide.Guide == nil || len(guide.Guide.Examples) == 0 || len(guide.Guide.Questions) < 2 {
			t.Fatal(id, err)
		}
		if id != "go:explore_objectives" && !strings.Contains(strings.Join(guide.Guide.Limits, " "), "execute_graphql") {
			t.Fatal("missing skill", id)
		}
	}
}

func TestPlanEvidenceDelegation(t *testing.T) {
	for _, mode := range []string{"explain_plan", "protect"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			raw := json.RawMessage(`{"fingerprint":"abc"}`)
			r := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
				if !d.ReadOnly || d.PlanMode != mode || !d.Feasibility || d.Proposal || d.Objective || d.Analysis != "" || d.ReplyTo != nil || d.KeepOpen {
					t.Fatalf("bad request %+v", d)
				}
				calls++
				return Response{Status: StatusAnswered, Answer: "verified", PlanReview: raw}, nil
			}}}
			args := map[string]ax.Value{"mode": mode, "questions": ax.Array("show your work")}
			if _, err := r.ask(t.Context(), args); err == nil {
				t.Fatal("disabled")
			}
			r.lead.Feasibility = true
			args["keep_open"] = true
			if _, err := r.ask(t.Context(), args); err == nil {
				t.Fatal("retained handle")
			}
			delete(args, "keep_open")
			for range 2 {
				result, err := r.ask(t.Context(), args)
				if err != nil || strings.Contains(stringifyPlanTest(result), "fingerprint") {
					t.Fatal("unsafe model view", err)
				}
			}
			if _, err := r.ask(t.Context(), map[string]ax.Value{"mode": "propose", "questions": ax.Array("submit")}); err == nil {
				t.Fatal("write after read")
			}
			out := r.finish(Response{Status: StatusAnswered, Answer: "guess"}, nil)
			if calls != 1 || string(out.PlanReview) != string(raw) || out.Answer != "verified" || out.DelegationCounts().Total != 1 {
				t.Fatal(out)
			}
			var saved Response
			if err := json.Unmarshal([]byte(stringifyPlanTest(out)), &saved); err != nil || saved.DelegationCounts().Total != 1 || string(saved.PlanReview) != string(raw) {
				t.Fatal(saved, err)
			}
		})
	}
}

func stringifyPlanTest(v any) string { raw, _ := json.Marshal(v); return string(raw) }

type planEvidenceRuntime struct {
	jointTestRuntime
	payload any
}

func (p *planEvidenceRuntime) PlanObjectives(ctx context.Context, input any) (any, error) {
	p.payload = input
	return p.jointTestRuntime.PlanObjectives(ctx, input)
}

func TestPlanEvidenceWorker(t *testing.T) {
	for mode, skill := range map[string]string{"protect": skillProtectObjectives, "explain_plan": skillPlanEvidence} {
		t.Run(mode, func(t *testing.T) {
			rt := &planEvidenceRuntime{}
			p := &fakeProgram{output: map[string]ax.Value{"status": StatusAnswered, "answer": "Infeasible"}}
			obj := map[string]any{"measures": []any{map[string]string{"metric_name": "review minutes", "op": "lte", "value": "60"}}}
			if mode == "protect" {
				obj["unavailable"] = []string{"9007199254740993"}
			}
			runner := newAgent(Config{ReadOnly: true, MaxSteps: 5}, rt,
				WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }),
				WithProgramFactory(func(_ string, options map[string]ax.Value) Program {
					p.options = options
					p.onForward = func(p *fakeProgram) {
						tools := toolsByName(t, p.options)
						skills := dumpAXValue(p.options["skills"])
						if len(tools) != 2 || tools["execute_graphql"].Name == "" || tools["graphql_help"].Name == "" || !strings.Contains(skills, skill) || strings.Contains(skills, skillFeasibility) {
							t.Fatal(skills, sortedKeys(tools))
						}
						callProgramTool(t, p, "execute_graphql", map[string]ax.Value{"objectives": obj})
					}
					return p
				}))
			resp, err := runner.Run(t.Context(), Request{FeasibilityOnly: true, PlanMode: mode, Instruction: "Which reports fit in 60 review minutes?", Context: map[string]any{"metrics_and_units": map[string]string{"review minutes": "minutes"}}})
			if err != nil || rt.calls != 1 || resp.Status != StatusAnswered || stringifyPlanTest(rt.payload) != stringifyPlanTest(obj) || strings.Contains(stringifyPlanTest(resp.Actions), "9007199254740993") {
				t.Fatal(rt.payload, resp, err)
			}
		})
	}
}

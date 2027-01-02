package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

var evidenceCases = []struct{ question, primary, limit, record string }{
	{"Maximize assigned pages for study reports. We need at least 20 assigned pages and at most 120 review minutes.", "20", "120", "2"},
	{"Maximize morning load. We need at least 10000 grams of morning load and at least 10000 grams of afternoon load.", "10000", "10000", "1"},
	{"Minimize queued panels. We need at most 44 queued panels and at most 90 minutes of inspection time.", "44", "90", "2"},
	{"Minimize matched balance. Keep matched balance at least 0 cents with at least 2 matched entries.", "0", "2", "1"},
}

func evidenceQuestion(i int, mode string) string {
	c := evidenceCases[i]
	if mode == "protect" {
		return c.question + " Can we still meet both targets if " + scenarioDomains[i].noun + " " + c.record + " is unavailable for a new assignment? Which options remain? Don't change anything."
	}
	return c.question + " Show me the arithmetic and record IDs behind the best plan and why an alternative fails. Don't change anything."
}

func runPlanEvidence(t *testing.T, f *objectiveFixture, i int, mode string) (*feasibilityRuntime, gjagent.Response) {
	t.Helper()
	rt, ctx := planFixture(t, f, evidenceQuestion(i, mode))
	rt.mode = mode
	input := feasibilityInput(f, i)
	m := input["measures"].([]map[string]any)
	m[0]["value"] = evidenceCases[i].primary
	m[1]["value"] = evidenceCases[i].limit
	delete(m[1], "reserve")
	if mode == "protect" {
		input["unavailable"] = []string{evidenceCases[i].record}
	}
	fake := runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
		if _, err := rt.PlanObjectives(ctx, input); err != nil {
			t.Fatal(err)
		}
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "unsupported"}, nil
	})
	resp, err := (feasibilityWorker{fake, rt}).Run(ctx, gjagent.Request{FeasibilityOnly: true, PlanMode: mode})
	if err != nil || resp.Answer == "unsupported" || len(resp.PlanReview) == 0 {
		t.Fatal(resp.Answer, err)
	}
	return rt, resp
}

// Replay from the original question and saved typed inputs under current
// access. Compare every sentence, including any requested extra arithmetic.
// The fixtures independently check the expected figures and recommendation.
func assertPlanReplay(t *testing.T, f *objectiveFixture, question string, resp gjagent.Response) *core.FeasibilityReport {
	t.Helper()
	var saved planReview
	if json.Unmarshal(resp.PlanReview, &saved) != nil || saved.Fingerprint == "" {
		t.Fatal("missing verified plan")
	}
	rt, ctx := planFixture(t, f, question)
	if _, err := rt.PlanObjectives(ctx, saved.Spec); err != nil || rt.report == nil || rt.answer != resp.Answer {
		t.Fatalf("plan replay disagreed with the complete answer: %v", err)
	}
	var checked planReview
	if json.Unmarshal(rt.review, &checked) != nil || checked.Fingerprint != saved.Fingerprint || checked.Binding != saved.Binding {
		t.Fatal("replay changed the search evidence or caller scope")
	}
	return rt.report
}

func checkPlanEvidence(t *testing.T, f *objectiveFixture, i int, mode string, resp gjagent.Response) {
	t.Helper()
	if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || len(resp.Errors) > 0 || len(resp.PlanReview) == 0 {
		t.Fatalf("missing plan %s %.500s", resp.Status, resp.Answer)
	}
	assertPlanReplay(t, f, evidenceQuestion(i, mode), resp)
	view, err := f.s.recheckPlan(f.ctx, resp.PlanReview, planInspection{})
	if err != nil || !view.Matches || view.Protection.Before != 1 || !strings.Contains(resp.Answer, "No changes were made") {
		t.Fatal(view.Protection, view.Matches, resp.Answer, err)
	}
	if mode == "protect" {
		if view.Protection.Status != "blocked" || view.Best != "" || len(view.Protection.Unavailable) != 1 || view.Protection.Unavailable[0].ID != evidenceCases[i].record || !strings.Contains(resp.Answer, "0 of 1 feasible plans") || !strings.Contains(resp.Answer, "restore feasibility") {
			t.Fatal(view.Protection, resp.Answer)
		}
	} else {
		if view.Best == "" || len(view.Protection.Required) != 1 || view.Protection.Required[0].ID != evidenceCases[i].record || !strings.Contains(resp.Answer, "Rejected") || !strings.Contains(resp.Answer, "(ID ") || !strings.Contains(resp.Answer, "Projected ") {
			t.Fatal(view.Protection, resp.Answer)
		}
		for _, c := range view.Choices {
			if c.Name == view.Best {
				for _, m := range c.Metrics {
					expected := f.d.primary.totals[f.d.winner]
					if m.Label == f.d.limit.name {
						expected = f.d.limit.totals[f.d.winner]
					}
					if m.Total != expected || !strings.Contains(resp.Answer, "= "+objectiveAmount(expected, m.Unit)+".") {
						t.Fatal(m, resp.Answer)
					}
				}
			}
		}
	}
	f.count(t, 0)
	f.check(t, 0)
	if rows, e := f.s.internalStoreAllRows(f.ctx, f.s.storeQuery("watches", watchStoreFields)); e != nil || len(rows) != 0 {
		t.Fatal("unexpected watch", e)
	}
}

func TestPlanEvidenceDomains(t *testing.T) {
	for i, d := range scenarioDomains {
		for _, mode := range []string{"explain_plan", "protect"} {
			t.Run(d.name+"/"+mode, func(t *testing.T) {
				f := newObjectiveFixture(t, i)
				f.db.SetMaxOpenConns(1)
				_, resp := runPlanEvidence(t, f, i, mode)
				checkPlanEvidence(t, f, i, mode, resp)
			})
		}
	}
}

// Lead and worker can independently recognize the request for detail.
// A general joint search uses exactly the same typed arguments and guards.
func TestPlanEvidenceGeneralWorker(t *testing.T) {
	for _, mode := range []string{"protect", "explain_plan"} {
		t.Run(mode, func(t *testing.T) {
			f := newObjectiveFixture(t, 2)
			rt, ctx := planFixture(t, f, evidenceQuestion(2, mode))
			input := feasibilityInput(f, 4)
			if mode == "protect" {
				input["unavailable"] = []string{"Lot 2"}
				if _, err := rt.PlanObjectives(ctx, input); err == nil || !strings.Contains(err.Error(), "digits") || rt.report != nil {
					t.Fatal(err)
				}
				input["unavailable"] = []string{"2"}
			} else {
				input["explain"] = true
			}
			if _, err := rt.PlanObjectives(ctx, input); err != nil {
				t.Fatal(err)
			}
			checkPlanEvidence(t, f, 2, mode, gjagent.Response{Status: gjagent.StatusAnswered, Answer: rt.answer, PlanReview: rt.review})
		})
	}
}

func TestPlanEvidencePrivateReplay(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	rt, resp := runPlanEvidence(t, f, 2, "explain_plan")
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: resp})
	result := askMetricTask(t, f.s, f.ctx, "", evidenceQuestion(2, "explain_plan"))
	rows, err := f.s.threadMessages(f.ctx, result.ThreadID)
	if err != nil || len(rows) < 2 {
		t.Fatal(len(rows), err)
	}
	cmd := planInspection{Thread: result.ThreadID, Message: stringMapValue(rows[len(rows)-1], "id")}
	v, err := f.s.inspectPlan(f.ctx, cmd)
	if err != nil || !v.Matches || len(v.Choices) != 4 || len(v.Candidates) != 2 {
		t.Fatal(v, err)
	}
	h := &HttpService{}
	h.Store(f.s)
	post := func(ctx context.Context, body string, expected int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/agent/metrics?view=plan", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.AgentMetrics(nil, nil).ServeHTTP(w, req)
		if w.Code != expected || strings.Contains(w.Body.String(), "metric_id") || strings.Contains(w.Body.String(), "mutation ") || strings.Contains(w.Body.String(), "guard") {
			t.Fatalf("%d %.320s", w.Code, w.Body.String())
		}
	}
	post(f.ctx, mustMarshalString(cmd), 200)
	post(f.ctx, `{"choice":"plan_1","query":"mutation { x }"}`, 400)
	for _, ctx := range []context.Context{approvalUserCtx("other"), metricMember("user", "other"), withAgentCaller(f.ctx), core.WithRequestAccess(f.ctx, core.RequestAccess{Sources: map[string]bool{}})} {
		if x, err := f.s.inspectPlan(ctx, cmd); err == nil || x.Snapshot != "" {
			t.Fatal("unauthorized", x)
		}
	}
	cmd.Snapshot = v.Snapshot
	cmd.Choice = v.Best
	cmd.Measure = "m2"
	detail, err := f.s.inspectPlan(f.ctx, cmd)
	if err != nil || len(detail.Records) != 2 || detail.Records[0].After != "70" || detail.Records[1].After != "10" {
		t.Fatal(detail, err)
	}
	cmd.Choice = ""
	cmd.Variation = &core.ObjectiveVariation{Limits: map[string]string{"m2": "79"}}
	changed, err := f.s.inspectPlan(f.ctx, cmd)
	if err != nil || changed.Best != "" || changed.Protection.Status != "blocked" {
		t.Fatal(changed, err)
	}
	cmd.Remember = true
	cmd.Measure = ""
	for i := 0; i < 2; i++ {
		saved, e := f.s.inspectPlan(f.ctx, cmd)
		if e != nil || len(saved.History) != 1 || saved.History[0].Variation.Limits["m2"] != "79" || saved.History[0].Remaining != 0 {
			t.Fatal("comparison", i, "can update", changed.CanRemember, saved.History, e)
		}
	}
	cmd.Remember = false
	cmd.Variation = nil
	cmd.Measure = "m2"
	transcript, err := f.s.threadMessages(f.ctx, result.ThreadID)
	if err != nil || len(transcript) != len(rows) || strings.Contains(mustMarshalString(transcript), "plan_checks") || strings.Contains(mustMarshalString(transcript), `"79"`) {
		t.Fatal("history leaked", err)
	}
	if _, err = f.db.Exec("UPDATE pcb_lots SET machine_minutes=85 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.inspectPlan(f.ctx, cmd); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal("stale", err)
	}
	post(f.ctx, mustMarshalString(cmd), 409)
	cmd.Snapshot, cmd.Measure = "", ""
	newer, err := f.s.inspectPlan(f.ctx, cmd)
	if err != nil || newer.Matches || newer.Best != "" || newer.Snapshot == v.Snapshot {
		t.Fatal("refresh", newer, err)
	}
	if len(newer.History) != 1 || newer.History[0].Variation != nil || newer.History[0].Status != "" || newer.History[0].Snapshot != "" {
		t.Fatal("stale inputs leaked", newer.History)
	}
	if err = f.s.undoMetric(f.ctx, "", rt.allowed["queued panels"]); err != nil {
		t.Fatal(err)
	}
	post(f.ctx, mustMarshalString(cmd), 404)
}

func TestPlanEvidenceHistoryBounds(t *testing.T) {
	var history []planCheck
	for i := 0; i < 40; i++ {
		entry := planCheck{Snapshot: fmt.Sprint(i), Variation: &core.ObjectiveVariation{Limits: map[string]string{"m1": fmt.Sprint(i)}}}
		got, raw, err := recordPlanCheck(history, entry)
		if err != nil || len(raw) > maxPlanCheckBytes || len(got) != min(12, i+1) || got[0].Snapshot != entry.Snapshot {
			t.Fatal(i, len(got), err)
		}
		history = got
	}
	large := planCheck{Snapshot: "next", Variation: &core.ObjectiveVariation{Unavailable: []core.ObjectiveRow{{ID: strings.Repeat("x", 15750)}}}}
	got, raw, err := recordPlanCheck(history, large)
	if err != nil || len(raw) > maxPlanCheckBytes || len(got) >= 12 {
		t.Fatal(len(raw), len(got), err)
	}
	large.Variation.Unavailable[0].ID += strings.Repeat("a", 2000)
	if _, _, err = recordPlanCheck(history, large); err != core.ErrObjectiveVariation {
		t.Fatal(err)
	}
}

func TestPlanEvidenceUntrustedInput(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	rt, ctx := planFixture(t, f, feasibilityCases[4].question)
	rt.mode = "protect"
	for _, ids := range []any{[]string{"44"}, []string{"90"}, []string{"2"}, []string{"3"}, []int{2}, []string{"1", "1", "1", "1", "1"}} {
		input := feasibilityInput(f, 4)
		input["unavailable"] = ids
		if _, e := rt.PlanObjectives(ctx, input); e == nil {
			t.Fatal(ids)
		}
	}
	if _, err := f.s.recheckPlan(f.ctx, json.RawMessage(`{"binding":"fake","fingerprint":"fake"}`), planInspection{}); err == nil {
		t.Fatal("forged")
	}
}

func TestLivePlanEvidenceLead(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LEAD_LIVE") != "1" {
		t.Skip("opt-in Luna evaluation")
	}
	for i, d := range scenarioDomains {
		for _, mode := range []string{"explain_plan", "protect"} {
			t.Run(fmt.Sprintf("%s/%s", d.name, mode), func(t *testing.T) {
				t.Parallel()
				f := newObjectiveFixture(t, i, liveReviewConfig)
				cfg := agentConfigFromService(f.s.conf())
				lead := cfg.LeadModelConfig()
				t.Logf("lead=%s/%s worker=%s/%s", lead.Provider, lead.Model, cfg.Provider, cfg.Model)
				if lead.Provider != "openai" || lead.Model != "gpt-6-luna" || cfg.Provider != lead.Provider || cfg.Model != lead.Model {
					t.Fatal("expected Luna")
				}
				resp := askMetricTask(t, f.s, f.ctx, "", evidenceQuestion(i, mode))
				t.Logf("%s %.720s errors=%v", resp.Status, resp.Answer, resp.Errors)
				if len(resp.PlanReview) == 0 {
					t.Logf("delegations %.2200s actions %.3800s", mustMarshalString(resp.Data), mustMarshalString(resp.Actions))
				}
				if gjagent.SummarizeUsage(resp.Usage).LLMCalls == 0 {
					t.Fatal("no live calls")
				}
				checkPlanEvidence(t, f, i, mode, resp.Response)
			})
		}
	}
}

// Run the same questions through the private worker without the lead. Only
// names, units and the person's question are available to the model.
func TestLivePlanEvidenceWorker(t *testing.T) {
	if os.Getenv("GJ_PLAN_WORKER_LIVE") != "1" {
		t.Skip("opt-in Luna evaluation")
	}
	for i, d := range scenarioDomains {
		for _, mode := range []string{"explain_plan", "protect"} {
			t.Run(d.name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				f := newObjectiveFixture(t, i, liveReviewConfig)
				cfg := agentConfigFromService(f.s.conf())
				t.Logf("worker=%s/%s", cfg.Provider, cfg.Model)
				if cfg.Provider != "openai" || cfg.Model != "gpt-6-luna" {
					t.Fatal("expected Luna")
				}
				ctx := withRunOrigin(context.WithValue(withAgentCaller(f.ctx), comparisonChatKey{}, true), runOrigin{Origin: approvalOriginChat})
				req := gjagent.Request{Instruction: evidenceQuestion(i, mode)}
				if err := f.s.ensureOperating(ctx, &req); err != nil {
					t.Fatal(err)
				}
				ctx = context.WithValue(ctx, operatingKey{}, req.Operating)
				d := gjagent.DelegateRequest{Index: 1, Question: req.Instruction, ReadOnly: true, Feasibility: true, PlanMode: mode, Observer: func(e gjagent.ActionEvent) {
					t.Logf("%s %s %.180s", e.Tool, e.Status, e.Error)
				}}
				response, err := (leadRunner{service: f.s, conf: cfg}).planObjectives(ctx, req, d)
				if err != nil || gjagent.SummarizeUsage(response.Usage).LLMCalls == 0 {
					t.Fatal(err, response.Status, response.Errors)
				}
				checkPlanEvidence(t, f, i, mode, response)
			})
		}
	}
}

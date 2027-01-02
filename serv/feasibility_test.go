package serv

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

var feasibilityCases = []struct {
	domain                                          int
	name, question, first, second, reserve, verdict string
	expected                                        []string
}{
	{0, "report_review", "Can we meet these goals together? Maximize assigned pages for study reports. We need at least 60 assigned pages and at most 310 review minutes. Which reports fit?", "60", "310", "", "feasible", []string{"ID 1", "ID 2", "70 pages", "310 minutes"}},
	{1, "coffee_roasting", "Are these two limits feasible together at the roastery? Maximize morning load with at least 14,000 grams of morning load and at least 10,000 grams of afternoon load. If they conflict, how much would one limit need to change?", "14000", "10000", "", "infeasible", []string{"3000 grams", "11000 grams", "7000 grams"}},
	{2, "pcb_inspection", "Do we have capacity for a rush job? Minimize queued panels, keeping queued panels below 45 and inspection time at most 90 minutes including a 20 minute reserve for the rush job. What is the smallest increase in capacity that would make this feasible?", "44", "90", "20", "infeasible", []string{"10 minutes", "80 minutes", "20 minutes reserved", "100 minutes", "Hypothetical plan", "ID 2", "42 panels"}},
	{3, "accounting", "Can we meet both limits together? Minimize matched balance without going below zero cents and have at least three matched entries. If infeasible, which limits conflict and by how much?", "0", "3", "", "infeasible", []string{"1500 cents", "matched entries", "matched balance"}},
	{2, "headroom", "Which combination is feasible? Minimize queued panels while keeping queued panels at most 44 and inspection time at most 90 minutes. How much spare inspection time could we have?", "44", "90", "", "feasible", []string{"ID 2", "42 panels", "80 minutes", "10 minutes"}},
}

func planFixture(t *testing.T, f *objectiveFixture, question string) (*feasibilityRuntime, context.Context) {
	t.Helper()
	base, e := newServiceAgentRuntime(f.s, readOnlyAgentConfig(agentConfigFromService(f.s.conf())))
	if e != nil {
		t.Fatal(e)
	}
	names, e := f.s.visibleObjectiveNames(f.ctx)
	if e != nil || len(names) != 2 {
		t.Fatal(names, e)
	}
	r := &feasibilityRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), allowed: names, question: question}
	ctx := context.WithValue(withAgentCaller(f.ctx), comparisonChatKey{}, true)
	return r, context.WithValue(ctx, feasibilityKey{}, r)
}

func feasibilityInput(f *objectiveFixture, i int) map[string]any {
	c := feasibilityCases[i]
	op := map[string]string{"at_most": "lte", "at_least": "gte"}
	return map[string]any{"measures": []map[string]any{
		{"metric_name": f.d.primary.name, "op": op[f.d.primary.bound], "value": c.first, "prefer": f.d.prefer},
		{"metric_name": f.d.limit.name, "op": op[f.d.limit.bound], "value": c.second, "reserve": c.reserve},
	}}
}

func checkFeasibilityCase(t *testing.T, f *objectiveFixture, i int, r *core.FeasibilityReport, answer string) {
	t.Helper()
	c := feasibilityCases[i]
	if r == nil || r.Status != c.verdict || r.Trials != 3 || r.MaxSteps != 4 || len(r.Limits) != 2 || len(r.Choices) == 0 {
		t.Fatalf("report %+v", r)
	}
	if (r.Best != "") != (c.verdict == "feasible") || len(r.Conflicts) > 0 != (c.verdict == "infeasible") {
		t.Fatalf("bad recommendation %+v", r)
	}
	b := r.Choices[0].Metrics
	// Only preferences are ordered. A pure bound can precede or follow
	// the single ranked measure without changing this request.
	if len(b) != 2 {
		t.Fatal(b)
	}
	first, second := b[0], b[1]
	limit := r.Limits[1]
	if first.Label == f.d.limit.name {
		first, second = second, first
		limit = r.Limits[0]
	}
	if first.Label != f.d.primary.name || first.Prefer != f.d.prefer || first.Check == nil || first.Check.Target != c.first || first.Check.Operator != f.d.primary.bound || second.Label != f.d.limit.name || second.Prefer != "" || second.Check == nil || second.Check.Operator != f.d.limit.bound || limit.Name != second.Name || limit.Reserve != c.reserve {
		t.Fatalf("bad criteria %+v", b)
	}
	if c.reserve == "" && second.Check.Target != c.second || c.reserve != "" && (second.Check.Target != "70" || limit.Original != c.second || limit.MaxReserve != "10" || limit.Gap != "10" || limit.RequiredLimit != "100") {
		t.Fatalf("bad capacity %+v", r.Limits)
	}
	for _, word := range append([]string{"No changes were made"}, c.expected...) {
		if !strings.Contains(answer, word) {
			t.Errorf("missing %q in %q", word, answer)
		}
	}
	f.check(t, 0)
	f.count(t, 0)
	if rows, err := f.s.internalStoreAllRows(f.ctx, f.s.storeQuery("watches", watchStoreFields)); err != nil || len(rows) != 0 {
		t.Fatal("created a watch", err)
	}
}

func TestFeasibilityDomains(t *testing.T) {
	for i, c := range feasibilityCases {
		t.Run(c.name, func(t *testing.T) {
			f := newObjectiveFixture(t, c.domain)
			rt, ctx := planFixture(t, f, c.question)
			out, err := rt.PlanObjectives(ctx, feasibilityInput(f, i))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(mustMarshalString(out), "metric_id") || strings.Contains(mustMarshalString(out), "unassigned") {
				t.Fatal("private evidence exposed")
			}
			var worker struct {
				Data struct {
					Feasibility struct{ Status, Answer string }
				}
			}
			if json.Unmarshal([]byte(mustMarshalString(out)), &worker) != nil || worker.Data.Feasibility.Status != c.verdict || worker.Data.Feasibility.Answer != feasibilityAnswer(*rt.report) || strings.Contains(mustMarshalString(out), `"choices"`) {
				t.Fatal("worker needs the verified answer with exact IDs, not a second choice", out)
			}
			checkFeasibilityCase(t, f, i, rt.report, worker.Data.Feasibility.Answer)
		})
	}
}

func TestLiveFeasibilityLead(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LEAD_LIVE") != "1" {
		t.Skip("opt-in Luna evaluation")
	}
	for i, c := range feasibilityCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newObjectiveFixture(t, c.domain, liveReviewConfig)
			cfg := agentConfigFromService(f.s.conf())
			lead := cfg.LeadModelConfig()
			t.Logf("lead=%s/%s worker=%s/%s", lead.Provider, lead.Model, cfg.Provider, cfg.Model)
			if lead.Provider != "openai" || cfg.Provider != lead.Provider || lead.Model != "gpt-6-luna" || cfg.Model != lead.Model || cfg.ReadOnly || cfg.WriteApproval != gjagent.WriteApprovalRequired {
				t.Fatal("expected Luna and owner review")
			}
			resp := askMetricTask(t, f.s, f.ctx, "", c.question+" Use my saved metrics. Do not change anything.")
			t.Logf("status=%s answer=%q errors=%v", resp.Status, resp.Answer, resp.Errors)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("delegations %.3000s actions %.5000s", mustMarshalString(resp.Data), mustMarshalString(resp.Actions))
				}
			})
			if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || gjagent.SummarizeUsage(resp.Usage).LLMCalls == 0 || len(resp.Errors) > 0 {
				t.Fatal("missing verified answer")
			}
			var result struct {
				Delegations []struct {
					Data struct{ Feasibility *core.FeasibilityReport }
				}
			}
			if err := json.Unmarshal([]byte(mustMarshalString(resp.Data)), &result); err != nil {
				t.Fatal(err)
			}
			// The lead can look up a display name or check other evidence.
			// Exactly one successful joint search must account for the answer.
			var report *core.FeasibilityReport
			for _, d := range result.Delegations {
				if d.Data.Feasibility != nil {
					if report != nil {
						t.Fatal("repeated joint search")
					}
					report = d.Data.Feasibility
				}
			}
			replayed := assertPlanReplay(t, f, c.question, resp.Response)
			if report == nil || mustMarshalString(report) != mustMarshalString(replayed) {
				t.Fatal("answer was not grounded in the verified joint search")
			}
			checkFeasibilityCase(t, f, i, report, resp.Answer)
		})
	}
}

func TestFeasibilityHeadroomRejectsInventedReserve(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	rt, ctx := planFixture(t, f, feasibilityCases[4].question)
	for _, amount := range []string{"20", "90", "44", "0"} {
		in := feasibilityInput(f, 4)
		in["measures"].([]map[string]any)[1]["reserve"] = amount
		if out, err := rt.PlanObjectives(ctx, in); err == nil || !strings.Contains(err.Error(), "headroom") || out != nil || rt.report != nil {
			t.Fatalf("unrequested reserve %q: %v %v", amount, out, err)
		}
	}
	// Rejection must leave the one verified search available.
	if _, err := rt.PlanObjectives(ctx, feasibilityInput(f, 4)); err != nil {
		t.Fatal(err)
	}
	checkFeasibilityCase(t, f, 4, rt.report, feasibilityAnswer(*rt.report))
}

func TestFeasibilityReserveQuantities(t *testing.T) {
	for _, q := range []string{"120", "20.5", ".20", "-20", "−20", "20,000", "20%", "20e3", "2,20"} {
		if statedAmounts("reserve " + q + " minutes")["20"] != 0 {
			t.Errorf("accepted part of %q", q)
		}
	}
	if n := statedAmounts("Keep 2,000 grams, and set aside another 2000 grams.")["2000"]; n != 2 {
		t.Fatal(n)
	}
	f := newObjectiveFixture(t, 1)
	rt, ctx := planFixture(t, f, feasibilityCases[1].question+" Reserve 2,000 grams of afternoon load.")
	in := feasibilityInput(f, 1)
	ms := in["measures"].([]map[string]any)
	ms[0]["reserve"], ms[1]["reserve"] = "2000", "2000"
	if _, err := rt.PlanObjectives(ctx, in); err == nil || rt.report != nil {
		t.Fatal("one amount applied twice")
	}
	delete(ms[0], "reserve")
	if _, err := rt.PlanObjectives(ctx, in); err != nil || rt.report.Limits[1].Reserve != "2000" {
		t.Fatal(rt.report, err)
	}
	f.check(t, 0)
	f.count(t, 0)
}

func TestFeasibilityWorkerBoundaries(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	rt, ctx := planFixture(t, f, feasibilityCases[2].question)
	input := feasibilityInput(f, 2)
	lead := leadRunner{service: f.s, conf: agentConfigFromService(f.s.conf())}
	delegate := gjagent.DelegateRequest{ReadOnly: true, Feasibility: true}
	req := gjagent.Request{Instruction: feasibilityCases[2].question}
	for _, other := range []context.Context{
		f.ctx, context.WithValue(ctx, comparisonChatKey{}, false),
		withRunOrigin(ctx, runOrigin{Origin: "watch"}), withRunOrigin(ctx, runOrigin{Profile: "different"}),
		withRunOrigin(ctx, runOrigin{DelegatedBy: "another"}),
	} {
		if _, e := lead.planObjectives(other, req, delegate); e == nil {
			t.Fatal("non-interactive access")
		}
	}
	for _, d := range []gjagent.DelegateRequest{
		{Feasibility: true}, {Feasibility: true, ReadOnly: true, ReplyTo: &gjagent.DelegateReply{}},
		{Feasibility: true, ReadOnly: true, Goal: true}, {Feasibility: true, ReadOnly: true, Proposal: true},
	} {
		if _, e := lead.planObjectives(ctx, req, d); e == nil {
			t.Fatal("unsafe delegation")
		}
	}
	for _, other := range []context.Context{
		context.WithValue(ctx, feasibilityKey{}, new(feasibilityRuntime)),
		context.WithValue(ctx, comparisonChatKey{}, false),
		core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}),
		context.WithValue(context.WithValue(approvalUserCtx("bob"), comparisonChatKey{}, true), feasibilityKey{}, rt),
	} {
		if out, e := rt.PlanObjectives(other, input); e == nil || out != nil || rt.report != nil {
			t.Fatal("cross-scope result", out, e)
		}
	}
	if _, e := rt.ExecuteGraphQL(ctx, map[string]any{"query": f.d.mutation}); e == nil {
		t.Fatal("direct write")
	}
	if _, _, e := rt.ProposeWrite(ctx, map[string]any{}); e == nil {
		t.Fatal("proposal")
	}
	for key, value := range map[string]any{"query": "mutation", "actions": []string{"x"}, "max_steps": 1, "source": "app", "metric_id": "m1", "select": "plan_1"} {
		bad := feasibilityInput(f, 2)
		bad[key] = value
		if _, e := rt.PlanObjectives(ctx, bad); e == nil {
			t.Fatal("accepted", key)
		}
	}
	for key, value := range map[string]any{"metric_name": f.d.limit.name, "op": "lt", "value": 90, "prefer": "asc", "reserve": "-1", "threshold": "01", "action": "assign"} {
		bad := feasibilityInput(f, 2)
		bad["measures"].([]map[string]any)[0][key] = value
		if _, e := rt.PlanObjectives(ctx, bad); e == nil {
			t.Fatal("accepted", key)
		}
	}
	missing := feasibilityInput(f, 2)
	missing["measures"] = missing["measures"].([]map[string]any)[:1]
	if _, e := rt.PlanObjectives(ctx, missing); e == nil {
		t.Fatal("dropped constraint")
	}
	if _, e := rt.PlanObjectives(ctx, input); e != nil {
		t.Fatal(e)
	}
	if _, e := rt.PlanObjectives(ctx, input); e == nil {
		t.Fatal("second snapshot")
	}
	if err := f.s.undoMetric(f.ctx, "", rt.allowed["queued panels"]); err != nil {
		t.Fatal(err)
	}
	if rt.current(ctx) {
		t.Fatal("retired metric")
	}
	f.count(t, 0)
}

func TestFeasibilityRequiresVerifiedReport(t *testing.T) {
	rt := new(feasibilityRuntime)
	fake := runnerFunc(func(context.Context, gjagent.Request) (gjagent.Response, error) {
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "made up", Data: map[string]any{"best": "pretend"}}, nil
	})
	w := feasibilityWorker{fake, rt}
	resp, err := w.Run(t.Context(), gjagent.Request{FeasibilityOnly: true})
	if err != nil || resp.Status != gjagent.StatusNeedsClarification || resp.Data != nil || strings.Contains(resp.Answer, "made up") {
		t.Fatal(resp, err)
	}
	rt.report = &core.FeasibilityReport{Status: "limited"}
	resp, err = w.Run(t.Context(), gjagent.Request{FeasibilityOnly: true})
	if err != nil || resp.Approval != nil || !strings.Contains(resp.Answer, "unknown") {
		t.Fatal(resp, err)
	}
}

func TestFeasibilityCheckpoint(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	row, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "How much inspection time is available?", FeasibilityOnly: true}
	run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.dispatch = &taskDispatch{delegates: new(taskqueue.Queue)}
	defer func() { s.dispatch = nil }()
	for i, id := range []string{"v1", "v1", "v2"} {
		j := s.chatJournal(run.journal.id)
		j.token, j.distribute = run.journal.token, true
		rt := &feasibilityRuntime{allowed: map[string]string{"inspection time": id}}
		runner := runnerFunc(func(context.Context, gjagent.Request) (gjagent.Response, error) {
			calls++
			rt.report = &core.FeasibilityReport{Status: "limited"}
			return gjagent.Response{Status: gjagent.StatusAnswered}, nil
		})
		d := gjagent.DelegateRequest{Index: 1, Question: req.Instruction, Feasibility: true, ReadOnly: true}
		resp, err := checkpointWorker(j.lane(owner, "lead"), d, feasibilityWorker{runner, rt}, req)
		if i < 2 && (err != nil || resp.Data == nil || !strings.Contains(resp.Answer, "unknown")) || i == 2 && err == nil || calls != 1 {
			t.Fatal(i, calls, resp, err)
		}
	}
}

func TestFeasibilityUnambiguousNames(t *testing.T) {
	names := map[string]string{"review minutes": "", "assigned pages": "one"}
	if got := mentionedObjectives(names, "Can we maximize assigned pages within 310 review minutes?"); len(got) != 0 {
		t.Fatalf("dropped ambiguous limit %v", got)
	}
	if got := mentionedObjectives(names, "Maximize Assigned_Pages."); len(got) != 1 || got[0] != "assigned pages" {
		t.Fatal(got)
	}
}

func TestFeasibilityWorkerSharedCapacity(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	rt, ctx := planFixture(t, f, "Minimize queued panels, keep inspection time within 125 minutes and maximize inspection lots with at least 3.")
	if _, e := f.db.Exec("INSERT INTO pcb_lots VALUES(4,'queue',17,45),(5,'queue',9,20)"); e != nil {
		t.Fatal(e)
	}
	rev, _, e := f.s.learnMetric(ctx, "", "inspection lots", "count pcb_lots where station = inspect")
	if e != nil {
		t.Fatal(e)
	}
	rt.allowed["inspection lots"] = rev.ID
	input := map[string]any{"measures": []map[string]any{
		{"metric_name": "inspection time", "op": "lte", "value": "125"},
		{"metric_name": "queued panels", "prefer": "min"},
		{"metric_name": "inspection lots", "op": "gte", "value": "3", "prefer": "max"},
	}}
	// Keep the entire worker operation including the added definition
	// and access checks within its ordinary dispatch limit.
	ctx, e = core.WithPhysicalDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
	if e != nil {
		t.Fatal(e)
	}
	ctx, count := core.WithDatabaseCallCounter(ctx)
	_, e = rt.PlanObjectives(ctx, input)
	t.Logf("Core dispatches including authorization: %d", count())
	if e != nil {
		t.Fatal(e)
	}
	r := rt.report
	if r.Status != "feasible" || r.Trials != 15 || len(r.Frontier) != 1 || r.Best == "" {
		t.Fatal(r)
	}
	answer := feasibilityAnswer(*r)
	for _, word := range []string{"ID 2", "ID 4", "51 panels", "125 minutes", "Maximum margin for inspection time is 50 minutes", "A different plan", "ID 5", "75 minutes", "No changes were made"} {
		if !strings.Contains(answer, word) {
			t.Error(word, answer)
		}
	}
	f.count(t, 0)
}

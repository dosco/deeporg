package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

var analysisCases = []struct {
	question, col, val, name, formula, from, to string
}{
	{"What would happen to my saved metrics and review limits if we assigned study report 2 to reviewer 'team'?", "reviewer", "team", "unassigned pages", "sum pages on review_tasks where reviewer = unassigned", "40", "25"},
	{"What would change in my saved metrics if I moved roasting batch 2 to shift 1?", "shift_no", "1", "afternoon load", "sum grams on roast_batches where shift_no = 2", "7000", "11000"},
	{"Which of my saved metrics and limits would be affected if I moved PCB lot 2 to station 'inspect'?", "station", "inspect", "queued panels", "sum panels on pcb_lots where station = queue", "42", "28"},
	{"What would happen to my saved metrics if I marked ledger entry 2 as matched (matched = 1)?", "matched", "1", "unmatched balance", "sum cents on ledger_entries where matched = 0", "-1200", "-1500"},
}

func analysisFixture(t *testing.T, i int, mode string, live bool) (*objectiveFixture, string, map[string]any) {
	t.Helper()
	c, d := analysisCases[i], scenarioDomains[i]
	if mode == "impact" {
		f := newObjectiveFixture(t, i, func(cfg *Config) {
			if live {
				liveReviewConfig(cfg)
			}
		})
		f.save(t)
		return f, c.question, map[string]any{"table": d.table, "id": "2", "set": map[string]string{c.col: c.val}}
	}
	s, db, ctx := newMetricFixture(t, func(cfg *Config) {
		cfg.Core.Tables = append(cfg.Core.Tables, core.Table{Name: d.table, Source: "app", Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"}})
		if live {
			liveReviewConfig(cfg)
		}
	}, d.seed+fmt.Sprintf(" ALTER TABLE %[1]s ADD COLUMN valid_from INTEGER DEFAULT 0; ALTER TABLE %[1]s ADD COLUMN valid_to INTEGER; UPDATE %[1]s SET valid_to=100 WHERE id=1; UPDATE %[1]s SET valid_from=100 WHERE id=2;", d.table))
	fields := strings.Fields(c.formula)
	if err := s.saveOperating(ctx, "installation", operatingLayer{operatingSettings: operatingSettings{Measures: []measureBinding{
		{Database: "app", Schema: "main", Table: d.table, Column: fields[1], Unit: d.units[0]},
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.learnMetric(ctx, "", c.name, c.formula); err != nil {
		t.Fatal(err)
	}
	return &objectiveFixture{s: s, db: db, ctx: ctx, d: d}, "Why did " + c.name + " change between recorded instants 90 and 100? Which records account for the difference?", map[string]any{"from": "90", "to": "100"}
}

func newAnalysisRuntime(t *testing.T, f *objectiveFixture, mode, question string) (*analysisRuntime, context.Context) {
	t.Helper()
	ctx := context.WithValue(withAgentCaller(f.ctx), comparisonChatKey{}, true)
	scope, err := f.s.analysisScope(ctx, mode, question)
	if err != nil {
		t.Fatal(err)
	}
	base, err := newServiceAgentRuntime(f.s, readOnlyAgentConfig(agentConfigFromService(f.s.conf())))
	if err != nil {
		t.Fatal(err)
	}
	r := &analysisRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), mode: mode, question: question, scope: scope}
	return r, context.WithValue(ctx, analysisKey{}, r)
}

func checkAnalysis(t *testing.T, f *objectiveFixture, i int, mode, answer string) {
	t.Helper()
	c := analysisCases[i]
	want := []string{"Recorded change from 90 to 100", c.name + " went from " + c.from + " to " + c.to + " " + f.d.units[0], "ID 1 left", "ID 2 entered", "cannot establish the cause"}
	if mode == "impact" {
		want = []string{"Projected impact", "rolled back", f.d.primary.name + " would go from " + f.d.primary.totals[0] + " to " + f.d.primary.totals[2], f.d.limit.name + " would go from " + f.d.limit.totals[0] + " to " + f.d.limit.totals[2], "objective \"standing\"", "ID 2"}
		f.check(t, 0)
	}
	for _, s := range want {
		if !strings.Contains(answer, s) {
			t.Errorf("missing %q in %q", s, answer)
		}
	}
	if strings.Contains(answer, "metric_id") || strings.Contains(answer, "expect_json") || strings.Contains(answer, "approval_") {
		t.Error(answer)
	}
	f.count(t, 0)
}

func TestMetricAnalysisDomains(t *testing.T) {
	for i, d := range scenarioDomains {
		for _, mode := range []string{"impact", "metric_history"} {
			t.Run(d.name+"/"+mode, func(t *testing.T) {
				f, q, input := analysisFixture(t, i, mode, false)
				f.db.SetMaxOpenConns(1)
				r, ctx := newAnalysisRuntime(t, f, mode, q)
				if _, e := r.AnalyzeMetrics(ctx, input); e != nil {
					t.Fatalf("%v scope=%+v", e, r.scope)
				}
				checkAnalysis(t, f, i, mode, r.answer)
				if _, e := r.AnalyzeMetrics(ctx, input); e == nil {
					t.Fatal("repeated analysis")
				}
			})
		}
	}
}

func TestMetricAnalysisBoundaries(t *testing.T) {
	f, q, input := analysisFixture(t, 2, "impact", false)
	r, ctx := newAnalysisRuntime(t, f, "impact", q)
	if _, e := r.ExecuteGraphQL(ctx, nil); e == nil {
		t.Fatal("raw execution")
	}
	if _, _, e := r.ProposeWrite(ctx, nil); e == nil {
		t.Fatal("write")
	}
	for _, bad := range []any{nil, map[string]any{"table": f.d.table, "id": "2", "set": map[string]string{"station": "invented"}}, map[string]any{"table": "accounts", "id": "2", "set": map[string]string{"station": "inspect"}}, map[string]any{"table": f.d.table, "id": "1", "set": map[string]string{"station": "inspect"}}, map[string]any{"table": f.d.table, "id": "2", "set": map[string]string{"id": "2"}}, map[string]any{"table": f.d.table, "id": "2", "set": map[string]string{"station": "inspect"}, "query": "mutation"}, map[string]string{"from": "1", "to": "2"}} {
		if v, e := r.AnalyzeMetrics(ctx, bad); e == nil || v != nil {
			t.Fatal(v, e)
		}
	}
	for _, other := range []context.Context{f.ctx, context.WithValue(ctx, comparisonChatKey{}, false), context.WithValue(context.WithValue(approvalUserCtx("bob"), comparisonChatKey{}, true), analysisKey{}, r)} {
		if v, e := r.AnalyzeMetrics(other, input); e == nil || v != nil {
			t.Fatal("unscoped", v, e)
		}
	}
	lead := leadRunner{service: f.s, conf: agentConfigFromService(f.s.conf())}
	for _, d := range []gjagent.DelegateRequest{{Analysis: "impact"}, {Analysis: "impact", ReadOnly: true, Proposal: true}, {Analysis: "impact", ReadOnly: true, KeepOpen: true}, {Analysis: "impact", ReadOnly: true, Compare: true}, {Analysis: "impact", ReadOnly: true, ReplyTo: &gjagent.DelegateReply{}}} {
		if _, e := lead.analyzeMetrics(ctx, gjagent.Request{Instruction: q}, d); e == nil {
			t.Fatal(d)
		}
	}
	f.proposal(t)
	if r.current(ctx) {
		t.Fatal("new decision did not invalidate previous scope")
	}
	fresh, c := newAnalysisRuntime(t, f, "impact", q)
	if _, e := fresh.AnalyzeMetrics(c, input); e != nil || !strings.Contains(fresh.answer, "Pending decision 1") {
		t.Fatal(e, fresh.answer)
	}
	f.count(t, 1)
	f.check(t, 0)
}

func TestMetricHistoryBoundaries(t *testing.T) {
	f, q, _ := analysisFixture(t, 2, "metric_history", false)
	r, ctx := newAnalysisRuntime(t, f, "metric_history", q)
	for _, bad := range []any{map[string]any{"from": "90", "to": "10"}, map[string]any{"from": "90", "to": "90"}, map[string]any{"from": "90", "to": "100", "metric_id": "other"}, map[string]any{"from": "100", "to": "90"}, map[string]any{"from": 90, "to": 100}} {
		if v, e := r.AnalyzeMetrics(ctx, bad); e == nil || v != nil {
			t.Fatal(v, e)
		}
	}
	if _, e := f.s.analysisScope(ctx, "metric_history", "Why did something change?"); e == nil {
		t.Fatal("invented measure")
	}
	if _, e := f.s.analysisScope(f.ctx, "metric_history", q); e == nil {
		t.Fatal("unbound history")
	}
	fake := runnerFunc(func(context.Context, gjagent.Request) (gjagent.Response, error) {
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "invented cause"}, nil
	})
	w := analysisWorker{fake, r}
	resp, e := w.Run(ctx, gjagent.Request{Analysis: "metric_history"})
	if e != nil || resp.Status != gjagent.StatusNeedsClarification || strings.Contains(resp.Answer, "invented") {
		t.Fatal(resp, e)
	}
}

func TestLiveMetricAnalysisLead(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LEAD_LIVE") != "1" {
		t.Skip("opt-in Luna evaluation")
	}
	for i, d := range scenarioDomains {
		for _, mode := range []string{"impact", "metric_history"} {
			t.Run(d.name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				f, q, _ := analysisFixture(t, i, mode, true)
				cfg := agentConfigFromService(f.s.conf())
				lead := cfg.LeadModelConfig()
				t.Logf("lead=%s/%s worker=%s/%s", lead.Provider, lead.Model, cfg.Provider, cfg.Model)
				if lead.Provider != "openai" || lead.Model != "gpt-6-luna" || cfg.Provider != lead.Provider || cfg.Model != lead.Model {
					t.Fatal("expected Luna")
				}
				resp := askMetricTask(t, f.s, f.ctx, "", q+" Don't change anything.")
				t.Logf("status=%s answer=%q errors=%v", resp.Status, resp.Answer, resp.Errors)
				if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || gjagent.SummarizeUsage(resp.Usage).LLMCalls == 0 || len(resp.Errors) > 0 {
					t.Errorf("unverified")
				}
				var out struct {
					Delegations []struct {
						Data struct {
							Analysis *struct{ Mode, Answer string }
						}
					}
				}
				if e := json.Unmarshal([]byte(mustMarshalString(resp.Data)), &out); e != nil {
					t.Fatal(e)
				}
				n := 0
				for _, d := range out.Delegations {
					if a := d.Data.Analysis; a != nil {
						n++
						if a.Mode != mode || a.Answer != resp.Answer {
							t.Error("unverified answer")
						}
					}
				}
				if n != 1 {
					t.Errorf("wanted one analysis, got %d, actions %.2400s", n, mustMarshalString(resp.Actions))
				}
				checkAnalysis(t, f, i, mode, resp.Answer)
			})
		}
	}
}

func TestMetricAnalysisPinnedWatchAndDecision(t *testing.T) {
	s, db, ctx, writer, m := metricOutcomeFixture(t, scenarioTable)
	db.SetMaxOpenConns(1)
	f := &objectiveFixture{s: s, ctx: ctx, db: db}
	args := map[string]any{"query": nil, "metric": map[string]any{"metric_id": m.ID, "op": "gte", "threshold": "500000"}}
	if _, e := insertMetricWatch(t, s, ctx, "overdue", args); e != nil {
		t.Fatal(e)
	}
	_, approval, e := writer.ProposeWrite(ctx, metricProposal(m.ID))
	if e != nil || approval == nil {
		t.Fatal(approval, e)
	}
	f.count(t, 1)
	question := "What would change if subscription 2 went to 290000 cents?"
	r, c := newAnalysisRuntime(t, f, "impact", question)
	in := map[string]any{"table": "subscriptions", "id": "2", "set": map[string]string{"mrr_cents": "290000"}}
	if _, e := r.AnalyzeMetrics(c, in); e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"watch \"overdue\" checks overdue balance ≥ 500000. Previously matched, projected clear.", "Pending decision 1 checks overdue balance ≤ 300000. Previously missed, projected met.", "ID 2 changed from 520000 to 290000."} {
		if !strings.Contains(r.answer, want) {
			t.Errorf("missing %q in %q", want, r.answer)
		}
	}
	if strings.Contains(r.answer, m.ID) || strings.Contains(r.answer, approval.ID) {
		t.Error("exposed private reference")
	}
	var n int
	if e := db.QueryRow("SELECT mrr_cents FROM subscriptions WHERE id=2").Scan(&n); e != nil || n != 520000 {
		t.Fatal(n, e)
	}
	if _, _, e := s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions where status = cancelled"); e != nil {
		t.Fatal(e)
	}
	if r.current(c) {
		t.Fatal("answered with superseded definition")
	}
	fresh, _ := newAnalysisRuntime(t, f, "impact", question)
	if len(fresh.scope.Registries["app"].Dependencies) != 0 {
		t.Fatal("matched another revision")
	}
	f.count(t, 1)
}

func TestMetricAnalysisCheckpoint(t *testing.T) {
	f, question, input := analysisFixture(t, 2, "impact", false)
	s := f.s
	db, kind, _ := s.threadDB()
	if err := migrateStore(f.ctx, db, kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "auth"); err != nil {
		t.Fatal(err)
	}
	s.dispatch = &taskDispatch{delegates: new(taskqueue.Queue)}
	defer func() { s.dispatch = nil }()
	row, e := s.createThread(f.ctx, threadSpec{})
	if e != nil {
		t.Fatal(e)
	}
	req := gjagent.Request{Instruction: question, Analysis: "impact"}
	run, e := s.prepareThreadRunFor(f.ctx, row, &req, threadRunOptions{Chat: &chatInput{}})
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	for i := range 4 {
		r, ctx := newAnalysisRuntime(t, f, "impact", question)
		j := s.chatJournal(run.journal.id)
		j.token, j.distribute = run.journal.token, true
		runner := runnerFunc(func(c context.Context, _ gjagent.Request) (gjagent.Response, error) {
			calls++
			_, err := r.AnalyzeMetrics(c, input)
			return gjagent.Response{Status: gjagent.StatusAnswered}, err
		})
		d := gjagent.DelegateRequest{Index: 1, Question: question, Analysis: "impact", ReadOnly: true}
		if i == 2 {
			ctx = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"app": true}, Version: "revoked", Current: func(context.Context, string) bool { return false }})
		}
		if i == 3 {
			f.proposal(t)
			r, ctx = newAnalysisRuntime(t, f, "impact", question)
		}
		resp, err := checkpointWorker(j.lane(ctx, "lead"), d, analysisWorker{runner, r}, req)
		if i < 2 && (err != nil || !strings.Contains(resp.Answer, "Projected impact")) || i >= 2 && (err == nil || resp.Data != nil) || calls != 1 {
			t.Fatal(i, calls, resp, err)
		}
	}
}

func TestMetricAnalysisSummaries(t *testing.T) {
	a := core.MetricAnalysis{Kind: "historical", Window: &core.HistoryWindow{From: "1", To: "2"}, Metrics: []core.MetricChange{
		{Label: "pending", Groups: []core.ContributionGroup{{Kind: "entered", Rows: 5, Delta: "5"}, {Kind: "left", Rows: 5, Delta: "-5"}}, Report: core.OutcomeReport{Baseline: &core.OutcomeReading{Total: "5"}, Current: core.OutcomeReading{Total: "5"}, Delta: "0"}},
	}}
	for i := range 10 {
		a.Metrics[0].Report.Contributions = append(a.Metrics[0].Report.Contributions, core.OutcomeContribution{ID: json.RawMessage(fmt.Sprint(i)), Kind: []string{"entered", "left"}[i%2], Delta: []string{"1", "-1"}[i%2]})
	}
	text := analysisAnswer(a, "")
	if strings.Contains(text, "ID 8") || !strings.Contains(text, "2 additional keys included") || !strings.Contains(text, "5 entered (net 5)") || !strings.Contains(text, "5 left (net -5)") || strings.Contains(text, "No contributions changed") {
		t.Fatal(text)
	}
}

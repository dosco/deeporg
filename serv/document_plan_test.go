package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func documentPlanFixture(t *testing.T, index int) (*objectiveFixture, *shareFixture) {
	t.Helper()
	d := scenarioDomains[index]
	changes := []struct {
		field         string
		before, after any
	}{{"reviewer", "unassigned", "team"}, {"shift_no", 2, 1}, {"station", "queue", "inspect"}, {"matched", 0, 1}}
	change := changes[index]
	db, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {
		c.Core.Threads.Enabled = true
		c.Memory.Enabled = true
		c.Core.Mode = modeAgentic
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		c.Core.Tables = append(c.Core.Tables, core.Table{Name: d.table, Source: "app", ScenarioSafe: true})
		c.GoalPlanning.Actions = []GoalActionConfig{{Name: "assign", GoalTableConfig: GoalTableConfig{Source: "app", Table: d.table},
			Require: map[string]any{change.field: change.before}, Set: map[string]any{change.field: change.after}}}
	})
	if _, err := db.Exec(d.seed); err != nil {
		t.Fatal(err)
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	s.setMetadataDB("")
	f := newShareFixtureWithService(t, s)
	account := f.owner.ID
	policy, err := s.workspaceDirectory.currentPolicy(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	policy.SourceCeiling = map[string]bool{"app": true}
	policy.Labels[0].Sources = policy.SourceCeiling
	if _, err := s.workspaceDirectory.savePolicy(t.Context(), account, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx := f.scoped(t, f.manager)
	var measures []measureBinding
	seen := map[string]bool{}
	for i, m := range []domainMeasure{d.primary, d.limit} {
		fields := strings.Fields(m.formula)
		if fields[0] == "sum" && !seen[fields[1]] {
			seen[fields[1]] = true
			measures = append(measures, measureBinding{Database: "app", Schema: "main", Table: d.table, Column: fields[1], Unit: d.units[i]})
		}
	}
	if err := s.saveOperating(ctx, "installation", operatingLayer{operatingSettings: operatingSettings{Measures: measures}}); err != nil {
		t.Fatal(err)
	}
	d.metrics(t, s, ctx)
	return &objectiveFixture{s: s, db: db, ctx: ctx, d: d}, f
}

func checkPlanNoWrites(t *testing.T, f *objectiveFixture, block gjagent.DocumentBlock) {
	t.Helper()
	for i, m := range block.Plan.Measures {
		r, err := f.s.outcomeRevision(f.ctx, "", m.MetricID)
		if err != nil {
			t.Fatal(err)
		}
		q, err := r.outcomeRead(m.Op, m.Value, nil)
		if err != nil {
			t.Fatal(err)
		}
		out, err := f.s.readMetricOutcome(f.ctx, "", q)
		want := []domainMeasure{f.d.primary, f.d.limit}[i].totals[0]
		if err != nil || out.Current.Total != want {
			t.Fatal("source changed during preview", out.Current, want, err)
		}
	}
	f.count(t, 0)
}

func objectiveDocumentBlock(t *testing.T, f *objectiveFixture, ctx context.Context, i int) gjagent.DocumentBlock {
	t.Helper()
	names, err := f.s.visibleObjectiveNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := feasibilityCases[i]
	ops := map[string]string{"at_least": "gte", "at_most": "lte"}
	return gjagent.DocumentBlock{ID: "plans", Kind: "compare_plans", Title: "Compare plans", Plan: &gjagent.DocumentPlan{
		Measures: []gjagent.DocumentPlanMeasure{
			{MetricID: names[metricKey(f.d.primary.name)], Op: ops[f.d.primary.bound], Value: c.first, Prefer: f.d.prefer},
			{MetricID: names[metricKey(f.d.limit.name)], Op: ops[f.d.limit.bound], Value: c.second, Reserve: c.reserve},
		},
	}}
}

func createPlanDocument(t *testing.T, s *graphjinService, ctx context.Context, b gjagent.DocumentBlock) gjagent.DocumentRef {
	t.Helper()
	value, err := s.documentCommand(ctx, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{
		Title: "Working plan", Put: []gjagent.DocumentBlock{{ID: "note", Kind: "markdown", Text: "Current plan"}, b},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return value.(documentView).Document.DocumentRef
}

func TestDocumentPlanDomains(t *testing.T) {
	for i, c := range feasibilityCases[:4] {
		t.Run(c.name, func(t *testing.T) {
			f, _ := documentPlanFixture(t, c.domain)
			block := objectiveDocumentBlock(t, f, f.ctx, i)
			ref := createPlanDocument(t, f.s, f.ctx, block)
			picker := documentCommand{Action: "plan_metrics", DocumentRef: ref, Block: block.ID}
			value, err := f.s.documentCommand(f.ctx, "", picker)
			if err != nil {
				t.Fatal(err)
			}
			choices := value.([]documentPlanMetric)
			if len(choices) != 2 || choices[0].Name != f.d.primary.name || choices[1].ID != block.Plan.Measures[1].MetricID {
				t.Fatal(choices)
			}
			cmd := documentCommand{Action: "compare_plans", DocumentRef: ref, Block: block.ID}
			value, err = f.s.documentCommand(f.ctx, "", cmd)
			if err != nil {
				t.Fatal(err)
			}
			report := value.(documentPlanResult)
			if report.Status != c.verdict || report.Trials != 3 || len(report.Limits) != 2 ||
				report.Choices[0].Metrics[0].Total != f.d.primary.totals[0] {
				t.Fatalf("unexpected report %+v", report)
			}
			if i == 0 {
				j := slices.IndexFunc(report.Choices, func(choice documentPlanChoice) bool { return choice.Name == report.Best })
				if j < 0 || len(report.Choices[j].Steps) != 2 || report.Choices[j].Metrics[0].Total != "70" ||
					report.Choices[j].Metrics[1].Total != "310" {
					t.Fatal("joint plan must assign two reports", report)
				}
			}
			raw := mustMarshalString(report)
			for _, key := range []string{`"before"`, `"after"`, `"metric_id"`, `"variables"`, `"source"`} {
				if strings.Contains(raw, key) {
					t.Fatalf("report leaked %s: %s", key, raw)
				}
			}
			checkPlanNoWrites(t, f, block)
			history, err := f.s.documentCommand(f.ctx, "", documentCommand{Action: "history", DocumentRef: ref})
			if err != nil || history.(map[string]any)["head"] != ref.Revision {
				t.Fatal("preview changed document", history, err)
			}
		})
	}
}

func TestDocumentPlanReserveAndRevision(t *testing.T) {
	f, _ := documentPlanFixture(t, 2)
	block := objectiveDocumentBlock(t, f, f.ctx, 2)
	ref := createPlanDocument(t, f.s, f.ctx, block)
	cmd := documentCommand{Action: "compare_plans", DocumentRef: ref, Block: block.ID}
	for _, test := range []struct{ value, status string }{{"", "feasible"}, {"10", "feasible"}, {"20", "infeasible"}} {
		cmd.Reserves = map[string]string{block.Plan.Measures[1].MetricID: test.value}
		value, err := f.s.documentCommand(f.ctx, "", cmd)
		if err != nil || value.(documentPlanResult).Status != test.status {
			t.Fatal(test, value, err)
		}
	}
	cmd.Reserves = nil
	value, err := f.s.documentCommand(f.ctx, "", cmd)
	if err != nil || value.(documentPlanResult).Limits[1].RequiredLimit != "100" {
		t.Fatal("preview did not preserve saved reserve", value, err)
	}
	for _, bad := range []map[string]string{
		{"invented": "20"}, {block.Plan.Measures[1].MetricID: "-1"}, {block.Plan.Measures[1].MetricID: "1e2"},
		{block.Plan.Measures[1].MetricID: "1.5"}, {block.Plan.Measures[1].MetricID: strings.Repeat("1", 81)},
	} {
		cmd.Reserves = bad
		if _, err := f.s.documentCommand(f.ctx, "", cmd); !errors.Is(err, errReportInputs) {
			t.Fatal(bad, err)
		}
	}
	cmd.Reserves = nil
	if _, err := f.s.documentCommand(withAgentCaller(f.ctx), "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal("agent reached the document comparison endpoint", err)
	}
	if _, err := f.s.documentCommand(f.ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Rename: map[string]string{"plans": "Inspection"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.documentCommand(f.ctx, "", cmd); !errors.Is(err, errDocumentConflict) {
		t.Fatal("stale revision accepted", err)
	}
	checkPlanNoWrites(t, f, block)
}

func TestDocumentPlanPrivateDefinitionsStayOutOfShares(t *testing.T) {
	f, share := documentPlanFixture(t, 2)
	owner, reader := share.scoped(t, share.manager), share.scoped(t, share.reader)
	b := objectiveDocumentBlock(t, f, owner, 2)
	ref := createPlanDocument(t, f.s, owner, b)
	_, err := f.s.documentCommand(owner, "", documentCommand{Action: "share", DocumentRef: ref,
		Sharing: &documentShareChange{Recipient: share.member.owner(), Mode: docViewer}})
	if err != nil {
		t.Fatal(err)
	}
	value, err := f.s.documentCommand(reader, "", documentCommand{Action: "live", DocumentRef: ref})
	if err != nil || len(value.(documentView).Document.Blocks) != 1 || strings.Contains(mustMarshalString(value), b.Plan.Measures[0].MetricID) {
		t.Fatal("private metric binding leaked to collaborator", value, err)
	}
	for _, action := range []string{"plan_metrics", "compare_plans"} {
		if _, err := f.s.documentCommand(reader, "", documentCommand{Action: action, Block: b.ID, DocumentRef: ref}); !errors.Is(err, errDocumentAccess) {
			t.Fatal("hidden block resolved by ID", action, err)
		}
	}
	// Give the collaborator the exact same revisions to isolate the document
	// access gate from the publication workflow's own tests.
	book, err := f.s.readMetricBook(owner, "")
	if err != nil {
		t.Fatal(err)
	}
	readerBook, err := f.s.readMetricBook(reader, "")
	if err != nil {
		t.Fatal(err)
	}
	readerBook.Active = book.Active
	if err := f.s.writeMetricBook(reader, "", readerBook); err != nil {
		t.Fatal(err)
	}
	cmd := documentCommand{Action: "compare_plans", Block: b.ID, DocumentRef: ref,
		Reserves: map[string]string{b.Plan.Measures[1].MetricID: "10"}}
	value, err = f.s.documentCommand(reader, "", cmd)
	if err != nil || value.(documentPlanResult).Status != "feasible" {
		t.Fatal("authorized reader could not compare", value, err)
	}
	readerBook, err = f.s.readMetricBook(reader, "")
	if err != nil {
		t.Fatal(err)
	}
	readerBook.Active = nil
	if err := f.s.writeMetricBook(reader, "", readerBook); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.documentCommand(reader, "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal("a retired definition remained available", err)
	}
}

func TestDocumentPlanHTTPUsesFreshSnapshot(t *testing.T) {
	f, share := documentPlanFixture(t, 2)
	f.db.SetMaxOpenConns(1)
	b := objectiveDocumentBlock(t, f, f.ctx, 2)
	ref := createPlanDocument(t, f.s, f.ctx, b)
	hs := &HttpService{}
	hs.Store(f.s)
	api := hs.AgentDocuments(nil, nil)
	cmd := documentCommand{Action: "compare_plans", DocumentRef: ref, Block: b.ID,
		Reserves: map[string]string{b.Plan.Measures[1].MetricID: "10"}}
	request := func() documentPlanResult {
		t.Helper()
		w := shareRequest(api, share.manager, routeAgentDocuments, mustMarshalString(cmd))
		var result documentPlanResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	if before := request(); before.Status != "feasible" || before.Limits[1].Attainable != "80" {
		t.Fatal(before)
	}
	if _, err := f.db.Exec("UPDATE pcb_lots SET machine_minutes = 75 WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if after := request(); after.Status != "infeasible" || after.Limits[1].Gap != "5" || after.Limits[1].Attainable != "85" {
		t.Fatal(after)
	}
	checkPlanNoWrites(t, f, b)
}

func TestDocumentPlanLimitedResultHidesPartialSearch(t *testing.T) {
	report := projectDocumentPlan(core.FeasibilityReport{Status: "limited", Trials: 3, Best: "choice", Frontier: []string{"choice"},
		Choices: []core.ObjectiveChoice{{ScenarioResult: core.ScenarioResult{Name: "choice"}}}})
	if report.Status != "limited" || report.Trials != 3 || report.Best != "" || len(report.Frontier)+len(report.Choices) != 0 {
		t.Fatal(report)
	}
}

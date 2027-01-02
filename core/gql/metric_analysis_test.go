package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func analysisFixture(t *testing.T) (*core.GraphJin, *sql.DB, context.Context, core.MetricRegistry) {
	t.Helper()
	db, e := sql.Open("sqlite3", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	repairSQL(t, db, `CREATE TABLE ledger (id INTEGER PRIMARY KEY,valid_from INTEGER,valid_to INTEGER,amount INTEGER,tag TEXT);
 INSERT INTO ledger VALUES (1,0,10,9007199254740993,'high'),(2,10,NULL,-7,'low'),(3,0,NULL,0,'zero');
 CREATE TABLE work (id INTEGER PRIMARY KEY, value INTEGER, start TEXT, finish TEXT);
 INSERT INTO work VALUES (1,1,'2025-01-01T00:00:00Z','2025-01-02T00:00:00Z'),(2,1,'2025-01-02T00:00:00Z',NULL);
 CREATE TRIGGER move AFTER UPDATE ON ledger BEGIN UPDATE work SET value=value+1 WHERE id=2; END`)
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Roles: []core.Role{{Name: "limited"}}, Tables: []core.Table{{Name: "ledger", Source: "main", ScenarioSafe: true, Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"}}, {Name: "work", Source: "main", Temporal: &core.TemporalPolicy{From: "start", To: "finish"}}}}
	cfg.Sources[0].Access.Grants = []core.SourceAccessGrant{{Role: "limited", Tables: []core.SourceAccessGrantTable{{Name: "ledger", Columns: []string{"id", "amount"}}}}}
	g, err := core.NewGraphJin(&cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	q, v, e := gql.Outcome(gql.From("ledger").Select("sum_amount")).AtLeast(0).Build()
	if e != nil {
		t.Fatal(e)
	}
	return g, db, context.WithValue(t.Context(), core.UserIDKey, 1), core.MetricRegistry{Measures: []core.ScenarioMeasure{
		{Name: "balance", Unit: "cents", MetricID: "rev", Outcome: core.ReviewQuery{Query: q.String(), Variables: v}},
		{Name: "entries", Outcome: core.ReviewQuery{Query: `query @outcome {ledger{count_id}}`}},
		{Name: "zeros", Outcome: core.ReviewQuery{Query: `query @outcome {ledger(where:{tag:{eq:$tag}}){count_id}}`, Variables: []byte(`{"tag":"zero"}`)}},
	}, Dependencies: []core.MetricDependency{{Measure: "balance", Kind: "watch", Ref: "monitor", Operator: "lt", Target: "0"}, {Measure: "balance", Kind: "decision", Ref: "proposal", Operator: "gte", Target: "0"}}}
}

func TestExplainMetricHistory(t *testing.T) {
	g, db, ctx, r := analysisFixture(t)
	w := core.HistoryWindow{From: "9", To: "10"}
	a, e := g.ExplainMetricHistory(ctx, "main", "", r, w)
	if e != nil || a.Kind != "historical" || !reflect.DeepEqual(a.Window, &w) || len(a.Metrics) != 3 {
		t.Fatal(a, e)
	}
	m := a.Metrics[0]
	if m.Report.Delta != "-9007199254741000" || m.Report.Current.Total != "-7" || !m.BeforeCheck.Met || m.Report.Check.Met || m.Report.Check.Gap != "7" || m.Unit != "cents" || m.MetricID != "rev" || !reflect.DeepEqual(m.Groups, []core.ContributionGroup{{Kind: "entered", Rows: 1, Delta: "-7"}, {Kind: "left", Rows: 1, Delta: "-9007199254740993"}}) {
		t.Fatal(m)
	}
	if len(m.Report.Contributions) != 2 || string(m.Report.Contributions[0].ID) != "1" || m.Report.Contributions[1].Kind != "entered" || a.Metrics[1].Status != "recomposed" || a.Metrics[1].Report.Delta != "0" || a.Metrics[2].Status != "unchanged" || len(a.Metrics[2].Report.Contributions) != 0 {
		t.Fatal(a)
	}
	if len(a.Dependencies) != 2 || a.Dependencies[0].Before || !a.Dependencies[0].After || !a.Dependencies[1].Before || a.Dependencies[1].After {
		t.Fatal(a.Dependencies)
	}
	if b, e := g.ExplainMetricHistory(ctx, "main", "", r, w); e != nil || !reflect.DeepEqual(a, b) {
		t.Fatal(b, e)
	}
	r.Measures = []core.ScenarioMeasure{{Name: "work", Outcome: core.ReviewQuery{Query: `query @outcome {work{sum_value}}`}}}
	r.Dependencies = nil
	if b, e := g.ExplainMetricHistory(ctx, "main", "", r, core.HistoryWindow{From: "2025-01-01T00:00:00Z", To: "2025-01-02T00:00:00Z"}); e != nil || b.Metrics[0].Status != "recomposed" {
		t.Fatal(b, e)
	}
	if db.Stats().InUse != 0 {
		t.Fatal("transaction leaked")
	}
}

func TestAnalyzeImpact(t *testing.T) {
	g, db, ctx, r := analysisFixture(t)
	doc, _, e := gql.From("ledger").Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"amount": gql.Param("amount")}).Returning("id").Build()
	if e != nil {
		t.Fatal(e)
	}
	target, e := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "amount"})
	if e != nil {
		t.Fatal(e)
	}
	target.Variables = []byte(`{"id":1,"amount":0}`)
	r.Measures = append(r.Measures, core.ScenarioMeasure{Name: "triggered", Outcome: core.ReviewQuery{Query: `query @outcome {work{sum_value}}`}}, core.ScenarioMeasure{Name: "positive", Outcome: core.ReviewQuery{Query: `query @outcome {ledger(where:{amount:{gt:0}}){count_id}}`}})
	a, e := g.AnalyzeImpact(ctx, target, doc.String(), r)
	if e != nil || a.Kind != "projected" || a.Matched != 1 || len(a.Metrics) != 5 {
		t.Fatal(a, e)
	}
	m := a.Metrics[0]
	if !reflect.DeepEqual(m.Direct, []string{"amount"}) || m.Report.Delta != "-9007199254740993" || m.Report.Contributions[0].Kind != "changed" || m.Report.Contributions[0].After != "0" || m.Report.Check.Met || !a.Dependencies[0].After || a.Metrics[1].Status != "unchanged" || a.Metrics[3].Report.Delta != "1" || len(a.Metrics[3].Direct) != 0 || len(a.Metrics[4].Direct) != 1 || a.Metrics[4].Report.Delta != "-1" {
		t.Fatal(a)
	}
	if b, e := g.AnalyzeImpact(ctx, target, doc.String(), r); e != nil || !reflect.DeepEqual(a, b) {
		t.Fatal(b, e)
	}
	target.Variables = []byte(`{"id":42,"amount":0}`)
	if b, e := g.AnalyzeImpact(ctx, target, doc.String(), r); !errors.Is(e, core.ErrMatchCount) || b.Metrics != nil {
		t.Fatal(b, e)
	}
	target.Variables = []byte(`{"id":1,"amount":0}`)
	repairSQL(t, db, "CREATE TRIGGER broken AFTER UPDATE ON ledger BEGIN UPDATE work SET value=NULL; END")
	if b, e := g.AnalyzeImpact(ctx, target, doc.String(), r); !errors.Is(e, core.ErrOutcomeIncomplete) || b.Metrics != nil {
		t.Fatal(b, e)
	}
	var n int
	if e = db.QueryRow("SELECT sum(value) FROM work").Scan(&n); e != nil || n != 2 || db.Stats().InUse != 0 {
		t.Fatal(n, e)
	}
}

func TestMetricAnalysisFailClosed(t *testing.T) {
	g, db, ctx, r := analysisFixture(t)
	w := core.HistoryWindow{From: "9", To: "10"}
	reject := func(c context.Context, q core.MetricRegistry, h core.HistoryWindow, want error) {
		t.Helper()
		a, e := g.ExplainMetricHistory(c, "main", "", q, h)
		if e == nil || want != nil && !errors.Is(e, want) || !reflect.DeepEqual(a, core.MetricAnalysis{}) || db.Stats().InUse != 0 {
			t.Fatal(a, e)
		}
	}
	for _, bad := range []core.HistoryWindow{{}, {From: "10", To: "10"}, {From: "1", To: "-2"}, {From: "01", To: "2"}, {From: "1", To: "2.0"}, {From: "9", To: "2025-01-01T00:00:00Z"}} {
		reject(ctx, r, bad, core.ErrHistoryWindow)
	}
	reject(ctx, r, core.HistoryWindow{From: "2025-01-01T00:00:00Z", To: "2025-01-02T00:00:00Z"}, nil)
	limited := core.WithRequestAccess(ctx, core.RequestAccess{Role: "limited", Sources: map[string]bool{"main": false}})
	reject(limited, r, w, nil)
	b, _ := core.WithDatabaseCallBudget(ctx, 1)
	reject(b, r, w, core.ErrDatabaseCallBudgetExceeded)
	c, cancel := context.WithCancel(ctx)
	cancel()
	reject(c, r, w, context.Canceled)
	for _, q := range []core.MetricRegistry{{}, {Measures: make([]core.ScenarioMeasure, 17)}, {Measures: append(r.Measures, r.Measures...)}, {Measures: r.Measures, Dependencies: []core.MetricDependency{{Measure: "bad", Kind: "watch", Ref: "1", Target: "10", Operator: "gt"}}}, {Measures: r.Measures, Dependencies: append(r.Dependencies, r.Dependencies...)}} {
		reject(ctx, q, w, core.ErrMetricAnalysis)
	}
	for _, s := range []string{`query @outcome {ledger(as_of:9){count_id}}`, `query @outcome {a:ledger{count_id} b:ledger{count_id}}`, `query @outcome {ledger(want:{tag:"new"}){count_id}}`, `query {ledger{id}}`} {
		reject(ctx, core.MetricRegistry{Measures: []core.ScenarioMeasure{{Name: "x", Outcome: core.ReviewQuery{Query: s}}}}, w, nil)
	}
	repairSQL(t, db, "UPDATE ledger SET amount=NULL WHERE id=2")
	reject(ctx, r, w, core.ErrOutcomeIncomplete)
	unsafe, _, u, target, p := scenarioFixture(t)
	target.Variables = p.Options[0].Variables
	if a, e := unsafe.AnalyzeImpact(u, target, p.Mutation, core.MetricRegistry{Measures: p.Measures}); e == nil || a.Metrics != nil {
		t.Fatal(a, e)
	}
	if a, e := unsafe.ExplainMetricHistory(u, "main", "", core.MetricRegistry{Measures: p.Measures}, w); e == nil || a.Metrics != nil {
		t.Fatal(a, e)
	}
}

func TestMetricAnalysisRawAndFluentParity(t *testing.T) {
	g, db, ctx, reg := analysisFixture(t)
	raw, e := core.ParseDocument(`mutation Adjust { ledger(where:{id:{eq:$id}},update:{amount:$amount}){id} }`)
	if e != nil {
		t.Fatal(e)
	}
	fluent, vars, e := gql.From("ledger").Where(gql.Eq("id", gql.Param("id"))).
		Update(gql.Values{"amount": gql.Param("amount")}).Returning("id").Build(gql.Vars{"id": 1, "amount": 0})
	if e != nil {
		t.Fatal(e)
	}
	analyze := func(c context.Context, doc core.Document, r core.MetricRegistry) (core.MetricAnalysis, error) {
		targets, e := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "amount"})
		if e != nil {
			t.Fatal(e)
		}
		targets.Variables = vars
		return g.AnalyzeImpact(c, targets, doc.String(), r)
	}
	a, e := analyze(ctx, raw, reg)
	if e != nil {
		t.Fatal(e)
	}
	b, e := analyze(ctx, fluent, reg)
	if e != nil || !reflect.DeepEqual(a, b) {
		t.Fatal(a, b, e)
	}
	for _, bad := range []core.MetricRegistry{
		{Measures: []core.ScenarioMeasure{{Name: "history", Outcome: core.ReviewQuery{Query: `query @outcome{ledger(as_of:10){count_id}}`}}}},
		{Measures: []core.ScenarioMeasure{{Name: "goal", Outcome: core.ReviewQuery{Query: `query @outcome{ledger(want:{amount:1}){count_id}}`}}}},
		{Measures: []core.ScenarioMeasure{{Name: "rank", Outcome: reg.Measures[0].Outcome, Prefer: "min"}}},
	} {
		if r, e := analyze(ctx, raw, bad); e == nil || !reflect.DeepEqual(r, core.MetricAnalysis{}) {
			t.Fatal(r, e)
		}
	}
	budget, _ := core.WithDatabaseCallBudget(ctx, 1)
	noWrite := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
	denied := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": true}, Version: "old", Current: func(context.Context, string) bool { return false }})
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []context.Context{budget, noWrite, denied, stopped} {
		if r, e := analyze(c, fluent, reg); e == nil || !reflect.DeepEqual(r, core.MetricAnalysis{}) || db.Stats().InUse != 0 {
			t.Fatal(r, e)
		}
	}
	var n int64
	if err := db.QueryRow("SELECT amount FROM ledger WHERE id=1").Scan(&n); err != nil || n != 9007199254740993 {
		t.Fatal(n, err)
	}
}

func TestMetricAnalysisBoundsAndConcurrency(t *testing.T) {
	g, db, ctx, reg := analysisFixture(t)
	w := core.HistoryWindow{From: "9", To: "10"}
	for _, op := range []string{"lt", "lte", "gt", "gte", "eq"} {
		reg.Dependencies = append(reg.Dependencies, core.MetricDependency{Measure: "balance", Kind: "objective", Ref: op, Operator: op, Target: "-7"})
	}
	a, e := g.ExplainMetricHistory(ctx, "main", "", reg, w)
	if e != nil {
		t.Fatal(e)
	}
	for i, want := range [][2]bool{{false, true}, {true, false}, {false, false}, {false, true}, {true, false}, {true, true}, {false, true}} {
		if got := a.Dependencies[i]; got.Before != want[0] || got.After != want[1] {
			t.Fatal(got, want)
		}
	}
	for _, bad := range []core.MetricDependency{
		{Measure: "balance", Kind: "watch", Ref: "r", Operator: "gt", Target: "1.5"},
		{Measure: "balance", Kind: "watch", Ref: "r", Operator: "gte", Target: "-0"},
		{Measure: "balance", Kind: "watch", Ref: "r", Operator: "ne", Target: "0"},
		{Measure: "balance", Kind: "subscription", Ref: "r", Operator: "lt", Target: "0"},
	} {
		if r, e := g.ExplainMetricHistory(ctx, "main", "", core.MetricRegistry{Measures: reg.Measures, Dependencies: []core.MetricDependency{bad}}, w); !errors.Is(e, core.ErrMetricAnalysis) || r.Metrics != nil {
			t.Fatal(r, e)
		}
	}
	t.Run("concurrent", func(t *testing.T) {
		for i := range 6 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				// Queue concurrent callers behind one connection with distinct endpoints.
				win := core.HistoryWindow{From: "0", To: "10"}
				if i%2 == 1 {
					win.To = "9"
				}
				r, e := g.ExplainMetricHistory(ctx, "main", "", reg, win)
				if e != nil || r.Metrics[0].Report.Delta != []string{"-9007199254741000", "0"}[i%2] {
					t.Fatal(r, e)
				}
			})
		}
	})
	repairSQL(t, db, "WITH RECURSIVE ids(x) AS (VALUES(4) UNION ALL SELECT x+1 FROM ids WHERE x<1004) INSERT INTO ledger SELECT x,10,NULL,0,'zero' FROM ids")
	if r, e := g.ExplainMetricHistory(ctx, "main", "", reg, w); !errors.Is(e, core.ErrOutcomeLimit) || r.Metrics != nil {
		t.Fatal(e)
	}
}

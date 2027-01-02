package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// TestOutcomeSQL exercises the actual dialect, role filters, review and
// transaction boundary with the same disposable drivers as TestGoalSQL.
func TestOutcomeSQL(t *testing.T) {
	kind, dsn := os.Getenv("GJ_REVISION_DB"), os.Getenv("GJ_REVISION_DSN")
	driver := kind
	switch kind {
	case "", "sqlite":
		kind, driver, dsn = "sqlite", "sqlite3", filepath.Join(t.TempDir(), "outcomes.db")
	case "postgres", "mysql":
	case "mariadb":
		driver = "mysql"
	case "mssql":
		driver = "sqlserver"
	default:
		t.Skip("outcome driver")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// The store DDL builder excludes SQL Server. Use the same portable
	// fixture DDL on all five drivers, as in TestGoalSQL.
	if _, err = db.Exec("CREATE TABLE outcome_cases (id INTEGER NOT NULL PRIMARY KEY, phase VARCHAR(40), amount INTEGER, account_id VARCHAR(40), valid_from INTEGER, valid_to INTEGER)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE outcome_cases")
	// Both tenants are seeded before the engine opens under one identity.
	if _, err = db.Exec("INSERT INTO outcome_cases (id,phase,amount,account_id,valid_from,valid_to) VALUES (1,'open',400,'ours',0,10),(2,'open',800,'theirs',0,NULL),(3,'done',100,'ours',10,NULL)"); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alex")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "ours"})
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Default: true, Access: core.SourceAccessConfig{Read: "account", Write: "account"}}}}
	cfg.Tables = []core.Table{{Name: "outcome_cases", Source: "app", ScenarioSafe: true, Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"}}}
	machine := core.StateMachine{Source: "app", Table: "outcome_cases", Column: "phase", Initial: "open", Transitions: []core.StateTransition{{Name: "finish", From: "open", To: "done"}}}
	g, err := core.NewGraphJin(&cfg, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)()), core.OptionSetStateMachines(machine))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	t.Run("MetricAnalysis", func(t *testing.T) {
		q := gql.From("outcome_cases")
		read, vars, e := gql.Outcome(q.Select("sum_amount").Where(gql.Eq("phase", "open"))).AtMost(0).Build()
		if e != nil {
			t.Fatal(e)
		}
		reg := core.MetricRegistry{Measures: []core.ScenarioMeasure{
			{Name: "open", Outcome: core.ReviewQuery{Query: read.String(), Variables: vars}},
			{Name: "all_rows", Outcome: core.ReviewQuery{Query: "query @outcome {outcome_cases{sum_amount}}"}},
		}}
		doc, bindings, e := q.Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"phase": gql.Param("next")}).Returning("id").Build(gql.Vars{"id": 1, "next": "done"})
		if e != nil {
			t.Fatal(e)
		}
		target, e := gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id", "phase", "amount"})
		if e != nil {
			t.Fatal(e)
		}
		target.Variables = bindings
		if p, e := g.AnalyzeImpact(ctx, target, doc.String(), reg); e == nil || p.Metrics != nil {
			t.Fatal("state machine bypass", p, e)
		}
		doc, bindings, e = q.Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"amount": gql.Param("next")}).Returning("id").Build(gql.Vars{"id": 1, "next": 0})
		if e != nil {
			t.Fatal(e)
		}
		target, e = gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id", "phase", "amount"})
		if e != nil {
			t.Fatal(e)
		}
		target.Variables = bindings
		for range 2 {
			p, e := g.AnalyzeImpact(ctx, target, doc.String(), reg)
			if e != nil || p.Metrics[0].Report.Delta != "-400" || !p.Metrics[0].Report.Check.Met || p.Metrics[1].Status != "changed" || p.Metrics[1].Report.Current.Total != "100" {
				t.Fatal(p, e)
			}
			h, e := g.ExplainMetricHistory(ctx, "app", "", reg, core.HistoryWindow{From: "9", To: "10"})
			if e != nil || h.Metrics[0].Report.Delta != "-400" || h.Metrics[1].Report.Delta != "-300" || h.Metrics[1].Report.Baseline.Total != "400" || h.Metrics[1].Report.Current.Total != "100" || len(h.Metrics[1].Report.Contributions) != 2 {
				t.Fatal(h, e)
			}
		}
	})
	t.Run("Objectives", func(t *testing.T) {
		read, vars, err := gql.Outcome(gql.From("outcome_cases").Where(gql.Eq("phase", "open")).Select("sum_amount")).AtMost(0).Build()
		if err != nil {
			t.Fatal(err)
		}
		for _, measure := range []core.ReviewQuery{
			{Query: `query @outcome(at_most:0){outcome_cases(where:{phase:{eq:"open"}}){sum_amount}}`},
			{Query: read.String(), Variables: vars},
		} {
			o := core.Objective{Source: "app", Measures: []core.ScenarioMeasure{
				{Name: "waiting", Prefer: "min", Outcome: measure},
				{Name: "done", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:500){outcome_cases(where:{phase:{eq:"done"}}){sum_amount}}`}},
			}}
			r, e := g.DiscoverOpportunities(ctx, o)
			if e != nil || r.Status != "drift" || r.Trials != 1 || r.Current.Metrics[0].Total != "400" || r.Recommendation == nil || r.Recommendation.Step.Action != "finish" || string(r.Recommendation.Step.ID) != "1" || r.Recommendation.Projected.Metrics[0].Total != "0" || r.Recommendation.Projected.Metrics[1].Total != "500" {
				t.Fatal(r, e)
			}
			var n int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM outcome_cases WHERE phase='open'").Scan(&n); err != nil || n != 2 {
				t.Fatal("preview changed rows", n, err)
			}
		}
	})
	t.Run("JointObjectives", func(t *testing.T) {
		if _, err := db.Exec("INSERT INTO outcome_cases (id,phase,amount,account_id) VALUES (4,'open',300,'ours'),(5,'open',200,'ours')"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DELETE FROM outcome_cases WHERE id IN (4,5)")
		done, vars, err := gql.Outcome(gql.From("outcome_cases").Where(gql.Eq("phase", "done")).Select("sum_amount")).AtMost(600).Build()
		if err != nil {
			t.Fatal(err)
		}
		search := core.ObjectiveSearch{Source: "app", Measures: []core.ScenarioMeasure{
			{Name: "waiting", Prefer: "min", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:400){outcome_cases(where:{phase:{eq:"open"}}){sum_amount}}`}},
			{Name: "assigned", Outcome: core.ReviewQuery{Query: done.String(), Variables: vars}},
		}}
		t.Run("DecisionEvidence", func(t *testing.T) {
			r, proof, err := g.ExplainObjectives(ctx, search)
			if err != nil || r.Best == "" {
				t.Fatal(r, err)
			}
			if _, _, err = g.VerifyObjectives(ctx, search, proof.Fingerprint); err != nil {
				t.Fatal(err)
			}
			for _, choice := range r.Choices {
				for _, m := range choice.Metrics {
					calc, err := proof.Calculation(choice.Name, m.Name)
					if err != nil || calc.VerifyArithmetic() != nil || m.Total != calc.Current.Total {
						t.Fatal(choice.Name, m.Name, err)
					}
					for _, row := range calc.Contributions {
						if string(row.ID) == "2" {
							t.Fatal("hidden contributor")
						}
					}
				}
			}
			variation := core.ObjectiveVariation{Unavailable: []core.ObjectiveRow{{ID: "4"}}}
			x, err := g.ExploreObjectives(ctx, search, variation, proof.Fingerprint)
			if err != nil || x.Protection.Status != "blocked" || len(x.Protection.Restore) != 1 {
				t.Fatal(x.Protection, err)
			}
			doc, v, err := gql.From("outcome_cases").Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"amount": gql.Param("next")}).Returning("id").Build(gql.Vars{"id": 4, "next": 310})
			if err != nil {
				t.Fatal(err)
			}
			target, err := gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id", "phase", "amount"})
			if err != nil {
				t.Fatal(err)
			}
			target.Variables = v
			projection, err := g.ProjectObjectives(ctx, target, doc.String(), search)
			if err != nil || projection.Protection.Status != "blocked" || projection.After.Limits[1].Gap != "10" {
				t.Fatal(projection.Protection, projection.After.Limits, err)
			}
			if _, _, err = g.VerifyObjectives(ctx, search, proof.Fingerprint); err != nil {
				t.Fatal("edit escaped rollback", err)
			}
		})
		for _, reserve := range []string{"0", "1", "0"} {
			search.Reserve = map[string]string{"assigned": reserve}
			r, e := g.PlanObjectives(ctx, search)
			if e != nil || r.Trials != 7 || len(r.Choices) != 8 || r.Choices[0].Metrics[0].Total != "900" || len(r.Limits) != 2 || r.Limits[1].Attainable != "600" || r.Limits[1].Gap != reserve {
				t.Fatal(r, e)
			}
			if reserve == "0" {
				found := false
				for _, c := range r.Choices {
					if c.Name == r.Best {
						found = len(c.Steps) == 2 && string(c.Steps[0].ID) == "4" && string(c.Steps[1].ID) == "5" && c.Metrics[0].Total == "400" && c.Metrics[1].Total == "600"
					}
				}
				if r.Status != "feasible" || !found {
					t.Fatal(r)
				}
			} else if r.Status != "infeasible" || r.Best != "" || len(r.Conflicts) != 1 || len(r.Conflicts[0]) != 2 || len(r.Frontier) != 2 {
				t.Fatal(r)
			}
			var open int
			if e = db.QueryRow("SELECT count(*) FROM outcome_cases WHERE phase='open'").Scan(&open); e != nil || open != 4 {
				t.Fatal("trial leaked", open, e)
			}
		}
	})
	t.Run("Scenarios", func(t *testing.T) { testScenariosSQL(t, ctx, g, db) })
	verify := func(res *core.Result, err error) core.OutcomeReport {
		t.Helper()
		if err != nil || res == nil || res.CacheHit() || len(res.Errors) != 0 {
			t.Fatal(res, err)
		}
		var data struct{ Outcome core.OutcomeReport }
		if json.Unmarshal(res.Data, &data) != nil {
			t.Fatal(string(res.Data))
		}
		return data.Outcome
	}
	raw := `query Balance @outcome(at_most:$cap) { allCases:outcome_cases {sum_amount} openCases:outcome_cases(where:{phase:{eq:$phase}}) {sum_amount} }`
	plan, err := gql.Prepare(ctx, g, raw)
	if err != nil {
		t.Fatal(err)
	}
	view := verify(plan.Run(ctx, gql.Vars{"phase": "open", "cap": 350}))
	if view.Check == nil || view.Check.Met || view.Check.Gap != "50" || view.Baseline == nil || view.Baseline.Total != "500" || view.Current.Total != "400" || view.Delta != "-100" || len(view.Contributions) != 2 {
		t.Fatalf("wrong account comparison %+v", view)
	}
	q := gql.From("outcome_cases")
	scoped, err := core.WithGoalPolicy(ctx, core.GoalPolicy{AllowedActions: []string{"finish"}, Require: []core.GoalFact{{Source: "app", Table: "outcome_cases", ID: 3, Values: map[string]any{"phase": "done"}}}})
	if err != nil {
		t.Fatal(err)
	}
	investigate := gql.Outcome(q.Select("count_id").Want(gql.Values{"phase": "done"}))
	view = verify(investigate.Run(scoped, g))
	if view.Current.Total != "2" || len(view.Routes) != 2 || view.Routes[0].Total != "1" || view.Routes[1].Total != "1" || view.Contributions[0].Route.Status != "found" || view.Contributions[1].Route.Status != "satisfied" {
		t.Fatal(view)
	}
	measure := gql.Outcome(q.Where(gql.Eq("phase", "open")).Select("sum_amount"))
	update := q.ByID(1).Require(gql.Eq("amount", 400)).Update(gql.Values{"amount": 450}).Returning("id")
	miss, err := update.PreviewImpact(ctx, g, measure.AtLeast(451), nil, nil)
	if err != nil || miss.Impact.Check == nil || miss.Impact.Check.Gap != "1" {
		t.Fatal(miss, err)
	}
	if _, err = g.ApplyReviewedImpact(ctx, miss); !errors.Is(err, core.ErrOutcomeUnmet) {
		t.Fatal(err)
	}
	preview, err := update.PreviewImpact(ctx, g, measure.AtLeast(450), nil, nil)
	if err != nil || preview.Impact.Delta != "50" {
		t.Fatal(preview, err)
	}
	if v := verify(measure.Run(ctx, g)); v.Current.Total != "400" {
		t.Fatal(v)
	}
	if _, err = g.ApplyReviewedImpact(ctx, preview); err != nil {
		t.Fatal(err)
	}
	if v := verify(measure.Run(ctx, g)); v.Current.Total != "450" {
		t.Fatal(v)
	}
	testReviewedOutcome(t, ctx, g, db, kind)
	goal := `query @goal {outcome_cases(id:1,want:{phase:"done"})}`
	route, err := g.PlanGoal(scoped, goal, nil, nil)
	if err != nil || len(route.Steps) != 1 {
		t.Fatal(route, err)
	}
	if result, err := g.ApplyReviewedGoal(scoped, goal, nil, nil, route.Fingerprint); err != nil || !result.Verified {
		t.Fatal(result, err)
	}
	if v := verify(measure.Run(ctx, g)); v.Current.Total != "0" || v.Current.Rows != 0 {
		t.Fatal(v)
	}
}

// Exercise the service's durable review protocol on each driver, including
// the caller's transaction, a single pooled connection and scope changes.
func testReviewedOutcome(t *testing.T, ctx context.Context, g *core.GraphJin, db *sql.DB, kind string) {
	t.Helper()
	q := gql.From("outcome_cases")
	write := q.Where(gql.Eq("id", 1)).Update(gql.Values{"amount": 455}).Returning("id")
	doc, vars, err := write.Build()
	if err != nil {
		t.Fatal(err)
	}
	selection, err := gql.MutationTargets(doc)
	if err != nil {
		t.Fatal(err)
	}
	count, _, err := selection.Select("count_id").Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := selection.Select("id", "phase", "amount").Build()
	if err != nil {
		t.Fatal(err)
	}
	r := core.RowReview{Source: "app", Root: "outcome_cases", Keys: []string{"id"}, Rows: rows, Count: count, Variables: vars}
	measurement := core.ReviewQuery{Query: `query @outcome(at_least:$min){ outcome_cases {sum_amount} }`, Variables: json.RawMessage(`{"min":555}`)}
	opts := &sql.TxOptions{Isolation: sql.LevelSerializable}
	attempts := 0
	do := func(ctx context.Context, tx *sql.Tx, amt int) error {
		attempts++
		res, err := q.Where(gql.Eq("id", 1)).Update(gql.Values{"amount": amt}).Returning("id").RunWith(ctx, g, nil, &core.RequestConfig{Tx: tx})
		if err == nil && (res == nil || len(res.Errors) != 0) {
			t.Fatalf("update result %+v", res)
		}
		return err
	}
	preview := func(c context.Context, review core.RowReview) (string, error) {
		tx, err := db.BeginTx(c, opts)
		if err != nil {
			t.Fatal(err)
		}
		return g.PreviewRowsTx(c, tx, review, func(c context.Context, observed []map[string]any) error {
			if len(observed) != 1 {
				t.Fatal(observed)
			}
			return do(c, tx, 455)
		})
	}
	check := func(want int) {
		t.Helper()
		var amount int
		if err := db.QueryRowContext(ctx, "SELECT amount FROM outcome_cases WHERE id=1").Scan(&amount); err != nil || amount != want {
			t.Fatalf("amount %d, want %d: %v", amount, want, err)
		}
	}
	for _, bad := range []string{`query {outcome_cases {sum_amount}}`, `query @outcome {a:outcome_cases{sum_amount} b:outcome_cases{sum_amount}}`, `query @outcome {outcome_cases(want:{phase:"done"}){count_id}}`} {
		if d, err := preview(ctx, r.WithOutcome(core.ReviewQuery{Query: bad}, nil)); err == nil || d != "" || attempts != 0 {
			t.Fatal(bad, d, err, attempts)
		}
	}
	bounded, err := core.WithDatabaseCallBudget(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := preview(bounded, r.WithOutcome(measurement, nil)); err == nil || d != "" || attempts != 0 {
		t.Fatalf("budget bypass %q %v %d", d, err, attempts)
	}
	miss := measurement
	miss.Variables = json.RawMessage(`{"min":556}`)
	var report core.OutcomeReport
	if d, err := preview(ctx, r.WithOutcome(miss, &report)); err != nil || d != "" || report.Check == nil || report.Check.Met || report.Check.Gap != "1" {
		t.Fatal("miss", d, report, err)
	}
	check(450)
	digest, err := preview(ctx, r.WithOutcome(measurement, &report))
	if err != nil || digest == "" || report.Baseline == nil || report.Baseline.Total != "550" || report.Current.Total != "555" || report.Delta != "5" {
		t.Fatal("preview", report, err)
	}
	check(450)
	apply := func(c context.Context, m core.ReviewQuery, amt int) error {
		attempts = 0
		run := func(c context.Context, tx *sql.Tx) error {
			return g.ApplyReviewedRowsTx(c, tx, r.WithOutcome(m, nil), digest, func(c context.Context) error { return do(c, tx, amt) })
		}
		if kind == "sqlite" {
			return core.RunSQLiteTransaction(c, db, opts, run)
		}
		tx, err := db.BeginTx(c, opts)
		if err != nil {
			return err
		}
		return core.RunCacheTransaction(c, tx, func(c context.Context) error { return run(c, tx) })
	}
	stale := func(c context.Context, m core.ReviewQuery, amount, writes int) {
		t.Helper()
		if err := apply(c, m, amount); !errors.Is(err, core.ErrReviewedDataChanged) || attempts != writes {
			t.Fatalf("expected stale proof, got %v after %d attempts", err, attempts)
		}
		check(450)
	}
	stale(context.WithValue(ctx, core.UserIDKey, "different"), measurement, 455, 0)
	stale(ctx, miss, 455, 0)
	// The actual effect still meets the bound but differs from the reviewed projection.
	stale(ctx, measurement, 456, 1)
	// Same target, total and value. A different contributor must invalidate the proof.
	if _, err := db.Exec("UPDATE outcome_cases SET id=4 WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	stale(ctx, measurement, 455, 0)
	if _, err := db.Exec("UPDATE outcome_cases SET id=3 WHERE id=4"); err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, measurement, 455); err != nil || attempts != 1 {
		t.Fatal("apply", err, attempts)
	}
	check(455)
	staleDigest, err := preview(ctx, r.WithOutcome(measurement, nil))
	if err != nil || staleDigest == digest {
		t.Fatal("review did not advance", err)
	}
}

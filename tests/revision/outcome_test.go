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
	if _, err = db.Exec("CREATE TABLE outcome_cases (id INTEGER NOT NULL PRIMARY KEY, phase VARCHAR(40), amount INTEGER, account_id VARCHAR(40))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE outcome_cases")
	// Both tenants are seeded before the engine opens under one identity.
	if _, err = db.Exec("INSERT INTO outcome_cases (id,phase,amount,account_id) VALUES (1,'open',400,'ours'),(2,'open',800,'theirs'),(3,'done',100,'ours')"); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alex")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "ours"})
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Default: true, Access: core.SourceAccessConfig{Read: "account", Write: "account"}}}}
	machine := core.StateMachine{Source: "app", Table: "outcome_cases", Column: "phase", Initial: "open", Transitions: []core.StateTransition{{Name: "finish", From: "open", To: "done"}}}
	g, err := core.NewGraphJin(&cfg, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)()), core.OptionSetStateMachines(machine))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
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

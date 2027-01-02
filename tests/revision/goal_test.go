package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/google/uuid"
)

// Uses the same disposable databases as TestRequireOneSQL. Exercise the
// compiler's real account filters and transaction boundaries on each dialect.
func TestGoalSQL(t *testing.T) {
	kind, dsn := os.Getenv("GJ_REVISION_DB"), os.Getenv("GJ_REVISION_DSN")
	driver := kind
	switch kind {
	case "", "sqlite":
		kind, driver, dsn = "sqlite", "sqlite3", filepath.Join(t.TempDir(), "goals.db")
	case "postgres", "mysql":
	case "mariadb":
		driver = "mysql"
	case "mssql":
		driver = "sqlserver"
	default:
		t.Skip("goal review requires a supported serializable SQL driver")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	name := "goal_" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return 'g' + r - '0'
		}
		return r
	}, uuid.NewString()[:8])
	if _, err = db.Exec("CREATE TABLE " + name + " (id INTEGER NOT NULL PRIMARY KEY, phase VARCHAR(40), note VARCHAR(40), account_id VARCHAR(40))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE " + name)
	if _, err = db.Exec("INSERT INTO " + name + " (id, phase, note, account_id) VALUES (1,'open','todo','ours'),(2,'open','todo','theirs')"); err != nil {
		t.Fatal(err)
	}
	receiptDDL, err := core.MutationReceiptDDL(kind)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(receiptDDL); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE _graphjin_mutation_receipts")
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alex")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "ours"})
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Default: true, Access: core.SourceAccessConfig{Read: "account", Write: "account"}}}}
	machine := core.StateMachine{Source: "app", Table: name, Column: "phase", Initial: "open", Transitions: []core.StateTransition{
		{Name: "approveJob", From: "open", To: "approved"}, {Name: "completeJob", From: "approved", To: "complete"},
	}}
	note, err := gql.Action("signJob", gql.From(name).ByID(gql.Param("id")).Require(gql.Eq("phase", "complete")).Update(gql.Values{"note": "done"}).Returning("id"), "id")
	if err != nil {
		t.Fatal(err)
	}
	tag, err := gql.Action("tagJob", gql.From(name).Where(gql.Eq("id", gql.Param("key"))).
		Require(gql.Eq("note", "done")).RequireOne().Update(gql.Values{"note": "tagged"}).Returning("id"), "key")
	if err != nil {
		t.Fatal(err)
	}
	finish, err := core.ParseDocument(`mutation { ` + name + `(where:{id:{eq:$key}}, require:{note:{eq:"tagged"}}, require_one:true, update:{note:"final"}) {id} }`)
	if err != nil {
		t.Fatal(err)
	}
	final := core.Action{Name: "finalizeJob", Document: finish, Arguments: []string{"key"}}
	g, err := core.NewGraphJin(&cfg, db, core.OptionSetDBSchemaWatcherDisabled(true),
		core.OptionSetResponseCache(testCaches(t)()), core.OptionSetStateMachines(machine), core.OptionSetActions(note, tag, final))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	goal := gql.Goal(gql.From(name).ByID(gql.Param("id")).Want(gql.Values{"phase": "complete", "note": "done"}))
	doc, vars, err := goal.Build(gql.Vars{"id": 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goal.Run(ctx, g, gql.Vars{"id": 2}); err == nil {
		t.Fatal("cross-account planning")
	}
	p, err := g.PlanGoal(ctx, doc.String(), vars, nil)
	if err != nil || len(p.Steps) != 3 || p.Steps[2].Action != "signJob" {
		t.Fatalf("%s %+v %v", doc.String(), p, err)
	}
	result, err := g.ApplyReviewedGoal(ctx, doc.String(), vars, nil, p.Fingerprint)
	if err != nil || len(result.Completed) != 3 || !result.Verified {
		t.Fatalf("result %+v %v", result, err)
	}
	if replay, err := g.ApplyReviewedGoal(ctx, doc.String(), vars, nil, p.Fingerprint); !errors.Is(err, core.ErrReviewedDataChanged) || len(replay.Completed) != 0 {
		t.Fatalf("replay %+v %v", replay, err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + name + " WHERE (id=1 AND phase='complete' AND note='done') OR (id=2 AND phase='open' AND note='todo')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored outcome %d %v", count, err)
	}

	// The first transaction commits, then execution is interrupted while
	// entering the next step. Reuse the exact approval on all five drivers.
	if _, err := db.Exec("UPDATE " + name + " SET phase='open', note='todo' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	run, err := g.PrepareGoalRun(ctx, doc.String(), vars, nil, p.Fingerprint, "run-"+name)
	if err != nil {
		t.Fatal(err)
	}
	interrupt := func(run core.GoalRun) {
		t.Helper()
		interrupted, stop := context.WithCancel(ctx)
		defer stop()
		calls := 0
		interrupted = core.WithGoalTransactionScope(interrupted, func(c context.Context, _ *sql.DB, _ *sql.Tx) context.Context {
			calls++
			if calls == 2 {
				stop()
			}
			return c
		})
		partial, err := g.ResumeGoal(interrupted, doc.String(), vars, nil, run)
		if err == nil || len(partial.Completed) != 1 || partial.Verified {
			t.Fatalf("interrupted %+v: %v", partial, err)
		}
	}
	interrupt(run)
	observed, err := g.InspectGoalRun(ctx, doc.String(), vars, nil, run)
	if err != nil || len(observed.Completed) != 1 || observed.Verified {
		t.Fatalf("inspect %+v: %v", observed, err)
	}
	resumeCtx := ctx
	var checked []string
	if kind == "sqlite" {
		resumeCtx = core.WithGoalStepCheck(ctx, func(_ context.Context, pool *sql.DB, tx *sql.Tx, step core.GoalStep) error {
			if pool != db || tx == nil {
				t.Fatal("step check outside target transaction")
			}
			checked = append(checked, step.Action)
			if len(checked) == 2 {
				return errors.New("database is locked (5) (SQLITE_BUSY)")
			}
			return nil
		})
	}
	for i := 0; i < 2; i++ {
		resumed, err := g.ResumeGoal(resumeCtx, doc.String(), vars, nil, run)
		if err != nil || len(resumed.Completed) != 3 || !resumed.Verified {
			t.Fatalf("resume %d %+v: %v", i, resumed, err)
		}
	}

	if kind == "sqlite" && (len(checked) != 3 || checked[0] != run.Steps[1].Action || checked[1] != run.Steps[2].Action || checked[2] != checked[1]) {
		t.Fatalf("expected only the blocked step to repeat its check, got %v", checked)
	}

	// In a separate run someone completes the second step independently.
	// Only signing remains. It needs a fresh decision bound to this prefix.
	if _, err := db.Exec("UPDATE " + name + " SET phase='open', note='todo' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	stale, err := g.PrepareGoalRun(ctx, doc.String(), vars, nil, p.Fingerprint, "stale-"+name)
	if err != nil {
		t.Fatal(err)
	}
	interrupt(stale)
	if _, err := db.Exec("UPDATE " + name + " SET phase='complete' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	repair, err := g.PlanGoalRepair(ctx, doc.String(), vars, nil, stale)
	if err != nil || repair.Status != "review" || len(repair.Completed) != 1 || repair.Plan == nil ||
		len(repair.Plan.Steps) != 1 || repair.Plan.Steps[0].Action != "signJob" || len(repair.Removed) != 1 || repair.Removed[0] != 2 {
		t.Fatalf("repair %+v: %v", repair, err)
	}
	revised, err := g.PrepareGoalRepair(ctx, doc.String(), vars, nil, stale, repair.Plan.Fingerprint, "repair-"+name)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM " + name + " WHERE note='todo'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("premature write %d %v", count, err)
	}
	for range 2 {
		got, err := g.ResumeGoal(ctx, doc.String(), vars, nil, revised)
		if err != nil || !got.Verified || len(got.Completed) != 1 {
			t.Fatalf("repaired %+v %v", got, err)
		}
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM " + name + " WHERE (id=1 AND phase='complete' AND note='done') OR (id=2 AND phase='open' AND note='todo')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored repair %d %v", count, err)
	}
	// Reuse each prepared document across the reviewed writes. The second
	// run must observe the actual commit even with response caching enabled.
	q := gql.Goal(gql.From(name).ByID(gql.Param("id")).Want(gql.Values{"note": gql.Param("value")}))
	prepared, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := gql.Prepare(ctx, g, `query @goal { `+name+`(id:$id,want:{note:$value}) }`)
	if err != nil {
		t.Fatal(err)
	}
	in := gql.Vars{"id": 1, "value": "final"}
	for pass := range 2 {
		for _, read := range []*gql.Prepared{raw, prepared} {
			if _, err := read.Run(ctx, gql.Vars{"id": 2, "value": "final"}); err == nil {
				t.Fatal("prepared goal ignored account filter")
			}
			res, err := read.Run(ctx, in)
			var data struct{ Goal core.GoalPlan }
			if err != nil || res.CacheHit() || json.Unmarshal(res.Data, &data) != nil || data.Goal.Status != "found" || len(data.Goal.Steps) != 2-2*pass {
				t.Fatalf("prepared pass %d: %+v %v", pass, data, err)
			}
		}
		if pass == 0 {
			d, v, err := q.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			proposal, err := g.PlanGoal(ctx, d.String(), v, nil)
			if err != nil || len(proposal.Steps) != 2 || proposal.Steps[0].Action != "tagJob" || proposal.Steps[1].Action != "finalizeJob" {
				t.Fatal(proposal, err)
			}
			if got, err := g.ApplyReviewedGoal(ctx, d.String(), v, nil, proposal.Fingerprint); err != nil || !got.Verified || len(got.Completed) != 2 {
				t.Fatal(got, err)
			}
		}
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM " + name + " WHERE (id=1 AND note='final') OR (id=2 AND note='todo')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored keyed actions %d %v", count, err)
	}
	if kind == "mysql" || kind == "mariadb" {
		if _, err := db.Exec("UPDATE " + name + " SET phase='open', note='todo' WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		run, err := g.PrepareGoalRun(ctx, doc.String(), vars, nil, p.Fingerprint, "nontransactional-"+name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("ALTER TABLE " + name + " ENGINE=MyISAM"); err != nil {
			t.Fatal(err)
		}
		if got, err := g.ResumeGoal(ctx, doc.String(), vars, nil, run); err == nil || len(got.Completed) > 0 {
			t.Fatalf("nontransactional goal %+v: %v", got, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM " + name + " WHERE phase='open'").Scan(&count); err != nil || count != 2 {
			t.Fatalf("nontransactional write %d %v", count, err)
		}
	}
}

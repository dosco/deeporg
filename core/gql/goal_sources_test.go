package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestGoalAcrossSources(t *testing.T) {
	for _, mode := range []string{"success", "recover", "read dependency", "rejected second write", "concurrent change", "hidden", "read only", "same connection"} {
		t.Run(mode, func(t *testing.T) {
			dbs := map[string]*sql.DB{}
			var sources []core.SourceConfig
			for _, source := range []string{"east", "west"} {
				db, err := sql.Open("sqlite3", ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				db.SetMaxOpenConns(1)
				table := "orders"
				if source == "west" {
					table = "packages"
				}
				_, err = db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY,status TEXT); INSERT INTO " + table + " VALUES (1,'new')")
				if err != nil {
					t.Fatal(err)
				}
				if mode == "read dependency" && source == "east" {
					if _, err := db.Exec("UPDATE orders SET status='paid'"); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "recover" || mode == "read dependency" && source == "west" {
					ddl, err := core.MutationReceiptDDL("sqlite")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(ddl); err != nil {
						t.Fatal(err)
					}
				}
				dbs[source] = db
				sources = append(sources, core.SourceConfig{Name: source, Kind: "database", Type: "sqlite", Default: source == "east", Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}})
			}
			if mode == "rejected second write" || mode == "recover" {
				if _, err := dbs["west"].Exec(`CREATE TRIGGER block BEFORE UPDATE ON packages BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
					t.Fatal(err)
				}
			}
			m := goalMachine()
			m.Source = "east"
			m.Transitions = m.Transitions[:1]
			pack, err := gql.Action("pack", gql.From("packages").Database("west").ByID(gql.Param("id")).
				Require(gql.Eq("status", "new")).Update(gql.Values{"status": "packed"}).Returning("id"), "id")
			if err != nil {
				t.Fatal(err)
			}
			engine, err := core.NewGraphJin(&core.Config{Sources: sources}, dbs["east"], core.OptionSetDatabases(dbs), core.OptionSetActions(pack), core.OptionSetStateMachines(m))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(engine.Close)
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 4*time.Second)
			defer cancel()
			access := core.RequestAccess{Sources: map[string]bool{"east": true, "west": true}}
			if mode == "hidden" {
				delete(access.Sources, "west")
			}
			if mode == "read only" {
				access.Sources["west"] = false
			}
			type scopeKey struct{}
			if mode == "same connection" {
				access.Current = func(c context.Context, _ string) bool {
					if tx, _ := c.Value(scopeKey{}).(*sql.Tx); tx != nil {
						var n int
						return tx.QueryRowContext(c, "SELECT 1").Scan(&n) == nil && n == 1
					}
					return true
				}
			}
			ctx = core.WithRequestAccess(ctx, access)
			// The alphabetical tie-breaker would otherwise choose box first.
			query := `query @goal { box:packages(id:1,want:{status:"packed"},after:"purchase") @database(name:"west")
                purchase:orders(id:1,want:{status:"paid"}) @database(name:"east") }`
			p, err := engine.PlanGoal(ctx, query, nil, nil)
			if mode == "read dependency" {
				if err != nil || len(p.Steps) != 1 {
					t.Fatalf("prerequisite %+v %v", p, err)
				}
				run, err := engine.PrepareGoalRun(ctx, query, nil, nil, p.Fingerprint, "prerequisite")
				if err != nil {
					t.Fatal(err)
				}
				if err := engine.Reload(); err != nil {
					t.Fatal(err)
				}
				got, err := engine.ResumeGoal(ctx, query, nil, nil, run)
				if !errors.Is(err, core.ErrReviewedDataChanged) || len(got.Completed) != 0 || got.Replan == nil {
					t.Fatalf("unproven prerequisite after reload %+v %v", got, err)
				}
				return
			}
			if mode == "hidden" {
				if err == nil || len(p.Steps) != 0 {
					t.Fatalf("disclosure %+v %v", p, err)
				}
				return
			}
			if mode == "read only" {
				if err != nil || p.Status != "impossible" || len(p.Steps) != 0 {
					t.Fatalf("partial plan %+v %v", p, err)
				}
				return
			}
			if err != nil || len(p.Steps) != 2 || p.Steps[0].Action != "accept" || p.Steps[1].Action != "pack" {
				t.Fatalf("plan %+v %v", p, err)
			}
			ctx = core.WithGoalTransactionScope(ctx, func(c context.Context, db *sql.DB, tx *sql.Tx) context.Context {
				if mode == "concurrent change" && db == dbs["east"] {
					if _, err := dbs["west"].ExecContext(c, "UPDATE packages SET status='packed'"); err != nil {
						t.Fatal(err)
					}
				}
				return context.WithValue(c, scopeKey{}, tx)
			})
			var result core.GoalExecution
			if mode == "recover" {
				run, e := engine.PrepareGoalRun(ctx, query, nil, nil, p.Fingerprint, "two-sources")
				if e != nil {
					t.Fatal(e)
				}
				var initial string
				if e := dbs["east"].QueryRow("SELECT request_hash FROM _graphjin_mutation_receipts").Scan(&initial); e != nil {
					t.Fatal(e)
				}
				if partial, e := engine.ResumeGoal(ctx, query, nil, nil, run); e == nil || len(partial.Completed) != 1 || partial.Completed[0].Source != "east" {
					t.Fatalf("first attempt %+v: %v", partial, e)
				}
				if _, e := dbs["west"].Exec("DROP TRIGGER block"); e != nil {
					t.Fatal(e)
				}
				if _, e := dbs["east"].Exec("CREATE TRIGGER no_replay BEFORE UPDATE ON orders BEGIN SELECT RAISE(ABORT,'replayed'); END"); e != nil {
					t.Fatal(e)
				}
				result, err = engine.ResumeGoal(ctx, query, nil, nil, run)
				// A restore of one database alone would imply that step two
				// committed before step one. Matching business rows are insufficient.
				if _, e := dbs["east"].Exec("UPDATE _graphjin_mutation_receipts SET request_hash=?", initial); e != nil {
					t.Fatal(e)
				}
				if gap, e := engine.ResumeGoal(ctx, query, nil, nil, run); !errors.Is(e, core.ErrGoalRecovery) || len(gap.Completed) != 0 {
					t.Fatalf("inconsistent proofs %+v: %v", gap, e)
				}
			} else {
				result, err = engine.ApplyReviewedGoal(ctx, query, nil, nil, p.Fingerprint)
			}
			var east, west string
			if e := dbs["east"].QueryRow("SELECT status FROM orders").Scan(&east); e != nil {
				t.Fatal(e)
			}
			if e := dbs["west"].QueryRow("SELECT status FROM packages").Scan(&west); e != nil {
				t.Fatal(e)
			}
			if east != "paid" {
				t.Fatalf("first step %s %+v %v", east, result, err)
			}
			switch mode {
			case "concurrent change":
				if !errors.Is(err, core.ErrReviewedDataChanged) || len(result.Completed) != 1 || result.Replan == nil || len(result.Replan.Steps) != 0 || result.Verified {
					t.Fatalf("drift %+v %v", result, err)
				}
			case "rejected second write":
				if err == nil || len(result.Completed) != 1 || result.Verified || west != "new" {
					t.Fatalf("partial %+v %s %v", result, west, err)
				}
			default:
				if err != nil || len(result.Completed) != 2 || !result.Verified || west != "packed" {
					t.Fatalf("apply %+v %s %v", result, west, err)
				}
			}
		})
	}
}

func TestGoalPostconditionRollback(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	if _, err := db.Exec(`CREATE TRIGGER change AFTER UPDATE ON orders BEGIN UPDATE orders SET status='other' WHERE id=NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || len(p.Steps) != 1 {
		t.Fatalf("plan %+v %v", p, err)
	}
	result, err := g.ApplyReviewedGoal(ctx, shipGoal, nil, nil, p.Fingerprint)
	var status string
	if e := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); e != nil {
		t.Fatal(e)
	}
	if err == nil || len(result.Completed) != 0 || result.Verified || status != "new" {
		t.Fatalf("rollback %+v %s %v", result, status, err)
	}
}

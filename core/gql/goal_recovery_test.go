package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

func recoveryDB(t *testing.T, path string, init bool) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=2000&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if init {
		ddl, err := core.MutationReceiptDDL("sqlite")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ddl + `;CREATE TABLE orders(id INTEGER PRIMARY KEY,status TEXT);
INSERT INTO orders VALUES (1,'new');
CREATE TABLE effects(phase TEXT);
CREATE TRIGGER observe AFTER UPDATE ON orders BEGIN INSERT INTO effects VALUES(NEW.status); END;`); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func recoveryEngine(t *testing.T, db *sql.DB, cost int) *core.GraphJin {
	t.Helper()
	g, err := core.NewGraphJin(&core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetStateMachines(goalMachine()), core.OptionSetGoalCosts(map[string]int{"express": 4, "ship": cost}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}

func TestGoalProcessExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 25*time.Second)
	defer cancel()
	const child = "GRAPHJIN_TEST_GOAL_CRASH_DIR"
	dir := os.Getenv(child)
	if dir == "" {
		dir = t.TempDir()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGoalProcessExit$")
		cmd.Env = append(os.Environ(), child+"="+dir)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 73 {
			t.Fatalf("did not interrupt execution: %v %s", err, out)
		}
	} else {
		db := recoveryDB(t, filepath.Join(dir, "process.db"), true)
		g := recoveryEngine(t, db, 1)
		plan, err := g.PlanGoal(ctx, shipGoal, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		run, err := g.PrepareGoalRun(ctx, shipGoal, nil, nil, plan.Fingerprint, "process")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		entered := 0
		ctx = core.WithGoalTransactionScope(ctx, func(c context.Context, _ *sql.DB, _ *sql.Tx) context.Context {
			entered++
			if entered == 2 {
				// Lose the process with step one committed and step two
				// open. No deferred rollbacks or service cleanup can run.
				os.Exit(73)
			}
			return c
		})
		_, err = g.ResumeGoal(ctx, shipGoal, nil, nil, run)
		t.Fatalf("expected process exit, got %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var run core.GoalRun
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "process.db")
	db := recoveryDB(t, path, false)
	g := recoveryEngine(t, db, 1)
	limited, err := core.WithDatabaseCallBudget(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.ResumeGoal(limited, shipGoal, nil, nil, run); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
		t.Fatalf("receipt read bypassed budget: %v", err)
	}
	got, err := g.InspectGoalRun(ctx, shipGoal, nil, nil, run)
	if err != nil || got.Verified || len(got.Completed) != 1 {
		t.Fatalf("interrupted run %+v: %v", got, err)
	}
	// Even a caller racing another pool must acquire the original proof.
	rival := recoveryEngine(t, recoveryDB(t, path, false), 1)
	done := make(chan struct{}, 2)
	for _, engine := range []*core.GraphJin{g, rival} {
		go func() {
			_, _ = engine.ResumeGoal(ctx, shipGoal, nil, nil, run)
			done <- struct{}{}
		}()
	}
	<-done
	<-done
	got, err = g.InspectGoalRun(ctx, shipGoal, nil, nil, run)
	if err != nil || !got.Verified || len(got.Completed) != 2 {
		t.Fatalf("recovered run %+v: %v", got, err)
	}
	var changes string
	if err := db.QueryRow("SELECT group_concat(phase,',') FROM (SELECT phase FROM effects ORDER BY rowid)").Scan(&changes); err != nil || changes != "paid,shipped" {
		t.Fatalf("writes %q: %v", changes, err)
	}
}

func TestGoalRecoveryAfterRestart(t *testing.T) {
	for _, mode := range []string{"before first", "between steps", "after last", "state changed", "new caller", "changed cost", "wrong request", "tampered ticket", "missing proof", "other database", "receipt blocked"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 5*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "goal.db")
			db := recoveryDB(t, path, true)
			g := recoveryEngine(t, db, 1)
			p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
			if err != nil || len(p.Steps) != 2 {
				t.Fatalf("plan %+v %v", p, err)
			}
			run, err := g.PrepareGoalRun(ctx, shipGoal, nil, nil, p.Fingerprint, "approval-1")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(run)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "after last" {
				if got, err := g.ResumeGoal(ctx, shipGoal, nil, nil, run); err != nil || !got.Verified {
					t.Fatalf("first execution %+v %v", got, err)
				}
			} else if mode != "before first" {
				if _, err := db.Exec(`CREATE TRIGGER stop BEFORE UPDATE ON orders WHEN NEW.status='shipped' BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
					t.Fatal(err)
				}
				got, err := g.ResumeGoal(ctx, shipGoal, nil, nil, run)
				if err == nil || len(got.Completed) != 1 || got.Verified {
					t.Fatalf("partial %+v %v", got, err)
				}
				if _, err := db.Exec("DROP TRIGGER stop"); err != nil {
					t.Fatal(err)
				}
			}
			// Lose the in-memory plan and the connection pool. Retain only
			// what a host could have persisted before the first business write.
			g.Close()
			db.Close()
			var saved core.GoalRun
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			if mode == "other database" {
				path = filepath.Join(t.TempDir(), "other.db")
			}
			db = recoveryDB(t, path, mode == "other database")
			cost := 1
			if mode == "changed cost" {
				cost = 2
			}
			g = recoveryEngine(t, db, cost)
			query := shipGoal
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			want := 1
			switch mode {
			case "other database":
				exec("UPDATE orders SET status='paid'")
			case "new caller":
				ctx = context.WithValue(ctx, core.UserIDKey, 2)
			case "wrong request":
				query = "query Changed @goal {orders(id:1,want:{status:\"shipped\"})}"
			case "tampered ticket":
				saved.Steps[0].Action = "express"
			case "missing proof":
				exec("DELETE FROM _graphjin_mutation_receipts")
			case "receipt blocked":
				exec(`CREATE TRIGGER no_receipt BEFORE UPDATE ON _graphjin_mutation_receipts BEGIN SELECT RAISE(IGNORE); END`)
			case "state changed":
				exec("UPDATE orders SET status='shipped'")
				want = 2
			case "before first", "between steps", "after last":
				want = 2
			}
			got, err := g.ResumeGoal(ctx, query, nil, nil, saved)
			switch mode {
			case "before first", "between steps", "after last":
				if err != nil || !got.Verified || len(got.Completed) != 2 {
					t.Fatalf("recovery %+v %v", got, err)
				}
				if again, err := g.ResumeGoal(ctx, query, nil, nil, saved); err != nil || !again.Verified {
					t.Fatalf("settlement replay %+v %v", again, err)
				}
			case "state changed", "changed cost":
				if !errors.Is(err, core.ErrReviewedDataChanged) || got.Replan == nil || len(got.Completed) != 1 {
					t.Fatalf("changed review %+v %v", got, err)
				}
			default:
				if err == nil || got.Verified {
					t.Fatalf("accepted unsafe recovery %+v", got)
				}
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM effects").Scan(&n); err != nil || n != want {
				t.Fatalf("got %d effects, want %d: %v", n, want, err)
			}
		})
	}
}

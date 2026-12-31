package gql_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/mattn/go-sqlite3"
)

// The route returns to the first database. Its second commit must advance
// the first receipt from step 1 to step 3, not from 0 or 2.
const crashGoal = `query @goal {
	first:orders(id:1,want:{status:"paid"}) @database(name:"east")
	box:packages(id:1,want:{status:"packed"},after:"first") @database(name:"west")
	last:orders(id:2,want:{status:"paid"},after:"box") @database(name:"east")
}`

// Interpose only on the actual driver commit. A process killed after Commit
// returns here has durable effects but Core has received no acknowledgement.
type crashPoint struct {
	step  atomic.Int32
	cut   int32
	after bool
}

type crashConnector struct {
	dsn   string
	point *crashPoint
}

func (c crashConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }
func (c crashConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &crashConn{conn.(*sqlite3.SQLiteConn), c.point}, nil
}

type crashConn struct {
	*sqlite3.SQLiteConn
	point *crashPoint
}

func (c *crashConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.SQLiteConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return crashTx{tx, c.point}, nil
}

type crashTx struct {
	driver.Tx
	point *crashPoint
}

func (tx crashTx) Commit() error {
	p := tx.point
	if p.step.Load() != p.cut {
		return tx.Tx.Commit()
	}
	if p.after {
		if err := tx.Tx.Commit(); err != nil {
			return err
		}
	}
	fmt.Println("goal-commit-boundary")
	select {} // parent kills the process without running any cleanup
}

func crashEngine(t *testing.T, dir, journal string, init bool, point *crashPoint) (*core.GraphJin, map[string]*sql.DB) {
	t.Helper()
	dbs := make(map[string]*sql.DB)
	var sources []core.SourceConfig
	for _, name := range []string{"east", "west"} {
		dsn := filepath.Join(dir, name+".db") + "?_busy_timeout=4000&_journal_mode=" + journal
		var db *sql.DB
		if point != nil {
			db = sql.OpenDB(crashConnector{dsn, point})
		} else {
			var err error
			db, err = sql.Open("sqlite3", dsn)
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if init {
			table, rows := "orders", "(1,'new'),(2,'new')"
			if name == "west" {
				table, rows = "packages", "(1,'new')"
			}
			ddl, err := core.MutationReceiptDDL("sqlite")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ddl + fmt.Sprintf(`;
CREATE TABLE %s(id INTEGER PRIMARY KEY,status TEXT);
INSERT INTO %s VALUES %s;
CREATE TABLE effects(id INTEGER, phase TEXT);
CREATE TRIGGER observe AFTER UPDATE ON %s BEGIN INSERT INTO effects VALUES(NEW.id, NEW.status); END;`, table, table, rows, table)); err != nil {
				t.Fatal(err)
			}
		}
		dbs[name] = db
		sources = append(sources, core.SourceConfig{Name: name, Kind: "database", Type: "sqlite", Default: name == "east", Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}})
	}
	m := goalMachine()
	m.Source, m.Transitions = "east", m.Transitions[:1]
	pack, err := gql.Action("pack", gql.From("packages").Database("west").ByID(gql.Param("id")).
		Require(gql.Eq("status", "new")).Update(gql.Values{"status": "packed"}).Returning("id"), "id")
	if err != nil {
		t.Fatal(err)
	}
	g, err := core.NewGraphJin(&core.Config{Sources: sources}, dbs["east"], core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetDatabases(dbs), core.OptionSetStateMachines(m), core.OptionSetActions(pack))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g, dbs
}

func TestGoalCrashBoundaries(t *testing.T) {
	const child = "GRAPHJIN_GOAL_CRASH_CHILD"
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	if dir := os.Getenv(child); dir != "" {
		cut, err := strconv.Atoi(os.Getenv("GOAL_CRASH_STEP"))
		if err != nil {
			t.Fatal(err)
		}
		point := &crashPoint{cut: int32(cut), after: os.Getenv("GOAL_CRASH_AFTER") == "true"}
		g, _ := crashEngine(t, dir, os.Getenv("GOAL_CRASH_MODE"), false, point)
		var run core.GoalRun
		raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
		if err != nil || json.Unmarshal(raw, &run) != nil {
			t.Fatal("missing durable run")
		}
		ctx = core.WithGoalTransactionScope(ctx, func(c context.Context, _ *sql.DB, _ *sql.Tx) context.Context {
			point.step.Add(1)
			return c
		})
		got, err := g.ResumeGoal(ctx, crashGoal, nil, nil, run)
		t.Fatalf("missed crash boundary: %+v %v", got, err)
	}
	for _, journal := range []string{"DELETE", "WAL"} {
		for step := 1; step <= 3; step++ {
			for _, after := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/step%d/after=%t", journal, step, after), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
					defer cancel()
					dir := t.TempDir()
					g, dbs := crashEngine(t, dir, journal, true, nil)
					p, err := g.PlanGoal(ctx, crashGoal, nil, nil)
					if err != nil || len(p.Steps) != 3 {
						t.Fatalf("initial plan %+v %v", p, err)
					}
					run, err := g.PrepareGoalRun(ctx, crashGoal, nil, nil, p.Fingerprint, "crash")
					if err != nil {
						t.Fatal(err)
					}
					raw, err := json.Marshal(run)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(filepath.Join(dir, "run.json"), raw, 0600); err != nil {
						t.Fatal(err)
					}
					g.Close()
					for _, db := range dbs {
						db.Close()
					}
					cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGoalCrashBoundaries$")
					cmd.Env = append(os.Environ(), child+"="+dir, "GOAL_CRASH_MODE="+journal, "GOAL_CRASH_STEP="+strconv.Itoa(step), "GOAL_CRASH_AFTER="+strconv.FormatBool(after))
					killAtGoalCommit(t, cmd)
					g, dbs = crashEngine(t, dir, journal, false, nil)
					prefix := step - 1
					if after {
						prefix++
					}
					check := func(n int) {
						t.Helper()
						got, err := g.InspectGoalRun(ctx, crashGoal, nil, nil, run)
						if err != nil || len(got.Completed) != n || got.Verified != (n == 3) {
							t.Fatalf("expected %d confirmed steps, got %+v %v", n, got, err)
						}
						expected := map[string]string{
							"east": []string{"", "1:paid", "1:paid", "1:paid,2:paid"}[n],
							"west": []string{"", "", "1:packed", "1:packed"}[n],
						}
						for source, want := range expected {
							var effects string
							err := dbs[source].QueryRowContext(ctx, `SELECT coalesce(group_concat(id || ':' || phase, ','),'') FROM (SELECT * FROM effects ORDER BY rowid)`).Scan(&effects)
							if err != nil || effects != want {
								t.Fatalf("%s: effects %q want %q: %v", source, effects, want, err)
							}
						}
					}
					check(prefix)
					revoked := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"east": true, "west": false}})
					if got, err := g.ResumeGoal(revoked, crashGoal, nil, nil, run); !errors.Is(err, core.ErrGoalRecovery) || got.Verified {
						t.Fatalf("revoked: %+v %v", got, err)
					}
					check(prefix)
					if step == 2 && after {
						// Race two independent pools on the final step. The host
						// should serialize takeovers, but a lost lease must not
						// produce a duplicate effect.
						rival, _ := crashEngine(t, dir, journal, false, nil)
						raceGoalRecovery(t, ctx, run, g, rival)
						check(3)
					}
					for range 2 {
						got, err := g.ResumeGoal(ctx, crashGoal, nil, nil, run)
						if err != nil || !got.Verified || len(got.Completed) != 3 {
							t.Fatalf("resume: %+v %v", got, err)
						}
						check(3)
					}
				})
			}
		}
	}
}

func raceGoalRecovery(t *testing.T, ctx context.Context, run core.GoalRun, engines ...*core.GraphJin) {
	t.Helper()
	type outcome struct {
		verified bool
		err      error
	}
	ready := make(chan struct{}, len(engines))
	start := make(chan struct{})
	done := make(chan outcome, len(engines))
	for _, g := range engines {
		go func() {
			ready <- struct{}{}
			<-start
			got, err := g.ResumeGoal(ctx, crashGoal, nil, nil, run)
			done <- outcome{got.Verified, err}
		}()
	}
	for range engines {
		<-ready
	}
	close(start)
	var verified bool
	var failures []error
	for range engines {
		result := <-done
		if result.err == nil && result.verified {
			verified = true
		} else {
			failures = append(failures, result.err)
		}
	}
	if !verified {
		t.Fatalf("neither pool verified: %v", failures)
	}
}

func TestGoalRevocationBeforeCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 10*time.Second)
	defer cancel()
	db := recoveryDB(t, filepath.Join(t.TempDir(), "grant.db"), true)
	g := recoveryEngine(t, db, 1)
	type txKey struct{}
	var revoked atomic.Bool
	ctx = core.WithRequestAccess(ctx, core.RequestAccess{
		Sources: map[string]bool{"main": true},
		Current: func(c context.Context, _ string) bool {
			tx, _ := c.Value(txKey{}).(*sql.Tx)
			if tx != nil {
				// Observe the uncommitted trigger effect using this very
				// transaction. At this point the receipt has advanced too.
				var n int
				if err := tx.QueryRowContext(c, "SELECT count(*) FROM effects").Scan(&n); err != nil {
					return false
				}
				if n > 0 {
					revoked.Store(true)
				}
			}
			return !revoked.Load()
		},
	})
	plan, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.PrepareGoalRun(ctx, shipGoal, nil, nil, plan.Fingerprint, "revocation")
	if err != nil {
		t.Fatal(err)
	}
	attempt := core.WithGoalTransactionScope(ctx, func(c context.Context, _ *sql.DB, tx *sql.Tx) context.Context {
		return context.WithValue(c, txKey{}, tx)
	})
	got, err := g.ResumeGoal(attempt, shipGoal, nil, nil, run)
	if !revoked.Load() || err == nil || got.Verified || len(got.Completed) != 0 {
		t.Fatalf("unauthorized commit %+v %v", got, err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM effects").Scan(&n); err != nil || n != 0 {
		t.Fatalf("effects %d: %v", n, err)
	}
	// With the original grant restored, inspection must find step zero.
	revoked.Store(false)
	got, err = g.InspectGoalRun(ctx, shipGoal, nil, nil, run)
	if err != nil || got.Verified || len(got.Completed) != 0 || got.Replan != nil {
		t.Fatalf("marker escaped rollback %+v %v", got, err)
	}
}

func killAtGoalCommit(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stdout)
	var log bytes.Buffer
	for lines.Scan() {
		if lines.Text() == "goal-commit-boundary" {
			err := cmd.Process.Kill()
			wait := cmd.Wait()
			if err != nil || wait == nil || cmd.ProcessState.ExitCode() != -1 {
				t.Fatalf("kill: %v, exit: %v", err, wait)
			}
			return
		}
		fmt.Fprintln(&log, lines.Text())
	}
	wait := cmd.Wait()
	t.Fatalf("child missed commit boundary: %v %v\n%s%s", wait, lines.Err(), log.String(), stderr.String())
}

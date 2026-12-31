package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

func beginGoal(t *testing.T, ctx context.Context, g *core.GraphJin, query string) core.GoalRun {
	t.Helper()
	plan, err := g.PlanGoal(ctx, query, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.PrepareGoalRun(ctx, query, nil, nil, plan.Fingerprint, "original")
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func stopAfterFirst(t *testing.T, ctx context.Context, g *core.GraphJin, query string, run core.GoalRun) {
	t.Helper()
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	entered := 0
	attempt = core.WithGoalTransactionScope(attempt, func(c context.Context, _ *sql.DB, _ *sql.Tx) context.Context {
		entered++
		if entered == 2 {
			cancel()
		}
		return c
	})
	got, err := g.ResumeGoal(attempt, query, nil, nil, run)
	if err == nil || len(got.Completed) != 1 || got.Verified {
		t.Fatalf("partial %+v: %v", got, err)
	}
}

func repairSQL(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

func TestGoalRepairAfterReversal(t *testing.T) {
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	path := filepath.Join(t.TempDir(), "repair.db")
	db := recoveryDB(t, path, true)
	g := recoveryEngine(t, db, 1)
	run := beginGoal(t, ctx, g, shipGoal)
	stopAfterFirst(t, ctx, g, shipGoal, run)
	current, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, run)
	if err != nil || current.Status != "resume" || len(current.Completed) != 1 || current.Plan != nil {
		t.Fatalf("unchanged %+v %v", current, err)
	}

	// Another writer reverses the first step. The cheapest unconstrained
	// route would charge for accept again. Only express remains eligible.
	repairSQL(t, db, "UPDATE orders SET status='new'")
	ordinary, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || len(ordinary.Steps) != 2 || ordinary.Steps[0].Action != "accept" {
		t.Fatalf("ordinary %+v %v", ordinary, err)
	}
	repair, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, run)
	if err != nil || repair.Status != "review" || repair.Reason != "state_changed" || len(repair.Completed) != 1 || repair.Completed[0].Action != "accept" ||
		repair.PreviousCost != 1 || repair.Plan == nil || repair.Plan.Cost != 4 || len(repair.Plan.Steps) != 1 || repair.Plan.Steps[0].Action != "express" ||
		repair.Plan.Fingerprint == "" || !slices.Equal(repair.Removed, []int{2}) || !slices.Equal(repair.Added, []int{1}) {
		t.Fatalf("repair %+v plan %+v: %v", repair, repair.Plan, err)
	}
	again, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, run)
	if err != nil || !reflect.DeepEqual(again, repair) {
		t.Fatalf("unstable repair %+v %v", again, err)
	}
	fp := repair.Plan.Fingerprint
	for _, bad := range []struct{ hash, id string }{{run.Fingerprint, "new"}, {ordinary.Fingerprint, "new"}, {fp, run.ID}, {fp, ""}, {"", "new"}} {
		if _, err := g.PrepareGoalRepair(ctx, shipGoal, nil, nil, run, bad.hash, bad.id); !errors.Is(err, core.ErrReviewedDataChanged) {
			t.Fatalf("accepted %v: %v", bad, err)
		}
	}
	if _, err := g.PrepareGoalRun(ctx, shipGoal, nil, nil, fp, "new"); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("accepted repair as ordinary plan: %v", err)
	}
	var receipts int
	if err := db.QueryRow("SELECT count(*) FROM _graphjin_mutation_receipts").Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("premature reservations: %d %v", receipts, err)
	}
	next, err := g.PrepareGoalRepair(ctx, shipGoal, nil, nil, run, fp, "replacement")
	if err != nil || !slices.Equal(next.Excluded, []string{"orders.accept"}) {
		t.Fatalf("reserve %+v: %v", next, err)
	}
	raw, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	db.Close()
	db = recoveryDB(t, path, false)
	g = recoveryEngine(t, db, 1)
	var saved core.GoalRun
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	tampered := saved
	tampered.Excluded = nil
	if _, err := g.ResumeGoal(ctx, shipGoal, nil, nil, tampered); !errors.Is(err, core.ErrGoalRecovery) {
		t.Fatalf("removed exclusions: %v", err)
	}
	for range 2 {
		got, err := g.ResumeGoal(ctx, shipGoal, nil, nil, saved)
		if err != nil || !got.Verified || len(got.Completed) != 1 || got.Completed[0].Action != "express" {
			t.Fatalf("resume %+v %v", got, err)
		}
	}
	verified, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, saved)
	if err != nil || verified.Status != "verified" || verified.Plan != nil {
		t.Fatalf("verified %+v %v", verified, err)
	}
	var phases string
	if err := db.QueryRow("SELECT group_concat(phase,',') FROM (SELECT phase FROM effects ORDER BY rowid)").Scan(&phases); err != nil || phases != "paid,new,shipped" {
		t.Fatalf("writes %s %v", phases, err)
	}
	// Exclusions accumulate across repairs, including after a restart.
	repairSQL(t, db, "UPDATE orders SET status='new'")
	blocked, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, saved)
	if err != nil || blocked.Status != "impossible" || blocked.Plan == nil || blocked.Plan.Fingerprint != "" || len(blocked.Plan.Steps) != 0 {
		t.Fatalf("repeated predecessor %+v %v", blocked, err)
	}
}

func TestGoalRepairChecksEvidence(t *testing.T) {
	for _, mode := range []string{"met elsewhere", "state changed again", "changed cost", "wrong caller", "changed request", "revoked", "budget", "canceled", "missing receipt", "wrong proof", "tampered run", "different run"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
			db := recoveryDB(t, filepath.Join(t.TempDir(), "run.db"), true)
			g := recoveryEngine(t, db, 1)
			run := beginGoal(t, ctx, g, shipGoal)
			stopAfterFirst(t, ctx, g, shipGoal, run)
			query := shipGoal
			want := core.ErrGoalRecovery
			switch mode {
			case "met elsewhere":
				repairSQL(t, db, "UPDATE orders SET status='shipped'")
				r, err := g.PlanGoalRepair(ctx, query, nil, nil, run)
				if err != nil || r.Status != "satisfied" || r.Plan == nil || r.Plan.Fingerprint != "" || len(r.Completed) != 1 || !slices.Equal(r.Removed, []int{2}) || len(r.Added) != 0 {
					t.Fatalf("satisfied %+v %v", r, err)
				}
				return
			case "state changed again", "different run":
				repairSQL(t, db, "UPDATE orders SET status='new'")
				r, err := g.PlanGoalRepair(ctx, query, nil, nil, run)
				if err != nil || r.Status != "review" {
					t.Fatalf("preview %+v %v", r, err)
				}
				if mode == "different run" {
					// Bind even identical evidence to the original run.
					other, err := g.PrepareGoalRun(ctx, query, nil, nil, run.Fingerprint, "other")
					if err != nil {
						t.Fatal(err)
					}
					stopAfterFirst(t, ctx, g, query, other)
					repairSQL(t, db, "UPDATE orders SET status='new'")
					run = other
				} else {
					repairSQL(t, db, "UPDATE orders SET status='paid'")
				}
				if _, err := g.PrepareGoalRepair(ctx, query, nil, nil, run, r.Plan.Fingerprint, "new"); !errors.Is(err, core.ErrReviewedDataChanged) {
					t.Fatalf("accepted changed evidence: %v", err)
				}
				return
			case "changed cost":
				g.Close()
				g = recoveryEngine(t, db, 2)
				r, err := g.PlanGoalRepair(ctx, query, nil, nil, run)
				if err != nil || r.Status != "review" || r.Reason != "route_changed" || r.Plan == nil || r.Plan.Cost != 2 || !slices.Equal(r.Removed, []int{2}) || !slices.Equal(r.Added, []int{1}) {
					t.Fatalf("cost %+v %v", r, err)
				}
				return
			case "wrong caller":
				ctx = context.WithValue(ctx, core.UserIDKey, 2)
			case "changed request":
				query = "query New @goal { orders(id:1,want:{status:\"shipped\"}) }"
			case "revoked":
				ctx = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
			case "budget":
				ctx, _ = core.WithDatabaseCallBudget(ctx, 1)
				want = core.ErrDatabaseCallBudgetExceeded
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
				want = context.Canceled
			case "missing receipt":
				repairSQL(t, db, "DELETE FROM _graphjin_mutation_receipts")
			case "wrong proof":
				repairSQL(t, db, "UPDATE _graphjin_mutation_receipts SET request_hash='unknown'")
			case "tampered run":
				run.Steps[0].Action = "express"
			}
			got, err := g.PlanGoalRepair(ctx, query, nil, nil, run)
			if !errors.Is(err, want) || got.Plan != nil || len(got.Completed) != 0 {
				t.Fatalf("unsafe result %+v %v, want %v", got, err, want)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM effects").Scan(&n); err != nil || n != 1 {
				t.Fatalf("unexpected write %d %v", n, err)
			}
		})
	}
}

func TestGoalRepairAcrossSources(t *testing.T) {
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	g, dbs := crashEngine(t, t.TempDir(), "WAL", true, nil)
	run := beginGoal(t, ctx, g, crashGoal)
	stopAfterFirst(t, ctx, g, crashGoal, run)
	repairSQL(t, dbs["west"], "UPDATE packages SET status='packed'")
	r, err := g.PlanGoalRepair(ctx, crashGoal, nil, nil, run)
	// The same action on a different order remains legal.
	if err != nil || r.Status != "review" || len(r.Completed) != 1 || r.Plan == nil || len(r.Plan.Steps) != 1 || r.Plan.Steps[0].Target != "last" || !slices.Equal(r.Removed, []int{2}) || len(r.Added) != 0 {
		t.Fatalf("diff %+v plan %+v %v", r, r.Plan, err)
	}
	next, err := g.PrepareGoalRepair(ctx, crashGoal, nil, nil, run, r.Plan.Fingerprint, "next")
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.ResumeGoal(ctx, crashGoal, nil, nil, next)
	if err != nil || !got.Verified || len(got.Completed) != 1 {
		t.Fatalf("apply %+v %v", got, err)
	}
	for name, db := range dbs {
		want := map[string]int{"east": 2, "west": 1}[name]
		var n int
		if err := db.QueryRow("SELECT count(*) FROM effects").Scan(&n); err != nil || n != want {
			t.Fatalf("%s unexpected writes %d %v", name, n, err)
		}
	}
}

func TestGoalRepairLimited(t *testing.T) {
	m := goalMachine()
	m.Transitions = m.Transitions[:2]
	for i := range 33 {
		from, to := fmt.Sprintf("s%d", i), fmt.Sprintf("s%d", i+1)
		if i == 0 {
			from = "new"
		}
		if i == 32 {
			to = "shipped"
		}
		m.Transitions = append(m.Transitions, core.StateTransition{Name: fmt.Sprintf("via%d", i), From: from, To: to})
	}
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	db := recoveryDB(t, filepath.Join(t.TempDir(), "limited.db"), true)
	g, err := core.NewGraphJin(&core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetStateMachines(m))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	run := beginGoal(t, ctx, g, shipGoal)
	stopAfterFirst(t, ctx, g, shipGoal, run)
	repairSQL(t, db, "UPDATE orders SET status='new' WHERE id=1")
	r, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, run)
	if err != nil || r.Status != "limited" || len(r.Completed) != 1 || r.Plan == nil || r.Plan.Fingerprint != "" || len(r.Plan.Steps) != 0 || len(r.Removed)+len(r.Added) != 0 {
		t.Fatalf("limited %+v %v", r, err)
	}
}

func TestGoalSixteenTargets(t *testing.T) {
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	db := recoveryDB(t, filepath.Join(t.TempDir(), "targets.db"), true)
	var query strings.Builder
	query.WriteString("query @goal {")
	for id := 16; id > 0; id-- {
		if id > 1 {
			repairSQL(t, db, fmt.Sprintf("INSERT INTO orders VALUES(%d,'new')", id))
		}
		fmt.Fprintf(&query, " row%02d:orders(id:%d,want:{status:\"shipped\"})", id, id)
	}
	query.WriteString(" }")
	g := recoveryEngine(t, db, 1)
	q := query.String()
	p, err := g.PlanGoal(ctx, q, nil, nil)
	if err != nil || p.Cost != 32 || p.States != 33 || len(p.Steps) != 32 || p.Steps[0].Target != "row01" || p.Steps[31].Target != "row16" {
		t.Fatalf("max rows %+v %v", p, err)
	}
	run := beginGoal(t, ctx, g, q)
	stopAfterFirst(t, ctx, g, q, run)
	got, err := g.ResumeGoal(ctx, q, nil, nil, run)
	if err != nil || !got.Verified || !reflect.DeepEqual(got.Completed, p.Steps) {
		t.Fatalf("max rows execution %+v %v", got, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM effects").Scan(&count); err != nil || count != 32 {
		t.Fatalf("changes %d %v", count, err)
	}
}

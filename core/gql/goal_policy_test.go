package gql_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func taskPolicy(t *testing.T, ctx context.Context, p core.GoalPolicy) context.Context {
	t.Helper()
	restricted, err := core.WithGoalPolicy(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return restricted
}
func shopEvidence() core.GoalPolicy {
	return core.GoalPolicy{AllowedActions: []string{"ship", "accept"}, Require: []core.GoalFact{
		{Source: "main", Table: "orders", ID: 1, Values: map[string]any{"shop_id": 1}},
		{Source: "main", Table: "shops", ID: 1, Values: map[string]any{"name": "Elm"}},
	}}
}

func TestGoalPolicyRestrictsSearchAndProof(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	policy := shopEvidence()
	restricted := taskPolicy(t, ctx, policy)
	policy.AllowedActions[0] = "express"
	policy.Require[1].Values["name"] = "changed"
	free, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || len(free.Steps) != 1 || free.Steps[0].Action != "express" {
		t.Fatal(free, err)
	}
	p, err := g.PlanGoal(restricted, shipGoal, nil, nil)
	if err != nil || len(p.Steps) != 2 || p.Steps[0].Action != "accept" || p.Steps[1].Action != "ship" {
		t.Fatal(p, err)
	}
	other := taskPolicy(t, ctx, core.GoalPolicy{AllowedActions: []string{"accept", "ship"}})
	for _, wrong := range []context.Context{ctx, other} {
		if _, err = g.ApplyReviewedGoal(wrong, shipGoal, nil, nil, p.Fingerprint); !errors.Is(err, core.ErrReviewedDataChanged) {
			t.Fatalf("missing constraints %v", err)
		}
	}
	deny := taskPolicy(t, ctx, core.GoalPolicy{AllowedActions: []string{}})
	nope, err := g.PlanGoal(deny, shipGoal, nil, nil)
	if err != nil || nope.Status != "impossible" || nope.Fingerprint != "" {
		t.Fatal(nope, err)
	}
	prepared, err := gql.Prepare(ctx, g, shipGoal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = prepared.Run(restricted); err != nil {
		t.Fatal(err)
	}
	repairSQL(t, db, "UPDATE shops SET name='Oak' WHERE id=1")
	if _, err = prepared.Run(restricted); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("stale prepared evidence %v", err)
	}
	if _, err = g.ApplyReviewedGoal(restricted, shipGoal, nil, nil, p.Fingerprint); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal(err)
	}
	repairSQL(t, db, "UPDATE shops SET name='Elm' WHERE id=1")
	outcome, err := g.ApplyReviewedGoal(restricted, shipGoal, nil, nil, p.Fingerprint)
	if err != nil || !outcome.Verified || len(outcome.Completed) != 2 {
		t.Fatal(outcome, err)
	}
}

func TestGoalPolicyPreservesFactsInsideTransaction(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	protected := taskPolicy(t, ctx, core.GoalPolicy{Require: []core.GoalFact{{Source: "main", Table: "orders", ID: 1, Values: map[string]any{"status": "new"}}}})
	p, err := g.PlanGoal(protected, shipGoal, nil, nil)
	if err != nil || p.Status != "impossible" {
		t.Fatal(p, err)
	}
	scoped := taskPolicy(t, ctx, shopEvidence())
	p, err = g.PlanGoal(scoped, shipGoal, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A trigger invalidates an independent fact. The action and trigger must both roll back.
	repairSQL(t, db, "CREATE TRIGGER disturb AFTER UPDATE ON orders BEGIN UPDATE shops SET name='changed'; END")
	got, err := g.ApplyReviewedGoal(scoped, shipGoal, nil, nil, p.Fingerprint)
	if !errors.Is(err, core.ErrReviewedDataChanged) || len(got.Completed) != 0 || got.Verified {
		t.Fatalf("effect survived %+v %v", got, err)
	}
	repairSQL(t, db, "DROP TRIGGER disturb")
	if result, e := g.ApplyReviewedGoal(scoped, shipGoal, nil, nil, p.Fingerprint); e != nil || !result.Verified {
		t.Fatal(result, e)
	}
}

func TestGoalPolicyDurable(t *testing.T) {
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	db := recoveryDB(t, filepath.Join(t.TempDir(), "policy.db"), true)
	repairSQL(t, db, "INSERT INTO orders VALUES(2,'paid')")
	g := recoveryEngine(t, db, 1)
	p := core.GoalPolicy{AllowedActions: []string{"accept", "ship"}, Require: []core.GoalFact{{Source: "main", Table: "orders", ID: 2, Values: map[string]any{"status": "paid"}}}}
	restricted := taskPolicy(t, ctx, p)
	run := beginGoal(t, restricted, g, shipGoal)
	stopAfterFirst(t, restricted, g, shipGoal, run)
	if _, err := g.ResumeGoal(ctx, shipGoal, nil, nil, run); !errors.Is(err, core.ErrGoalRecovery) {
		t.Fatal(err)
	}
	if _, err := g.PlanGoalRepair(ctx, shipGoal, nil, nil, run); !errors.Is(err, core.ErrGoalRecovery) {
		t.Fatal(err)
	}
	repairSQL(t, db, "UPDATE orders SET status='new' WHERE id=2")
	if _, err := g.ResumeGoal(restricted, shipGoal, nil, nil, run); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal(err)
	}
	repairSQL(t, db, "UPDATE orders SET status='paid' WHERE id=2; UPDATE orders SET status='new' WHERE id=1")
	fix, err := g.PlanGoalRepair(restricted, shipGoal, nil, nil, run)
	if err != nil || fix.Status != "impossible" || len(fix.Completed) != 1 {
		t.Fatal(fix, err)
	}
	repairSQL(t, db, "UPDATE orders SET status='paid' WHERE id=1")
	g = recoveryEngine(t, db, 1)
	result, err := g.ResumeGoal(taskPolicy(t, ctx, p), shipGoal, nil, nil, run)
	if err != nil || !result.Verified || len(result.Completed) != 2 {
		t.Fatal(result, err)
	}
}

func TestGoalPolicyInvalid(t *testing.T) {
	g, _, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	if _, err := core.WithGoalPolicy(taskPolicy(t, ctx, shopEvidence()), core.GoalPolicy{}); err == nil {
		t.Fatal("overrode policy")
	}
	for _, f := range []core.GoalFact{
		{}, {Source: "other", Table: "shops", ID: 1, Values: map[string]any{"name": "Elm"}},
		{Source: "main", Table: "shops", ID: 1, Values: map[string]any{"missing": "Elm"}},
		{Source: "main", Table: "shops", ID: 1, Values: map[string]any{"name": nil}},
		{Source: "main", Table: "shops", ID: 8, Values: map[string]any{"name": "Elm"}},
	} {
		scoped, err := core.WithGoalPolicy(ctx, core.GoalPolicy{Require: []core.GoalFact{f}})
		if err == nil {
			_, err = g.PlanGoal(scoped, shipGoal, nil, nil)
		}
		if err == nil {
			t.Fatal(f)
		}
	}
}

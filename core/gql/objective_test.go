package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func objectiveEngine(t *testing.T) (*core.GraphJin, *sql.DB, context.Context, core.Objective) {
	t.Helper()
	_, db, ctx := fixture(t)
	conf := &core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Tables: []core.Table{{Name: "orders", Source: "main", ScenarioSafe: true}}}
	g, err := core.NewGraphJin(conf, db, core.OptionSetStateMachines(goalMachine()), core.OptionSetGoalCosts(map[string]int{"express": 0}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	q, vars, err := gql.Outcome(gql.From("orders").Where(gql.Eq("status", "new")).Select("count_id")).AtMost(0).Build()
	if err != nil {
		t.Fatal(err)
	}
	return g, db, ctx, core.Objective{Source: "main", Measures: []core.ScenarioMeasure{
		{Name: "waiting", Outcome: core.ReviewQuery{Query: q.String(), Variables: vars}, Prefer: "min"},
		{Name: "ready", Outcome: core.ReviewQuery{Query: `query @outcome(at_least: 2) { orders(where:{status:{eq:"paid"}}) { count_id } }`}},
	}}
}

func TestObjectiveDiscovery(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	r, e := g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Status != "drift" || r.Trials != 3 || r.Rejected != 2 || r.Recommendation == nil || r.Recommendation.Step.Action != "accept" || r.Recommendation.Projected.Metrics[1].Total != "2" {
		t.Fatalf("%+v %v", r, e)
	}
	again, e := g.DiscoverOpportunities(ctx, o)
	if e != nil || !reflect.DeepEqual(r, again) {
		t.Fatalf("changed after preview %+v %v", again, e)
	}
	db.SetMaxOpenConns(1)
	o.Measures = o.Measures[:1]
	r, e = g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Recommendation == nil || r.Recommendation.Step.Action != "express" {
		t.Fatal(r, e)
	}
	o.Measures[0].Outcome = core.ReviewQuery{Query: `query @outcome(at_most:1){orders(where:{status:{eq:"new"}}){count_id}}`}
	r, e = g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Status != "healthy" || r.Trials != 0 || r.Recommendation != nil {
		t.Fatal(r, e)
	}
	o.Improve = true
	r, e = g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Status != "opportunity" || r.Recommendation == nil || r.Recommendation.Step.Action != "express" {
		t.Fatal(r, e)
	}
	o.Actions = []string{"ship"}
	r, e = g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Status != "healthy" || r.Trials != 1 || r.Recommendation != nil {
		t.Fatal(r, e)
	}
	o.Actions = nil
	restricted, _ := core.WithGoalPolicy(ctx, core.GoalPolicy{AllowedActions: []string{"accept"}})
	r, e = g.DiscoverOpportunities(restricted, o)
	if e != nil || r.Recommendation == nil || r.Recommendation.Step.Action != "accept" {
		t.Fatal(r, e)
	}
}

func TestObjectiveBounds(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	unsafe, _, user := fixture(t, core.OptionSetStateMachines(goalMachine()))
	if _, e := unsafe.DiscoverOpportunities(user, o); !errors.Is(e, core.ErrObjective) {
		t.Fatal(e)
	}
	restricted := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
	if r, e := g.DiscoverOpportunities(restricted, o); e != nil || r.Recommendation != nil || r.Trials != 0 {
		t.Fatal(r, e)
	}
	budget, _ := core.WithDatabaseCallBudget(ctx, 1)
	if r, e := g.DiscoverOpportunities(budget, o); !errors.Is(e, core.ErrDatabaseCallBudgetExceeded) || r.Recommendation != nil {
		t.Fatal(r, e)
	}
	for _, query := range []string{`query @outcome { orders { count_id } }`, `mutation {orders(id:1,update:{status:"paid"}){id}}`, `query {orders{id}}`} {
		invalid := core.Objective{Source: "main", Measures: []core.ScenarioMeasure{{Name: "test", Prefer: "max", Outcome: core.ReviewQuery{Query: query}}}}
		if r, e := g.DiscoverOpportunities(ctx, invalid); e == nil || r.Recommendation != nil {
			t.Fatal(r, e)
		}
	}
	for i := 3; i <= 66; i++ {
		if _, e := db.Exec("INSERT INTO orders VALUES(?,1,'new')", i); e != nil {
			t.Fatal(e)
		}
		if i == 22 || i == 66 {
			r, e := g.DiscoverOpportunities(ctx, o)
			if e != nil || r.Status != "limited" || r.Recommendation != nil || r.Trials != 0 {
				t.Fatal(r, e)
			}
		}
	}
}

func TestObjectiveRecheck(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	r, e := g.DiscoverOpportunities(ctx, o)
	if e != nil || r.Recommendation == nil {
		t.Fatal(r, e)
	}
	const goal = `query @goal{orders(id:1,want:{status:"paid"})}`
	p, e := g.PlanGoal(ctx, goal, nil, nil)
	if e != nil || len(p.Steps) != 1 || !r.Recommendation.Matches(p.Steps[0]) {
		t.Fatal(p, e)
	}
	c := core.WithGoalStepCheck(ctx, func(c context.Context, d *sql.DB, tx *sql.Tx, step core.GoalStep) error {
		return g.VerifyOpportunityTx(c, d, tx, o, r.Fingerprint, step)
	})
	if _, e = db.Exec("UPDATE orders SET status='new' WHERE id=2"); e != nil {
		t.Fatal(e)
	}
	if _, e = g.ApplyReviewedGoal(c, goal, nil, nil, p.Fingerprint); !errors.Is(e, core.ErrReviewedDataChanged) {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE orders SET status='paid' WHERE id=2"); e != nil {
		t.Fatal(e)
	}
	if executed, e := g.ApplyReviewedGoal(c, goal, nil, nil, p.Fingerprint); e != nil || !executed.Verified {
		t.Fatal(executed, e)
	}
	if next, e := g.DiscoverOpportunities(ctx, o); e != nil || next.Status != "healthy" {
		t.Fatal(next, e)
	}
}

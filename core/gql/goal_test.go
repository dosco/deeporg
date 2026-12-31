package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func goalMachine() core.StateMachine {
	return core.StateMachine{Source: "main", Table: "orders", Column: "status", Initial: "new", Transitions: []core.StateTransition{
		{Name: "accept", From: "new", To: "paid"},
		{Name: "ship", From: "paid", To: "shipped"},
		{Name: "express", From: "new", To: "shipped"},
	}}
}

const shipGoal = `query @goal { orders(id:1, want:{status:"shipped"}) }`

func TestGoalTransition(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()), core.OptionSetGoalCosts(map[string]int{"express": 4}))
	p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || p.Status != "found" || p.Cost != 2 || len(p.Steps) != 2 || p.Steps[0].Action != "accept" || p.Steps[1].Action != "ship" || p.Fingerprint == "" {
		t.Fatalf("plan %+v: %v", p, err)
	}
	res, err := g.GraphQL(ctx, shipGoal, nil, nil)
	var data struct {
		Goal core.GoalPlan `json:"goal"`
	}
	if err != nil || json.Unmarshal(res.Data, &data) != nil || data.Goal.Fingerprint != p.Fingerprint {
		t.Fatalf("graphql %+v: %v", res, err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
		t.Fatalf("planning wrote %s %v", status, err)
	}
	result, err := g.ApplyReviewedGoal(ctx, shipGoal, nil, nil, p.Fingerprint)
	if err != nil || !result.Verified || len(result.Completed) != 2 {
		t.Fatalf("apply %+v %v", result, err)
	}
	again, err := g.ApplyReviewedGoal(ctx, shipGoal, nil, nil, p.Fingerprint)
	if !errors.Is(err, core.ErrReviewedDataChanged) || again.Replan == nil || len(again.Replan.Steps) != 0 || len(again.Completed) != 0 {
		t.Fatalf("duplicate %+v %v", again, err)
	}
}

func TestGoalActionAndFluent(t *testing.T) {
	ship, err := gql.Action("dispatch", gql.From("orders").ByID(gql.Param("key")).Require(gql.Eq("status", "paid")).Update(gql.Values{"status": "shipped"}).Returning("id"), "key")
	if err != nil {
		t.Fatal(err)
	}
	g, _, ctx := fixture(t, core.OptionSetActions(ship))
	q := gql.Goal(gql.From("orders").ByID(2).Want(gql.Values{"status": "shipped"}))
	doc, vars, err := q.Build()
	if err != nil {
		t.Fatal(err)
	}
	p, err := g.PlanGoal(ctx, doc.String(), vars, nil)
	if err != nil || p.Cost != 1 || len(p.Steps) != 1 || p.Steps[0].Action != "dispatch" {
		t.Fatalf("plan %s %s %+v: %v", doc.String(), vars, p, err)
	}
	res, err := q.Run(ctx, g)
	if err != nil || len(res.Data) == 0 {
		t.Fatalf("run %+v %v", res, err)
	}
	result, err := g.ApplyReviewedGoal(ctx, doc.String(), vars, nil, p.Fingerprint)
	if err != nil || !result.Verified {
		t.Fatalf("apply %+v %v", result, err)
	}
	readOnly := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
	for _, c := range []context.Context{readOnly, t.Context()} {
		denied, err := g.PlanGoal(c, shipGoal, nil, nil)
		if err != nil || denied.Status != "impossible" || len(denied.Steps) != 0 {
			t.Fatalf("denied %+v %v", denied, err)
		}
	}
}

func TestGoalStalePlan(t *testing.T) {
	for _, reason := range []string{"new state", "changed goal", "caller", "namespace", "reload", "changed grant", "stale hash"} {
		t.Run(reason, func(t *testing.T) {
			g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()), core.OptionSetGoalCosts(map[string]int{"express": 4}))
			query := shipGoal
			plan, err := g.PlanGoal(ctx, query, nil, nil)
			if err != nil || len(plan.Steps) != 2 {
				t.Fatalf("plan %+v %v", plan, err)
			}
			var rc core.RequestConfig
			expected := "new"
			switch reason {
			case "new state":
				if _, err := gql.Call(ctx, g, "accept", gql.Vars{"id": 1}); err != nil {
					t.Fatal(err)
				}
				expected = "paid"
			case "changed goal":
				query = `query @goal { orders(id:1,want:{status:"paid"}) }`
			case "caller":
				ctx = context.WithValue(ctx, core.UserIDKey, 2)
			case "namespace":
				rc.SetNamespace("other")
			case "reload":
				if err := g.Reload(); err != nil {
					t.Fatal(err)
				}
			case "changed grant":
				ctx = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": true}, Version: "new"})
			case "stale hash":
				plan.Fingerprint = "tampered"
			}
			result, err := g.ApplyReviewedGoal(ctx, query, nil, &rc, plan.Fingerprint)
			if !errors.Is(err, core.ErrReviewedDataChanged) || result.Verified || len(result.Completed) != 0 || result.Replan == nil {
				t.Fatalf("expected replan %+v: %v", result, err)
			}
			var got string
			if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&got); err != nil || got != expected {
				t.Fatalf("unreviewed change %s: %v", got, err)
			}
			if reason == "new state" {
				if len(result.Replan.Steps) != 1 || result.Replan.Steps[0].Action != "ship" {
					t.Fatalf("route %+v", result.Replan)
				}
				result, err = g.ApplyReviewedGoal(ctx, query, nil, &rc, result.Replan.Fingerprint)
				if err != nil || !result.Verified || len(result.Completed) != 1 {
					t.Fatalf("new approval %+v %v", result, err)
				}
			}
		})
	}
}

func TestGoalInvalidAndBudget(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	for _, query := range []string{
		`mutation @goal {orders(id:1,update:{shop_id:2}){id}}`,
		`query @goal @goal { orders(id:1,want:{status:"paid"}) }`,
		`query @goal @fresh { orders(id:1,want:{status:"paid"}) }`,
		`query @goal @explain { orders(id:1,want:{status:"paid"}) }`,
		`query @goal { orders(id:1,want:{status:"paid"}){id} }`,
		`query @goal { orders(id:1,want:{status:null}) }`,
		`query @goal { orders(id:1,want:{status:{eq:"paid"}}) }`,
		`query @goal { orders(id:1,want:{id:3}) }`,
		`query @goal { orders(id:1,want:{secret:"paid"}) }`,
		`query @goal { orders(id:1,want:{status:"paid"},where:{id:{eq:1}}) }`,
		`query @goal { orders(id:1,want:{status:"paid"},after:"no") }`,
		`query @goal { orders(id:1,want:{status:"paid"},after:"orders") }`,
		`query @goal { orders(id:1,want:{status:"paid"}) other:orders(id:1,want:{status:"new"}) }`,
		`query @goal { orders(id:40,want:{status:"paid"}) }`,
		`query @goal { orders(want:{status:"paid"}) }`,
		`query @goal { orders(id:1) }`,
		`query @goal { orders(id:1,want:{status:"paid"}) @database(name:"missing") }`,
		`query @goal @budget(max_roots:1) { a:orders(id:1,want:{status:"paid"}) b:orders(id:2,want:{status:"paid"}) }`,
	} {
		if _, err := g.PlanGoal(ctx, query, nil, nil); err == nil {
			t.Errorf("accepted %s", query)
		}
		if _, err := g.GraphQL(ctx, query, nil, nil); err == nil {
			t.Errorf("GraphQL accepted %s", query)
		}
	}
	if _, err := g.PlanGoal(ctx, `mutation {orders(id:1,update:{shop_id:2}){id}}`, nil, nil); err == nil {
		t.Fatal("ordinary mutation accepted")
	}
	var shop int
	if err := db.QueryRow("SELECT shop_id FROM orders WHERE id=1").Scan(&shop); err != nil || shop != 1 {
		t.Fatal("wrote during preview")
	}
	hidden := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
	if _, err := g.PlanGoal(hidden, shipGoal, nil, nil); err == nil {
		t.Fatal("source invisible")
	}
	revoked := core.WithRequestAccess(ctx, core.RequestAccess{Current: func(context.Context, string) bool { return false }})
	if _, err := g.PlanGoal(revoked, shipGoal, nil, nil); err == nil {
		t.Fatal("access stale")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.PlanGoal(cancelled, shipGoal, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel %v", err)
	}
	budget := `query @goal @budget(max_db_calls:1) { orders(id:1,want:{status:"paid"}) }`
	if _, err := g.PlanGoal(ctx, budget, nil, nil); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
		t.Fatalf("budget %v", err)
	}
	if _, err := g.GraphQL(ctx, budget, nil, nil); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
		t.Fatalf("GraphQL budget %v", err)
	}
}

func TestGoalUnsupportedAndBoundAssignments(t *testing.T) {
	row := gql.From("orders").ByID(gql.Param("id"))
	action := func(name string, q gql.Query, args ...string) core.Action {
		a, err := gql.Action(name, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	opaque := action("opaque", row.Update(gql.Param("patch")).Returning("id"), "id", "patch")
	bulk := action("bulk", gql.From("orders").Where(gql.Eq("status", "new")).Update(gql.Values{"status": "closed"}).Returning("id"))
	unknown := action("unknown", row.Require(gql.Neq("status", "paid")).Update(gql.Values{"status": "closed"}).Returning("id"), "id")
	remove := action("remove", row.Delete().Returning("id"), "id")
	a := action("route", row.Require(gql.Eq("status", "new"), gql.Eq("shop_id", 1)).Update(gql.Values{"shop_id": gql.Param("destination")}).Returning("id"), "id", "destination")
	g, _, ctx := fixture(t, core.OptionSetActions(opaque, bulk, remove, a, unknown))
	p, err := g.PlanGoal(ctx, `query @goal { orders(id:1,want:{status:"closed"}) }`, nil, nil)
	if err != nil || p.Status != "impossible" || p.Fingerprint != "" {
		t.Fatalf("opaque %+v %v", p, err)
	}
	q := `query @goal { orders(id:1,want:{shop_id:2}) }`
	p, err = g.PlanGoal(ctx, q, nil, nil)
	if err != nil || len(p.Steps) != 1 || p.Steps[0].Action != "route" {
		t.Fatalf("bound %+v %v", p, err)
	}
	applied, err := g.ApplyReviewedGoal(ctx, q, nil, nil, p.Fingerprint)
	if err != nil || !applied.Verified {
		t.Fatalf("bound apply %+v %v", applied, err)
	}
}

func TestGoalLimitedRouteAndTieBreak(t *testing.T) {
	machine := goalMachine()
	machine.Transitions = nil
	for i := 0; i < 33; i++ {
		from, to := fmt.Sprintf("phase%d", i), fmt.Sprintf("phase%d", i+1)
		if i == 0 {
			from = "new"
		}
		machine.Transitions = append(machine.Transitions, core.StateTransition{Name: fmt.Sprintf("step%d", i), From: from, To: to})
	}
	g, _, ctx := fixture(t, core.OptionSetStateMachines(machine))
	p, err := g.PlanGoal(ctx, `query @goal {orders(id:1,want:{status:"phase33"})}`, nil, nil)
	if err != nil || p.Status != "limited" || p.Reason != "step_limit" || len(p.Steps) != 0 || p.Fingerprint != "" {
		t.Fatalf("limit %+v %v", p, err)
	}
	tie, _, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()), core.OptionSetGoalCosts(map[string]int{"express": 2}))
	p, err = tie.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || p.Cost != 2 || len(p.Steps) != 1 || p.Steps[0].Action != "express" {
		t.Fatalf("tie %+v %v", p, err)
	}
}

func TestGoalCancellationDuringExecution(t *testing.T) {
	g, _, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	c = core.WithGoalTransactionScope(c, func(ctx context.Context, _ *sql.DB, _ *sql.Tx) context.Context { cancel(); return ctx })
	result, err := g.ApplyReviewedGoal(c, shipGoal, nil, nil, p.Fingerprint)
	if err == nil || len(result.Completed) != 0 || result.Verified {
		t.Fatalf("cancel %+v %v", result, err)
	}
	// Cancellation may discard a single-connection SQLite in-memory database.
	// Refuse a second execution under the cancelled context either way.
	if _, err := g.ApplyReviewedGoal(c, shipGoal, nil, nil, p.Fingerprint); err == nil {
		t.Fatal("retry after cancellation")
	}
}

func TestGoalRelevanceAndCycles(t *testing.T) {
	move, err := gql.Action("moveStore", gql.From("orders").ByID(gql.Param("id")).Require(gql.Eq("shop_id", 1)).Update(gql.Values{"shop_id": 2}).Returning("id"), "id")
	if err != nil {
		t.Fatal(err)
	}
	m := goalMachine()
	m.Transitions = append(m.Transitions, core.StateTransition{Name: "undoAccept", From: "paid", To: "new"})
	costs := map[string]int{"accept": 0, "undoAccept": 0, "express": 9}
	opt := core.OptionSetGoalCosts(costs)
	costs["express"] = 0
	g, _, ctx := fixture(t, core.OptionSetStateMachines(m), core.OptionSetActions(move), opt)
	p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || len(p.Steps) != 2 || p.Cost != 1 {
		t.Fatalf("optimal route %+v %v", p, err)
	}
	if _, err := gql.Call(ctx, g, "moveStore", gql.Vars{"id": 1}); err != nil {
		t.Fatal(err)
	}
	fresh, err := g.PlanGoal(ctx, shipGoal, nil, nil)
	if err != nil || fresh.Fingerprint != p.Fingerprint {
		t.Fatalf("unrelated change invalidated review %+v %v", fresh, err)
	}
	applied, err := g.ApplyReviewedGoal(ctx, shipGoal, nil, nil, p.Fingerprint)
	if err != nil || !applied.Verified {
		t.Fatalf("failed %+v %v", applied, err)
	}
}

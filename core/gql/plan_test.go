package gql_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/plan"
)

func TestPlanStateRoute(t *testing.T) {
	machine := core.StateMachine{Source: "main", Table: "orders", Column: "status", Initial: "new", Transitions: []core.StateTransition{
		{Name: "acceptOrder", From: "new", To: "paid"},
		{Name: "shipOrder", From: "paid", To: "shipped"},
		{Name: "cancelOrder", From: "new", To: "cancelled"},
	}}
	engine, _, ctx := fixture(t, core.OptionSetStateMachines(machine))
	costs := map[string]int{"acceptOrder": 1, "shipOrder": 1}
	readOnly := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
	if r, err := plan.StateRoute(readOnly, engine, machine, 1, "shipped", costs); err != nil || r.Status != plan.Impossible || len(r.Actions) != 0 {
		t.Fatalf("read-only caller got a route %+v %v", r, err)
	}
	denied := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
	if _, err := plan.StateRoute(denied, engine, machine, 1, "new", costs); err == nil {
		t.Fatal("source-hidden row exposed")
	}
	route, err := plan.StateRoute(ctx, engine, machine, 1, "shipped", costs)
	if err != nil || route.Status != plan.Found || !slices.Equal(route.Actions, []string{"acceptOrder", "shipOrder"}) || route.Cost != 2 {
		t.Fatalf("route %+v %v", route, err)
	}
	if r, err := plan.StateRoute(ctx, engine, machine, 1, "cancelled", costs); err != nil || r.Status != plan.Impossible {
		t.Fatalf("not allowlisted %+v %v", r, err)
	}
	if _, err := plan.StateRoute(ctx, engine, machine, 999, "shipped", costs); err == nil {
		t.Fatal("missing row accepted")
	}
	if _, err := gql.Call(ctx, engine, "cancelOrder", gql.Vars{"id": 1}); err != nil {
		t.Fatalf("planning changed row: %v", err)
	}
	if _, err := gql.Call(ctx, engine, route.Actions[0], gql.Vars{"id": 1}); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("stale plan bypassed guard: %v", err)
	}
	if r, err := plan.StateRoute(ctx, engine, machine, 1, "shipped", costs); err != nil || r.Status != plan.Impossible {
		t.Fatalf("stale state %+v %v", r, err)
	}
	if r, err := plan.StateRoute(ctx, engine, machine, 2, "paid", costs); err != nil || r.Status != plan.Found || len(r.Actions) != 0 {
		t.Fatalf("satisfied %+v %v", r, err)
	}
}

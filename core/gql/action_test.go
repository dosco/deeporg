package gql_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestNamedAction(t *testing.T) {
	action, err := gql.Action("shipOrder", gql.From("orders").ByID(gql.Param("id")).
		Require(gql.Eq("status", "paid")).Update(gql.Values{"status": "shipped"}).
		Returning("id", "status"), "id")
	if err != nil {
		t.Fatal(err)
	}
	engine, db, ctx := fixture(t, core.OptionSetActions(action))
	actions, err := engine.Actions(ctx)
	if err != nil || len(actions) != 1 || actions[0].Name != "shipOrder" {
		t.Fatalf("action discovery: %+v %v", actions, err)
	}
	intro, err := engine.GraphQL(ctx, `query IntrospectionQuery { __schema { mutationType { name } } }`, nil, nil)
	if err != nil || !strings.Contains(string(intro.Data), `"name":"shipOrder"`) {
		t.Fatalf("action introspection: %v", err)
	}
	bad := []string{
		`mutation @action { shipOrder(id: 2, status: "cancelled") }`,
		`mutation @action { shipOrder(id: 2, id: 1) }`,
		`mutation @action { shipOrder(id: null) }`,
		`mutation Bad($id: JSON = {nested: $id}) @action { shipOrder(id: $id) }`,
		`mutation @action { shipOrder(id: 2) { status } }`,
		`mutation @action { shipOrder(id: 2) orders(id: 1, delete: true) { id } }`,
	}
	for _, query := range bad {
		if _, err := engine.GraphQL(ctx, query, nil, nil); err == nil {
			t.Fatalf("accepted %s", query)
		}
	}
	if _, err := gql.Call(t.Context(), engine, "shipOrder", gql.Vars{"id": 2}); err == nil {
		t.Fatal("an anonymous caller bypassed write permissions")
	}
	if _, err := gql.Call(ctx, engine, "shipOrder", gql.Vars{"id": 1}); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("precondition: %v", err)
	}
	if err := engine.Reload(); err != nil {
		t.Fatal(err)
	}
	res, err := engine.GraphQL(ctx, `mutation Ship @action { result: shipOrder(id: $id) }`, []byte(`{"id":2}`), nil)
	if err != nil || !strings.Contains(string(res.Data), `"result":{"orders":`) || !strings.Contains(string(res.Data), `"status":"shipped"`) {
		t.Fatalf("action result %+v: %v", res, err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=2").Scan(&status); err != nil || status != "shipped" {
		t.Fatalf("stored status=%q: %v", status, err)
	}
}

func TestActionPostcondition(t *testing.T) {
	write := gql.From("orders").ByID(gql.Param("id")).RequireOne().
		Update(gql.Values{"status": "cancelled"}).Returning("id")
	action, err := gql.Action("cancelOrder", gql.ChangeSet(write), "id")
	if err != nil {
		t.Fatal(err)
	}
	// A paid order must remain. Status is passed as a named input to both
	// the write and the check without passing raw query text from the caller.
	check, err := gql.ActionCheck(gql.From("orders").As("paid").Select("id").
		Where(gql.Eq("status", gql.Param("mustRemain"))).Limit(1), "paid", true, false)
	if err != nil {
		t.Fatal(err)
	}
	action.Arguments = append(action.Arguments, "mustRemain")
	action.Checks = []core.MutationCheck{check}
	engine, db, ctx := fixture(t, core.OptionSetActions(action))
	if _, err := gql.Call(ctx, engine, "cancelOrder", gql.Vars{"id": 2, "mustRemain": "paid"}); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("postcondition failure: %v", err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=2").Scan(&status); err != nil || status != "paid" {
		t.Fatalf("postcondition rollback: %s %v", status, err)
	}
	if _, err := gql.Call(ctx, engine, "cancelOrder", gql.Vars{"id": 1, "mustRemain": "paid"}); err != nil {
		t.Fatalf("successful postcondition: %v", err)
	}
}

func TestStateMachine(t *testing.T) {
	policy := core.StateMachine{
		Source: "main", Table: "orders", Column: "status", Initial: "new",
		Transitions: []core.StateTransition{{Name: "acceptOrder", From: "new", To: "paid"}},
	}
	engine, _, ctx := fixture(t, core.OptionSetStateMachines(policy))
	row := gql.From("orders").ByID(1).Select("id", "status")
	for _, op := range []gql.Query{row.Permissions(), row.Contract().Permissions()} {
		r, err := op.Run(ctx, engine)
		if err != nil || r.Extensions == nil || r.Extensions.Permissions == nil {
			t.Fatalf("read permissions: %+v %v", r, err)
		}
		if fields := r.Extensions.Permissions.EditableFields; slices.Contains(fields, "status") || !slices.Contains(fields, "shop_id") {
			t.Errorf("unexpected editable fields for state-controlled order: %v", fields)
		}
	}
	update := gql.From("orders").ByID(1).Update(gql.Values{"status": "paid"}).Returning("id")
	if _, err := update.Run(ctx, engine); err == nil {
		t.Fatal("ordinary update bypassed the transition")
	}
	insert := func(id int, state string) error {
		_, err := gql.From("orders").Insert(gql.Values{"id": id, "status": state}).Returning("id").Run(ctx, engine)
		return err
	}
	if err := insert(3, "paid"); err == nil {
		t.Fatal("insert bypassed the initial state")
	}
	if err := insert(3, "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := gql.Call(ctx, engine, "acceptOrder", gql.Vars{"id": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := gql.Call(ctx, engine, "acceptOrder", gql.Vars{"id": 1}); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("the previously accepted order was accepted twice: %v", err)
	}
}

func TestActionBudget(t *testing.T) {
	update := func(name string, id int) gql.Query {
		return gql.From("orders").As(name).ByID(id).RequireOne().Update(gql.Values{"status": "done"}).Returning("id")
	}
	mark, err := gql.Action("markBoth", gql.ChangeSet(update("first", 1), update("second", 2)))
	if err != nil {
		t.Fatal(err)
	}
	engine, db, ctx := fixture(t, core.OptionSetActions(mark))
	if _, err := engine.GraphQL(ctx, `mutation @budget(max_roots: 1) @action { markBoth }`, nil, nil); err == nil {
		t.Error("action exceeded the caller's root budget")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM orders WHERE status='done'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("over-budget action changed %d orders: %v", count, err)
	}
	if _, err := engine.GraphQL(ctx, `mutation @budget(max_roots: 2) @action { markBoth }`, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTransitionFields(t *testing.T) {
	fields := []string{"shop_id"}
	option := core.OptionSetStateMachines(core.StateMachine{
		Source: "main", Table: "orders", Column: "status", Initial: "new",
		Transitions: []core.StateTransition{{Name: "assignOrder", From: "new", To: "assigned", Fields: fields}},
	})
	fields[0] = "status"
	engine, db, ctx := fixture(t, option)
	for _, args := range []gql.Vars{
		{"id": 1},
		{"id": 1, "shop_id": map[string]any{"id": 2}},
		{"id": 1, "shop_id": 2, "status": "other"},
		{"id": 1, "shop_id": 2, "state_after": "other"},
	} {
		if _, err := gql.Call(ctx, engine, "assignOrder", args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if _, err := gql.Call(ctx, engine, "assignOrder", gql.Vars{"id": 1, "shop_id": 2}); err != nil {
		t.Fatal(err)
	}
	var status string
	var shop int
	if err := db.QueryRow("SELECT status,shop_id FROM orders WHERE id=1").Scan(&status, &shop); err != nil || shop != 2 || status != "assigned" {
		t.Fatalf("transition wrote %q %d: %v", status, shop, err)
	}
}

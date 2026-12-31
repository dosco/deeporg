// Run with go test -v docs/proposals/testdata/task_definitions_test.go.
// These are design experiments on disposable data. No service or model is used.
package tasks_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/plan"
	_ "github.com/mattn/go-sqlite3"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, options ...core.Option) (*core.GraphJin, context.Context) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	check(t, err)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	tables, err := ddl.Compile("sqlite", "",
		ddl.Table("dispatches").Column("id", ddl.Integer().PrimaryKey()).Column("region", ddl.Text()).Column("status", ddl.Text()),
		ddl.Table("invoices").Column("id", ddl.Integer().PrimaryKey()).Column("status", ddl.Text()))
	check(t, err)
	for _, table := range tables {
		_, err = db.Exec(table.Create)
		check(t, err)
	}
	conf := &core.Config{Sources: []core.SourceConfig{{
		Name: "main", Kind: "database", Type: "sqlite", Default: true,
		Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"},
	}}}
	g, err := core.NewGraphJin(conf, db, options...)
	check(t, err)
	t.Cleanup(func() { g.Close() })
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	for i, region := range []string{"south", "east"} {
		run(t, ctx, g, gql.From("dispatches").Insert(gql.Values{"id": 7001 + i, "region": region, "status": "queued"}).Returning("id"))
	}
	return g, ctx
}

func run(t *testing.T, ctx context.Context, g *core.GraphJin, q gql.Query) []byte {
	t.Helper()
	r, err := q.Run(ctx, g)
	check(t, err)
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	return r.Data
}

func preview(t *testing.T, ctx context.Context, g *core.GraphJin, id int) core.GoalPlan {
	t.Helper()
	doc, vars, err := gql.Goal(gql.From("dispatches").ByID(id).Want(gql.Values{"status": "held"})).Build()
	check(t, err)
	p, err := g.PlanGoal(ctx, doc.String(), vars, nil)
	check(t, err)
	return p
}

func TestDispatchEvidence(t *testing.T) {
	hold, err := gql.Action("holdSouth", gql.From("dispatches").ByID(gql.Param("key")).
		Require(gql.Eq("status", "queued"), gql.Eq("region", "south")).
		Update(gql.Values{"status": "held"}).Returning("id"), "key")
	check(t, err)
	g, ctx := fixture(t, core.OptionSetActions(hold))
	run(t, ctx, g, gql.From("invoices").Insert(gql.Values{"id": 7001, "status": "unpaid"}).Returning("id"))

	// The host supplies the reviewed condition and optional explicit invoice ID.
	// An absent or unreadable result cannot establish payment.
	decide := func(needsPayment bool, invoice int) string {
		if needsPayment {
			if invoice == 0 {
				return "ask for link"
			}
			var r struct{ Invoices *struct{ Status string } }
			check(t, json.Unmarshal(run(t, ctx, g, gql.From("invoices").ByID(invoice).Select("status")), &r))
			if r.Invoices == nil {
				return "unknown"
			}
			switch r.Invoices.Status {
			case "unpaid":
				return "wait for payment"
			case "paid":
			default:
				return "unknown"
			}
		}
		p := preview(t, ctx, g, 7001)
		if p.Status != "found" || len(p.Steps) != 1 || p.Steps[0].Action != "holdSouth" || string(p.Steps[0].ID) != "7001" {
			t.Fatalf("unexpected route %+v", p)
		}
		return "preview"
	}
	if got := decide(false, 0); got != "preview" {
		t.Fatal("inspection", got)
	}
	if got := decide(true, 0); got != "ask for link" {
		t.Fatal("unlinked", got)
	}
	if got := decide(true, 7001); got != "wait for payment" {
		t.Fatal("unpaid", got)
	}
	if got := decide(true, 7003); got != "unknown" {
		t.Fatal("unavailable", got)
	}
	if p := preview(t, ctx, g, 7002); p.Status != "impossible" {
		t.Fatalf("east %+v", p)
	}

	before := preview(t, ctx, g, 7001)
	run(t, ctx, g, gql.From("invoices").ByID(7001).Update(gql.Values{"status": "paid"}).Returning("id"))
	if got := decide(true, 7001); got != "preview" {
		t.Fatal("paid", got)
	}
	after := preview(t, ctx, g, 7001)
	if before.Fingerprint == "" || before.Fingerprint != after.Fingerprint {
		t.Fatal("revisit the separate evidence assumption")
	}
	t.Log("Payment changed the task decision while the dispatch plan fingerprint stayed the same")
	var q struct{ Dispatches []struct{ ID int } }
	check(t, json.Unmarshal(run(t, ctx, g, gql.From("dispatches").Where(gql.Eq("status", "queued")).Select("id")), &q))
	if len(q.Dispatches) != 2 {
		t.Fatal("dispatch mutated")
	}
}

func TestNarrowerTaskRoute(t *testing.T) {
	machine := core.StateMachine{Source: "main", Table: "dispatches", Column: "status", Initial: "queued", Transitions: []core.StateTransition{
		{Name: "directHold", From: "queued", To: "held"},
		{Name: "startInspection", From: "queued", To: "inspecting"},
		{Name: "holdAfterInspection", From: "inspecting", To: "held"},
	}}
	g, ctx := fixture(t, core.OptionSetStateMachines(machine))
	full := preview(t, ctx, g, 7001)
	if full.Status != "found" || len(full.Steps) != 1 || full.Steps[0].Action != "directHold" {
		t.Fatalf("full route %+v", full)
	}
	allowed := map[string]int{"startInspection": 1, "holdAfterInspection": 1}
	restricted, err := plan.StateRoute(ctx, g, machine, 7001, "held", allowed)
	check(t, err)
	if restricted.Status != plan.Found || !slices.Equal(restricted.Actions, []string{"startInspection", "holdAfterInspection"}) {
		t.Fatalf("task route %+v", restricted)
	}
	t.Logf("Full route uses %s. Task permits %v. Both are previews.", full.Steps[0].Action, restricted.Actions)
}

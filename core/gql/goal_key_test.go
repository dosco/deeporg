package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func rawGoalAction(t testing.TB, body string, args ...string) core.Action {
	t.Helper()
	d, err := core.ParseDocument("mutation { " + body + " }")
	if err != nil {
		t.Fatal(err)
	}
	return core.Action{Name: "dispatch", Document: d, Arguments: args}
}

func TestGoalActionKey(t *testing.T) {
	for _, mode := range []string{"rawID", "rawWhere", "fluentID", "fluentWhere", "fixed", "literal"} {
		t.Run(mode, func(t *testing.T) {
			var action core.Action
			var err error
			switch mode {
			case "fluentID", "fluentWhere", "fixed":
				q := gql.From("orders")
				key := gql.Param("k")
				switch mode {
				case "fluentID":
					q = q.ByID(key)
				case "fluentWhere":
					q = q.Where(gql.Eq("id", key))
				case "fixed":
					q = q.Where(gql.Eq("id", 2))
				}
				args := []string{"k"}
				if mode == "fixed" {
					args = nil
				}
				action, err = gql.Action("dispatch", q.Require(gql.Eq("status", "paid")).RequireOne().Update(gql.Values{"status": "shipped"}).Returning("id"), args...)
				if err != nil {
					t.Fatal(err)
				}
			default:
				key := "id:$k"
				args := []string{"k"}
				if mode == "rawWhere" {
					key = "where:{id:{eq:$k}}"
				}
				if mode == "literal" {
					key = "where:{id:{eq:2}}"
					args = nil
				}
				action = rawGoalAction(t, `orders(`+key+`,require:{status:{eq:"paid"}},require_one:true,update:{status:"shipped"}){id}`, args...)
			}
			g, db, ctx := fixture(t, core.OptionSetActions(action))
			if _, err := db.Exec("UPDATE orders SET status='paid' WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			const text = `query @goal { orders(id:$key,want:{status:"shipped"}) }`
			vars := json.RawMessage(`{"key":2}`)
			plan, err := g.PlanGoal(ctx, text, vars, nil)
			if err != nil || len(plan.Steps) != 1 || plan.Steps[0].Action != "dispatch" || string(plan.Steps[0].ID) != "2" {
				t.Fatal(plan, err)
			}
			other := json.RawMessage(`{"key":1}`)
			if mode == "literal" || mode == "fixed" {
				p, err := g.PlanGoal(ctx, text, other, nil)
				if err != nil || p.Status != "impossible" {
					t.Fatal(p, err)
				}
			}
			if r, err := g.ApplyReviewedGoal(ctx, text, other, nil, plan.Fingerprint); !errors.Is(err, core.ErrReviewedDataChanged) || len(r.Completed) != 0 {
				t.Fatal(r, err)
			}
			ro := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
			for _, c := range []context.Context{ro, t.Context()} {
				p, err := g.PlanGoal(c, text, vars, nil)
				if err != nil || p.Status != "impossible" || len(p.Steps) > 0 {
					t.Fatal(p, err)
				}
			}
			if r, err := g.ApplyReviewedGoal(ctx, text, vars, nil, plan.Fingerprint); err != nil || !r.Verified || len(r.Completed) != 1 {
				t.Fatal(r, err)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM orders WHERE (id=1 AND status='paid') OR (id=2 AND status='shipped')").Scan(&n); err != nil || n != 2 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestGoalActionWhereRequiresSinglePrimaryKey(t *testing.T) {
	for _, selector := range []string{
		"where:{shop_id:{eq:1}}", "where:{id:{neq:2}}", "where:{id:{in:[1]}}",
		"where:{id:{eq:1,lt:2}}", "where:{id:{eq:1},shop_id:{eq:1}}",
		"where:{or:[{id:{eq:1}},{id:{eq:2}}]}", "where:{not:{id:{eq:2}}}",
		"where:{id:{eq:1},id:{eq:2}}", "where:{id:{eq:1,eq:2}}",
		"where:{id:{eq:null}}", "where:{id:{eq:true}}", "where:{id:{eq:2}}", "where:{id:{eq:\"1\"}}",
		"id:1,where:{id:{eq:1}}",
	} {
		t.Run(selector, func(t *testing.T) {
			act := rawGoalAction(t, `orders(`+selector+`,update:{status:"shipped"}){id}`)
			g, _, ctx := fixture(t, core.OptionSetActions(act))
			p, err := g.PlanGoal(ctx, shipGoal, nil, nil)
			if err != nil || p.Status != "impossible" || p.Reason != "no_eligible_action" || p.Fingerprint != "" || len(p.Steps) != 0 {
				t.Fatal(p, err)
			}
		})
	}
}

func TestGoalActionTextPrimaryKey(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE parcels(code TEXT PRIMARY KEY, id INTEGER, state TEXT);
 INSERT INTO parcels VALUES ('box-a',1,'waiting'),('box-b',1,'ready');`); err != nil {
		t.Fatal(err)
	}
	good := rawGoalAction(t, `parcels(where:{code:{eq:$key}},require:{state:{eq:"ready"}},update:{state:"sent"}){code}`, "key")
	wrong := rawGoalAction(t, `parcels(where:{id:{eq:$key}},update:{state:"sent"}){code}`, "key")
	wrong.Name = "bulk"
	cfg := &core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}}
	g, err := core.NewGraphJin(cfg, db, core.OptionSetActions(wrong, good))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	const text = `query @goal {parcels(id:$key,want:{state:"sent"})}`
	p, err := g.PlanGoal(ctx, text, json.RawMessage(`{"key":"box-a"}`), nil)
	if err != nil || p.Status != "impossible" || p.Reason != "unreachable" {
		t.Fatal(p, err)
	}
	v := json.RawMessage(`{"key":"box-b"}`)
	p, err = g.PlanGoal(ctx, text, v, nil)
	if err != nil || p.Status != "found" || p.Reason != "" || len(p.Steps) != 1 || p.Steps[0].Action != "dispatch" {
		t.Fatal(p, err)
	}
	if r, err := g.ApplyReviewedGoal(ctx, text, v, nil, p.Fingerprint); err != nil || !r.Verified {
		t.Fatal(r, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM parcels WHERE (code='box-a' AND state='waiting') OR (code='box-b' AND state='sent')").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

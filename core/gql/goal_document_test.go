package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func readGoal(t *testing.T, res *core.Result, err error) core.GoalPlan {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ Goal core.GoalPlan }
	if res == nil || res.CacheHit() || len(res.Errors) > 0 || json.Unmarshal(res.Data, &data) != nil || data.Goal.Status == "" {
		t.Fatalf("expected a fresh plan: %+v", res)
	}
	return data.Goal
}

func TestGoalDocumentParity(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	first := gql.From("orders").As("z").Database("main").ByID(gql.Param("key"))
	second := gql.From("orders").As("a").ByID(2).Want(gql.Values{"status": "shipped"})
	vars := gql.Vars{"key": 1, "state": "shipped", "changes": gql.Values{"status": "shipped"}, "parent": "z"}
	mixed := gql.Values{"status": gql.Param("state"), "shop_id": 1}
	frozen := first.Want(mixed)
	mixed["shop_id"] = 5
	for _, tc := range []struct {
		name   string
		goal   gql.Query
		status string
		steps  int
	}{
		{"field", gql.Goal(first.Want(gql.Values{"status": gql.Param("state")})), "found", 1},
		{"mixed", gql.Goal(frozen), "found", 1},
		{"object", gql.Goal(first.Want(gql.Param("changes"))), "found", 1},
		{"default", gql.Goal(first.Want(gql.Param("changes2"))).Default("changes2", map[string]any{"status": "paid"}), "found", 1},
		{"literalDependency", gql.Goal(second.After("z"), frozen).BudgetWithDatabaseCalls(2, 5000, 80), "found", 2},
		{"variableDependency", gql.Goal(second.After(gql.Param("parent")), frozen), "found", 2},
		{"satisfied", gql.Goal(first.Want(gql.Values{"status": "new"})), "found", 0},
		{"impossible", gql.Goal(first.Want(gql.Values{"status": "missing"})), "impossible", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.goal.Named("Plan")
			doc, v, err := q.Build(vars)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(doc.String(), "shipped") {
				t.Fatalf("data in document %s", doc)
			}
			if tc.name == "literalDependency" && !strings.Contains(doc.String(), `after: "z"`) {
				t.Fatal(doc)
			}
			if tc.name == "variableDependency" && !strings.Contains(doc.String(), `after: $parent`) {
				t.Fatal(doc)
			}
			p, err := g.PlanGoal(ctx, doc.String(), v, nil)
			if err != nil || p.Status != tc.status || len(p.Steps) != tc.steps || tc.steps > 0 && p.Steps[0].Target != "z" {
				t.Fatal(doc, string(v), p, err)
			}
			check := func(r *core.Result, e error) {
				t.Helper()
				if got := readGoal(t, r, e); !reflect.DeepEqual(got, p) {
					t.Fatalf("plan mismatch: %+v != %+v", got, p)
				}
			}
			check(q.Run(ctx, g, vars))
			check(g.GraphQL(ctx, doc.String(), v, nil))
			check(g.Execute(ctx, doc, v, nil))
			fluent, err := q.Prepare(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			check(fluent.Run(ctx, vars))
			raw, err := gql.Prepare(ctx, g, doc.String())
			if err != nil {
				t.Fatal(err)
			}
			var inputs gql.Vars
			if err := json.Unmarshal(v, &inputs); err != nil {
				t.Fatal(err)
			}
			check(raw.Run(ctx, inputs))
			prepared, err := g.Prepare(ctx, doc)
			if err != nil {
				t.Fatal(err)
			}
			check(prepared.Run(ctx, v, nil))
		})
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM orders WHERE (id=1 AND status='new') OR (id=2 AND status='paid')").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestPreparedGoalFreshScope(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	q := gql.Goal(gql.From("orders").ByID(gql.Param("k")).Want(gql.Values{"status": gql.Param("s")}))
	fluent, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := gql.Prepare(ctx, g, `query @goal { orders(id:$k,want:{status:$s}) }`)
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range []*gql.Prepared{fluent, raw} {
		vars := gql.Vars{"k": 1, "s": "shipped"}
		run := func(c context.Context, rc *core.RequestConfig) core.GoalPlan {
			r, e := plan.RunWith(c, vars, rc)
			return readGoal(t, r, e)
		}
		p := run(ctx, nil)
		if len(p.Steps) != 1 || p.Steps[0].Action != "express" {
			t.Fatal(p)
		}
		rc := &core.RequestConfig{}
		rc.SetNamespace("other")
		if run(ctx, rc).Fingerprint == p.Fingerprint {
			t.Fatal("ignored namespace")
		}
		if e := g.Reload(); e != nil {
			t.Fatal(e)
		}
		if run(ctx, nil).Fingerprint == p.Fingerprint {
			t.Fatal("stale generation")
		}
		if _, e := db.Exec("UPDATE orders SET status='paid' WHERE id=1"); e != nil {
			t.Fatal(e)
		}
		if got := run(ctx, nil); len(got.Steps) != 1 || got.Steps[0].Action != "ship" {
			t.Fatal(got)
		}
		if got := run(t.Context(), nil); got.Status != "impossible" || got.Fingerprint != "" {
			t.Fatal(got)
		}
		for _, access := range []core.RequestAccess{{Sources: map[string]bool{}}, {Current: func(context.Context, string) bool { return false }}, {AllowedRoles: []string{}}} {
			denied := core.WithRequestAccess(ctx, access)
			if _, e := plan.Run(denied, vars); e == nil {
				t.Fatal("reused permission")
			}
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, e := plan.Run(canceled, vars); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		_, e = plan.RunWith(ctx, vars, &core.RequestConfig{Tx: tx})
		tx.Rollback()
		if !errors.Is(e, core.ErrMutationPreviewUnavailable) {
			t.Fatal(e)
		}
		if _, e := db.Exec("UPDATE orders SET status='new' WHERE id=1"); e != nil {
			t.Fatal(e)
		}
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Go(func() {
				id := i%2 + 1
				caller := context.WithValue(ctx, core.UserIDKey, 100+i)
				v := gql.Vars{"s": "shipped", "k": id}
				if i%3 == 0 {
					caller = t.Context()
				}
				r, err := plan.Run(caller, v)
				var data struct{ Goal core.GoalPlan }
				if err != nil || r == nil || json.Unmarshal(r.Data, &data) != nil {
					t.Errorf("run %d: %v", i, err)
					return
				}
				if i%3 == 0 {
					if data.Goal.Status != "impossible" || len(data.Goal.Steps) != 0 {
						t.Errorf("scope %d: %+v", i, data)
					}
				} else if len(data.Goal.Steps) != 1 || string(data.Goal.Steps[0].ID) != fmt.Sprint(id) {
					t.Errorf("target %d: %+v", id, data)
				}
			})
		}
		wg.Wait()
	}
}

func TestGoalResolveTargets(t *testing.T) {
	dbs := map[string]*sql.DB{}
	var sources []core.SourceConfig
	for _, name := range []string{"east", "west"} {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if _, err = db.Exec("CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT); INSERT INTO orders VALUES(1,'new')"); err != nil {
			t.Fatal(err)
		}
		dbs[name] = db
		sources = append(sources, core.SourceConfig{Name: name, Kind: "database", Type: "sqlite", Default: name == "east", Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}})
	}
	g, err := core.NewGraphJin(&core.Config{Sources: sources}, dbs["east"], core.OptionSetDatabases(dbs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	doc, err := core.ParseDocument(`query @goal {
 b: orders(id:$k,want:{status:"new"},after:"a") @database(name:"west") @schema(name:"main")
 a: orders(id:$k,want:{status:"new"})
 }`)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := g.ResolveGoalTargets(ctx, doc)
	expected := []core.ActionTarget{{Source: "west", Schema: "main", Table: "orders"}, {Source: "east", Schema: "main", Table: "orders"}}
	if err != nil || !reflect.DeepEqual(refs, expected) {
		t.Fatalf("%+v %v", refs, err)
	}
	pre, err := g.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	denied := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"east": true}})
	if got, e := g.ResolveGoalTargets(denied, doc); e == nil || len(got) > 0 {
		t.Fatal(got, e)
	}
	if _, e := g.Prepare(denied, doc); e == nil {
		t.Fatal("prepared hidden target")
	}
	v := json.RawMessage(`{"k":1}`)
	if _, e := pre.Run(denied, v, nil); e == nil {
		t.Fatal("ran on hidden target")
	}
	res, err := pre.Run(ctx, v, nil)
	if p := readGoal(t, res, err); p.Status != "found" || len(p.Steps) > 0 {
		t.Fatal(p)
	}
}

func TestGoalValidationAcrossEntryPoints(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	row := gql.From("orders").ByID(1)
	want := row.Want(gql.Values{"status": "paid"})
	for _, tc := range []struct {
		name, text string
		q          gql.Query
	}{
		{"missing", `query @goal {orders(id:1)}`, gql.Goal(row)},
		{"empty", `query @goal {orders(id:1,want:{})}`, gql.Goal(row.Want(gql.Values{}))},
		{"null", `query @goal {orders(id:1,want:{status:null})}`, gql.Goal(row.Want(gql.Values{"status": nil}))},
		{"nested", `query @goal {orders(id:1,want:{status:{eq:"paid"}})}`, gql.Goal(row.Want(gql.Values{"status": map[string]any{"eq": "paid"}}))},
		{"selection", `query @goal {orders(id:1,want:{status:"paid"}){id}}`, gql.Goal(want.Select("id"))},
		{"reserved", `query IntrospectionQuery @goal {orders(id:1,want:{status:"paid"})}`, gql.Goal(want).Named("IntrospectionQuery")},
		{"where", `query @goal {orders(id:1,want:{status:"paid"},where:{id:{eq:1}})}`, gql.Goal(want.Where(gql.Eq("id", 1)))},
		{"fresh", `query @fresh @goal {orders(id:1,want:{status:"paid"})}`, gql.Goal(want).Fresh()},
		{"unknown", `query @goal {orders(id:1,want:{status:"paid"},after:"missing")}`, gql.Goal(want.After("missing"))},
		{"alias", `query @goal {a:orders(id:1,want:{status:"paid"}) a:orders(id:2,want:{status:"new"})}`, gql.Goal(want.As("a"), want.As("a"))},
		{"cycle", `query @goal {a:orders(id:1,want:{status:"paid"},after:"b") b:orders(id:2,want:{status:"new"},after:"a")}`, gql.Goal(want.As("a").After("b"), gql.From("orders").ByID(2).As("b").Want(gql.Values{"status": "new"}).After("a"))},
		{"duplicate", `query @goal {orders(id:1,want:{status:"paid"},want:{status:"new"})}`, gql.Goal(want.Want(gql.Values{"status": "new"}))},
		{"booleanID", `query @goal {orders(id:true,want:{status:"paid"})}`, gql.Goal(gql.From("orders").ByID(true).Want(gql.Values{"status": "paid"}))},
		{"roots", `query @goal @budget(max_roots:1) {a:orders(id:1,want:{status:"paid"}) b:orders(id:2,want:{status:"paid"})}`, gql.Goal(want.As("a"), want.As("b")).Budget(1, 5000)},
		{"mutation", `mutation @goal {orders(id:1,update:{shop_id:2}){id}}`, gql.Goal(row.Update(gql.Values{"shop_id": 2}).Returning("id"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, e := tc.q.Build(); e == nil {
				t.Error("builder accepted invalid shape")
			}
			if _, e := tc.q.Prepare(ctx, g); e == nil {
				t.Error("fluent prepare accepted invalid shape")
			}
			if _, e := gql.Prepare(ctx, g, tc.text); e == nil {
				t.Error("raw prepare accepted invalid shape")
			}
			if _, e := g.GraphQL(ctx, tc.text, nil, nil); e == nil {
				t.Error("raw execution accepted invalid shape")
			}
			if _, e := g.PlanGoal(ctx, tc.text, nil, nil); e == nil {
				t.Error("PlanGoal accepted invalid shape")
			}
			if d, e := core.ParseDocument(tc.text); e == nil {
				if e := core.ValidateGoalDocument(d, nil); e == nil {
					t.Error("validator accepted invalid shape")
				}
				if _, e := g.ResolveGoalTargets(ctx, d); e == nil {
					t.Error("resolved invalid shape")
				}
				if _, e := g.Execute(ctx, d, nil, nil); e == nil {
					t.Error("Execute accepted invalid shape")
				}
			}
		})
	}
	res, err := g.GraphQL(ctx, `query IntrospectionQuery { __schema { types { name } } }`, nil, nil)
	if err != nil || !strings.Contains(string(res.Data), "__schema") {
		t.Fatal("ordinary introspection", err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM orders WHERE id=1 AND shop_id=1 AND status='new'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestPreparedGoalBindingsAndBudget(t *testing.T) {
	g, _, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	raw := `query @goal { a:orders(id:$id,want:$want) b:orders(id:2,want:{status:"shipped"},after:$before) }`
	pre, err := gql.Prepare(ctx, g, raw)
	if err != nil {
		t.Fatal(err)
	}
	q := gql.Goal(gql.From("orders").As("a").ByID(gql.Param("id")).Want(gql.Param("want")), gql.From("orders").As("b").ByID(2).Want(gql.Values{"status": "shipped"}).After(gql.Param("before")))
	fluent, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	vars := func() gql.Vars { return gql.Vars{"id": 1, "want": gql.Values{"status": "paid"}, "before": "a"} }
	for _, p := range []*gql.Prepared{fluent, pre} {
		for name, bad := range map[string][]any{"want": {nil, "paid", gql.Values{}, gql.Values{"status": nil}, gql.Values{"id": 9}, gql.Values{"missing": 1}}, "before": {"b", "none", nil, 1}, "id": {nil, true, 2, 404}} {
			for _, v := range bad {
				input := vars()
				input[name] = v
				if _, err := p.Run(ctx, input); err == nil {
					t.Fatalf("accepted %s=%v", name, v)
				}
			}
			input := vars()
			delete(input, name)
			if _, err := p.Run(ctx, input); err == nil {
				t.Fatalf("accepted missing %s", name)
			}
		}
		r, e := p.Run(ctx, vars())
		if got := readGoal(t, r, e); len(got.Steps) != 2 {
			t.Fatal(got)
		}
	}
	collision := vars()
	collision["_gjv0"] = map[string]any{"status": "paid"}
	if _, e := fluent.Run(ctx, collision); e == nil {
		t.Fatal("changed fixed fields")
	}
	for _, text := range []string{`query @goal {orders(id:$id,want:{unknown:$s})}`, `query @goal {orders(id:$id,want:{id:$s})}`, `query @goal {missing_table(id:$id,want:$s)}`} {
		if _, e := gql.Prepare(ctx, g, text); e == nil {
			t.Fatal(text)
		}
	}
	budget, err := q.BudgetWithDatabaseCalls(2, 5000, 1).Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	budgetRaw, err := gql.Prepare(ctx, g, strings.Replace(raw, "@goal", "@goal @budget(max_db_calls:1)", 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*gql.Prepared{budget, budgetRaw} {
		for range 2 {
			if _, e := p.Run(ctx, vars()); !errors.Is(e, core.ErrDatabaseCallBudgetExceeded) {
				t.Fatal(e)
			}
		}
	}
}

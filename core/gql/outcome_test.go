package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func reportOf(t *testing.T, res *core.Result, err error) core.OutcomeReport {
	t.Helper()
	if err != nil || res == nil || len(res.Errors) != 0 || res.CacheHit() {
		t.Fatal(res, err)
	}
	var view struct{ Outcome *core.OutcomeReport }
	if err = json.Unmarshal(res.Data, &view); err != nil || view.Outcome == nil {
		t.Fatalf("outcome: %s %v", res.Data, err)
	}
	return *view.Outcome
}

func TestOutcomeReport(t *testing.T) {
	g, db, ctx := fixture(t)
	counted, calls := core.WithDatabaseCallCounter(ctx)
	const raw = `query Compare @outcome @budget(max_roots:2,max_db_calls:1) {
   initial:orders(where:{status:{eq:$s}}){sum_shop_id}
   all:orders { sum(column:shop_id) }
 }`
	r, err := g.GraphQL(counted, raw, json.RawMessage(`{"s":"new"}`), nil)
	report := reportOf(t, r, err)
	if calls() != 1 || report.Measure != "sum_shop_id" || report.Source != "main" || report.Table != "orders" || report.Baseline == nil || report.Baseline.Label != "initial" || report.Baseline.Total != "1" || report.Current.Total != "3" || report.Delta != "2" || len(report.Contributions) != 2 {
		t.Fatalf("calls %d %+v", calls(), report)
	}
	if c := report.Contributions[0]; string(c.ID) != "1" || c.Kind != "unchanged" || c.Delta != "0" {
		t.Fatal(c)
	}
	if c := report.Contributions[1]; string(c.ID) != "2" || c.Kind != "entered" || c.Before != "" || c.After != "2" || c.Delta != "2" {
		t.Fatal(c)
	}
	selection := gql.From("orders").Select("sum_shop_id")
	q := gql.Outcome(selection.As("initial").Where(gql.Eq("status", gql.Param("s"))), selection.As("all"))
	fluent, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := gql.Prepare(ctx, g, raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*gql.Prepared{fluent, parsed} {
		res, e := p.Run(ctx, gql.Vars{"s": "new"})
		if got := reportOf(t, res, e); !reflect.DeepEqual(report, got) {
			t.Fatalf("prepared mismatch %+v", got)
		}
		if _, e = p.Run(ctx); e == nil {
			t.Fatal("missing binding")
		}
		denied := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
		if _, e = p.Run(denied, gql.Vars{"s": "new"}); e == nil {
			t.Fatal("reused permission")
		}
	}
	repairSQL(t, db, "UPDATE orders SET shop_id=1 WHERE id=2")
	var wg sync.WaitGroup
	for n := 0; n < 20; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := []*gql.Prepared{fluent, parsed}[n%2]
			state := []string{"new", "paid", "closed"}[n%3]
			res, e := p.Run(ctx, gql.Vars{"s": state})
			got := reportOf(t, res, e)
			if got.Current.Total != "2" || got.Delta != []string{"1", "1", "2"}[n%3] {
				t.Error(got)
			}
		}()
	}
	wg.Wait()
}

func TestOutcomeReachability(t *testing.T) {
	g, db, ctx := fixture(t, core.OptionSetStateMachines(goalMachine()))
	q := gql.Outcome(gql.From("orders").Select("count_id").Want(gql.Values{"status": gql.Param("state")}))
	p, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	scoped := taskPolicy(t, ctx, core.GoalPolicy{AllowedActions: []string{"ship", "accept"}})
	r, err := p.Run(scoped, gql.Vars{"state": "shipped"})
	view := reportOf(t, r, err)
	if view.Current.Total != "2" || len(view.Contributions) != 2 || !slices.Equal(view.Contributions[0].Route.Actions, []string{"accept", "ship"}) || view.Contributions[1].Route.Cost != 1 || strings.Contains(string(r.Data), "fingerprint") {
		t.Fatal(string(r.Data))
	}
	r, err = p.Run(ctx, gql.Vars{"state": "paid"})
	view = reportOf(t, r, err)
	if len(view.Routes) != 2 || view.Routes[0].Label != "found" || view.Routes[1].Label != "satisfied" || view.Contributions[1].Route.Status != "satisfied" {
		t.Fatal(view)
	}
	const filtered = `query @outcome { orders(where:{or:[{status:{eq:"new"}},{status:{eq:"paid"}}]},want:{status:"shipped"}){sum_shop_id} }`
	r, err = g.GraphQL(scoped, filtered, nil, nil)
	view = reportOf(t, r, err)
	if len(view.Routes) != 1 || view.Routes[0].Rows != 2 || view.Routes[0].Total != "3" || view.Routes[0].Label != "found" {
		t.Fatal(view)
	}
	for _, row := range view.Contributions {
		if !slices.Equal(row.Route.MeasureInputs, []string{"status"}) {
			t.Fatal(row)
		}
	}
	denied := taskPolicy(t, ctx, core.GoalPolicy{AllowedActions: []string{}})
	r, err = g.GraphQL(denied, filtered, nil, nil)
	view = reportOf(t, r, err)
	if len(view.Routes) != 1 || view.Routes[0].Label != "impossible" || view.Routes[0].Total != "3" || len(view.Contributions[0].Route.Actions) != 0 {
		t.Fatal(view)
	}
	for _, caller := range []context.Context{ctx, taskPolicy(t, ctx, core.GoalPolicy{AllowedActions: []string{}})} {
		r, err = p.Run(caller, gql.Vars{"state": "impossible"})
		for _, c := range reportOf(t, r, err).Contributions {
			if c.Route.Status != "impossible" || len(c.Route.Actions) != 0 {
				t.Fatal(c)
			}
		}
	}
	limited, _ := core.WithDatabaseCallBudget(ctx, 1)
	if result, e := p.Run(limited, gql.Vars{"state": "shipped"}); !errors.Is(e, core.ErrDatabaseCallBudgetExceeded) || result != nil && len(result.Data) > 0 {
		t.Fatal(result, e)
	}
	var status string
	if err = db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
		t.Fatal(status, err)
	}
	repairSQL(t, db, "WITH RECURSIVE ids(x) AS (VALUES(3) UNION ALL SELECT x+1 FROM ids WHERE x<17) INSERT INTO orders SELECT x,1,'new' FROM ids")
	if _, err = p.Run(ctx, gql.Vars{"state": "paid"}); !errors.Is(err, core.ErrOutcomeLimit) {
		t.Fatal(err)
	}
}

func TestOutcomeTemporalAndVisibility(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	repairSQL(t, db, `CREATE TABLE ledger (id INTEGER PRIMARY KEY,valid_from INTEGER,valid_to INTEGER,amount INTEGER,tag TEXT);
 INSERT INTO ledger VALUES (1,0,10,9007199254740993,'high'),(2,10,NULL,-7,'low'),(3,0,NULL,0,'zero')`)
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public"}}}, Roles: []core.Role{{Name: "limited"}}, Tables: []core.Table{{Name: "ledger", Source: "main", Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"}}}}
	cfg.Sources[0].Access.Grants = []core.SourceAccessGrant{{Role: "limited", Tables: []core.SourceAccessGrantTable{{Name: "ledger", Columns: []string{"id"}}}}}
	g, err := core.NewGraphJin(&cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	q := gql.From("ledger").Select("sum_amount")
	compare := gql.Outcome(q.As("earlier").AsOf(9), q.As("later").AsOf(10))
	res, err := compare.Run(t.Context(), g)
	v := reportOf(t, res, err)
	if v.Delta != "-9007199254741000" || v.Baseline.Total != "9007199254740993" || v.Current.Total != "-7" || v.Contributions[0].Kind != "left" || v.Contributions[1].Kind != "entered" || v.Contributions[2].Before != "0" {
		t.Fatal(v)
	}
	limited := core.WithRequestAccess(context.WithValue(t.Context(), core.UserIDKey, 1), core.RequestAccess{Role: "limited", Sources: map[string]bool{"main": false}})
	for _, query := range []gql.Query{compare, gql.Outcome(gql.From("ledger").Select("count_id").AsOf(9)), gql.Outcome(q), gql.Outcome(gql.From("ledger").Where(gql.Eq("tag", "high")).Select("count_id"))} {
		if _, err := query.Prepare(limited, g); err == nil {
			t.Fatal("prepared hidden field")
		}
		if r, err := query.Run(limited, g); err == nil || r != nil && len(r.Data) > 0 {
			t.Fatal("hidden outcome", r, err)
		}
	}
	repairSQL(t, db, "UPDATE ledger SET amount=NULL WHERE id=1")
	if _, err = compare.Run(t.Context(), g); !errors.Is(err, core.ErrOutcomeIncomplete) {
		t.Fatal(err)
	}
}

func TestOutcomeInvalid(t *testing.T) {
	g, db, ctx := fixture(t)
	invalid := []string{
		`mutation @outcome { orders(id:1,update:{status:"bad"}){count_id} }`,
		`query IntrospectionQuery @outcome { orders{count_id} }`,
		`query @goal @outcome { orders{count_id} }`,
		`query @outcome @fresh {orders{count_id}}`,
		`query @outcome @outcome {orders{count_id}}`,
		`query @outcome(limit:1){orders{count_id}}`,
		`query @outcome(at_least:1, at_most:2){orders{count_id}}`,
		`query @outcome(at_least:1.5){orders{count_id}}`,
		`query @outcome(at_least:"1"){orders{count_id}}`,
		`query @outcome {orders(as_of:9){count_id}}`,
		`query @outcome {orders(limit:1){count_id}}`,
		`query @outcome {orders{sum_status}}`,
		`query @outcome {orders{count_shop_id}}`,
		`query @outcome {orders{sum_miss}}`,
		`query @outcome {orders{avg_id}}`,
		`query @outcome {orders {count_id sum_shop_id}}`,
		`query @outcome {orders {shops {id}}}`,
		`query @outcome {orders(where:{status:{eq:null}}){count_id}}`,
		`query @outcome {orders(where:{shop_id:{gt:1,lt:2}}){count_id}}`,
		`query @outcome {a:orders {sum_id} b:orders {count_id}}`,
		`query @outcome {a:orders {count_id} b:shops {count_id}}`,
		`query @outcome {a:orders {count_id} a:orders {count_id}}`,
		`query @outcome @budget(max_roots:1) {a:orders {count_id} b:orders{count_id}}`,
		`query @outcome {orders(as_of:8,want:{status:"paid"}){count_id}}`,
	}
	for _, raw := range invalid {
		if _, err := gql.Prepare(ctx, g, raw); err == nil {
			t.Errorf("prepared %s", raw)
		}
		if r, err := g.GraphQL(ctx, raw, nil, nil); err == nil || r != nil && len(r.Data) > 0 {
			t.Errorf("ran %s %v %v", raw, r, err)
		}
	}
	q := gql.Outcome(gql.From("orders").Select("count_id"))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.RunWith(ctx, g, nil, &core.RequestConfig{Tx: tx}); err == nil {
		t.Fatal("joined transaction")
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	repairSQL(t, db, "WITH RECURSIVE ids(x) AS (VALUES(3) UNION ALL SELECT x+1 FROM ids WHERE x<=1000) INSERT INTO orders SELECT x,1,'new' FROM ids")
	if _, err = q.Run(ctx, g); !errors.Is(err, core.ErrOutcomeLimit) {
		t.Fatal(err)
	}
}

func TestOutcomeImpact(t *testing.T) {
	for _, mode := range []string{"confirm", "stale baseline", "different effect", "revoked", "wrong identity", "no proof", "budget"} {
		t.Run(mode, func(t *testing.T) {
			g, db, ctx := fixture(t)
			q := gql.Outcome(gql.From("orders").Where(gql.Eq("status", "paid")).Select("sum_shop_id"))
			write := gql.From("orders").ByID(1).Require(gql.Eq("status", "new")).Update(gql.Values{"status": "paid"}).Returning("id")
			p, err := write.PreviewImpact(ctx, g, q, nil, nil)
			if err != nil || p.Impact.Delta != "1" || p.Impact.Current.Total != "3" || p.Impact.Contributions[0].Kind != "entered" {
				t.Fatal(p, err)
			}
			status := func() string {
				var s string
				if e := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&s); e != nil {
					t.Fatal(e)
				}
				return s
			}
			if status() != "new" {
				t.Fatal("preview persisted")
			}
			switch mode {
			case "confirm":
				if _, err = g.ApplyReviewedImpact(ctx, p); err != nil || status() != "paid" {
					t.Fatal(err)
				}
				if _, err = g.ApplyReviewedImpact(ctx, p); !errors.Is(err, core.ErrReviewedDataChanged) {
					t.Fatal(err)
				}
				return
			case "stale baseline":
				repairSQL(t, db, "UPDATE orders SET shop_id=1 WHERE id=2")
			case "different effect":
				repairSQL(t, db, "UPDATE orders SET shop_id=2 WHERE id=1")
			case "revoked":
				ctx = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
			case "wrong identity":
				ctx = context.WithValue(ctx, core.UserIDKey, 2)
			case "no proof":
				p = core.ImpactPreview{Impact: p.Impact}
			case "budget":
				ctx, _ = core.WithDatabaseCallBudget(ctx, 1)
			}
			if _, err = g.ApplyReviewedImpact(ctx, p); err == nil || status() != "new" {
				t.Fatal("commit", err, status())
			}
		})
	}
}

func TestOutcomeChecks(t *testing.T) {
	g, _, ctx := fixture(t)
	q := gql.Outcome(gql.From("orders").Where(gql.Eq("status", "paid")).Select("sum_shop_id"))
	p, err := q.AtLeast(gql.Param("min")).Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	for threshold, gap := range map[int]string{-1: "0", 2: "0", 8: "6"} {
		result, e := p.Run(ctx, gql.Vars{"min": threshold})
		check := reportOf(t, result, e).Check
		if check == nil || check.Gap != gap || check.Met != (gap == "0") {
			t.Fatal(check)
		}
	}
	for _, vars := range []gql.Vars{nil, {"min": nil}, {"min": true}, {"min": "100"}, {"min": 1.25}, {"min": json.Number(strings.Repeat("8", 81))}} {
		if _, e := p.Run(ctx, vars); e == nil {
			t.Fatalf("invalid target accepted %v", vars)
		}
	}
	result, e := g.GraphQL(ctx, `query @outcome(at_most:1){orders{count_id}}`, nil, nil)
	if check := reportOf(t, result, e).Check; check == nil || check.Met || check.Gap != "1" {
		t.Fatal(check)
	}
	if _, _, err = q.AtLeast(1).AtMost(4).Build(); err == nil {
		t.Fatal("duplicate target")
	}
	write := gql.From("orders").ByID(1).Require(gql.Eq("status", "new")).Update(gql.Values{"status": "paid"}).Returning("id")
	preview, err := write.PreviewImpact(ctx, g, q.AtLeast(4), nil, nil)
	if err != nil || preview.Impact.Check.Met || preview.Impact.Check.Gap != "1" {
		t.Fatal(preview, err)
	}
	preview.Impact.Check.Met = true
	if _, err = g.ApplyReviewedImpact(ctx, preview); !errors.Is(err, core.ErrOutcomeUnmet) {
		t.Fatal(err)
	}
	preview, err = write.PreviewImpact(ctx, g, q.AtMost(3), nil, nil)
	if err != nil || !preview.Impact.Check.Met {
		t.Fatal(preview, err)
	}
	if _, err = g.ApplyReviewedImpact(ctx, preview); err != nil {
		t.Fatal(err)
	}
	result, e = q.Run(ctx, g)
	if got := reportOf(t, result, e); got.Check != nil || got.Current.Total != "3" {
		t.Fatal(got)
	}
}

// The comparison in the embedded guide is executable in both surfaces.
// Changing contributions without changing the sum must also invalidate review.
func TestOutcomeSubscriptionComparison(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	repairSQL(t, db, `CREATE TABLE subscriptions(id INTEGER PRIMARY KEY, status TEXT, monthly_cents INTEGER);
	INSERT INTO subscriptions VALUES (1,'active',14600),(2,'past_due',4800),(3,'past_due',400),(4,'cancelled',7560);`)
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}}
	g, err := core.NewGraphJin(&cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	doc, err := os.ReadFile("../DATA_OPERATIONS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, ok := strings.Cut(string(doc), "### Reconcile two totals")
	if !ok {
		t.Fatal("missing comparison")
	}
	_, text, _ = strings.Cut(text, "```graphql\n")
	text, _, _ = strings.Cut(text, "```")
	r, err := g.GraphQL(ctx, text, json.RawMessage(`{"target":20000}`), nil)
	fromGuide := reportOf(t, r, err)
	if fromGuide.Current.Total != "19800" || fromGuide.Baseline.Total != "14600" || fromGuide.Delta != "5200" || fromGuide.Check.Met || fromGuide.Check.Gap != "200" || len(fromGuide.Contributions) != 3 || fromGuide.Contributions[1].Delta != "4800" || fromGuide.Contributions[2].Delta != "400" {
		t.Fatal(fromGuide)
	}
	subs := gql.From("subscriptions").Select("sum_monthly_cents")
	active := gql.Eq("status", "active")
	expanded := subs.As("expanded").Where(gql.Or(active, gql.Eq("status", "past_due")))
	compare := gql.Outcome(subs.As("active").Where(active), expanded).AtLeast(gql.Param("target"))
	r, err = compare.Run(ctx, g, gql.Vars{"target": 20000})
	if got := reportOf(t, r, err); !reflect.DeepEqual(got, fromGuide) {
		t.Fatal(got)
	}
	measure := gql.Outcome(expanded).AtLeast(gql.Param("minimum"))
	write := gql.From("subscriptions").ByID(gql.Param("key")).Require(gql.Eq("monthly_cents", 14600)).Update(gql.Values{"monthly_cents": 14800}).Returning("id")
	preview, err := write.PreviewImpact(ctx, g, measure, gql.Vars{"minimum": 20000, "key": 1}, nil)
	if err != nil || !preview.Impact.Check.Met || preview.Impact.Contributions[0].Kind != "changed" {
		t.Fatal(preview, err)
	}
	repairSQL(t, db, `UPDATE subscriptions SET monthly_cents=monthly_cents+1 WHERE id=2;
	UPDATE subscriptions SET monthly_cents=monthly_cents-1 WHERE id=3;`)
	if _, err = g.ApplyReviewedImpact(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("accepted a different breakdown: %v", err)
	}
	r, err = compare.Run(ctx, g, gql.Vars{"target": 20000})
	if current := reportOf(t, r, err); current.Check.Met || current.Current.Total != "19800" {
		t.Fatal(current)
	}
}

func TestOutcomeRawImpact(t *testing.T) {
	g, db, ctx := fixture(t)
	read := core.ReviewQuery{
		Query:     `query Measure @outcome(at_least:$min) @budget(max_db_calls:20) {orders(where:{status:{eq:$state}}){count_id}}`,
		Variables: json.RawMessage(`{"state":"paid","min":2}`),
	}
	const write = `mutation Edit {orders(id:$id,require:{status:{eq:"new"}},update:{status:"paid"}){id}}`
	vars := json.RawMessage(`{"id":1}`)
	for _, invalid := range []string{
		`query {orders{count_id}}`,
		`query @outcome { a:orders{count_id} b:orders{count_id} }`,
		`query @outcome { orders(want:{status:"paid"}){count_id} }`,
		`query @outcome @budget(max_db_calls:1) { orders { count_id } }`,
	} {
		_, err := g.PreviewImpact(ctx, core.ReviewQuery{Query: invalid}, write, vars, nil)
		if err == nil {
			t.Errorf("unexpected preview for %s", invalid)
		}
	}
	p, err := g.PreviewImpact(ctx, read, write, vars, nil)
	if err != nil || p.Impact.Check == nil || !p.Impact.Check.Met || p.Impact.Delta != "1" {
		t.Fatal(p, err)
	}
	// Simulate a client changing the input buffers and round-tripping display JSON.
	clear(read.Variables)
	clear(vars)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var untrusted core.ImpactPreview
	if err = json.Unmarshal(raw, &untrusted); err != nil {
		t.Fatal(err)
	}
	if _, err = g.ApplyReviewedImpact(ctx, untrusted); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal(err)
	}
	if _, err = g.ApplyReviewedImpact(ctx, p); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM orders WHERE status='paid'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestOutcomeSourceIsolation(t *testing.T) {
	dbs := map[string]*sql.DB{}
	cfg := core.Config{}
	for i, name := range []string{"east", "west"} {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		repairSQL(t, db, `CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT, amount INTEGER);
		INSERT INTO orders VALUES (1,'new',10);`)
		if i == 1 {
			repairSQL(t, db, "UPDATE orders SET amount=90")
		}
		dbs[name] = db
		cfg.Sources = append(cfg.Sources, core.SourceConfig{Name: name, Kind: "database", Type: "sqlite", Default: i == 0, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}})
	}
	m := goalMachine()
	m.Source = "east"
	g, err := core.NewGraphJin(&cfg, dbs["east"], core.OptionSetDatabases(dbs), core.OptionSetStateMachines(m))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	orders := gql.From("orders").Select("sum_amount")
	east, west := orders.Database("east"), orders.Database("west")
	if _, err := gql.Outcome(east.As("here"), west.As("there")).Prepare(ctx, g); err == nil {
		t.Fatal("compared different sources")
	}
	read := gql.Outcome(west)
	r, err := read.Run(ctx, g)
	if v := reportOf(t, r, err); v.Source != "west" || v.Current.Total != "90" {
		t.Fatal(v)
	}
	limited := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"east": true}})
	if r, err = read.Run(limited, g); err == nil || r != nil && len(r.Data) > 0 {
		t.Fatal("disclosed west", r, err)
	}
	guarded := taskPolicy(t, ctx, core.GoalPolicy{Require: []core.GoalFact{{Source: "west", Table: "orders", ID: 1, Values: map[string]any{"amount": 90}}}})
	if _, err := g.PlanGoal(guarded, `query @goal {orders(id:1,want:{status:"shipped"}) @database(name:"east")}`, nil, nil); err == nil {
		t.Fatal("used evidence outside the goal transaction")
	}
	write := gql.From("orders").Database("east").ByID(1).RequireOne().Update(gql.Values{"amount": 11}).Returning("id")
	if _, err = write.PreviewImpact(ctx, g, read, nil, nil); err == nil {
		t.Fatal("used a cross-source impact")
	}
	r, err = gql.Outcome(east).Run(ctx, g)
	if v := reportOf(t, r, err); v.Current.Total != "10" {
		t.Fatal(v)
	}
}

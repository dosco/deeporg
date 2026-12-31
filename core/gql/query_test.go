package gql_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	_ "github.com/mattn/go-sqlite3"
)

func fixture(t testing.TB, options ...core.Option) (*core.GraphJin, *sql.DB, context.Context) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE shops (id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE orders (id INTEGER PRIMARY KEY, shop_id INTEGER REFERENCES shops(id), status TEXT);
INSERT INTO shops VALUES (1,'Elm'),(2,'Oak');
INSERT INTO orders VALUES (1,1,'new'),(2,2,'paid');`); err != nil {
		t.Fatal(err)
	}
	conf := &core.Config{Sources: []core.SourceConfig{{
		Name: "main", Kind: "database", Type: "sqlite", Default: true,
		Access: core.SourceAccessConfig{Read: "public", Write: "authenticated", Delete: "authenticated"},
	}}}
	g, err := core.NewGraphJin(conf, db, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g, db, context.WithValue(t.Context(), core.UserIDKey, 1)
}

func TestReadMatchesGraphQL(t *testing.T) {
	g, _, ctx := fixture(t)
	base := gql.From("orders").Select("id", "status").Where(gql.In("id", []int{1, 2}))
	query := base.Where(gql.Or(gql.Eq("status", "new"), gql.Eq("status", "paid"))).
		Include(gql.From("shops").As("store").Select("name")).
		OrderBy(gql.Desc("id")).Limit(1).Offset(1)
	doc, vars, err := query.Build()
	if err != nil || strings.Contains(doc.String(), "paid") {
		t.Fatalf("document %s, %v", doc, err)
	}
	got, err := g.Execute(ctx, doc, vars, nil)
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	want, err := g.GraphQL(ctx, doc.String(), vars, nil)
	if err != nil || got.SQL() != want.SQL() || !bytes.Equal(got.Data, want.Data) || !bytes.Contains(got.Data, []byte("Elm")) {
		t.Fatalf("round trip %s: got %s want %s: %v", doc, got.Data, want.Data, err)
	}
	both, err := base.Run(ctx, g)
	if err != nil || !bytes.Contains(both.Data, []byte("paid")) || !bytes.Contains(both.Data, []byte("new")) {
		t.Fatalf("base query changed: %s %v", both.Data, err)
	}
}

func TestMutationRequirements(t *testing.T) {
	g, db, ctx := fixture(t)
	base := gql.From("orders").Update(gql.Values{"status": "done"}).Returning("id", "status")
	check := base.ByID(gql.Param("id")).Require(gql.Eq("status", gql.Param("before")))
	if _, err := check.Run(ctx, g, gql.Vars{"id": 1, "before": "paid"}); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("false requirement: %v", err)
	}
	if _, err := base.Where(gql.In("id", []int{1, 2})).Require(gql.Neq("status", "done")).Run(ctx, g); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("multiple matches: %v", err)
	}
	if _, err := g.GraphQL(ctx, `mutation { orders(require:{status:{eq:"paid"}},where:{status:{eq:"paid"}},id:1,update:{status:"done"}) {id} }`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("argument order bypass: %v", err)
	}
	doc, vars, err := check.Build(gql.Vars{"id": 1, "before": "new"})
	if err != nil || !strings.Contains(doc.String(), "require:") {
		t.Fatalf("document %s: %v", doc, err)
	}
	if res, err := g.GraphQL(ctx, doc.String(), vars, nil); err != nil || !bytes.Contains(res.Data, []byte(`"status":"done"`)) {
		t.Fatalf("GraphQL round trip: %v, %v", res, err)
	}
	if _, err := check.Run(ctx, g, gql.Vars{"id": 2, "before": "paid"}); err != nil {
		t.Fatal(err)
	}
	var done int
	if err := db.QueryRow("SELECT count(*) FROM orders WHERE status='done'").Scan(&done); err != nil || done != 2 {
		t.Fatalf("affected rows %d: %v", done, err)
	}
}

func TestFluentMutationReceipt(t *testing.T) {
	g, db, ctx := fixture(t)
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err := g.Reload(); err != nil {
		t.Fatal(err)
	}
	update := gql.From("orders").ByID(1).Require(gql.Eq("status", "new")).
		Update(gql.Values{"status": "done"}).Returning("id", "status")
	for i := range 2 {
		_, receipt, err := update.RunWithReceipt(ctx, g, "finish-order", nil, nil)
		if err != nil || receipt.ID == "" || receipt.Replay != (i == 1) {
			t.Fatalf("attempt %d: %+v, %v", i, receipt, err)
		}
	}
}

func TestWritesAndTransactions(t *testing.T) {
	g, db, ctx := fixture(t)
	values := gql.Values{"id": 3, "shop_id": 1, "status": "pending"}
	insert := gql.From("orders").Insert(values).Returning("id", "status")
	values["status"] = "changed"
	res, err := insert.Run(ctx, g)
	if err != nil || !bytes.Contains(res.Data, []byte("pending")) {
		t.Fatalf("insert: %v %v", res, err)
	}
	row := gql.From("orders").Where(gql.Eq("id", gql.Param("id"))).Select("status")
	input := gql.Vars{"id": 3}
	update := row.Update(gql.Values{"status": "paid"})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	res, err = update.RunWith(ctx, g, input, &core.RequestConfig{Tx: tx})
	if err != nil || !bytes.Contains(res.Data, []byte("paid")) {
		t.Fatalf("update: %v %v", res, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	res, err = row.Run(ctx, g, input)
	if err != nil || !bytes.Contains(res.Data, []byte("pending")) {
		t.Fatalf("rollback: %v %v", res, err)
	}
	if _, err := row.Delete().Run(ctx, g, input); err != nil {
		t.Fatal(err)
	}
	res, err = row.Run(ctx, g, input)
	if err != nil || string(res.Data) != `{"orders":[]}` {
		t.Fatalf("after delete: %s %v", res.Data, err)
	}
}

func TestBuilderValidation(t *testing.T) {
	for _, q := range []gql.Query{
		gql.From("orders) { id }").Select("id"),
		gql.From("orders").Select("id name"),
		gql.From("orders").Select("id").Where(gql.Eq("id", gql.Param("_gjv0"))),
		gql.From("orders").Select("id").Where(gql.Or()),
		gql.From("orders").Select("id").Where(gql.Eq("id", make(chan int))),
		gql.From("orders").Select("id").Offset(-1),
		gql.From("orders").Delete().Returning("id"),
		gql.From("orders").Upsert(gql.Values{"id": 1}).Returning("id"),
		gql.From("orders").Insert(gql.Values{"nested": gql.Values{"id": gql.Param("id")}}).Returning("id"),
		gql.From("orders").Insert(gql.Bindings{"status": ""}).Returning("id"),
		gql.From("orders").Include(gql.From("shops").Insert(gql.Values{}).Returning("id")),
	} {
		if doc, _, err := q.Build(); err == nil {
			t.Fatalf("accepted %s", doc)
		}
	}
}

func TestTypedColumnsAndBindings(t *testing.T) {
	g, _, ctx := fixture(t)
	orders := struct {
		gql.Table
		ID     gql.Column[int64]
		Status gql.Column[string]
	}{gql.Table{Name: "orders"}, "id", "status"}
	insert := gql.From(orders).Insert(gql.Values{"id": 3, "shop_id": 1, "status": gql.Param("initial")}).Returning(orders.ID, orders.Status)
	created, err := insert.Run(ctx, g, gql.Vars{"initial": "queued"})
	if err != nil || !bytes.Contains(created.Data, []byte("queued")) {
		t.Fatalf("mixed input: %v %v", created, err)
	}
	input := gql.Bindings{"status": "status"}
	update := gql.From(orders).Where(orders.ID.EqParam("id")).Update(input).Returning(orders.ID, orders.Status)
	input["status"] = "other"
	res, err := update.Run(ctx, g, gql.Vars{"id": 1, "status": "shipped"})
	if err != nil || !bytes.Contains(res.Data, []byte("shipped")) {
		t.Fatalf("bound update: %v %v", res, err)
	}
	res, err = gql.From(orders).Select(orders.ID).Where(orders.Status.Eq("shipped"), orders.ID.In([]int64{1, 2})).OrderBy(orders.ID.Desc()).Run(ctx, g)
	if err != nil || string(res.Data) != `{"orders":[{"id":1}]}` {
		t.Fatalf("typed query: %v %v", res, err)
	}
}

func TestUpsertMatchesGraphQL(t *testing.T) {
	g, _, ctx := fixture(t)
	for _, test := range []struct {
		where        int
		status, want string
		text         bool
	}{
		{3, "pending", "pending", false},  // insert
		{3, "approved", "approved", true}, // handwritten update
		{3, "final", "final", false},      // built update
		{2, "denied", "final", false},     // conflict fails the filter
	} {
		q := gql.From("orders").Where(gql.Eq("id", test.where)).
			Upsert(gql.Values{"id": 3, "shop_id": 1, "status": test.status}).Returning("id", "status")
		doc, vars, err := q.Build()
		if err != nil {
			t.Fatal(err)
		}
		var res *core.Result
		if test.text {
			res, err = g.GraphQL(ctx, doc.String(), vars, nil)
		} else {
			res, err = g.Execute(ctx, doc, vars, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if test.where == 3 && !strings.Contains(string(res.Data), test.want) || test.where != 3 && string(res.Data) != `{"orders":[]}` {
			t.Fatalf("upsert %q returned %s", test.status, res.Data)
		}
		read, err := gql.From("orders").Where(gql.Eq("id", 3)).Select("status").Run(ctx, g)
		if err != nil || !strings.Contains(string(read.Data), test.want) {
			t.Fatalf("after upsert %q: %s, %v", test.status, read.Data, err)
		}
	}
}

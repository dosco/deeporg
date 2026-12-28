package gql_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

func matchText(t *testing.T, g *core.GraphJin, ctx context.Context, q gql.Query, vars gql.Vars) string {
	t.Helper()
	doc, raw, err := q.Build(vars)
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.Execute(ctx, doc, raw, nil)
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	want, err := g.GraphQL(ctx, doc.String(), raw, nil)
	if err != nil {
		t.Fatalf("text %s: %v", doc, err)
	}
	if !bytes.Equal(got.Data, want.Data) || got.SQL() != want.SQL() {
		t.Fatalf("%s\nbuilt: %s %s\ntext: %s %s", doc, got.Data, got.SQL(), want.Data, want.SQL())
	}
	return string(got.Data)
}

func TestFluentFragmentsAndRoots(t *testing.T) {
	g, _, ctx := fixture(t)
	status := gql.Field(gql.Column[string]("status")).As("state").Directive("include", gql.Arg("ifVar", gql.Param("show")))
	details := gql.Fragment("Details", gql.From("orders").Select(status).Include(
		gql.From("shops").Where(gql.Neq("name", "hidden")).Select("name")))
	info := gql.Fragment("Info", gql.From("orders").Select("id").Spread(details))
	base := gql.From("orders").Spread(info)
	q := gql.Roots(base.As("firstOrder").Where(gql.Eq("id", 1)), base.As("secondOrder").Where(gql.Eq("id", 2))).
		Named("CompareOrders").OperationDirective("cacheControl", gql.Arg("maxAge", 15))
	doc, raw, err := q.Build()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(doc.String(), "fragment Details on orders") != 1 || strings.Count(doc.String(), "...Info") != 2 ||
		strings.Contains(doc.String(), "hidden") || bytes.Count(raw, []byte("hidden")) != 1 {
		t.Fatalf("%s %s", doc, raw)
	}
	if !strings.HasPrefix(doc.String(), `query CompareOrders @cacheControl(maxAge: 15)`) {
		t.Fatal(doc)
	}
	for _, show := range []bool{true, false} {
		data := matchText(t, g, ctx, q, gql.Vars{"show": show})
		if !strings.Contains(data, "Elm") || !strings.Contains(data, "Oak") || strings.Contains(data, "paid") != show ||
			(!show && strings.Count(data, `"state":null`) != 2) {
			t.Fatal(data)
		}
	}
	p, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			show := i%2 == 0
			r, err := p.Run(ctx, gql.Vars{"show": show})
			if err != nil || strings.Contains(string(r.Data), "paid") != show {
				t.Errorf("show=%v: %v %v", show, r, err)
			}
		})
	}
	wg.Wait()
}

func TestFluentDirectiveAndArgumentParity(t *testing.T) {
	g, _, ctx := fixture(t)
	doubled := gql.Field("sum").As("doubled").Arg("expr",
		gql.Object(gql.Arg("mul", gql.List(gql.Column[int64]("id"), 2))))
	if data := matchText(t, g, ctx, gql.From("orders").Select(doubled), nil); !strings.Contains(data, `"doubled":6`) {
		t.Fatal(data)
	}
	rank := gql.Field("id").As("position").Directive("rank",
		gql.Arg("orderBy", gql.Object(gql.Arg("id", gql.Enum("desc")))))
	q := gql.From("orders").Select("id", rank).OrderBy(gql.Asc("id"))
	if data := matchText(t, g, ctx, q, nil); !strings.Contains(data, `"position":2`) {
		t.Fatal(data)
	}
	q = gql.From("orders").Select("id", gql.Field("status").Directive("skip", gql.Arg("ifRole", "user"))).
		Where(gql.Not(gql.Eq("id", 2)), gql.Related("shops", gql.Compare("name", "like", "E%")))
	if data := matchText(t, g, ctx, q, nil); !strings.Contains(data, `"status":null`) || strings.Contains(data, `"id":2`) {
		t.Fatal(data)
	}
	q = gql.From("orders").Arg("id", gql.Param("id")).Select("status").Default("id", 2)
	if data := matchText(t, g, ctx, q, nil); !strings.Contains(data, "paid") {
		t.Fatal(data)
	}
	if data := matchText(t, g, ctx, q, gql.Vars{"id": 1}); !strings.Contains(data, "new") {
		t.Fatal(data)
	}
	q = gql.From("orders").Database("main").Select("id").First(1).After("cursor").Cursor()
	doc, _, err := q.Build()
	if err != nil || !strings.Contains(doc.String(), `orders(first: 1, after: $cursor) @database(name: "main") { id } orders_cursor`) {
		t.Fatalf("%v: %v", doc, err)
	}
	if data := matchText(t, g, ctx, q, nil); !strings.Contains(data, `"orders_cursor"`) {
		t.Fatal(data)
	}
}

func TestFluentSubscription(t *testing.T) {
	g, db, ctx := fixture(t)
	q := gql.From("orders").Select("id", "status").Where(gql.Eq("id", gql.Param("id"))).Named("WatchOrder").Default("id", 1)
	doc, _, err := q.Subscription().Build()
	if err != nil || !doc.IsSubscription() || !strings.HasPrefix(doc.String(), "subscription WatchOrder(") {
		t.Fatal(doc, err)
	}
	read, _, _ := q.Build()
	if _, err = g.SubscribeDocument(ctx, read, nil, nil); err == nil {
		t.Fatal("subscribed to a query")
	}
	if _, err = q.Subscription().Prepare(ctx, g); err == nil {
		t.Fatal("prepared a subscription")
	}
	if _, err = q.Subscribe(core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}), g, gql.Vars{"id": 1}); err == nil {
		t.Fatal("ignored source scope")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = q.SubscribeWith(ctx, g, gql.Vars{"id": 1}, &core.RequestConfig{Tx: tx})
	tx.Rollback()
	if err == nil {
		t.Fatal("subscribed with transaction")
	}
	m, err := q.Subscribe(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
	receive := func(member *core.Member, want string) {
		t.Helper()
		select {
		case r := <-member.Result:
			if r == nil || !strings.Contains(string(r.Data), want) {
				t.Fatalf("want %s: %v", want, r)
			}
		case <-member.Done():
			t.Fatal("subscription ended early")
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", want)
		}
	}
	receive(m, "new")
	m2, err := q.Subscribe(ctx, g, gql.Vars{"id": 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Unsubscribe()
	receive(m2, "paid")
	if _, err = db.Exec("UPDATE orders SET status='shipped' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	receive(m, "shipped")
}

func TestFluentArgumentSnapshots(t *testing.T) {
	names := []string{"private"}
	dirs := []gql.Argument{gql.Arg("ifVar", gql.Param("show"))}
	input := []gql.Argument{gql.Arg("id", gql.Param("id")), gql.Arg("names", gql.Bind(names))}
	items := []any{gql.Object(input...), gql.Enum("asc"), nil, true, 3.5, "quoted \"text\"\n<>&"}
	field := gql.Field("calculate").As("total").Arg("args", gql.List(items...)).Directive("include", dirs...)
	base := gql.From("orders").Select(field)
	q := base.Include(gql.From("shops").Select("id").Directive("through", gql.Arg("column", "shop_id")))
	input[0], dirs[0], items[1], names[0] = gql.Arg("oops", 0), gql.Arg("oops", false), false, "oops"
	doc, raw, err := q.Build(gql.Vars{"id": 1})
	if err != nil {
		t.Fatal(err)
	}
	text := doc.String()
	if strings.Contains(text, "private") || strings.Contains(text, "oops") || !strings.Contains(text, "asc, null, true, 3.5") ||
		!strings.Contains(text, `@through(column: "shop_id")`) || !bytes.Contains(raw, []byte("private")) {
		t.Fatal(text, string(raw))
	}
	reparsed, err := core.ParseDocument(text)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []core.Document{doc, reparsed} {
		op := graph.Unwrap(d)
		fn := op.Fields[1]
		if fn.Name != "calculate" || fn.Alias != "total" || fn.Directives[0].Args[0].Val.Val != "show" {
			t.Fatal(fn)
		}
		list := fn.Args[0].Val
		if list.Type != graph.NodeList || list.Children[0].CMap["names"].Val != "_gjv0" || list.Children[0].Parent != list ||
			list.Children[5].Val != "quoted \"text\"\n<>&" {
			t.Fatal(list)
		}
	}
	if _, _, err := q.Build(gql.Vars{"_gjv0": "changed"}); err == nil {
		t.Fatal("overrode an argument binding")
	}
	baseDoc, _, err := base.Build()
	if err != nil || strings.Contains(baseDoc.String(), "shops") {
		t.Fatal("base changed", err)
	}
}

func TestFluentValidation(t *testing.T) {
	read := gql.From("orders").Select("id")
	write := gql.From("orders").Where(gql.Eq("id", 1)).Delete().Returning("id")
	fragment := gql.Fragment("Details", read)
	bad := []gql.Query{
		gql.Roots(), gql.Roots(read, write), gql.Roots(write, read), gql.Roots(read, read.Named("extra")),
		gql.Roots(write, gql.From("orders").Insert(gql.Values{"id": 2}).Returning("id")),
		read.Include(read.Subscription()), read.Include(read.OperationDirective("cacheControl")),
		read.Spread(gql.FragmentDefinition{}), read.Spread(gql.Fragment("on", read)), read.Spread(gql.Fragment("A", read.Limit(1))),
		read.Spread(gql.Fragment("A", write)), read.Spread(fragment, gql.Fragment("Details", read.Select("status"))),
		read.Spread(gql.Fragment("bad!", read)), read.Spread(gql.Fragment("A", gql.From("orders"))),
		read.On(read), read.Include(gql.From("subject").On(read.Where(gql.Eq("id", 1)))),
		read.Include(gql.From("subject").On(write)), read.Include(gql.From("subject").On(read).Select("id")),
		read.Select(gql.Field("name").As("a b")), read.Select(gql.Field("x").Directive("bad input")),
		read.Arg("delete", true), read.Arg("update", gql.Param("input")), write.Subscription(), write.Cursor(),
		read.Arg("limit", 2).Limit(1), read.Arg("a", gql.Object(gql.Arg("x", 1), gql.Arg("x", 2))),
		read.Arg("a", gql.Enum("shops..name")), read.Arg("a", gql.Enum("x) { name }")), read.Arg("a", gql.Param("_gjv3")), read.Arg("a", gql.List(make(chan int))),
		read.Directive("skip", gql.Arg("ifVar", gql.Param(""))), read.Named("not valid"),
		read.OperationDirective("directive", gql.Arg("bad!", 3)), read.Default("p", gql.Param("x")),
		read.Default("p", 0).Default("p", 1), read.Default("_gjv0", 0),
		read.Where(gql.Compare("id", "bad!", 2)), read.Where(gql.Compare("id", "is_null", 1)), read.Where(gql.Related("shops")),
	}
	for i, q := range bad {
		if doc, _, err := q.Build(); err == nil {
			t.Errorf("%d: accepted %s", i, doc)
		}
	}
	g, _, ctx := fixture(t)
	if _, err := read.Directive("unknown").Run(ctx, g); err == nil {
		t.Fatal("ignored unknown directive")
	}
	if _, err := gql.Roots(read, read).Run(ctx, g); err == nil {
		t.Fatal("duplicate response keys")
	}
}

func TestFluentFragmentLimits(t *testing.T) {
	q := gql.From("orders").Select("id")
	for i := 0; i <= graph.MaxFragmentDepth; i++ {
		q = gql.From("orders").Spread(gql.Fragment(fmt.Sprintf("F%d", i), q))
	}
	if _, _, err := q.Build(); err == nil {
		t.Fatal("excessive fragment nesting")
	}
	q = gql.From("orders").Select("id")
	for i := 0; i < 12; i++ {
		f := gql.Fragment(fmt.Sprintf("F%d", i), q)
		q = gql.From("orders").Spread(f, f)
	}
	if _, _, err := q.Build(); err == nil {
		t.Fatal("excessive expanded fields")
	}
}

func TestFluentMultipleMutationRoots(t *testing.T) {
	g, db, ctx := fixture(t)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	orders := gql.From("orders").Returning("id", "status")
	q := gql.Roots(
		orders.As("one").Where(gql.Eq("id", 1)).Update(gql.Values{"status": "processing"}),
		orders.As("two").Where(gql.Eq("id", 2)).Update(gql.Values{"status": "shipped"}),
	)
	doc, _, err := q.Build()
	if err != nil || !strings.HasPrefix(doc.String(), "mutation { one:") || strings.Contains(doc.String(), "processing") {
		t.Fatal(doc, err)
	}
	got, err := q.RunWith(ctx, g, nil, &core.RequestConfig{Tx: tx})
	if err != nil {
		t.Fatal(err)
	}
	if data := string(got.Data); !strings.Contains(data, `"one"`) || !strings.Contains(data, `"two"`) || !strings.Contains(data, "processing") || !strings.Contains(data, "shipped") {
		t.Fatal(data)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	original, err := orders.OrderBy(gql.Asc("id")).Run(ctx, g)
	if err != nil || string(original.Data) != `{"orders":[{"id":1,"status":"new"},{"id":2,"status":"paid"}]}` {
		t.Fatal(original, err)
	}
}

package tests_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestFluentPolymorphicFragments(t *testing.T) {
	parallelFixtureRead(t)
	skipCassandra(t, "polymorphic fragments need joins to different tables")
	skipClickHouse(t, "polymorphic fragment selections are not supported by the ClickHouse compiler")
	if dbType == "snowflake" {
		t.Skip("Snowflake polymorphic relationships need lateral joins")
	}
	conf := newConfig(&core.Config{DefaultLimit: 2})
	conf.Tables = []core.Table{{
		Source: core.DefaultDBName, Name: "subject", Type: "polymorphic",
		Columns: []core.Column{{Name: "subject_id", ForeignKey: "subject_type.id"}},
	}}
	engine, err := newFixtureGraphJin(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := t.Context()
	user := gql.Fragment("UserFields", gql.From("users").Select("email"))
	product := gql.Fragment("ProductFields", gql.From("products").Select("name"))
	q := gql.From("notifications").OrderBy(gql.Asc("id")).Select("id", "verb").Include(
		gql.From("subject").On(gql.From("users").Spread(user), gql.From("products").Spread(product)))
	built, err := q.Run(ctx, engine)
	if err != nil {
		t.Fatal(err)
	}
	text, err := engine.GraphQL(ctx, `query { notifications(order_by: {id:asc}) { id verb subject {
		... on users { ...UserFields }
		... on products { ...ProductFields }
	} } }
	fragment UserFields on users {email}
	fragment ProductFields on products {name}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(built.Data, text.Data) || built.SQL() != text.SQL() || !bytes.Contains(built.Data, []byte("user1@test.com")) || !bytes.Contains(built.Data, []byte("Product 2")) {
		t.Fatalf("built: %s, text: %s", built.Data, text.Data)
	}
}

func TestFluentSubscriptionWithCursor(t *testing.T) {
	parallelFixtureRead(t)
	skipBigQuerySubscriptionsUnsupported(t)
	skipCassandra(t, "cursor subscriptions require an OR predicate CQL cannot serve")
	conf := newConfig(&core.Config{SecretKey: "subscription test"})
	engine, err := newFixtureGraphJin(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	columns := gql.Fragment("Product", gql.From("products").Select("id",
		gql.Field("name").Directive("include", gql.Arg("ifVar", gql.Param("show")))))
	q := gql.From("products").Spread(columns).OrderBy(gql.Asc("id")).First(1).After("cursor").Cursor().Named("LiveProducts")
	m, err := q.Subscribe(t.Context(), engine, gql.Vars{"show": true, "cursor": nil})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
	select {
	case r := <-m.Result:
		if r == nil {
			t.Fatal("no first page")
		}
		var page struct {
			Products []struct {
				ID   int
				Name string
			}
			Cursor string `json:"products_cursor"`
		}
		if err := json.Unmarshal(r.Data, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Products) != 1 || page.Products[0].ID != 1 || page.Products[0].Name != "Product 1" || page.Cursor == "" {
			t.Fatalf("expected first product and its cursor, got %s", r.Data)
		}
	case <-m.Done():
		t.Fatal("subscription ended before the first page")
	case <-time.After(10 * time.Second):
		t.Fatal("no subscription page")
	}
}

func TestFluentRelatedColumnExpression(t *testing.T) {
	parallelFixtureRead(t)
	switch dbType {
	case "postgres", "mysql", "mariadb", "sqlite":
	default:
		t.Skip("uses the SQL purchases and products fixtures for related-column aggregates")
	}
	engine, err := newFixtureGraphJin(newConfig(&core.Config{}))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	revenue := gql.Field("sum").As("revenue").Arg("expr", gql.Object(
		gql.Arg("mul", gql.List(gql.Column[int64]("quantity"), gql.Enum("products.price")))))
	q := gql.From("purchases").Where(gql.Lte("id", 20)).Select(revenue)
	got, err := q.Run(t.Context(), engine)
	if err != nil {
		t.Fatal(err)
	}
	want, err := engine.GraphQL(t.Context(), `query { purchases(where: {id: {lteq: 20}}) {
		revenue: sum(expr: {mul: [quantity, products.price]})
	} }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, want.Data) || !bytes.Contains(got.Data, []byte("revenue")) {
		t.Fatalf("built: %s, text: %s", got.Data, want.Data)
	}
}

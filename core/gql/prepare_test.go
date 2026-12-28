package gql_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestPreparedRead(t *testing.T) {
	g, db, ctx := fixture(t)
	q := gql.From("orders").Select("id", "status").Where(gql.Eq("id", gql.Param("id")), gql.Neq("status", "cancelled"))
	p, err := q.Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	sqlPlan, err := gql.Prepare(ctx, g, `query Find { orders(where:{id:{eq:$id}}) { id status } }`)
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range []*gql.Prepared{p, sqlPlan} {
		var wg sync.WaitGroup
		for i := range 32 {
			wg.Go(func() {
				id := i%2 + 1
				call := context.WithValue(ctx, core.UserIDKey, i+1)
				if i%3 == 0 {
					call = t.Context()
				}
				res, err := plan.Run(call, gql.Vars{"id": id})
				if err != nil || !strings.Contains(string(res.Data), fmt.Sprintf(`"id":%d`, id)) {
					t.Errorf("id=%d: %v %v", id, res, err)
				}
			})
		}
		wg.Wait()
		for _, access := range []core.RequestAccess{
			{Sources: map[string]bool{}},
			{AllowedRoles: []string{}},
			{Current: func(context.Context, string) bool { return false }},
		} {
			denied := core.WithRequestAccess(ctx, access)
			if _, err = plan.Run(denied, gql.Vars{"id": 1}); err == nil {
				t.Fatalf("ignored access: %+v", access)
			}
		}
	}
	if _, err = p.Run(ctx, gql.Vars{"id": 1, "_gjv0": "other"}); err == nil {
		t.Fatal("overrode a bound constant")
	}
	if _, err = q.Delete().Prepare(ctx, g); err == nil {
		t.Fatal("prepared a mutation")
	}
	if _, err = gql.Prepare(ctx, g, `subscription { orders { id } }`); err == nil {
		t.Fatal("prepared a subscription")
	}
	if _, err = gql.Prepare(ctx, g, `query { orders { unknown_field } }`); err == nil {
		t.Fatal("invalid column accepted at prepare")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE orders SET status='draft' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	res, err := p.RunWith(ctx, gql.Vars{"id": 1}, &core.RequestConfig{Tx: tx})
	if err != nil || !strings.Contains(string(res.Data), "draft") {
		t.Fatalf("transaction: %v %v", res, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	res, err = p.Run(ctx, gql.Vars{"id": 1})
	if err != nil || !strings.Contains(string(res.Data), "new") {
		t.Fatalf("after rollback: %v %v", res, err)
	}
}

func TestPreparedFragmentDirectives(t *testing.T) {
	g, _, ctx := fixture(t)
	p, err := gql.Prepare(ctx, g, `
		query Find { orders(where: {id: {eq: $id}}) { ...details } }
		fragment details on orders {
			id @skip(ifVar: $showStatus)
			status @include(ifVar: $showStatus)
		}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, show := range []bool{false, true, false} {
		res, err := p.Run(ctx, gql.Vars{"id": 1, "showStatus": show})
		if err != nil {
			t.Fatal(err)
		}
		id, status := `"id":1`, `"status":null`
		if show {
			id, status = `"id":null`, `"status":"new"`
		}
		if data := string(res.Data); !strings.Contains(data, id) || !strings.Contains(data, status) {
			t.Fatalf("showStatus=%v: %s", show, data)
		}
	}
}

func BenchmarkRead(b *testing.B) {
	g, _, ctx := fixture(b)
	q := gql.From("orders").Select("id", "status").Where(gql.Eq("id", gql.Param("id")))
	input := gql.Vars{"id": 1}
	doc, vars, err := q.Build(input)
	if err != nil {
		b.Fatal(err)
	}
	query := doc.String()
	p, err := q.Prepare(ctx, g)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		run  func() (*core.Result, error)
	}{
		{"GraphQL", func() (*core.Result, error) { return g.GraphQL(ctx, query, vars, nil) }},
		{"Builder", func() (*core.Result, error) { return q.Run(ctx, g, input) }},
		{"Document", func() (*core.Result, error) { return g.Execute(ctx, doc, vars, nil) }},
		{"Prepared", func() (*core.Result, error) { return p.Run(ctx, input) }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := tc.run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestPreparedReadBindsCurrentIdentity(t *testing.T) {
	g, _, ctx := fixture(t)
	read, err := gql.From("orders").Select("id").Where(gql.Eq("id", gql.Param("user_id"))).Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{1, 2, 1} {
		call := context.WithValue(ctx, core.UserIDKey, id)
		res, err := read.Run(call, gql.Vars{"user_id": 42})
		if err != nil || string(res.Data) != fmt.Sprintf(`{"orders":[{"id":%d}]}`, id) {
			t.Fatalf("caller %d: %v %v", id, res, err)
		}
	}
}

package core

import (
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

func TestReportViewBounds(t *testing.T) {
	const query = "query Orders { orders(order_by:{id:asc}) { id status } }"
	for _, q := range []string{
		"mutation { orders(insert:$a){id} }",
		"subscription { orders(order_by:{id:asc}){id} }",
		"query { orders {id} }",
		"query { orders(order_by:{id:asc},offset:10){id} }",
		"query { orders(order_by:{id:asc},limit:10){id} }",
		"query { orders(order_by:{id:asc},after:$after){id} }",
		"query { orders(order_by:{id:asc}){id} other{id} }",
	} {
		for _, sub := range []bool{false, true} {
			if _, err := reportView(q, 10, sub); err == nil {
				t.Fatalf("accepted %q subscription=%v", q, sub)
			}
		}
	}
	for _, size := range []int{-1, 101} {
		if _, err := reportView(query, size, false); err == nil {
			t.Fatal("accepted size", size)
		}
	}
	view := func(size int, sub bool) *graph.Operation {
		t.Helper()
		d, err := reportView(query, size, sub)
		if err != nil || d.IsSubscription() != sub {
			t.Fatal(d, err)
		}
		return graph.Unwrap(d)
	}
	args := view(12, false).Fields[0].Args
	if len(args) != 3 || args[1].Name != "first" || args[1].Val.Val != "12" || args[2].Name != "after" || args[2].Val.Type != graph.NodeVar || args[2].Val.Val != "cursor" {
		t.Fatalf("page arguments %+v", args)
	}
	if v := view(0, false).Fields[0].Args; len(v) != 2 || v[1].Name != "limit" || v[1].Val.Val != "500" {
		t.Fatal(v)
	}
	key := func(size int) string {
		t.Helper()
		op := view(size, true)
		if a := op.Fields[0].Args; len(a) != 2 || a[1].Name != "limit" {
			t.Fatal("expected first page subscription", a)
		}
		return BuildCacheKey(t.Context(), op.Name, op.Query, nil, "user")
	}
	if key(12) == key(25) || key(12) != key(12) {
		t.Fatal("pollers must share only matching bounds")
	}
}

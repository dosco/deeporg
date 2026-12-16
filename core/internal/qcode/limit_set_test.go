package qcode_test

import (
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// LimitSet separates a limit the query asked for from the default page size,
// so a deliberate top-N is not reported as a truncated page.
func TestPagingLimitSetOnlyForQueryLimits(t *testing.T) {
	qc, _ := qcode.NewCompiler(dbs, qcode.Config{DefaultLimit: 20})
	if err := qc.AddRole("user", "public", "products", qcode.TRConfig{
		Query: qcode.QueryConfig{Columns: []string{"id", "price"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		limit int32
		set   bool
	}{
		{`query { products { id } }`, 20, false},
		{`query { products(limit: 1, order_by: { price: desc }) { id } }`, 1, true},
		{`query { products(first: 3, order_by: { price: asc }) { id } }`, 3, true},
	} {
		q, err := qc.Compile([]byte(tc.query), nil, "user", "")
		if err != nil {
			t.Fatalf("compile %q: %v", tc.query, err)
		}
		p := q.Selects[0].Paging
		if p.Limit != tc.limit || p.LimitSet != tc.set {
			t.Fatalf("%s: limit=%d set=%v, want %d %v", tc.query, p.Limit, p.LimitSet, tc.limit, tc.set)
		}
	}
}

func TestReportLimitsPerSelection(t *testing.T) {
	qc, err := qcode.NewCompiler(dbs, qcode.Config{DefaultLimit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := qc.AddRole("reader", "public", "products", qcode.TRConfig{
		Query: qcode.QueryConfig{Limit: 2},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query  string
		role   string
		limits []int32 // -1 means no LIMIT, 0 means an uncapped variable.
	}{
		{`{ products { id } }`, "user", []int32{3}},
		{`{ products(distinct: [price]) { price } }`, "user", []int32{3}},
		{`{ products { count_id sum_price } }`, "user", []int32{-1}},
		{`{ products { user_id sum_price } }`, "user", []int32{-1}},
		{`{ products(distinct: [user_id]) { user_id count_id } }`, "user", []int32{-1}},
		{`{ products(order_by: {sum_price: desc}) { user_id } }`, "user", []int32{-1}},
		{`{ products { id running: price @running(aggregate: sum, orderBy: {id: asc}) } }`, "user", []int32{-1}},
		{`{ products { id pos: price @rank(order: desc) } }`, "user", []int32{-1}},
		{`{ users { id products { user_id sum_price } } }`, "user", []int32{3, -1}},
		{`{ products(order_by: {sum_price: desc}, limit: 8) { user_id sum_price } }`, "user", []int32{8}},
		{`{ products(first: 8) { user_id sum_price } }`, "user", []int32{8}},
		{`{ products(limit: $n) { user_id sum_price } }`, "user", []int32{0}},
		{`{ products(limit: $n) { id } }`, "user", []int32{3}},
		{`subscription { products { user_id count_id } }`, "user", []int32{-1}},
		{`{ products { user_id count_id } }`, "reader", []int32{2}},
		{`{ products(limit: 8) { user_id count_id } }`, "reader", []int32{2}},
		{`{ products(limit: $n) { id pos: price @rank(order: desc) } }`, "reader", []int32{2}},
		{`subscription { products { user_id count_id } }`, "reader", []int32{2}},
	} {
		t.Run(tc.role+tc.query, func(t *testing.T) {
			q, err := qc.Compile([]byte(tc.query), nil, tc.role, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(q.Selects) != len(tc.limits) {
				t.Fatalf("got %d selections, want %d", len(q.Selects), len(tc.limits))
			}
			for i, want := range tc.limits {
				p := q.Selects[i].Paging
				if p.NoLimit != (want == -1) || p.Limit != max(want, 0) || (want == 0 && p.LimitVar != "n") {
					t.Errorf("%s paging = %+v, want limit %d", q.Selects[i].Table, p, want)
				}
			}
		})
	}
}

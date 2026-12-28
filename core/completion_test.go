package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func completionLabels(t testing.TB, g *GraphJin, ctx context.Context, op, scope, prefix string, path ...string) []string {
	t.Helper()
	items, err := g.Complete(ctx, CompletionRequest{op, path, scope, prefix})
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, item := range items {
		labels = append(labels, item.Label)
	}
	return labels
}

func TestCompletionChecksPathAndRole(t *testing.T) {
	g := hiddenTablesEngine(t,
		"CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT)",
		"CREATE TABLE orders (id INTEGER PRIMARY KEY)",
		"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER, nullable_value TEXT, customer_id INTEGER REFERENCES customers(id))")
	user, admin := hiddenTablesUser(), hiddenTablesAdmin()
	for _, tc := range []struct {
		ctx           context.Context
		scope, prefix string
		path          []string
		want          []string
	}{
		{admin, "field", "Cu", nil, []string{"customers"}},
		{user, "field", "cu", nil, nil},
		{admin, "field", "or", nil, nil},
		{user, "field", "", []string{"customers"}, nil},
		{user, "field", "customer", []string{"invoices"}, []string{"customer_id"}},
		{admin, "field", "customer", []string{"invoices"}, []string{"customer_id", "customer"}},
		{admin, "field", "em", []string{"invoices", "customer"}, []string{"email"}},
		{user, "field", "", []string{"invoices", "customer"}, nil},
		{admin, "where", "eq", []string{"invoices", "customer", "email"}, []string{"eq"}},
		{user, "where", "eq", []string{"invoices", "customer", "email"}, nil},
		{user, "field", "sum_t", []string{"invoices"}, []string{"sum_total"}},
		{user, "field", "null", []string{"invoices"}, []string{"nullable_value"}},
		{user, "argument", "ord", []string{"invoices"}, []string{"order_by"}},
		{user, "order_by", "tot", []string{"invoices"}, []string{"total"}},
	} {
		got := completionLabels(t, g, tc.ctx, "query", tc.scope, tc.prefix, tc.path...)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s %v %q: got %v, want %v", tc.scope, tc.path, tc.prefix, got, tc.want)
		}
	}
}

func TestCompletionAccountScope(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Roles = []Role{{Name: "reader"}}
		c.Sources[0].Access.Grants = []SourceAccessGrant{{Role: "reader", Tables: []SourceAccessGrantTable{{Name: "tickets", Columns: []string{"id"}}}}}
	})
	all := WithRequestAccess(hiddenTablesUser(), RequestAccess{Role: "user", Sources: map[string]bool{"app": true, "ledger": true}})
	limited := WithRequestAccess(hiddenTablesUser(), RequestAccess{Role: "reader", Sources: map[string]bool{"app": false}})
	for _, ctx := range []context.Context{all, limited, all} {
		full := ctx == all
		for _, tc := range []struct {
			op, scope, prefix string
			path              []string
		}{
			{"query", "field", "notes", nil},
			{"query", "field", "body", []string{"notes"}},
			{"query", "field", "status", []string{"tickets"}},
			{"query", "field", "count_status", []string{"tickets"}},
			{"query", "where", "eq", []string{"tickets", "status"}},
			{"mutation", "field", "tickets", nil},
			{"mutation", "argument", "update", []string{"tickets"}},
			{"mutation", "update", "status", []string{"tickets"}},
		} {
			got := completionLabels(t, e.gj, ctx, tc.op, tc.scope, tc.prefix, tc.path...)
			if (len(got) > 0) != full {
				t.Errorf("%v full=%t, got %v", tc, full, got)
			}
		}
	}
	checks := 0
	stale := WithRequestAccess(hiddenTablesUser(), RequestAccess{Sources: map[string]bool{"app": false}, Current: func(context.Context, string) bool { checks++; return checks == 1 }})
	if items, err := e.gj.Complete(stale, CompletionRequest{Operation: "query", Scope: "field"}); err == nil || len(items) > 0 {
		t.Fatalf("released results after revocation: %v %v", items, err)
	}
}

func TestCompletionLimitAfterPrefixMatch(t *testing.T) {
	var ddl []string
	for i := 49; i >= 0; i-- {
		ddl = append(ddl, fmt.Sprintf("CREATE TABLE sales_%02d (id INTEGER PRIMARY KEY)", i))
	}
	g := hiddenTablesEngine(t, ddl...)
	all := completionLabels(t, g, hiddenTablesUser(), "query", "field", "sales_")
	if len(all) != 40 || all[0] != "sales_00" || all[39] != "sales_39" {
		t.Fatalf("expected first 40 sorted matches, got %v", all)
	}
	if last := completionLabels(t, g, hiddenTablesUser(), "query", "field", "sales_49"); !slices.Equal(last, []string{"sales_49"}) {
		t.Fatalf("expected match beyond initial page, got %v", last)
	}
}

func TestCompletionWideIndexChecksEachCaller(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	var ddl strings.Builder
	ddl.WriteString("CREATE TABLE revenue_reports (id INTEGER PRIMARY KEY, total_cents INTEGER, private_cost INTEGER")
	for i := range 100 {
		fmt.Fprintf(&ddl, ", metric_%d INTEGER", i)
	}
	if _, err := db.Exec(ddl.String() + ")"); err != nil {
		t.Fatal(err)
	}
	conf := &Config{
		EnableCamelcase: true,
		Roles:           []Role{{Name: "reader"}},
		Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true,
			Access: SourceAccessConfig{Read: AccessModeAuthenticated, Grants: []SourceAccessGrant{
				{Role: "reader", Tables: []SourceAccessGrantTable{{Name: "revenue_reports", Columns: []string{"total_cents"}}}},
			}},
		}},
	}
	g, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	// Race the first lookup, then reuse the same index with opposite grants.
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			for _, role := range []string{"user", "reader", "user"} {
				ctx := WithRequestAccess(hiddenTablesUser(), RequestAccess{Role: role, Sources: map[string]bool{"app": false}})
				for _, label := range []string{"totalCents", "sumTotalCents", "privateCost", "countPrivateCost"} {
					got := completionLabels(t, g, ctx, "query", "field", strings.ToUpper(label), "revenueReports")
					if role == "reader" && strings.Contains(strings.ToLower(label), "private") {
						if len(got) > 0 {
							t.Errorf("reader received hidden field %v", got)
						}
					} else if !slices.Equal(got, []string{label}) {
						t.Errorf("%s: expected %s, got %v", role, label, got)
					}
				}
			}
		})
	}
}

func BenchmarkCompletion5000Tables(b *testing.B) {
	benchmarkCompletion(b, 5000, 0, []CompletionRequest{
		{Operation: "query", Scope: "field", Prefix: "sales_"},
		{Operation: "query", Scope: "field", Prefix: "sales_4999"},
		{Operation: "query", Scope: "field", Path: []string{"sales_4999"}, Prefix: "pri"},
	})
}

func BenchmarkCompletionWide(b *testing.B) {
	benchmarkCompletion(b, 1, 1000, []CompletionRequest{
		{Operation: "query", Scope: "field", Path: []string{"sales_0000"}, Prefix: "metric_0999"},
		{Operation: "query", Scope: "field", Path: []string{"sales_0000"}, Prefix: "sum_metric_0999"},
		{Operation: "query", Scope: "field", Path: []string{"sales_0000"}, Prefix: "pri"},
		{Operation: "query", Scope: "field", Path: []string{"sales_0000"}, Prefix: "metric_"},
	})
}

func benchmarkCompletion(b *testing.B, tables, columns int, requests []CompletionRequest) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var extra strings.Builder
	for i := range columns {
		fmt.Fprintf(&extra, ", metric_%04d INTEGER", i)
	}
	for i := range tables {
		if _, err := db.Exec(fmt.Sprintf("CREATE TABLE sales_%04d (id INTEGER PRIMARY KEY, price INTEGER%s)", i, extra.String())); err != nil {
			b.Fatal(err)
		}
	}
	g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true, Access: SourceAccessConfig{Read: AccessModeAuthenticated}}}}, db)
	if err != nil {
		b.Fatal(err)
	}
	defer g.Close()
	ctx := WithRequestAccess(hiddenTablesUser(), RequestAccess{Role: "user", Sources: map[string]bool{"app": false}})
	for _, req := range requests {
		b.Run(req.Prefix, func(b *testing.B) {
			got, err := g.Complete(ctx, req)
			want := 1
			if req.Prefix == "sales_" || req.Prefix == "metric_" {
				want = completionLimit
			}
			if err != nil || len(got) != want {
				b.Fatalf("%v: %v", got, err)
			}
			payload, _ := json.Marshal(got)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := g.Complete(ctx, req); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(payload)), "bytes/response")
		})
	}
}

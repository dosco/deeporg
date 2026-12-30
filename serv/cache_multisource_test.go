package serv

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

// The default suite uses two SQLite files. Enable the mixed database matrix
// with GJ_TEST_MIXED_SOURCES=1 to start the three disposable Docker servers.
func TestCrossSourceCacheMatrix(t *testing.T) {
	kinds := []string{"sqlite"}
	if os.Getenv("GJ_TEST_MIXED_SOURCES") == "1" {
		kinds = append(kinds, "postgres", "mysql", "mariadb")
	}
	servers := make([]testStoreServer, len(kinds))
	for i, kind := range kinds {
		servers[i] = startTestStoreServerFor(t, kind)
	}
	pair := func(left, right testStoreServer) {
		t.Run(left.kind+"_"+right.kind, func(t *testing.T) {
			for _, backend := range []string{"memory", "redis"} {
				t.Run(backend, func(t *testing.T) {
					prefix := "mixed_" + left.kind + "_" + right.kind + "_" + backend
					inventory := mixedSourceDB(t, left, prefix+"_inventory", "stock_items", 10)
					billing := mixedSourceDB(t, right, prefix+"_billing", "price_items", 20)
					gj := mixedSourceEngine(t, inventory, billing, backend)
					testMixedSourceDependencyPlan(t, gj, inventory.schema, billing.schema)
					const aliases = `query Aliases { stock_items(id:1) { costs: price_items { amount: value tags: price_labels { tag: label } } } }`
					warmCache(t, gj, aliases, `{"stock_items":{"costs":[{"amount":20,"tags":[{"tag":"primary"}]}]}}`)
					testMixedSourceCache(t, gj)
				})
			}
		})
	}
	if len(servers) == 1 {
		pair(servers[0], servers[0])
		return
	}
	for i, left := range servers {
		for _, right := range servers[i+1:] {
			pair(left, right)
		}
	}
}

type mixedSource struct {
	db           *sql.DB
	kind, schema string
}

func mixedSourceDB(t *testing.T, server testStoreServer, name, data string, value int) mixedSource {
	t.Helper()
	schema := name
	switch server.kind {
	case "sqlite":
		name = filepath.Join(t.TempDir(), name)
		schema = "main"
	case "postgres":
		schema = "public"
	}
	db := server.create(t, name)
	crashExec(t, db,
		"CREATE TABLE "+data+" (id INTEGER NOT NULL PRIMARY KEY, peer_id INTEGER NOT NULL, value INTEGER NOT NULL)",
		fmt.Sprintf("INSERT INTO %s VALUES (1, 1, %d)", data, value),
	)
	if data == "price_items" {
		crashExec(t, db,
			"CREATE TABLE price_labels (id INTEGER NOT NULL PRIMARY KEY, price_id INTEGER NOT NULL, label VARCHAR(32) NOT NULL, FOREIGN KEY (price_id) REFERENCES price_items(id))",
			"INSERT INTO price_labels VALUES (1, 1, 'primary')",
		)
	}
	return mixedSource{db, server.kind, schema}
}

func mixedSourceEngine(t *testing.T, inventory, billing mixedSource, backend string) *core.GraphJin {
	t.Helper()
	var cache ResponseCache
	var err error
	caching := CachingConfig{TTL: 120}
	if backend == "redis" {
		cache, err = NewRedisCache("unix://"+startRedisUnixForTest(t).Options().Addr, caching)
	} else {
		cache, err = NewMemoryCache(caching, 128)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	access := core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated}
	conf := &core.Config{
		CacheTrackingEnabled: true,
		Sources: []core.SourceConfig{
			{Name: "inventory", Kind: "database", Type: inventory.kind, Default: true, Access: access},
			{Name: "billing", Kind: "database", Type: billing.kind, Access: access},
		},
		Tables: []core.Table{
			{Name: "stock_items", Source: "inventory", Columns: []core.Column{{Name: "peer_id", ForeignKey: "billing:" + billing.schema + ".price_items.id"}}},
			{Name: "price_items", Source: "billing", Columns: []core.Column{{Name: "peer_id", ForeignKey: "inventory:" + inventory.schema + ".stock_items.id"}}},
		},
	}
	gj, err := core.NewGraphJin(conf, inventory.db,
		core.OptionSetDatabases(map[string]*sql.DB{"inventory": inventory.db, "billing": billing.db}),
		core.OptionSetResponseCache(cache), core.OptionSetDBSchemaWatcherDisabled(true),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	inventory.db.SetMaxOpenConns(1)
	billing.db.SetMaxOpenConns(1)
	return gj
}

func testMixedSourceDependencyPlan(t *testing.T, gj *core.GraphJin, inventorySchema, billingSchema string) {
	t.Helper()
	const query = `query FutureStock { stock_items(id:999) { price_items { value } } }`
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	ctx = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"inventory": false, "billing": false}})
	want := []core.QueryDependency{
		{Source: "billing", Schema: billingSchema, Table: "price_items", Columns: []string{"id", "value"}},
		{Source: "inventory", Schema: inventorySchema, Table: "stock_items", Columns: []string{"id", "peer_id"}},
	}
	checkPlan := func() {
		t.Helper()
		plan, err := gj.PlanQueryDependencies(ctx, query, nil, nil)
		if err != nil || plan.Incomplete || !slices.EqualFunc(plan.Tables, want, func(a, b core.QueryDependency) bool {
			return a.Source == b.Source && a.Schema == b.Schema && a.Table == b.Table && slices.Equal(a.Columns, b.Columns)
		}) {
			t.Fatalf("expected both logical tables: %+v, %v", plan, err)
		}
	}
	checkPlan()
	var audit core.ExecutionAudit
	observed := core.WithExecutionAudit(ctx, func(_ context.Context, record core.ExecutionAudit) { audit = record })
	for _, wantHit := range []bool{false, true} {
		data, hit := cacheRequestContext(t, observed, gj, query, nil)
		if data != `{"stock_items":null}` || hit != wantHit || len(audit.Fragments) != 1 || audit.Fragments[0].Source != "inventory" {
			t.Fatalf("expected empty parent with cache hit %t: %s, %t, %+v", wantHit, data, hit, audit)
		}
	}
	checkPlan()
}

func testMixedSourceCache(t *testing.T, gj *core.GraphJin) {
	t.Helper()
	const stock = `query Stock { stock_items(id:1) { id value } }`
	const price = `query Price { price_items(id:1) { id value } }`
	const forward = `query Forward { stock_items(id:1) { id value price_items { id value } } }`
	const reverse = `query Reverse { price_items(id:1) { id value stock_items { id value } } }`
	const reverseList = `query ReverseList { price_items(order_by:{id:asc},limit:1) { stock_items { id } } }`
	const combined = `query Combined {
		stock_items(id:1) { id price_items { value } }
		standalone_price: price_items(id:1) { value stock_items { id } }
	}`
	checkJoin := func(query, root, child string, rootValue, childValue int, inventoryHit, billingHit bool) {
		t.Helper()
		want := fmt.Sprintf(`{"%s":{"id":1,"%s":[{"id":1,"value":%d}],"value":%d}}`,
			root, child, childValue, rootValue)
		var audit core.ExecutionAudit
		ctx := core.WithExecutionAudit(t.Context(), func(_ context.Context, record core.ExecutionAudit) { audit = record })
		if data, _ := cacheRequestContext(t, ctx, gj, query, nil); data != want {
			t.Fatalf("joined %s: got %s, want %s", root, data, want)
		}
		seen := map[string]core.AuditFragment{}
		for _, f := range audit.Fragments {
			if _, exists := seen[f.Source]; exists {
				t.Fatalf("repeated source call for %s: %+v", root, audit.Fragments)
			}
			seen[f.Source] = f
		}
		for source, cached := range map[string]bool{"inventory": inventoryHit, "billing": billingHit} {
			f := seen[source]
			if f.Cached+f.Direct != 1 || (f.Cached == 1) != cached || f.Failed != 0 {
				t.Fatalf("%s fragment in %s: %+v, expected cache hit %t", source, root, f, cached)
			}
		}
	}

	warmCache(t, gj, stock, `{"stock_items":{"id":1,"value":10}}`)
	warmCache(t, gj, price, `{"price_items":{"id":1,"value":20}}`)
	checkJoin(forward, "stock_items", "price_items", 10, 20, false, false)
	checkJoin(forward, "stock_items", "price_items", 10, 20, true, true)
	checkJoin(reverse, "price_items", "stock_items", 20, 10, false, false)
	checkJoin(reverse, "price_items", "stock_items", 20, 10, true, true)
	warmCache(t, gj, reverseList, `{"price_items":[{"stock_items":[{"id":1}]}]}`)

	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	checkPartial := func(query, committed, failed, read, want string) {
		t.Helper()
		_, err := gj.GraphQL(ctx, query, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "database "+failed+":") ||
			!strings.Contains(err.Error(), "database "+committed+" were applied") {
			t.Fatalf("expected %s to commit and %s to fail: %v", committed, failed, err)
		}
		checkCacheResult(t, gj, read, want, false, nil)
	}
	checkPartial(`mutation {
		stock_items(id:1,update:{value:11}) { id }
		price_items(insert:{id:1,peer_id:1,value:21}) { id }
	}`, "inventory", "billing", stock, `{"stock_items":{"id":1,"value":11}}`)
	if data, _ := cacheRequest(t, gj, price, nil); data != `{"price_items":{"id":1,"value":20}}` {
		t.Fatalf("failed billing root changed: %s", data)
	}
	// A failed statement can also invalidate conservatively. Warm both join
	// fragments again before reversing which source commits.
	checkJoin(forward, "stock_items", "price_items", 11, 20, false, false)
	checkJoin(forward, "stock_items", "price_items", 11, 20, true, true)
	checkPartial(`mutation {
		stock_items(insert:{id:1,peer_id:1,value:12}) { id }
		price_items(id:1,update:{value:21}) { id }
	}`, "billing", "inventory", price, `{"price_items":{"id":1,"value":21}}`)
	checkJoin(reverse, "price_items", "stock_items", 21, 11, false, false)
	checkJoin(reverse, "price_items", "stock_items", 21, 11, true, true)

	cacheRequest(t, gj, `mutation { price_items(id:1,update:{value:22}) { id } }`, nil)
	// Warm this query again after the partial commit affected both dependencies.
	checkJoin(forward, "stock_items", "price_items", 11, 22, false, false)
	checkJoin(forward, "stock_items", "price_items", 11, 22, true, true)
	warmCache(t, gj, combined, `{"standalone_price":{"stock_items":[{"id":1}],"value":22},"stock_items":{"id":1,"price_items":[{"value":22}]}}`)
	cacheRequest(t, gj, `mutation { price_items(id:1,update:{value:23}) { id } }`, nil)
	// The child changed. Its parent lookup continues to use the warm cache.
	checkJoin(forward, "stock_items", "price_items", 11, 23, true, false)
	checkCacheResult(t, gj, combined, `{"standalone_price":{"stock_items":[{"id":1}],"value":23},"stock_items":{"id":1,"price_items":[{"value":23}]}}`, false, nil)
}

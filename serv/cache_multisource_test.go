package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The default suite uses two SQLite files. Enable the mixed database matrix
// with GJ_TEST_MIXED_SOURCES=1 to start the three disposable Docker servers.
func TestCrossSourceCacheAndRevisions(t *testing.T) {
	testSourcePairs(t, mixedTestServers(t), false)
}

func mixedTestServers(t *testing.T) []testStoreServer {
	t.Helper()
	kinds := []string{"sqlite"}
	if os.Getenv("GJ_TEST_MIXED_SOURCES") == "1" {
		kinds = append(kinds, "postgres", "mysql", "mariadb")
	}
	servers := make([]testStoreServer, len(kinds))
	for i, kind := range kinds {
		servers[i] = startTestStoreServerFor(t, kind)
	}
	return servers
}

func testSourcePairs(t *testing.T, servers []testStoreServer, stress bool) {
	t.Helper()
	pair := func(left, right testStoreServer) {
		t.Run(left.kind+"_"+right.kind, func(t *testing.T) {
			for _, backend := range []string{"memory", "redis"} {
				t.Run(backend, func(t *testing.T) {
					prefix := "mixed_" + left.kind + "_" + right.kind + "_" + backend
					inventory := mixedSourceDB(t, left, prefix+"_inventory", "stock_items", "stock_changes", 10)
					billing := mixedSourceDB(t, right, prefix+"_billing", "price_items", "price_changes", 20)
					gj := mixedSourceEngine(t, inventory, billing, backend, stress)
					const aliases = `query Aliases { stock_items(id:1) { costs: price_items { amount: value tags: price_labels { tag: label } } } }`
					warmCache(t, gj, aliases, `{"stock_items":{"costs":[{"amount":20,"tags":[{"tag":"primary"}]}]}}`)
					t.Run("explicit_database", func(t *testing.T) {
						testMixedSourceRouting(t, gj)
					})
					t.Run("user_sessions", func(t *testing.T) {
						testMixedSourceSessions(t, gj, inventory, billing)
					})
					t.Run("joins_and_partial_commits", func(t *testing.T) {
						testMixedSourceCache(t, gj)
					})
					t.Run("revision_history_and_undo", func(t *testing.T) {
						testMixedSourceRevisions(t, gj, inventory.db, billing.db)
					})
					t.Run("join_selection_and_worker_bypass", func(t *testing.T) {
						testMixedSourceSelections(t, gj, inventory.db, billing.db)
					})
					if stress {
						t.Run("load", func(t *testing.T) { testMixedSourceLoad(t, gj, inventory.db, billing.db) })
					}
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

func mixedSourceDB(t *testing.T, server testStoreServer, name, data, guarded string, value int) mixedSource {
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
		"CREATE TABLE shared_items (id INTEGER NOT NULL PRIMARY KEY, value INTEGER NOT NULL)",
		fmt.Sprintf("INSERT INTO shared_items VALUES (1, %d)", value),
		"CREATE TABLE "+data+" (id INTEGER NOT NULL PRIMARY KEY, peer_id INTEGER NOT NULL, value INTEGER NOT NULL)",
		fmt.Sprintf("INSERT INTO %s VALUES (1, 1, %d)", data, value),
		"CREATE TABLE "+guarded+" (id INTEGER NOT NULL PRIMARY KEY, value INTEGER NOT NULL, revision VARCHAR(64) NOT NULL)",
		fmt.Sprintf("INSERT INTO %s VALUES (1, %d, 'initial')", guarded, value),
		"CREATE TABLE _gj_revision_"+guarded+" ("+`
			gj_change VARCHAR(64) NOT NULL, gj_phase VARCHAR(8) NOT NULL,
			gj_previous VARCHAR(64), gj_undo VARCHAR(64), gj_actor VARCHAR(128),
			gj_role VARCHAR(128), gj_scope VARCHAR(128), gj_shape VARCHAR(64) NOT NULL,
			gj_at TIMESTAMP, id INTEGER NOT NULL, value INTEGER NOT NULL,
			PRIMARY KEY (gj_change, gj_phase),
			CHECK (gj_phase <> 'after' OR value <> -99))`,
	)
	if data == "price_items" {
		crashExec(t, db,
			"CREATE TABLE price_labels (id INTEGER NOT NULL PRIMARY KEY, price_id INTEGER NOT NULL, label VARCHAR(32) NOT NULL, FOREIGN KEY (price_id) REFERENCES price_items(id))",
			"INSERT INTO price_labels VALUES (1, 1, 'primary')",
		)
	}
	return mixedSource{db, server.kind, schema}
}

func mixedSourceEngine(t *testing.T, inventory, billing mixedSource, backend string, requireRedis bool) *core.GraphJin {
	t.Helper()
	var cache ResponseCache
	var err error
	caching := CachingConfig{TTL: 120}
	if backend == "redis" {
		cache, err = NewRedisCache(dataTestRedisURL(t, requireRedis), caching)
	} else {
		cache, err = NewMemoryCache(caching, 128)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	access := core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated}
	policy := &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"value"}}
	conf := &core.Config{
		CacheTrackingEnabled: true,
		SetUserID:            true,
		Sources: []core.SourceConfig{
			{Name: "inventory", Kind: "database", Type: inventory.kind, Default: true, Access: access},
			{Name: "billing", Kind: "database", Type: billing.kind, Access: access},
		},
		Tables: []core.Table{
			{Name: "stock_items", Source: "inventory", Columns: []core.Column{{Name: "peer_id", ForeignKey: "billing:" + billing.schema + ".price_items.id"}}},
			{Name: "price_items", Source: "billing", Columns: []core.Column{{Name: "peer_id", ForeignKey: "inventory:" + inventory.schema + ".stock_items.id"}}},
			{Name: "stock_changes", Source: "inventory", Revision: policy, Columns: []core.Column{{Name: "id", ForeignKey: "billing:" + billing.schema + ".price_items.id"}}},
			{Name: "price_changes", Source: "billing", Revision: policy},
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
		res, err := gj.GraphQL(ctx, query, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "database "+failed+":") ||
			!strings.Contains(err.Error(), "database "+committed+" were applied") {
			t.Fatalf("expected %s to commit and %s to fail: %v", committed, failed, err)
		}
		status := map[string]core.SourceWriteStatus{committed: core.SourceWriteApplied, failed: core.SourceWriteUnknown}
		checkMixedSourceWrites(t, res, status["billing"], status["inventory"])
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
	// HTTP uses Result.Hash as the ETag, including on partial cache hits.
	digest := func(query string) [sha256.Size]byte {
		t.Helper()
		res, err := gj.GraphQL(ctx, query, nil, nil)
		if err != nil || res.Hash != sha256.Sum256(res.Data) {
			t.Fatalf("hash does not describe the returned data for %s: %+v, %v", query, res, err)
		}
		return res.Hash
	}
	before := map[string][sha256.Size]byte{forward: digest(forward), combined: digest(combined)}
	change, err := gj.GraphQL(ctx, `mutation { price_items(id:1,update:{value:23}) { id stock_items { value } } }`, nil, nil)
	want := []core.SourceWriteOutcome{{Source: "billing", Status: core.SourceWriteApplied}}
	if err != nil || change.Extensions == nil || !reflect.DeepEqual(change.Extensions.SourceWrites, want) {
		t.Fatalf("one write with a cross-source result: %+v, %v", change, err)
	}
	// The child changed. Its parent lookup continues to use the warm cache.
	checkJoin(forward, "stock_items", "price_items", 11, 23, true, false)
	checkCacheResult(t, gj, combined, `{"standalone_price":{"stock_items":[{"id":1}],"value":23},"stock_items":{"id":1,"price_items":[{"value":23}]}}`, false, nil)
	for query, old := range before {
		if digest(query) == old {
			t.Errorf("child update did not change the hash for %s", query)
		}
	}
}

func checkMixedSourceWrites(t *testing.T, res *core.Result, billing, inventory core.SourceWriteStatus) {
	t.Helper()
	want := []core.SourceWriteOutcome{
		{Source: "billing", Status: billing},
		{Source: "inventory", Status: inventory},
	}
	if res == nil || res.Extensions == nil || !reflect.DeepEqual(res.Extensions.SourceWrites, want) {
		t.Fatalf("missing source outcomes %v: %+v", want, res)
	}
}

func testMixedSourceSelections(t *testing.T, gj *core.GraphJin, inventory, billing *sql.DB) {
	t.Helper()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	res, err := gj.GraphQL(ctx, `mutation {
		stock_items(id:1,update:{value:41}){price_items{value}}
		price_items(id:1,update:{value:51}){stock_items{value}}
	}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkMixedSourceWrites(t, res, core.SourceWriteApplied, core.SourceWriteApplied)
	assertMixedSourceJSON(t, res.Data, `{"price_items":{"stock_items":[{"value":41}]},"stock_items":{"price_items":[{"value":51}]}}`)
	res, err = gj.GraphQL(ctx, `mutation {
		stock_items(id:1,update:{value:99}){price_items{missing_column}}
		price_items(id:1,update:{value:99}){id}
	}`, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "missing_column") {
		t.Fatalf("invalid child projection dispatched writes: %v", err)
	}
	checkMixedSourceWrites(t, res, core.SourceWriteNotRun, core.SourceWriteNotRun)

	for _, invalid := range []string{
		`mutation {
			stock_items(id:$missing,update:{value:99}){id}
			price_items(id:1,update:{value:99}){id}
		}`,
		`mutation {
			stock_items(id:1,update:{value:99}){price_items(where:{value:{eq:$missing}}){id}}
			price_items(id:1,update:{value:99}){id}
		}`,
	} {
		res, err := gj.GraphQL(ctx, invalid, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("expected missing variable error before dispatch: %v", err)
		}
		checkMixedSourceWrites(t, res, core.SourceWriteNotRun, core.SourceWriteNotRun)
	}

	const selection = `query JoinedSelections($value: Int = 51) {
		stock: stock_items(id:1) { value owner: price_items(where:{value:{eq:$value}},order_by:{id:asc},limit:1) { amount:value } }
		second: stock_items(id:1) { owner: price_items { id stock_items { value } } }
		billing: price_items(id:1) { value }
	}`
	const expected = `{"billing":{"value":51},"second":{"owner":[{"id":1,"stock_items":[{"value":41}]}]},"stock":{"owner":[{"amount":51}],"value":41}}`
	warmCache(t, gj, selection, expected)
	const filtered = `{"billing":{"value":51},"second":{"owner":[{"id":1,"stock_items":[{"value":41}]}]},"stock":{"owner":[],"value":41}}`
	res, err = gj.GraphQL(ctx, selection, []byte(`{"value":99}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	assertMixedSourceJSON(t, res.Data, filtered)
	// A second call with different variables must leave the default binding intact.
	checkCacheResult(t, gj, selection, expected, true, nil)

	crashExec(t, inventory, "INSERT INTO stock_items VALUES (2, 1, 42), (3, 1, 43), (4, 1, 44)")
	const workerQuery = `query JoinedWorker {
		stock_items(order_by:{id:asc}) {id price_items {value}}
		price_items(id:1){value}
	}`
	wantWorker := func(v int) string {
		row := fmt.Sprintf(`{"value":%d}`, v)
		return fmt.Sprintf(`{"price_items":%s,"stock_items":[{"id":1,"price_items":[%s]},{"id":2,"price_items":[%s]},{"id":3,"price_items":[%s]},{"id":4,"price_items":[%s]}]}`, row, row, row, row, row)
	}
	warmCache(t, gj, workerQuery, wantWorker(51))
	crashExec(t, billing, "UPDATE price_items SET value = 52 WHERE id = 1")
	runtime, err := gjagent.NewCoreRuntime(gj, gjagent.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var audit core.ExecutionAudit
	auditCtx := core.WithExecutionAudit(ctx, func(_ context.Context, record core.ExecutionAudit) { audit = record })
	for range 2 {
		res, err := runtime.ExecuteGraphQL(auditCtx, map[string]any{"query": workerQuery})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), wantWorker(52)) {
			t.Fatalf("worker read stale joined data: %s", raw)
		}
		calls := map[string]int{}
		for _, f := range audit.Fragments {
			if f.Cached != 0 || f.Failed != 0 {
				t.Fatalf("worker read did not bypass cache: %+v", audit.Fragments)
			}
			calls[f.Source] += f.Direct
		}
		if !reflect.DeepEqual(calls, map[string]int{"inventory": 1, "billing": 2}) {
			t.Fatalf("expected one billing root and one lookup for four equal keys, got %v", calls)
		}
	}
	checkCacheResult(t, gj, workerQuery, wantWorker(51), true, nil)
}

func assertMixedSourceJSON(t *testing.T, data json.RawMessage, want string) {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	compact, err := json.Marshal(value)
	if err != nil || string(compact) != want {
		t.Fatalf("got %s, want %s: %v", compact, want, err)
	}
}

func testMixedSourceRevisions(t *testing.T, gj *core.GraphJin, inventory, billing *sql.DB) {
	t.Helper()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "account-a"})
	const stock = `query StockRevision { stock_changes(id:1) { id revision value } }`
	const price = `query PriceRevision { price_changes(id:1) { id revision value } }`
	want := func(table string, value int, token string) string {
		return fmt.Sprintf(`{"%s":{"id":1,"revision":%q,"value":%d}}`, table, token, value)
	}
	check := func(q, table string, value int, token string, cached bool) {
		t.Helper()
		if data, hit := cacheRequestContext(t, ctx, gj, q, nil); data != want(table, value, token) || hit != cached {
			t.Fatalf("%s: cache hit %t, data %s; want hit %t, %s", table, hit, data, cached, want(table, value, token))
		}
	}
	reject := func(q, message string, conflict bool) {
		t.Helper()
		res, err := gj.GraphQL(ctx, q, nil, nil)
		if err == nil || !strings.Contains(err.Error(), message) || (conflict && !errors.Is(err, core.ErrRevisionConflict)) {
			t.Fatalf("accepted or misclassified %s: res=%+v err=%v", q, res, err)
		}
		if conflict && (res == nil || len(res.Errors) != 1 || res.Errors[0].Extensions["code"] != "PRECONDITION_FAILED") {
			t.Fatalf("missing conflict code for %s: %+v", q, res)
		}
	}
	edit := func(table, seen string, value int) string {
		return fmt.Sprintf(`mutation { %s(id:1,if_revision:%q,update:{value:%d}) { id revision value } }`, table, seen, value)
	}
	undo := func(table, seen string) string {
		return fmt.Sprintf(`mutation { %s(id:1,undo:%q) { id revision value } }`, table, seen)
	}
	token := func(db *sql.DB, table string) string {
		t.Helper()
		var r string
		if err := db.QueryRowContext(ctx, "SELECT revision FROM "+table+" WHERE id=1").Scan(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	check(stock, "stock_changes", 10, "initial", false)
	check(price, "price_changes", 20, "initial", false)
	check(stock, "stock_changes", 10, "initial", true)
	check(price, "price_changes", 20, "initial", true)

	const singleSourceTransaction = "a SQL transaction can only cover one database"
	reject(`mutation { stock_changes(id:1,if_revision:"initial",update:{value:99}) { id }
		price_changes(id:1,if_revision:"initial",update:{value:99}) { id } }`, singleSourceTransaction, false)
	var priceBefore int
	if err := billing.QueryRowContext(ctx, "SELECT value FROM price_items WHERE id=1").Scan(&priceBefore); err != nil {
		t.Fatal(err)
	}
	reject(`mutation { price_items(id:1,update:{value:99}) { id }
		stock_changes(id:1,if_revision:"initial",update:{value:99}) { id } }`, singleSourceTransaction, false)
	var priceAfter int
	if err := billing.QueryRowContext(ctx, "SELECT value FROM price_items WHERE id=1").Scan(&priceAfter); err != nil || priceAfter != priceBefore {
		t.Fatalf("a rejected guarded mutation changed the ordinary billing root: %d to %d, err=%v", priceBefore, priceAfter, err)
	}
	reject(`mutation { stock_changes(id:1,if_revision:"initial",update:{value:99}) { price_items { id } } }`,
		"revision updates require a single SQL source", false)
	check(stock, "stock_changes", 10, "initial", true)
	check(price, "price_changes", 20, "initial", true)

	cacheRequestContext(t, ctx, gj, edit("stock_changes", "initial", 12), nil)
	left := token(inventory, "stock_changes")
	check(stock, "stock_changes", 12, left, false)
	check(price, "price_changes", 20, "initial", true)
	reject(edit("price_changes", left, 99), "", true)
	reject(undo("price_changes", left), "", true)

	// Force a matching current token in the other source. The revision
	// comparison alone now succeeds there, but that source has no receipt.
	crashExec(t, billing, fmt.Sprintf("UPDATE price_changes SET revision='%s' WHERE id=1", left))
	reject(undo("price_changes", left), "", true)
	if got := token(billing, "price_changes"); got != left {
		t.Fatalf("wrong-source undo changed the billing revision: %s", got)
	}
	cacheRequestContext(t, ctx, gj, edit("price_changes", left, 24), nil)
	right := token(billing, "price_changes")
	check(price, "price_changes", 24, right, false)
	// The same token is an edit on one source and a starting token on the
	// other. Exact routing matters even when both tables have the same key.
	for _, local := range []struct {
		source, table  string
		prior, current int
	}{
		{"inventory", "stock_changes", 12, 12}, {"billing", "price_changes", 20, 24},
	} {
		read := fmt.Sprintf(`query Check @permissions @history(revision:%q) {row:%s(id:1) @database(name:%q){id value revision}}`, left, local.table, local.source)
		res, err := gj.GraphQL(ctx, read, nil, nil)
		if err != nil || res.CacheHit() || res.Extensions == nil || res.Extensions.Permissions == nil || !res.Extensions.Permissions.Update || res.Extensions.History == nil {
			t.Fatalf("source metadata %s %+v %v", read, res, err)
		}
		assertMixedSourceJSON(t, res.Extensions.History.After, fmt.Sprintf(`{"value":%d}`, local.prior))
		expectedRevision := left
		if local.source == "billing" {
			expectedRevision = right
		}
		assertMixedSourceJSON(t, res.Data, want("row", local.current, expectedRevision))
		denied := core.WithRequestAccess(ctx, core.RequestAccess{Role: "user", Sources: map[string]bool{}})
		if r, err := gj.GraphQL(denied, read, nil, nil); err == nil || r.Extensions != nil || len(r.Data) != 0 {
			t.Fatalf("history outside scope %+v, %v", r, err)
		}
	}
	reject(fmt.Sprintf(`mutation Merge @merge(base:%q) {price_changes(id:1,update:{value:99}) @database(name:"billing"){id value revision}}`, left), "", true)
	check(stock, "stock_changes", 12, left, true)
	reject(edit("stock_changes", left, -99), "", false)
	check(stock, "stock_changes", 12, left, true)
	check(price, "price_changes", 24, right, true)

	cacheRequestContext(t, ctx, gj, undo("stock_changes", left), nil)
	leftUndo := token(inventory, "stock_changes")
	check(stock, "stock_changes", 10, leftUndo, false)
	check(price, "price_changes", 24, right, true)
	reject(undo("stock_changes", left), "", true)
	restricted := core.WithRequestAccess(ctx, core.RequestAccess{Role: "user", Sources: map[string]bool{"inventory": true}})
	if _, err := gj.GraphQL(restricted, undo("price_changes", right), nil, nil); err == nil {
		t.Fatal("undo used a source excluded by the caller's permission")
	}
	cacheRequestContext(t, ctx, gj, undo("price_changes", right), nil)
	rightUndo := token(billing, "price_changes")
	check(price, "price_changes", 20, rightUndo, false)
	check(stock, "stock_changes", 10, leftUndo, true)

	verifyMixedHistory(t, inventory, "stock_changes", "initial", left, leftUndo, 10, 12)
	verifyMixedHistory(t, billing, "price_changes", left, right, rightUndo, 20, 24)
}

func verifyMixedHistory(t *testing.T, db *sql.DB, table, seed, edit, undo string, original, changed int) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT gj_change, gj_phase, gj_previous, gj_undo, gj_actor, gj_scope, id, value FROM _gj_revision_"+table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type snapshot struct {
		previous, undoes string
		value            int
	}
	want := map[[2]string]snapshot{
		{edit, "before"}: {seed, "", original},
		{edit, "after"}:  {seed, "", changed},
		{undo, "before"}: {edit, edit, changed},
		{undo, "after"}:  {edit, edit, original},
	}
	for rows.Next() {
		var key [2]string
		var s snapshot
		var undoes sql.NullString
		var actor, scope string
		var id int
		if err := rows.Scan(&key[0], &key[1], &s.previous, &undoes, &actor, &scope, &id, &s.value); err != nil {
			t.Fatal(err)
		}
		s.undoes = undoes.String
		if expected, ok := want[key]; !ok || s != expected || id != 1 || actor != "1" || scope != "account-a" {
			t.Fatalf("%s history %v: %+v actor=%q scope=%q id=%d; want %+v", table, key, s, actor, scope, id, expected)
		}
		delete(want, key)
	}
	if err := rows.Err(); err != nil || len(want) != 0 {
		t.Fatalf("%s missing history %+v: %v", table, want, err)
	}
}

// These pools each have one connection. Inspect that exact session after a
// parallel root and again after it was borrowed for a relationship lookup.
func testMixedSourceSessions(t *testing.T, gj *core.GraphJin, inventory, billing mixedSource) {
	t.Helper()
	check := func(source mixedSource, want string) {
		t.Helper()
		var statement string
		switch source.kind {
		case "postgres":
			statement = "SELECT current_setting('user.id', true)"
		case "mysql", "mariadb":
			statement = "SELECT @`user.id`"
		default:
			return
		}
		var got sql.NullString
		if err := source.db.QueryRowContext(t.Context(), statement).Scan(&got); err != nil || !got.Valid || got.String != want {
			t.Fatalf("%s session user = %v, want %q: %v", source.kind, got, want, err)
		}
	}
	for i, query := range []string{
		`query { stock_items(id:1) {id} price_items(id:1) {id} }`,
		`query { stock_items(id:1) {price_items {id}} }`,
		`query { price_items(id:1) {stock_items {id}} }`,
	} {
		user := fmt.Sprintf("O'Neil-%d", i)
		ctx := context.WithValue(t.Context(), core.UserIDKey, user)
		if _, err := gj.GraphQL(ctx, query, nil, nil); err != nil {
			t.Fatal(err)
		}
		check(inventory, user)
		check(billing, user)
	}
}

// Both databases own a table with the same name and key. Only the explicit
// database directives distinguish the roots. Exercise the same cached query
// before and after each source changes, including a prepared read.
func testMixedSourceRouting(t *testing.T, gj *core.GraphJin) {
	t.Helper()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	const query = `query Shared {
		a:shared_items(id:1) @database(name:"inventory") {value}
		b:shared_items(id:1) @database(name:"billing") {value}
	}`
	doc, err := core.ParseDocument(query)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := gj.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	check := func(left, right int) {
		t.Helper()
		want := fmt.Sprintf(`{"a":{"value":%d},"b":{"value":%d}}`, left, right)
		warmCache(t, gj, query, want)
		fresh, err := gj.GraphQL(ctx, strings.Replace(query, "Shared {", "Shared @fresh {", 1), nil, nil)
		if err != nil || fresh.CacheHit() || fresh.CacheControl() != "private, no-store" {
			t.Fatalf("fresh multi-source read %+v %v", fresh, err)
		}
		assertMixedSourceJSON(t, fresh.Data, want)
		for _, bypass := range []bool{false, true} {
			c := ctx
			if bypass {
				c = core.WithoutDataCache(c)
			}
			res, err := plan.Run(c, nil, nil)
			if err != nil || res.CacheHit() == bypass {
				t.Fatalf("prepared read, bypass %t: %+v %v", bypass, res, err)
			}
			assertMixedSourceJSON(t, res.Data, want)
		}
	}
	check(10, 20)
	if _, err := gj.GraphQL(ctx, `mutation {shared_items(id:1,update:{value:21}) @database(name:"billing"){value}}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(10, 21)
	res, err := gj.GraphQL(ctx, `mutation {
		a:shared_items(id:1,update:{value:11}) @database(name:"inventory"){value}
		b:shared_items(id:1,update:{value:22}) @database(name:"billing"){value}
	}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkMixedSourceWrites(t, res, core.SourceWriteApplied, core.SourceWriteApplied)
	check(11, 22)
}

// Keep the fixture independent of the smaller cases so this subtest can also
// run alone. Each child appears in 128 different parent rows.
func testMixedSourceLoad(t *testing.T, gj *core.GraphJin, inventory, billing *sql.DB) {
	const rows, keys, base = 4096, 32, 1000
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	seedDataRange(t, billing, "price_items", keys, func(i int) string {
		return fmt.Sprintf("(%d,1,%d)", base+i, i)
	})
	seedDataRange(t, inventory, "stock_items", rows, func(i int) string {
		return fmt.Sprintf("(%d,%d,%d)", base+i, base+1+(i-1)%keys, i)
	})
	query := fmt.Sprintf(`query LoadJoin {
		stock_items(where:{id:{gt:%d}},order_by:{id:asc},limit:%d) {id price_items {id value}}
	}`, base, rows)
	plan, err := gql.Prepare(ctx, gj, query)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := gjagent.NewCoreRuntime(gj, gjagent.Config{})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		Stock []struct {
			ID     int
			Prices []struct{ ID, Value int } `json:"price_items"`
		} `json:"stock_items"`
	}
	type readMode int
	const (
		ordinary readMode = iota
		fresh
		worker
	)
	freshPlan, err := gql.Prepare(ctx, gj, strings.Replace(query, "query LoadJoin", "query LoadJoin @fresh", 1))
	if err != nil {
		t.Fatal(err)
	}
	check := func(mode readMode, first int, warm bool) error {
		var audit core.ExecutionAudit
		c := core.WithExecutionAudit(ctx, func(_ context.Context, a core.ExecutionAudit) { audit = a })
		var got result
		if mode == worker {
			out, err := agent.ExecuteGraphQL(c, map[string]any{"query": query})
			if err != nil {
				return err
			}
			data, err := json.Marshal(out)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(data, &struct{ Data *result }{&got}); err != nil {
				return err
			}
		} else {
			reader := plan
			if mode == fresh {
				reader = freshPlan
			}
			res, err := reader.Run(c)
			if err != nil {
				return err
			}
			if res.CacheHit() != warm || res.Hash != sha256.Sum256(res.Data) {
				return fmt.Errorf("cache hit %t, want %t, or incorrect response hash", res.CacheHit(), warm)
			}
			if err := json.Unmarshal(res.Data, &got); err != nil {
				return err
			}
		}
		if len(got.Stock) != rows {
			return fmt.Errorf("got %d parents, want %d", len(got.Stock), rows)
		}
		for i, row := range got.Stock {
			key := 1 + i%keys
			value := key
			if key == 1 {
				value = first
			}
			if row.ID != base+1+i || len(row.Prices) != 1 || row.Prices[0].ID != base+key || row.Prices[0].Value != value {
				return fmt.Errorf("parent %d, got %+v, want child %d value %d", i, row, base+key, value)
			}
		}
		counts := map[string]int{}
		for _, f := range audit.Fragments {
			if f.Failed != 0 || mode != ordinary && f.Cached != 0 || warm && f.Direct != 0 {
				return fmt.Errorf("unexpected reads %+v", f)
			}
			counts[f.Source] += f.Cached + f.Direct
		}
		if counts["inventory"] != 1 || counts["billing"] != keys {
			return fmt.Errorf("expected 1 parent read and %d child lookups, got %v", keys, counts)
		}
		return nil
	}
	assertRead := func(first int, warm bool) {
		t.Helper()
		if err := check(ordinary, first, warm); err != nil {
			t.Fatal(err)
		}
	}
	assertRead(1, false)
	assertRead(1, true)
	// Deliberately bypass invalidation. The worker must see the new child
	// without consulting or replacing the ordinary reader's cached child.
	crashExec(t, billing, "UPDATE price_items SET value=-1 WHERE id=1001")
	if err := check(fresh, -1, false); err != nil {
		t.Fatalf("@fresh: %v", err)
	}
	assertRead(1, true)
	dataLoadBatch(t, "uncached worker joins", 4, 4, func(int) error { return check(worker, -1, false) })
	assertRead(1, true)
	res, err := gj.GraphQL(ctx, `mutation {
		stock_items(insert:{id:1001,peer_id:1001,value:0}){id}
		price_items(id:1001,update:{value:77}){id}
	}`, nil, nil)
	if err == nil {
		t.Fatal("duplicate parent unexpectedly committed")
	}
	checkMixedSourceWrites(t, res, core.SourceWriteApplied, core.SourceWriteUnknown)
	assertRead(77, false)
	assertRead(77, true)
}

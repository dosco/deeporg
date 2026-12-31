package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const (
	rowQuery     = `query Item { cache_items(where: {id: {eq: 1}}) { id value } }`
	itemsQuery   = `query Items { cache_items(order_by: {id: asc}) { id value } }`
	missingQuery = `query Missing { cache_items(where: {id: {eq: 2}}) { id value } }`
	countQuery   = `query Count { cache_items { count_id } }`
	update       = `mutation { cache_items(id: 1, update: {value: 20}) { id value } }`
	updateValue  = `mutation { cache_items(id: 1, update: {value: 20}) { value } }`
	insert       = `mutation { cache_items(insert: {id: 2, value: 22}) { id value } }`
	del          = `mutation { cache_items(id: 1, delete: true) { id } }`
	oldRow       = `{"cache_items":[{"id":1,"value":10}]}`
	newRow       = `{"cache_items":[{"id":1,"value":20}]}`
)

func cacheRequest(t *testing.T, engine *core.GraphJin, gql string, cfg *core.RequestConfig) (string, bool) {
	t.Helper()
	return cacheRequestContext(t, t.Context(), engine, gql, cfg)
}

func cacheRequestContext(t *testing.T, ctx context.Context, engine *core.GraphJin, gql string, cfg *core.RequestConfig) (string, bool) {
	t.Helper()
	ctx = context.WithValue(ctx, core.UserIDKey, 1)
	res, err := engine.GraphQL(ctx, gql, nil, cfg)
	if err != nil || res == nil || len(res.Errors) != 0 {
		t.Fatalf("execute %s: %v (%+v)", gql, err, res)
	}
	var value any
	if err := json.Unmarshal(res.Data, &value); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	got := string(encoded)
	if strings.Contains(got, "__gj_id") {
		t.Errorf("internal cache columns in %s", got)
	}
	return got, res.CacheHit()
}

func checkCacheResult(t *testing.T, engine *core.GraphJin, gql, want string, wantHit bool, cfg *core.RequestConfig) {
	t.Helper()
	got, hit := cacheRequest(t, engine, gql, cfg)
	if got != want || hit != wantHit {
		t.Errorf("%s: result=%s cacheHit=%t, want result=%s cacheHit=%t", gql, got, hit, want, wantHit)
	}
}

func warmCache(t *testing.T, engine *core.GraphJin, gql, data string) {
	t.Helper()
	checkCacheResult(t, engine, gql, data, false, nil)
	checkCacheResult(t, engine, gql, data, true, nil)
}

func cacheContractDB(t *testing.T, server testStoreServer, name string) *sql.DB {
	t.Helper()
	if server.kind == "sqlite" {
		name = filepath.Join(t.TempDir(), name)
	}
	db := server.create(t, name)
	crashExec(t, db,
		"CREATE TABLE cache_items (id INTEGER PRIMARY KEY, value INTEGER NOT NULL)",
		"INSERT INTO cache_items VALUES (1, 10)",
	)
	return db
}

func newCacheContractEngine(t *testing.T, dialect string, db *sql.DB, c core.ResponseCacheProvider) *core.GraphJin {
	t.Helper()
	conf := core.Config{
		CacheTrackingEnabled: true,
		Sources: []core.SourceConfig{{
			Name: "default", Kind: "database", Type: dialect,
			Access: core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated, Delete: core.AccessModeAuthenticated},
		}},
	}
	gj, err := core.NewGraphJin(&conf, db, core.OptionSetResponseCache(c), core.OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	return gj
}

func checkStoredValue(t *testing.T, db *sql.DB, id int, expected int) {
	t.Helper()
	var value int
	err := db.QueryRowContext(t.Context(), fmt.Sprintf("SELECT value FROM cache_items WHERE id = %d", id)).Scan(&value)
	if err != nil || value != expected {
		t.Fatalf("database row %d: value=%d err=%v, want value=%d", id, value, err, expected)
	}
}

func TestDataCacheContract(t *testing.T) {
	server := startTestStoreServer(t)
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			var redisURL string
			if backend == "redis" {
				redisURL = "unix://" + startRedisUnixForTest(t).Options().Addr
			}

			fixtures := 0
			setup := func(t *testing.T, exclude bool) (*sql.DB, *core.GraphJin, *core.GraphJin) {
				t.Helper()
				fixtures++
				name := fmt.Sprintf("cache_%s_%d", backend, fixtures)
				dbHandle := cacheContractDB(t, server, name)
				conf := CachingConfig{TTL: 120}
				if exclude {
					conf.ExcludeTables = []string{"cache_items"}
				}
				t.Setenv("DEEPORG_TASK_QUEUE", t.Name())
				newCache := func() interface {
					core.ResponseCacheProvider
					Close() error
				} {
					t.Helper()
					if backend == "redis" {
						c, err := NewRedisCache(redisURL, conf)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { _ = c.Close() })
						return c
					}
					c, err := NewMemoryCache(conf, 128)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = c.Close() })
					return c
				}
				first := newCache()
				second := first
				if backend == "redis" {
					second = newCache()
				}
				return dbHandle, newCacheContractEngine(t, server.kind, dbHandle, first), newCacheContractEngine(t, server.kind, dbHandle, second)
			}
			t.Run("warm_update", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				checkCacheResult(t, writer, rowQuery, oldRow, true, nil)
				cacheRequest(t, writer, update, nil)
				checkStoredValue(t, db, 1, 20)
				checkCacheResult(t, reader, rowQuery, newRow, false, nil)
				checkCacheResult(t, reader, rowQuery, newRow, true, nil)
			})
			t.Run("nonempty_list_insert", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, itemsQuery, oldRow)
				cacheRequest(t, writer, insert, nil)
				checkStoredValue(t, db, 2, 22)
				checkCacheResult(t, reader, itemsQuery, `{"cache_items":[{"id":1,"value":10},{"id":2,"value":22}]}`, false, nil)
			})
			t.Run("empty_result_insert", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, missingQuery, `{"cache_items":[]}`)
				cacheRequest(t, writer, insert, nil)
				checkStoredValue(t, db, 2, 22)
				checkCacheResult(t, reader, missingQuery, `{"cache_items":[{"id":2,"value":22}]}`, false, nil)
			})
			t.Run("count_insert", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, countQuery, `{"cache_items":[{"count_id":1}]}`)
				cacheRequest(t, writer, insert, nil)
				checkStoredValue(t, db, 2, 22)
				checkCacheResult(t, reader, countQuery, `{"cache_items":[{"count_id":2}]}`, false, nil)
			})
			t.Run("filter_on_related_table", func(t *testing.T) {
				db := cacheContractDB(t, server, "cache_"+backend+"_filter_related")
				crashExec(t, db,
					"CREATE TABLE cache_notes (id INTEGER PRIMARY KEY, item_id INTEGER NOT NULL, score INTEGER NOT NULL, FOREIGN KEY (item_id) REFERENCES cache_items(id))",
					"INSERT INTO cache_notes VALUES (1, 1, 0)",
				)
				var cache ResponseCache
				var err error
				if backend == "redis" {
					t.Setenv("DEEPORG_TASK_QUEUE", t.Name())
					cache, err = NewRedisCache(redisURL, CachingConfig{TTL: 120})
				} else {
					cache, err = NewMemoryCache(CachingConfig{TTL: 120}, 128)
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cache.Close() })
				gj := newCacheContractEngine(t, server.kind, db, cache)
				const query = `query Related { cache_notes(where: {cache_items: {value: {eq: 20}}}) { id } }`
				warmCache(t, gj, query, `{"cache_notes":[]}`)
				cacheRequest(t, gj, update, nil)
				checkCacheResult(t, gj, query, `{"cache_notes":[{"id":1}]}`, false, nil)
			})
			t.Run("update_without_returning_id", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				cacheRequest(t, writer, updateValue, nil)
				checkStoredValue(t, db, 1, 20)
				checkCacheResult(t, reader, rowQuery, newRow, false, nil)
			})
			t.Run("delete", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				result, _ := cacheRequest(t, writer, del, nil)
				var count int
				if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM cache_items WHERE id = 1").Scan(&count); err != nil || count != 0 {
					t.Fatalf("delete left %d matching rows: %v", count, err)
				}
				t.Logf("deleted row count=%d, mutation result=%s", count, result)
				checkCacheResult(t, reader, rowQuery, `{"cache_items":[]}`, false, nil)
			})
			t.Run("excluded_table", func(t *testing.T) {
				db, reader, writer := setup(t, true)
				checkCacheResult(t, reader, rowQuery, oldRow, false, nil)
				checkCacheResult(t, reader, rowQuery, oldRow, false, nil)
				cacheRequest(t, writer, update, nil)
				checkStoredValue(t, db, 1, 20)
				checkCacheResult(t, reader, rowQuery, newRow, false, nil)
			})
			t.Run("transaction_commit_after_concurrent_fill", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				tx, err := db.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				cfg := &core.RequestConfig{Tx: tx}
				cacheRequest(t, writer, update, cfg)
				checkCacheResult(t, writer, rowQuery, newRow, false, cfg)
				time.Sleep(2 * time.Millisecond)
				got, hit := cacheRequest(t, reader, rowQuery, nil)
				if got != oldRow {
					t.Fatalf("uncommitted data escaped transaction: %s", got)
				}
				t.Logf("concurrent reader before commit: cache hit=%t", hit)
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				checkStoredValue(t, db, 1, 20)
				got, hit = cacheRequest(t, reader, rowQuery, nil)
				if got != newRow {
					t.Errorf("after commit: %s cache hit=%t, want %s", got, hit, newRow)
				}
			})
			t.Run("transaction_commit", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				tx, err := db.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				err = core.RunCacheTransaction(t.Context(), tx, func(ctx context.Context) error {
					cacheRequestContext(t, ctx, writer, update, &core.RequestConfig{Tx: tx})
					checkCacheResult(t, writer, rowQuery, newRow, false, &core.RequestConfig{Tx: tx})
					checkCacheResult(t, reader, rowQuery, oldRow, true, nil)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}

				checkStoredValue(t, db, 1, 20)
				checkCacheResult(t, reader, rowQuery, newRow, false, nil)
				checkCacheResult(t, reader, rowQuery, newRow, true, nil)
			})
			t.Run("transaction_rollback", func(t *testing.T) {
				db, reader, writer := setup(t, false)
				warmCache(t, reader, rowQuery, oldRow)
				tx, err := db.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				discard := errors.New("discard transaction")
				err = core.RunCacheTransaction(t.Context(), tx, func(ctx context.Context) error {
					cacheRequestContext(t, ctx, writer, update, &core.RequestConfig{Tx: tx})
					return discard
				})
				if !errors.Is(err, discard) {
					t.Fatal(err)
				}
				got, hit := cacheRequest(t, reader, rowQuery, nil)
				if got != oldRow {
					t.Errorf("after rollback: %s cache hit=%t, want %s", got, hit, oldRow)
				}
				if !hit {
					t.Error("rollback evicted a committed cache entry")
				}
			})
		})
	}
}

func TestRedisCacheSurvivesMissedInvalidation(t *testing.T) {
	control := startRedisUnixForTest(t)
	endpoint := "unix://" + control.Options().Addr
	conf := CachingConfig{TTL: 120}
	makeCache := func() *RedisCache {
		t.Helper()
		c, err := NewRedisCache(endpoint, conf)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	db := cacheContractDB(t, testStoreServer{kind: "sqlite"}, "cache")
	reader := newCacheContractEngine(t, "sqlite", db, makeCache())
	writer := newCacheContractEngine(t, "sqlite", db, makeCache())
	warmCache(t, reader, rowQuery, oldRow)
	if err := control.Do(t.Context(), "CLIENT", "PAUSE", 1800, "ALL").Err(); err != nil {
		t.Fatal(err)
	}
	cacheRequest(t, writer, update, nil)
	var value int
	if err := db.QueryRowContext(t.Context(), "SELECT value FROM cache_items WHERE id = 1").Scan(&value); err != nil || value != 20 {
		t.Fatalf("database value=%d: %v", value, err)
	}
	time.Sleep(1950 * time.Millisecond)
	// Also check a healthy reader replica after recovery, which can immediately see old keys
	// if invalidation failed while the writer's Redis connection was unavailable.
	healthy := newCacheContractEngine(t, "sqlite", db, makeCache())
	got, hit := cacheRequest(t, healthy, rowQuery, nil)
	if got != newRow {
		t.Errorf("committed value=%d, recovered cache returned %s cache hit=%t", value, got, hit)
	}
}

func TestPostInvalidationStaleFill(t *testing.T) {
	endpoint := "unix://" + startRedisUnixForTest(t).Options().Addr
	conf := CachingConfig{TTL: 120}
	for _, name := range []string{"memory", "redis"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DEEPORG_TASK_QUEUE", t.Name())
			var c core.ResponseCacheProvider
			if name == "memory" {
				cache, err := NewMemoryCache(conf, 128)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cache.Close() })
				c = cache
			} else {
				cache, err := NewRedisCache(endpoint, conf)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cache.Close() })
				c = cache
			}
			ctx := t.Context()
			refs := []core.RowRef{core.DBRowRef("default", "cache_items", "1")}
			oldRead := time.Now().Add(-time.Second)
			if err := c.InvalidateRows(ctx, refs); err != nil {
				t.Fatal(err)
			}
			if err := c.Set(ctx, "old-read", []byte("old"), refs, oldRead); err != nil {
				t.Fatal(err)
			}
			if value, _, ok := c.Get(ctx, "old-read"); ok {
				t.Errorf("stale pre-invalidation read reinserted %q", value)
			}
			staleStores := 0
			for i := range 100 {
				key := fmt.Sprintf("same-millisecond-%d", i)
				oldRead = time.Now()
				if err := c.InvalidateRows(ctx, refs); err != nil {
					t.Fatal(err)
				}
				if err := c.Set(ctx, key, []byte("old"), refs, oldRead); err != nil {
					t.Fatal(err)
				}
				if _, _, ok := c.Get(ctx, key); ok {
					staleStores++
				}
			}
			if staleStores != 0 {
				t.Errorf("%d/100 pre-invalidation reads were stored after the invalidation", staleStores)
			}
		})
	}
}

func TestRedisDependencySurvivesShorterEntry(t *testing.T) {
	endpoint := "unix://" + startRedisUnixForTest(t).Options().Addr
	cache, err := NewRedisCache(endpoint, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	ctx := t.Context()
	refs := []core.RowRef{core.DBRowRef("app", "items", "1")}
	if err := cache.Set(ctx, "long", []byte("long lived"), refs, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := cache.SetWithOptions(ctx, "short", []byte("short lived"), refs, time.Now(), core.CacheEntryOptions{HardTTL: time.Second}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, _, found := cache.Get(ctx, "short"); found {
		t.Fatal("short-lived response is still cached")
	}
	if _, _, found := cache.Get(ctx, "long"); !found {
		t.Fatal("long-lived response should still be cached")
	}
	if err := cache.InvalidateRows(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if _, _, found := cache.Get(ctx, "long"); found {
		t.Error("short-lived entry expired the shared dependency index for a long-lived entry")
	}
}

func TestRedisCacheDoesNotReviveAnEntryAfterDependencyLoss(t *testing.T) {
	control := startRedisUnixForTest(t)
	cache, err := NewRedisCache("unix://"+control.Options().Addr, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	ctx := t.Context()
	ref := core.DBTableRef("app", "items")
	refs := []core.RowRef{ref}
	slowRead := time.Now()
	if err := cache.Set(ctx, "old", []byte("before"), refs, slowRead); err != nil {
		t.Fatal(err)
	}
	if err := cache.InvalidateRows(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if err := control.Del(ctx, cache.depModKey(ref)).Err(); err != nil {
		t.Fatal(err)
	}
	if err := cache.Set(ctx, "slow", []byte("before"), refs, slowRead); err != nil {
		t.Fatal(err)
	}
	if got, _, found := cache.Get(ctx, "slow"); found {
		t.Errorf("in-flight read revived stale data after dependency eviction: %q", got)
	}
	if err := cache.Set(ctx, "fresh", []byte("after"), refs, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _, found := cache.Get(ctx, "fresh"); !found || string(got) != "after" {
		t.Fatalf("fresh value = %q, found=%t", got, found)
	}
	if got, _, found := cache.Get(ctx, "old"); found {
		t.Fatalf("revived an invalidated value %q", got)
	}
}

func TestWarmCacheWithBusyConnectionPool(t *testing.T) {
	db := cacheContractDB(t, testStoreServer{kind: "sqlite"}, "cache")
	cache, err := NewMemoryCache(CachingConfig{TTL: 120}, 128)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	reader := newCacheContractEngine(t, "sqlite", db, cache)
	db.SetMaxOpenConns(1)
	warmCache(t, reader, rowQuery, oldRow)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 100*time.Millisecond)
	defer cancel()
	res, err := reader.GraphQL(ctx, rowQuery, nil, nil)
	if err != nil || res == nil || !res.CacheHit() {
		t.Errorf("warm query with no available connection: result=%v error=%v", res != nil, err)
	}
}

func TestMultiSourceMutationInvalidatesEachCommit(t *testing.T) {
	for _, mode := range []string{"both_commit", "one_commits"} {
		t.Run(mode, func(t *testing.T) {
			app := cacheContractDB(t, testStoreServer{kind: "sqlite"}, "cache")
			other := cacheContractDB(t, testStoreServer{kind: "sqlite"}, "cache")
			if _, err := other.Exec("ALTER TABLE cache_items RENAME TO cache_orders"); err != nil {
				t.Fatal(err)
			}
			cache, err := NewMemoryCache(CachingConfig{TTL: 120}, 128)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cache.Close() })
			access := core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated}
			engine, err := core.NewGraphJin(&core.Config{
				CacheTrackingEnabled: true,
				Sources: []core.SourceConfig{
					{Name: "app", Kind: "database", Type: "sqlite", Default: true, Access: access},
					{Name: "other", Kind: "database", Type: "sqlite", Access: access},
				},
			}, app, core.OptionSetDatabases(map[string]*sql.DB{"app": app, "other": other}), core.OptionSetResponseCache(cache), core.OptionSetDBSchemaWatcherDisabled(true))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(engine.Close)
			const orders = `query Orders { cache_orders(where: {id: {eq: 1}}) { id value } }`
			const oldOrder = `{"cache_orders":[{"id":1,"value":10}]}`
			warmCache(t, engine, rowQuery, oldRow)
			warmCache(t, engine, orders, oldOrder)
			if mode == "both_commit" {
				cacheRequest(t, engine, `mutation { cache_items(id: 1, update: {value: 20}) { id } cache_orders(id: 1, update: {value: 20}) { id } }`, nil)
				checkCacheResult(t, engine, orders, `{"cache_orders":[{"id":1,"value":20}]}`, false, nil)
			} else {
				ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
				_, err := engine.GraphQL(ctx, `mutation { cache_items(id: 1, update: {value: 20}) { id } cache_orders(insert: {id: 1, value: 20}) { id } }`, nil, nil)
				if err == nil || !strings.Contains(err.Error(), "were applied") {
					t.Fatalf("expected partial commit, got %v", err)
				}
				if data, _ := cacheRequest(t, engine, orders, nil); data != oldOrder {
					t.Fatalf("failed branch changed: %s", data)
				}
			}
			var value int
			if err := app.QueryRow("SELECT value FROM cache_items WHERE id = 1").Scan(&value); err != nil || value != 20 {
				t.Fatalf("app value=%d err=%v", value, err)
			}
			checkCacheResult(t, engine, rowQuery, newRow, false, nil)
		})
	}
}

func TestWorkerDynamicQueriesBypassCache(t *testing.T) {
	server := startTestStoreServer(t)
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			db := cacheContractDB(t, server, "worker_"+backend)
			var cache ResponseCache
			var err error
			conf := CachingConfig{TTL: 120}
			if backend == "redis" {
				cache, err = NewRedisCache("unix://"+startRedisUnixForTest(t).Options().Addr, conf)
			} else {
				cache, err = NewMemoryCache(conf, 128)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cache.Close() })
			reader := newCacheContractEngine(t, server.kind, db, cache)
			runtime, err := gjagent.NewCoreRuntime(reader, gjagent.Config{})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
			warmCache(t, reader, rowQuery, oldRow)
			// Out-of-band change lets this exercise a warm cache independently of invalidation.
			crashExec(t, db, "UPDATE cache_items SET value = 20 WHERE id = 1")
			before := cache.Metrics().Snapshot()
			for range 2 {
				out, err := runtime.ExecuteGraphQL(ctx, map[string]any{"query": rowQuery})
				raw, _ := json.Marshal(out)
				if err != nil || !strings.Contains(string(raw), newRow) {
					t.Fatalf("worker got %s, err=%v", raw, err)
				}
			}
			after := cache.Metrics().Snapshot()
			if after["hits"] != before["hits"] || after["misses"] != before["misses"] || after["bytes_cached"] != before["bytes_cached"] {
				t.Fatalf("worker changed cache counters: before=%v after=%v", before, after)
			}
			checkCacheResult(t, reader, rowQuery, oldRow, true, nil)
			// Worker writes still run and invalidate warmed rows.
			const workerUpdate = `mutation { cache_items(id: 1, update: {value: 30}) { id value } }`
			out, err := runtime.ExecuteGraphQL(ctx, map[string]any{"query": workerUpdate})
			raw, _ := json.Marshal(out)
			if err != nil || !strings.Contains(string(raw), `"value":30`) {
				t.Fatalf("worker update got %s, err=%v", raw, err)
			}
			checkCacheResult(t, reader, rowQuery, `{"cache_items":[{"id":1,"value":30}]}`, false, nil)
		})
	}
}

func TestRedisInvalidationAdvancesPastAnotherReplicasClock(t *testing.T) {
	control := startRedisUnixForTest(t)
	cache, err := NewRedisCache("unix://"+control.Options().Addr, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	ref := core.DBTableRef("app", "items")
	key := cache.depModKey(ref)
	// A prior replica published a dependency version using its faster clock.
	ahead := fmt.Sprint(time.Now().Add(time.Minute).UnixNano())
	if err := control.Set(t.Context(), key, ahead, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if err := cache.InvalidateRows(t.Context(), []core.RowRef{ref}); err != nil {
		t.Fatal(err)
	}
	now, err := control.Get(t.Context(), key).Result()
	if err != nil || now == ahead {
		t.Fatalf("committed edit retained the previous dependency version: %q, %v", now, err)
	}
}

func TestCanceledRedisReadKeepsHealthyCacheAvailable(t *testing.T) {
	endpoint := "unix://" + startRedisUnixForTest(t).Options().Addr
	cache, err := NewRedisCache(endpoint, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	if err := cache.Set(t.Context(), "entry", []byte("current"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cache.Get(canceled, "entry")
	if data, _, ok := cache.Get(t.Context(), "entry"); !ok || string(data) != "current" {
		t.Fatal("one canceled request disabled the healthy cache for other readers")
	}
}

func TestRedisReadDeadlineKeepsHealthyCacheAvailable(t *testing.T) {
	control := startRedisUnixForTest(t)
	cache, err := NewRedisCache("unix://"+control.Options().Addr, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	if err := cache.Set(t.Context(), "entry", []byte("current"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Expire the socket deadline during a real GET, after the connection
	// has been established. A canceled context before dispatch is different.
	if err := control.Do(t.Context(), "CLIENT", "PAUSE", 300, "ALL").Err(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, _, hit := cache.Get(ctx, "entry"); hit {
		t.Fatal("paused Redis served a cache hit past the deadline")
	}
	// Wait for the server to resume without sleeping through a retry interval.
	if err := control.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	if data, _, ok := cache.Get(t.Context(), "entry"); !ok || string(data) != "current" {
		t.Fatalf("one read deadline disabled the cache after recovery, available=%t", cache.isAvailable())
	}
}

func TestRedisCacheAllowsTimeForInitialConnection(t *testing.T) {
	server := startRedisUnixForTest(t)
	// A live server can be briefly busy while the process starts. Handshake
	// and dependency initialization have a separate budget from cache hits.
	if err := server.Do(t.Context(), "CLIENT", "PAUSE", 200, "ALL").Err(); err != nil {
		t.Fatal(err)
	}
	cache, err := NewRedisCache("unix://"+server.Options().Addr, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
}

func TestRedisDirectFillAfterAnotherReplicaInvalidates(t *testing.T) {
	url := "unix://" + startRedisUnixForTest(t).Options().Addr
	open := func() *RedisCache {
		t.Helper()
		c, err := NewRedisCache(url, CachingConfig{TTL: 120})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	reader, writer := open(), open()
	ctx := t.Context()
	refs := []core.RowRef{core.DBTableRef("app", "items")}
	oldRead := time.Now()
	if err := writer.InvalidateRows(ctx, refs); err != nil {
		t.Fatal(err)
	}
	// The first attempt observes the new marker. Retrying that same old
	// source result must still miss after the reader has learned the marker.
	for range 2 {
		if err := reader.Set(ctx, "row", []byte("old"), refs, oldRead); err != nil {
			t.Fatal(err)
		}
		if _, _, found := reader.Get(ctx, "row"); found {
			t.Fatal("cached a read from before the other replica's commit")
		}
	}
	if err := reader.Set(ctx, "row", []byte("fresh"), refs, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _, found := reader.Get(ctx, "row"); !found || string(got) != "fresh" {
		t.Fatalf("expected a fresh fill, got %q, hit=%t", got, found)
	}
}

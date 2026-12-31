package serv

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"go.opentelemetry.io/otel"
)

func TestCacheMutationEventReplay(t *testing.T) {
	server := startTestStoreServer(t)
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			db := cacheContractDB(t, server, "events_"+backend)
			ddl, err := core.MutationEventDDL(server.kind)
			if err != nil {
				t.Fatal(err)
			}
			crashExec(t, db, ddl...)
			const name = "default"
			newReader := func(cache ResponseCache) *graphjinService {
				cfg := &Config{Core: core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{
					Name: name, Kind: "database", Type: server.kind, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"},
				}}}}
				cfg.DataDir = t.TempDir()
				cfg.Caching.MutationEventSources = []string{name}
				if err := cfg.Core.NormalizeSources(); err != nil {
					t.Fatal(err)
				}
				s := seedRuntime(&graphjinService{cache: cache, fs: &fixtureAssets{}, tracer: otel.Tracer("test")}, runtimeSnapshot{conf: cfg, dbs: map[string]*sql.DB{name: db}})
				engine, err := core.NewGraphJin(&cfg.Core, db, s.buildCoreOptions()...)
				if err != nil {
					t.Fatal(err)
				}
				s.setGJ(engine)
				t.Cleanup(engine.Close)
				return s
			}
			var cache ResponseCache
			conf := CachingConfig{TTL: 120}
			if backend == "memory" {
				cache, err = NewMemoryCache(conf, 128)
			} else {
				cache, err = NewRedisCache("unix://"+startRedisUnixForTest(t).Options().Addr, conf)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cache.Close() })
			s := newReader(cache)
			writer := newReader(nil)
			warmCache(t, s.gj(), rowQuery, oldRow)
			// The independent writer commits while the consumer is down.
			cacheRequest(t, writer.gj(), update, nil)
			checkCacheResult(t, s.gj(), rowQuery, oldRow, true, nil)
			var cursor mutationEventCursor
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := s.replayMutationEvents(canceled, name, &cursor); err == nil || cursor.position != 0 {
				t.Fatalf("canceled replay advanced: %v %v", cursor, err)
			}
			if n, err := s.replayMutationEvents(t.Context(), name, &cursor); err != nil || n != 1 {
				t.Fatalf("replay: %d %v", n, err)
			}
			warmCache(t, s.gj(), rowQuery, newRow)
			if backend == "redis" {
				// A newly started reader resumes the shared checkpoint.
				s = newReader(cache)
				cursor = mutationEventCursor{}
			}
			if n, err := s.replayMutationEvents(t.Context(), name, &cursor); err != nil || n != 0 {
				t.Fatalf("duplicate replay: %d %v", n, err)
			}
			checkCacheResult(t, s.gj(), rowQuery, newRow, true, nil)

			// Let the live worker repair another missed write, then verify
			// service shutdown can drain it before releasing the engine.
			cacheRequest(t, writer.gj(), del, nil)
			s.startMutationEventReplay()
			defer func() { s.closeFn(); s.revisionConsumerWG.Wait() }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				result, _ := cacheRequest(t, s.gj(), rowQuery, nil)
				if result == `{"cache_items":[]}` {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("event reader did not refresh cached row: %s", result)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

func TestMutationEventSourceConfig(t *testing.T) {
	conf, err := NewConfig(`
sources:
  - name: app
    kind: database
    type: sqlite
    path: app.db
caching:
  mutation_event_sources: [app]
`, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateServiceSources(conf); err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{{"app", "app"}, {"unknown"}} {
		conf.Caching.MutationEventSources = names
		if err := validateServiceSources(conf); err == nil {
			t.Errorf("accepted invalid event sources: %v", names)
		}
	}
}

package serv

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

func TestStoredConfigDataCache(t *testing.T) {
	server := startTestStoreServer(t)
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			conf := CachingConfig{TTL: 120, FreshTTL: 60}
			var cache ResponseCache
			var err error
			if backend == "redis" {
				cache, err = NewRedisCache("unix://"+startRedisUnixForTest(t).Options().Addr, conf)
			} else {
				cache, err = NewMemoryCache(conf, 64)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cache.Close() })
			name := "cache_config_" + backend
			if server.kind == "sqlite" {
				name = filepath.Join(t.TempDir(), name)
			}
			db := server.create(t, name)
			store, err := initSQLAuthStore(ctx, db, server.kind, defaultStoreSchema, name)
			if err != nil {
				t.Fatal(err)
			}
			store.configCache = newStoredConfigCache(cache, name, store.schema)
			const first = `sources:
  - name: first_source
    kind: database
    type: sqlite
    path: /tmp/config-cache-value.sqlite
    access:
      read: account
      grants:
        - role: analysts
          tables: [{name: orders}]
roles: [{name: analysts}]
`
			const second = "sources: []\n"
			const third = "sources: [{name: from_cli, kind: database, type: sqlite}]\n"
			write := func(dst *sqlAuthStore, doc, previous, expected string) {
				t.Helper()
				if got, err := writeStoredConfigIfVersion(ctx, dst, testSealKey, doc, previous); err != nil || got != expected {
					t.Fatalf("write version %s: got %s, error %v", expected, got, err)
				}
			}
			read := func(ctx context.Context, doc, expected string) {
				t.Helper()
				if got, version, err := readStoredConfigWithVersion(ctx, store, testSealKey); err != nil || version != expected || !sameStoredSettings(doc, got) {
					t.Fatalf("read version %s: got %s, error %v", expected, version, err)
				}
			}
			currentRow := func() *authStoreRow {
				t.Helper()
				row, err := store.get(ctx, storedConfigKind, storedConfigID)
				if row == nil || err != nil {
					t.Fatalf("read current row: %v", err)
				}
				return row
			}
			write(store, first, storedConfigNoVersion, "0")
			read(ctx, first, "0")
			firstRow := currentRow()
			key := store.configCache.key(firstRow)
			firstSealed, _, found := cache.Get(ctx, key)
			if !found || bytes.Contains(firstSealed, []byte("config-cache-value.sqlite")) {
				t.Fatal("expected a sealed snapshot in the data cache")
			}
			before := cache.Metrics().Snapshot()["hits"]
			read(ctx, first, "0")
			if got := cache.Metrics().Snapshot()["hits"]; got != before+1 {
				t.Fatal("repeated config load did not hit the data cache")
			}
			if _, _, err := readStoredConfigWithVersion(ctx, store, "different seal key"); err == nil {
				t.Fatal("a wrong key could read the warm config")
			}
			before = cache.Metrics().Snapshot()["hits"]
			read(core.WithoutDataCache(ctx), first, "0")
			if got := cache.Metrics().Snapshot()["hits"]; got != before {
				t.Fatal("uncached read used the data cache")
			}
			if _, err := writeStoredConfigIfVersion(ctx, store, testSealKey, second, "999"); !errors.Is(err, ErrStoredConfigChanged) {
				t.Fatalf("stale compare-and-swap: %v", err)
			}
			if _, _, found := cache.Get(ctx, key); !found {
				t.Fatal("rejected config write invalidated a committed snapshot")
			}
			replacement, err := prepareStoredConfig(ctx, store, testSealKey, second, nil)
			if err != nil {
				t.Fatal(err)
			}
			abort := errors.New("stop before config commit")
			_, err = commitCompilerConfig(ctx, store, replacement, func(writer *sqlAuthStore) (string, error) {
				if _, err := writeConfigCAS(ctx, writer, replacement, "0"); err != nil {
					return "", err
				}
				return "", abort
			})
			if !errors.Is(err, abort) {
				t.Fatalf("rolled-back write: %v", err)
			}
			original, err := sealStoredConfig(testSealKey, "original-key")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.upsert(ctx, storedSecretKind, StoredModelKey, &storedConfigRecord{Sealed: original}, time.Time{}); err != nil {
				t.Fatal(err)
			}
			replacement, err = prepareConfigWrite(ctx, store, testSealKey, third)
			if err != nil {
				t.Fatal(err)
			}
			replacement.sealedModelKey, err = sealStoredConfig(testSealKey, "replacement-key")
			if err != nil {
				t.Fatal(err)
			}
			// Force a source insert to fail after the settings and key writes.
			replacement.sources = append(replacement.sources, replacement.sources[0])
			if _, err := commitStoredConfig(ctx, store, replacement, "0"); err == nil || errors.Is(err, ErrStoredConfigChanged) {
				t.Fatalf("expected source insert to abort model rotation, got %v", err)
			}
			if key, err := readStoredSecret(ctx, store, testSealKey, StoredModelKey); key != "original-key" || err != nil {
				t.Fatalf("model key changed during a rolled-back config update: %v", err)
			}
			if _, _, found := cache.Get(ctx, key); !found {
				t.Fatal("rolled-back config write invalidated a committed snapshot")
			}
			read(core.WithoutDataCache(ctx), first, "0")
			if err := cache.Set(ctx, key, []byte("damaged cache data"), store.configCache.refs, time.Now()); err != nil {
				t.Fatal(err)
			}
			read(ctx, first, "0")
			write(store, second, "0", "1")
			if _, _, found := cache.Get(ctx, key); found {
				t.Fatal("committed config write left a warm snapshot")
			}
			read(ctx, second, "1")
			secondKey := store.configCache.key(currentRow())
			if err := cache.Set(ctx, secondKey, firstSealed, store.configCache.refs, time.Now()); err != nil {
				t.Fatal(err)
			}
			read(ctx, second, "1")
			cli := newSQLAuthStore(server.open(t, server.dsn(name, false)), store.dbType, store.schema)
			write(cli, third, "1", "2")
			if _, _, found := cache.Get(ctx, secondKey); !found {
				t.Fatal("fixture requires an old snapshot after a write without a cache connection")
			}
			read(ctx, third, "2")
			thirdRow := *currentRow()
			thirdRow.version = firstRow.version
			if key == store.configCache.key(&thirdRow) {
				t.Fatal("restored revision number could select another record's snapshot")
			}
			before = cache.Metrics().Snapshot()["hits"]
			if got, err := storedConfigVersion(ctx, store); got != "2" || err != nil {
				t.Fatalf("live config revision = %s: %v", got, err)
			}
			if got := cache.Metrics().Snapshot()["hits"]; got != before {
				t.Fatal("version check used the data cache")
			}
		})
	}
}

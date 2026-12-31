package serv

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func TestInstallationConfigHistory(t *testing.T) {
	server := startTestStoreServer(t)
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			name := "config_history_" + backend
			if server.kind == "sqlite" {
				name = filepath.Join(t.TempDir(), name)
			}
			db := server.create(t, name)
			ctx := context.WithValue(t.Context(), core.UserIDKey, int64(42))
			const schema = defaultStoreSchema
			const oldDoc = `sources:
  - name: shop
    kind: database
    type: postgres
    host: old.example
    password: retired-password
    access:
      read: account
      grants:
        - role: auditor
          tables: [{name: orders, filter: '{ amount: { gt: 0 } }'}]
roles:
  - name: auditor
`
			const newDoc = `sources:
  - name: shop
    kind: database
    type: postgres
    host: new.example
    password: current-password
roles: []
`
			seedLegacyConfig(t, db, server.kind, oldDoc)
			var st *sqlAuthStore
			for range 2 {
				var err error
				st, err = initSQLAuthStore(ctx, db, server.kind, schema, "test")
				if err != nil {
					t.Fatal(err)
				}
			}
			conf := CachingConfig{TTL: 120}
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
			st.configCache = newStoredConfigCache(cache, name, schema)

			read := func(ctx context.Context, want string) string {
				t.Helper()
				doc, revision, err := readStoredConfigWithVersion(ctx, st, testSealKey)
				if revision != want || err != nil {
					t.Fatalf("read revision %q, want %q: %v", revision, want, err)
				}
				return doc
			}
			cacheKey := func() string {
				t.Helper()
				row, err := st.get(ctx, storedConfigKind, storedConfigID)
				if err != nil || row == nil {
					t.Fatalf("read config row: %v", err)
				}
				return st.configCache.key(row)
			}
			archive := func(revision int64) string {
				t.Helper()
				var snapshot string
				if err := st.statement(configRevisionSnapshot).Row(ctx, db, revision).Scan(&snapshot); err != nil {
					t.Fatal(err)
				}
				return snapshot
			}
			assertCredential := func(doc, want string) {
				t.Helper()
				settings, err := parseStoredConfig(doc)
				if err != nil {
					t.Fatal(err)
				}
				source := settings["sources"].([]any)[0].(map[string]any)
				ref := source["password"].(string)
				if !isSecretRef(ref) {
					t.Fatal("the stored document exposed a source credential")
				}
				credentials, err := storedCredentials(ctx, st)
				if err != nil || len(credentials) != 1 {
					t.Fatalf("expected exactly one current credential: %v", err)
				}
				path := []string{"password"}
				value, err := resolveSourceCredential(credentials, testSealKey, sourceCredentialScope(source, path), path, ref)
				if err != nil || value != want {
					t.Fatalf("could not recover the expected source credential: %v", err)
				}
			}
			legacy := read(ctx, "0")
			assertCredential(legacy, "retired-password")
			oldModelKey, err := sealStoredConfig(testSealKey, "old-model-key")
			if err != nil {
				t.Fatal(err)
			}
			if err := st.upsert(ctx, storedSecretKind, StoredModelKey, &storedConfigRecord{Sealed: oldModelKey}, time.Time{}); err != nil {
				t.Fatal(err)
			}
			assertModelKey := func(want string) {
				t.Helper()
				key, err := readStoredSecret(ctx, st, testSealKey, StoredModelKey)
				if err != nil || key != want {
					t.Fatalf("could not restore the expected model key: %v", err)
				}
			}
			if history, err := st.configHistory(ctx, ""); err != nil || history.CurrentRevision != "0" || len(history.Revisions) != 0 {
				t.Fatalf("legacy history: %+v, %v", history, err)
			}
			change, err := prepareConfigWrite(ctx, st, testSealKey, newDoc)
			if err != nil {
				t.Fatal(err)
			}
			change.sealedModelKey, err = sealStoredConfig(testSealKey, "new-model-key")
			if err != nil {
				t.Fatal(err)
			}
			if v, err := commitStoredConfig(ctx, st, testSealKey, change, "0", nil); v != "1" || err != nil {
				t.Fatalf("first audited write: %s, %v", v, err)
			}
			assertModelKey("new-model-key")
			current := read(ctx, "1")
			assertCredential(current, "current-password")
			key := cacheKey()
			if _, _, found := cache.Get(ctx, key); !found {
				t.Fatal("current revision should be cached")
			}
			if history, err := st.configHistory(ctx, "1"); err != nil || len(history.Revisions) != 1 || history.Revisions[0].Operation != "baseline" || history.Revisions[0].Revision != "0" || history.Revisions[0].Actor != "" {
				t.Fatalf("upgraded baseline: %+v, %v", history, err)
			}
			sealed := archive(0)
			if bytes.Contains([]byte(sealed), []byte("retired-password")) || bytes.Contains([]byte(sealed), []byte("old.example")) {
				t.Fatal("the audit snapshot was stored in plaintext")
			}
			if _, err := openStoredConfig(configSnapshotKey(testSealKey, 1), sealed); err == nil {
				t.Fatal("a snapshot could impersonate another revision")
			}
			if _, err := st.undoConfig(ctx, "incorrect key", "0", "1", nil); err == nil {
				t.Fatal("undo opened history with an incorrect key")
			}
			refused := errors.New("invalid under the current startup settings")
			if _, err := st.undoConfig(ctx, testSealKey, "0", "1", func(string) error { return refused }); !errors.Is(err, refused) {
				t.Fatalf("undo bypassed startup validation: %v", err)
			}

			// Block the append after the aggregate write and verify the whole
			// transaction rolls back, including normalized sources and permissions.
			if _, err := st.statement(configRevisionInsert).Exec(ctx, db, int64(2), nil, nil, "fixture", "", int64(0), sealed); err != nil {
				t.Fatal(err)
			}
			if _, err := st.undoConfig(ctx, testSealKey, "0", "1", nil); err == nil || errors.Is(err, ErrStoredConfigChanged) {
				t.Fatalf("undo ignored its failed history append: %v", err)
			}
			if _, _, found := cache.Get(ctx, key); !found {
				t.Fatal("the rolled-back write invalidated the cache")
			}
			if got := read(core.WithoutDataCache(ctx), "1"); !sameStoredSettings(got, current) {
				t.Fatalf("a failed audit changed the live document: %s", got)
			}
			assertModelKey("new-model-key")
			remove := testRows(t, gql.Rows(configRevisionCols).Where(gql.Match(configRevisionCols.Revision, "eq", gql.Param("v1"))).Delete())
			if _, err := st.statement(remove).Exec(ctx, db, int64(2)); err != nil {
				t.Fatal(err)
			}
			if v, err := st.undoConfig(ctx, testSealKey, "0", "1", nil); v != "2" || err != nil {
				t.Fatalf("undo: %s, %v", v, err)
			}
			if _, _, found := cache.Get(ctx, key); found {
				t.Fatal("committed undo left the old config in cache")
			}
			restored := read(ctx, "2")
			if !sameStoredSettings(restored, legacy) {
				t.Fatalf("undo did not restore the complete legacy document: %s", restored)
			}
			assertCredential(restored, "retired-password")
			assertModelKey("old-model-key")
			if _, err := st.undoConfig(ctx, testSealKey, "0", "1", nil); !errors.Is(err, ErrStoredConfigChanged) {
				t.Fatalf("stale undo: %v", err)
			}
			if history, err := st.configHistory(ctx, ""); err != nil || len(history.Revisions) != 3 || history.Revisions[0].Operation != "undo" ||
				history.Revisions[0].Actor != "42" || history.Revisions[0].Restored != "0" || history.Revisions[0].Previous != "1" {
				t.Fatalf("undo audit history: %+v, %v", history, err)
			}

			other := newSQLAuthStore(server.open(t, server.dsn(name, false)), server.kind, schema)
			start, results := make(chan struct{}), make(chan error, 2)
			go func() {
				<-start
				_, err := other.undoConfig(ctx, testSealKey, "1", "2", nil)
				results <- err
			}()
			go func() {
				<-start
				_, err := writeStoredConfigIfVersion(ctx, st, testSealKey, "sources: []\n", "2")
				results <- err
			}()
			close(start)
			first, second := <-results, <-results
			if !(first == nil && errors.Is(second, ErrStoredConfigChanged) || second == nil && errors.Is(first, ErrStoredConfigChanged)) {
				t.Fatalf("concurrent apply and undo: %v, %v", first, second)
			}
			history, err := st.configHistory(ctx, "")
			if err != nil || history.CurrentRevision != "3" || len(history.Revisions) != 4 || history.Revisions[0].Previous != "2" {
				t.Fatalf("concurrent audit history: %+v, %v", history, err)
			}
			want := "sources: []\n"
			if history.Revisions[0].Operation == "undo" {
				want = current
				assertModelKey("new-model-key")
			} else {
				assertModelKey("old-model-key")
			}
			if got := read(ctx, "3"); !sameStoredSettings(got, want) {
				t.Fatalf("writer on a second connection left a stale snapshot: %s", got)
			}
		})
	}
}

func seedLegacyConfig(t *testing.T, db *sql.DB, kind, doc string) {
	t.Helper()
	ctx := t.Context()
	const schema = defaultStoreSchema
	if err := migrateStore(ctx, db, kind, schema, "auth"); err != nil {
		t.Fatal(err)
	}
	tables, err := storeschema.Group("config")
	if err != nil {
		t.Fatal(err)
	}
	m := ddl.Migrate(db, kind).Schema(schema).AdditiveOnly()
	for _, table := range tables {
		info, err := table.Describe()
		if err != nil {
			t.Fatal(err)
		}
		if info.Name != configRevisionCols.TableName() {
			m = m.Tables(table)
		}
	}
	if err := m.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	st := newSQLAuthStore(db, kind, schema)
	record, err := prepareStoredConfig(ctx, st, testSealKey, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
		st.tx = tx
		if err := st.upsert(ctx, storedConfigKind, storedConfigID, record, time.Time{}); err != nil {
			return err
		}
		if err := persistStoredSources(ctx, tx, st, record.sources); err != nil {
			return err
		}
		return persistCompilerRules(ctx, tx, st, record.roles)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConfigUndoRestoresMissingModelKey(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	st, err := initSQLAuthStore(ctx, db, "sqlite", defaultStoreSchema, "test")
	if err != nil {
		t.Fatal(err)
	}
	const doc = "sources: []\n"
	if _, err := writeStoredConfigIfVersion(ctx, st, testSealKey, doc, storedConfigNoVersion); err != nil {
		t.Fatal(err)
	}
	rec, err := prepareConfigWrite(ctx, st, testSealKey, doc)
	if err != nil {
		t.Fatal(err)
	}
	rec.sealedModelKey, err = sealStoredConfig(testSealKey, "new-model-key")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := commitStoredConfig(ctx, st, testSealKey, rec, "0", nil); v != "1" || err != nil {
		t.Fatalf("set model key: %s, %v", v, err)
	}
	if v, err := st.undoConfig(ctx, testSealKey, "0", "1", nil); v != "2" || err != nil {
		t.Fatalf("restore config: %s, %v", v, err)
	}
	if value, err := readStoredSecret(ctx, st, testSealKey, StoredModelKey); err != nil || value != "" {
		t.Fatalf("restoring the earlier config did not remove the later model key: %v", err)
	}
}

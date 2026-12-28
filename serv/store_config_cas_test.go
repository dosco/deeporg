package serv

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestInstallationStoreMigrations runs this on each backend after an upgrade.
func testStoreConfigRevisions(t *testing.T, st *sqlAuthStore) {
	ctx := t.Context()
	checkVersion := func(want string) {
		t.Helper()
		if got, err := storedConfigVersion(ctx, st); err != nil || got != want {
			t.Fatalf("poll got %q, want %q, err=%v", got, want, err)
		}
	}
	checkConfig := func(doc, version string) {
		t.Helper()
		checkVersion(version)
		got, v, err := readStoredConfigWithVersion(ctx, st, testSealKey)
		if err != nil || v != version || !sameStoredSettings(doc, got) {
			t.Fatalf("failed to reconstruct revision %s, got version %s, err=%v", version, v, err)
		}
	}
	// The declared source and table order differs from alphabetical order.
	const populated = `
sources:
  - name: sales
    kind: database
    type: sqlite
    access:
      read: account
      grants:
        - role: analysts
          tables: [{name: orders}, {name: customers}]
  - name: inventory
    kind: database
    type: sqlite
roles: [{name: analysts}]
`
	const empty = "sources: []\n"
	checkVersion(storedConfigNoVersion)
	if _, err := writeStoredConfigIfVersion(ctx, st, testSealKey, populated, storedConfigNoVersion); err != nil {
		t.Fatal(err)
	}
	checkConfig(populated, "0")
	if _, err := writeStoredConfigIfVersion(ctx, st, testSealKey, empty, "0"); err != nil {
		t.Fatal(err)
	}
	checkConfig(empty, "1")
	// An empty current revision must still reject both reads of the old revision.
	if _, err := loadStoredSources(ctx, st, testSealKey, 0, 0); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("stale sources: %v", err)
	}
	if _, err := hydrateCompilerRoles(ctx, st, testSealKey, "{}", 0, 0, nil, false); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("stale rules: %v", err)
	}
	if err := writeStoredConfig(ctx, st, testSealKey, populated); err != nil {
		t.Fatal(err)
	}
	checkConfig(populated, "2")
}

func TestWriteStoredConfigIfVersionChecksAndReturnsVersions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")

	ver, err := StoredConfigVersion(ctx, path)
	if err != nil {
		t.Fatalf("initial version: %v", err)
	}
	if ver != storedConfigNoVersion {
		t.Fatalf("initial version = %q, want %q", ver, storedConfigNoVersion)
	}

	const firstDoc = "sources:\n  - name: shop\n    kind: database\n    type: sqlite\n"
	ver0, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, firstDoc, ver)
	if err != nil {
		t.Fatalf("initial versioned write: %v", err)
	}
	if ver0 != "0" {
		t.Fatalf("first version = %q, want 0", ver0)
	}

	// Empty or "none" fails once a document exists; the stored document stays intact.
	for _, stale := range []string{"", storedConfigNoVersion, "1"} {
		if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "sources: []\n", stale); !errors.Is(err, ErrStoredConfigChanged) {
			t.Fatalf("write with expected=%q got err=%v, want ErrStoredConfigChanged", stale, err)
		}
	}
	// A value that is not a version is a caller mistake, not a lost race.
	if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "sources: []\n", "invalid"); err == nil || errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("write with expected=%q got err=%v, want a non-conflict error", "invalid", err)
	}

	const secondDoc = "sources:\n  - name: warehouse\n    kind: database\n    type: sqlite\n"
	ver1, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, secondDoc, ver0)
	if err != nil {
		t.Fatalf("matching update: %v", err)
	}
	if ver1 != "1" {
		t.Fatalf("updated version = %q, want 1", ver1)
	}
	if cur, err := StoredConfigVersion(ctx, path); err != nil || cur != ver1 {
		t.Fatalf("StoredConfigVersion = %q err=%v, want %q", cur, err, ver1)
	}

	// Writing with the superseded version is refused and preserves secondDoc.
	if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, firstDoc, ver0); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("stale write got err=%v, want ErrStoredConfigChanged", err)
	}
	if got, err := ReadStoredConfig(ctx, path, testSealKey); err != nil || !sameStoredSettings(got, secondDoc) {
		t.Fatalf("stored doc after rejected write = %q err=%v, want %q", got, err, secondDoc)
	}

	// Unconditional WriteStoredConfig still bumps the row version so versioned writers detect it.
	const thirdDoc = "sources:\n  - name: crm\n    kind: database\n    type: sqlite\n"
	if err := WriteStoredConfig(ctx, path, testSealKey, thirdDoc); err != nil {
		t.Fatalf("unconditional write: %v", err)
	}
	if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, secondDoc, ver1); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("versioned write after WriteStoredConfig got err=%v, want ErrStoredConfigChanged", err)
	}
}

func TestWriteStoredConfigIfVersionInitialEmptyStringAndValidation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")

	// Refused keys fail validation without creating or mutating any row.
	if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "mode: agentic\n", storedConfigNoVersion); err == nil || errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if ver, err := StoredConfigVersion(ctx, path); err != nil || ver != storedConfigNoVersion {
		t.Fatalf("version after invalid doc = %q err=%v, want %q", ver, err, storedConfigNoVersion)
	}

	// "" also works for initial creation and guards against a racing writer.
	ver, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "sources: []\n", "")
	if err != nil || ver != "0" {
		t.Fatalf("initial write with empty expected: ver=%q err=%v", ver, err)
	}
	if _, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "app_name: Late\n", ""); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("second write with empty expected got %v, want ErrStoredConfigChanged", err)
	}
}

func TestWriteStoredConfigIfVersionConcurrentFirstWriteOnlyOneWins(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")
	// Initialize schema cleanly before starting concurrent writers.
	if ver, err := StoredConfigVersion(ctx, path); err != nil || ver != storedConfigNoVersion {
		t.Fatalf("init store: ver=%q err=%v", ver, err)
	}

	const writers = 6
	var wins atomic.Int32
	var conflicts atomic.Int32
	var errs atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			doc := "app_name: Writer\n"
			if i%2 == 0 {
				doc = "sources: []\n"
			}
			_, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, doc, storedConfigNoVersion)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, ErrStoredConfigChanged):
				conflicts.Add(1)
			default:
				errs.Add(1)
				t.Errorf("writer %d unexpected err: %v", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if errs.Load() != 0 {
		t.Fatalf("unexpected errors: %d", errs.Load())
	}
	if wins.Load() != 1 || conflicts.Load() != writers-1 {
		t.Fatalf("wins=%d conflicts=%d, want wins=1 conflicts=%d", wins.Load(), conflicts.Load(), writers-1)
	}
}

func TestUpdateStoredConfigRetriesWhenAnotherWriterIntervenes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")
	st1, done1, err := openStoreSettings(ctx, path)
	if err != nil {
		t.Fatalf("open st1: %v", err)
	}
	defer done1()
	st2, done2, err := openStoreSettings(ctx, path)
	if err != nil {
		t.Fatalf("open st2: %v", err)
	}
	defer done2()

	v0, err := WriteStoredConfigIfVersion(ctx, path, testSealKey, "sources: []\n", storedConfigNoVersion)
	if err != nil || v0 != "0" {
		t.Fatalf("seed store: v=%q err=%v", v0, err)
	}

	var attempts int
	newVer, err := updateStoredConfig(ctx, st1, testSealKey, func(doc string) (string, error) {
		attempts++
		if attempts == 1 {
			// Simulate another server replica or `config import` committing while
			// st1 is preparing its update.
			intervened, err := storedConfigWithSource(doc, map[string]any{
				"name": "replica_db",
				"kind": "database",
				"type": "sqlite",
				"path": "/tmp/replica.db",
			})
			if err != nil {
				return "", err
			}
			if _, err := writeStoredConfigIfVersion(ctx, st2, testSealKey, intervened, v0); err != nil {
				return "", err
			}
		}
		return storedConfigWithModel(doc, "anthropic", "claude-sonnet-4-5")
	})
	if err != nil {
		t.Fatalf("updateStoredConfig: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (initial read + retry after conflict)", attempts)
	}
	if newVer != "2" {
		t.Fatalf("newVer = %q, want 2", newVer)
	}
	saved, err := ReadStoredConfig(ctx, path, testSealKey)
	if err != nil {
		t.Fatalf("ReadStoredConfig: %v", err)
	}
	if !strings.Contains(saved, "replica_db") || !strings.Contains(saved, "anthropic") {
		t.Fatalf("concurrent update lost one change:\n%s", saved)
	}
}

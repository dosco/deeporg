package serv

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testSealKey = "a sealing key for tests"

func TestStoredConfigRoundTripsThroughTheStoreFile(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "store.db")

	// A new store has no document and is created on first read.
	if doc, err := ReadStoredConfig(ctx, path, testSealKey); err != nil || doc != "" {
		t.Fatalf("new store: doc=%q err=%v", doc, err)
	}
	const doc = "sources:\n  - name: shop\n    kind: database\n    type: sqlite\n"
	if err := WriteStoredConfig(ctx, path, testSealKey, doc); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got, err := ReadStoredConfig(ctx, path, testSealKey); err != nil || !sameStoredSettings(got, doc) {
		t.Fatalf("read back: %q err=%v", got, err)
	}
	// Writing again replaces the document.
	if err := WriteStoredConfig(ctx, path, testSealKey, "sources: []\n"); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if got, _ := ReadStoredConfig(ctx, path, testSealKey); got != "sources: []\n" {
		t.Fatalf("after rewrite: %q", got)
	}

	// The document carries database passwords, so it is encrypted at rest:
	// the store file does not contain it, and another key cannot read it.
	const secret = "sources:\n  - name: shop\n    password: hunter2-in-the-store\n"
	if err := WriteStoredConfig(ctx, path, testSealKey, secret); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal"} {
		if raw, err := os.ReadFile(file); err == nil && strings.Contains(string(raw), "hunter2-in-the-store") {
			t.Fatalf("%s holds the stored configuration in the clear", filepath.Base(file))
		}
	}
	if _, err := ReadStoredConfig(ctx, path, "some other key"); err == nil || !strings.Contains(err.Error(), "different") {
		t.Fatalf("a different key read the stored configuration: %v", err)
	}
}

func TestStoredConfigRefusesSettingsThatBelongToTheStartConfig(t *testing.T) {
	for _, key := range append(storedConfigRefusedKeys, "Auth", "AUTH.jwt.secret", "Artifacts.source", "INHERITS") {
		doc := key + ": anything\n"
		if err := ValidateStoredConfig(doc); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("%s was accepted in a stored configuration: %v", key, err)
		}
		if err := WriteStoredConfig(context.Background(), filepath.Join(t.TempDir(), "store.db"), testSealKey, doc); err == nil {
			t.Fatalf("%s was written to the store", key)
		}
	}
	if err := ValidateStoredConfig("sources: []\nlog_format: json\n"); err != nil {
		t.Fatalf("an ordinary document was refused: %v", err)
	}
	if err := ValidateStoredConfig("not: [valid"); err == nil {
		t.Fatal("invalid YAML was accepted")
	}
}

// A document already in the store may predate a rule, or have been edited by
// hand. It must not be able to move the store or change how callers are
// identified, so those settings are dropped when it is loaded.
func TestMergeStoredConfigKeepsTheBaseForRefusedSettings(t *testing.T) {
	base := "mode: agentic\nauth:\n  type: jwt\nhost_port: 127.0.0.1:8080\nsources: []\n"
	doc := "mode: agentic\nauth:\n  type: none\nhost_port: 0.0.0.0:1\nartifacts:\n  source: elsewhere\nsources:\n  - name: shop\n    kind: database\n    type: sqlite\napp_name: Shop\n"
	merged, ignored, err := MergeStoredConfig(base, doc)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := strings.Join(ignored, ","); got != "artifacts,auth,host_port,mode" {
		t.Fatalf("ignored = %q", got)
	}
	settings, err := parseStoredConfig(merged)
	if err != nil {
		t.Fatal(err)
	}
	if settings["mode"] != "agentic" || settings["host_port"] != "127.0.0.1:8080" {
		t.Fatalf("a refused setting overrode the base: %v", settings)
	}
	if auth, _ := settings["auth"].(map[string]any); auth["type"] != "jwt" {
		t.Fatalf("auth was overridden: %v", settings["auth"])
	}
	if _, ok := settings["artifacts"]; ok {
		t.Fatal("artifacts was taken from the stored document")
	}
	if settings["app_name"] != "Shop" {
		t.Fatalf("an allowed setting was not applied: %v", settings["app_name"])
	}
	if sources, _ := settings["sources"].([]any); len(sources) != 1 {
		t.Fatalf("sources were not taken from the stored document: %v", settings["sources"])
	}
}

func TestDeriveStoreSecretSeparatesPurposes(t *testing.T) {
	session := DeriveStoreSecret("one secret key", "session")
	sealing := DeriveStoreSecret("one secret key", "sealing")
	if session == sealing {
		t.Fatal("two purposes got the same key")
	}
	if session != DeriveStoreSecret("one secret key", "session") {
		t.Fatal("the same key and purpose gave different results")
	}
	if session == DeriveStoreSecret("another secret key", "session") {
		t.Fatal("two secret keys gave the same session key")
	}
	if len(session) < 32 {
		t.Fatalf("derived key is too short: %d", len(session))
	}
}

// The relational store reconstructs exported YAML from typed records.
// Key order and whitespace are not part of the configuration.
func sameStoredSettings(a, b string) bool {
	left, leftErr := parseStoredConfig(a)
	right, rightErr := parseStoredConfig(b)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}

func TestRemoteInstallationStoreURL(t *testing.T) {
	for _, kind := range []string{"mysql", "mariadb"} {
		addr := kind + "://writer:p%40ss%3Aword@[::1]/installation"
		if !StoreIsRemote(addr) || storeDialect(addr) != kind {
			t.Fatal("misidentified store URL")
		}
		cfg, err := mysqlStoreConfig(addr)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TLSConfig != "true" || cfg.Addr != "[::1]:3306" || cfg.User != "writer" || cfg.Passwd != "p@ss:word" || cfg.DBName != "installation" || cfg.MultiStatements || cfg.ClientFoundRows {
			t.Fatal("wrong connection options")
		}
		if got := storeAddressForError(addr + "?tls=false"); got != "the "+kind+" store at [::1]/installation" {
			t.Error("unexpected address or credential disclosure")
		}
		for _, bad := range []string{addr + "?tls=skip-verify", addr + "?tls=false&tls=true", addr + "?multiStatements=true", addr + "/extra", kind + "://user:pass@localhost", kind + "://localhost/install"} {
			if _, err := mysqlStoreConfig(bad); err == nil {
				t.Fatal("accepted unsupported store URL")
			}
		}
	}
}

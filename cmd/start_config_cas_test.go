package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
	"gopkg.in/yaml.v3"
)

func TestImportStoredConfigChecksVersionAndReturnsNewVersion(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "store.db")
	sc := &startConfig{
		SecretKey: "test-secret-key-for-import-cas-checks",
		Store:     storePath,
	}
	assertStoredConfig := func(want string) {
		t.Helper()
		got, err := serv.ReadStoredConfig(ctx, storePath, sc.sealKey())
		if err != nil {
			t.Fatal(err)
		}
		var actual, expected map[string]any
		if err := yaml.Unmarshal([]byte(got), &actual); err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("stored config = %q, want %q", got, want)
		}
	}

	version, err := serv.StoredConfigVersion(ctx, storePath)
	if err != nil {
		t.Fatalf("initial version: %v", err)
	}
	const imported = "sources:\n  - name: shop\n    kind: database\n    type: sqlite\n    path: /tmp/shop.db\n"
	newVer, err := importStoredConfig(ctx, sc, imported, version)
	if err != nil {
		t.Fatalf("importStoredConfig: %v", err)
	}
	if newVer != "0" {
		t.Fatalf("newVer = %q, want 0", newVer)
	}

	// Neither an old provider layout nor a table without a source may
	// replace a working installation.
	for _, invalid := range []string{
		"database: {type: sqlite}",
		"tables: [{name: orders, database: shop}]",
		"roles: [{name: staff, tables: [{name: orders}]}]",
		"tables: [{name: orders}]",
		"sources: []\ntables: [{name: orders, source: missing}]",
	} {
		if _, err := importStoredConfig(ctx, sc, invalid, newVer); err == nil || errors.Is(err, serv.ErrStoredConfigChanged) {
			t.Fatalf("config %q should fail validation before writing, got %v", invalid, err)
		}
	}
	assertStoredConfig(imported)

	// Simulate another writer advancing the store after import read its version.
	const concurrent = "sources:\n  - name: concurrent\n    kind: database\n    type: sqlite\n    path: /tmp/concurrent.db\n"
	if _, err := serv.WriteStoredConfigIfVersion(ctx, storePath, sc.sealKey(), concurrent, newVer); err != nil {
		t.Fatalf("concurrent write: %v", err)
	}
	if _, err := importStoredConfig(ctx, sc, imported, newVer); !errors.Is(err, serv.ErrStoredConfigChanged) {
		t.Fatalf("stale import got err=%v, want ErrStoredConfigChanged", err)
	}
	assertStoredConfig(concurrent)
}

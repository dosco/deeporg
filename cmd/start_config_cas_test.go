package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
)

func TestImportStoredConfigChecksVersionAndReturnsNewVersion(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "store.db")
	sc := &startConfig{
		SecretKey: "test-secret-key-for-import-cas-checks",
		Store:     storePath,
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
	if got, err := serv.ReadStoredConfig(ctx, storePath, sc.sealKey()); err != nil || got != imported {
		t.Fatalf("invalid config replaced the source: %q (err=%v)", got, err)
	}

	// Simulate another writer advancing the store after import read its version.
	const concurrent = "sources:\n  - name: concurrent\n    kind: database\n    type: sqlite\n    path: /tmp/concurrent.db\n"
	if _, err := serv.WriteStoredConfigIfVersion(ctx, storePath, sc.sealKey(), concurrent, newVer); err != nil {
		t.Fatalf("concurrent write: %v", err)
	}
	if _, err := importStoredConfig(ctx, sc, imported, newVer); !errors.Is(err, serv.ErrStoredConfigChanged) {
		t.Fatalf("stale import got err=%v, want ErrStoredConfigChanged", err)
	}
	if got, err := serv.ReadStoredConfig(ctx, storePath, sc.sealKey()); err != nil || got != concurrent {
		t.Fatalf("concurrent write was overwritten: %q (err=%v)", got, err)
	}
}

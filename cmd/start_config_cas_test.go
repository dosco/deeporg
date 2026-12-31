package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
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

func TestConfigExportCarriesRevisionForGuardedApply(t *testing.T) {
	inEmptyDir(t)
	ctx := t.Context()
	sc, err := loadStartConfig()
	if err != nil {
		t.Fatal(err)
	}
	const original = "sources: [{name: original, kind: database, type: sqlite, path: /tmp/original.db}]\n"
	revision, err := importStoredConfig(ctx, sc, original, "none")
	if err != nil {
		t.Fatal(err)
	}
	run := func(input string, args ...string) (string, error) {
		cmd := configCmd()
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetErr(out)
		cmd.SetIn(strings.NewReader(input))
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(ctx)
		return out.String(), err
	}
	exported, err := run("", "export", "--with-revision")
	header, _, _ := strings.Cut(exported, "\n")
	base, ok := strings.CutPrefix(header, "# config_revision: ")
	if err != nil || !ok || base != revision || !strings.Contains(exported, "name: original") {
		t.Fatalf("versioned export %q: %v", exported, err)
	}
	if _, err := run("sources: []\n", "apply", "--expect", base); err != nil {
		t.Fatal(err)
	}
	if _, err := run(exported, "apply", "--expect", base); !errors.Is(err, serv.ErrStoredConfigChanged) {
		t.Fatalf("stale apply returned %v", err)
	}
}

func TestConfigHistoryAndUndoCommands(t *testing.T) {
	inEmptyDir(t)
	ctx := t.Context()
	sc, err := loadStartConfig()
	if err != nil {
		t.Fatal(err)
	}
	const original = "sources: [{name: original, kind: database, type: sqlite, path: /tmp/original.db}]\n"
	if _, err := importStoredConfig(ctx, sc, original, "none"); err != nil {
		t.Fatal(err)
	}
	run := func(input string, args ...string) (string, error) {
		cmd := configCmd()
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetErr(out)
		cmd.SetIn(strings.NewReader(input))
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(ctx)
		return out.String(), err
	}
	if _, err := run("sources: []\n", "apply", "--expect", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(original, "apply", "--expect", "0"); !errors.Is(err, serv.ErrStoredConfigChanged) {
		t.Fatalf("stale apply: %v", err)
	}
	if out, err := run("", "export", "--revision", "0"); err != nil || !strings.Contains(out, "name: original") {
		t.Fatalf("historical export %q: %v", out, err)
	}
	if _, err := run("", "export", "--revision", "99"); !errors.Is(err, serv.ErrStoredConfigRevisionNotFound) {
		t.Fatalf("missing historical export: %v", err)
	}
	if _, err := run("", "undo", "0"); err == nil {
		t.Fatal("undo accepted a missing expected revision")
	}
	if out, err := run("", "undo", "0", "--expect", "1"); err != nil || out != "2\n" {
		t.Fatalf("undo output %q: %v", out, err)
	}
	out, err := run("", "history")
	if err != nil {
		t.Fatal(err)
	}
	var history serv.StoredConfigHistory
	if err := json.Unmarshal([]byte(out), &history); err != nil || history.CurrentRevision != "2" || len(history.Revisions) != 3 ||
		history.Revisions[0].Restored != "0" || strings.Contains(out, "/tmp/original.db") {
		t.Fatalf("history output %q: %v", out, err)
	}
	doc, err := serv.ReadStoredConfig(ctx, sc.Store, sc.sealKey())
	if err != nil || !strings.Contains(doc, "name: original") {
		t.Fatalf("restored document %q: %v", doc, err)
	}
}

package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
	_ "modernc.org/sqlite"
)

func TestApplySourceConfigPatchesMergePatchSemantics(t *testing.T) {
	existing := []core.SourceConfig{{
		Name:         "main",
		Kind:         sourcecap.KindDatabase,
		Type:         "sqlite",
		Path:         "old.sqlite3",
		Default:      true,
		ReadOnly:     true,
		Capabilities: map[string]bool{sourcecap.KeyDataRead: true, sourcecap.KeySchemaRead: true},
		Access: core.SourceAccessConfig{
			PublicTables:  []string{"users"},
			BlockedTables: []string{"secrets"},
		},
	}}

	updated, changes, err := applySourceConfigMergePatches(existing, []any{map[string]any{
		"name":      "main",
		"path":      "new.sqlite3",
		"read_only": nil,
		"capabilities": map[string]any{
			sourcecap.KeySchemaRead: false,
			sourcecap.KeyDataWrite:  true,
		},
		"access": map[string]any{
			"public_tables":  []any{"accounts"},
			"blocked_tables": nil,
		},
	}})
	if err != nil {
		t.Fatalf("apply source patch: %v", err)
	}
	if len(changes) != 1 || changes[0] != "updated source: main" {
		t.Fatalf("changes = %v", changes)
	}
	if len(updated) != 1 {
		t.Fatalf("updated len = %d", len(updated))
	}
	got := updated[0]
	if got.Kind != sourcecap.KindDatabase || got.Type != "sqlite" || !got.Default {
		t.Fatalf("omitted fields were not preserved: %+v", got)
	}
	if got.Path != "new.sqlite3" {
		t.Fatalf("path = %q, want new.sqlite3", got.Path)
	}
	if got.ReadOnly {
		t.Fatalf("read_only should be cleared by null: %+v", got)
	}
	if !got.Capabilities[sourcecap.KeyDataRead] || got.Capabilities[sourcecap.KeySchemaRead] || !got.Capabilities[sourcecap.KeyDataWrite] {
		t.Fatalf("capabilities merge failed: %+v", got.Capabilities)
	}
	if len(got.Access.PublicTables) != 1 || got.Access.PublicTables[0] != "accounts" || len(got.Access.BlockedTables) != 0 {
		t.Fatalf("nested access merge failed: %+v", got.Access)
	}

	updated, changes, err = applySourceConfigMergePatches(updated, []any{map[string]any{
		"name": "logs",
		"kind": sourcecap.KindDatabase,
		"type": "sqlite",
		"path": "logs.sqlite3",
	}})
	if err != nil {
		t.Fatalf("apply new source patch: %v", err)
	}
	if len(updated) != 2 || changes[0] != "added source: logs" {
		t.Fatalf("new source update = %+v changes=%v", updated, changes)
	}

	if _, _, err := applySourceConfigMergePatches(existing, []any{map[string]any{"name": "missing_kind"}}); err == nil ||
		!strings.Contains(err.Error(), "requires kind") {
		t.Fatalf("expected new source kind error, got %v", err)
	}
}

func TestHandleUpdateCurrentConfig_TransactionalFailureLeavesLiveStateUntouched(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	emptyPath := createSQLiteDBFile(t, "empty.sqlite3", false)
	ms := newTransactionalConfigMCPServer(t, livePath)

	oldGJ := ms.service.gj()
	oldDB := ms.service.dbs()["main"]
	oldPath := ms.service.conf().Core.Resolved.Databases["main"].Path

	res, err := previewAndApply(t, ms, newToolRequest(replaceMainSource(emptyPath)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var out ConfigUpdateResult
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Success {
		t.Fatalf("expected staged update to fail, got %+v", out)
	}
	if out.Scope != ConfigScopeCore || out.ReloadMode != servReloadHot || out.ReloadStrategy != "full" {
		t.Fatalf("expected staged failure impact core/hot/full, got scope=%q mode=%q strategy=%q", out.Scope, out.ReloadMode, out.ReloadStrategy)
	}
	if ms.service.gj() != oldGJ {
		t.Fatal("expected live GraphJin instance to remain unchanged on staged failure")
	}
	if ms.service.dbs()["main"] != oldDB {
		t.Fatal("expected live database handle to remain unchanged on staged failure")
	}
	if got := ms.service.conf().Core.Resolved.Databases["main"].Path; got != oldPath {
		t.Fatalf("expected live config path %q to remain unchanged, got %q", oldPath, got)
	}
	if err := oldDB.Ping(); err != nil {
		t.Fatalf("expected original database handle to remain open, ping failed: %v", err)
	}
}

func TestLegacyProviderPatchesAreRejected(t *testing.T) {
	ms := newTransactionalConfigMCPServer(t, createSQLiteDBFile(t, "main.sqlite3", true))
	before := ms.service.gj()
	for _, key := range append(removedProviderKeys, "remove_databases") {
		out := applyConfigUpdate(t, ms, map[string]any{"mode": "validate", key: map[string]any{}, "blocklist": []any{"private_notes"}})
		if out.Valid || out.Success || !strings.Contains(strings.Join(out.Errors, " "), key) || ms.service.gj() != before {
			t.Fatalf("old setting %q was not rejected: %+v", key, out)
		}
	}
}

func TestHandleUpdateCurrentConfig_RejectsPlaintextSecretWithoutStore(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)

	out := applyConfigUpdate(t, ms, map[string]any{
		"mode": "validate", "update_sources": []any{map[string]any{
			"name": "main", "kind": "database", "type": "sqlite", "connection_string": replacementPath,
		}},
	})
	if out.Success {
		t.Fatalf("expected missing database store rejection, got %+v", out)
	}
	if len(out.Errors) == 0 || !strings.Contains(out.Errors[0], "encrypted database store") {
		t.Fatalf("expected encrypted database store error, got %+v", out.Errors)
	}
	if got := ms.service.conf().Core.Resolved.Databases["main"].ConnString; got != "" {
		t.Fatalf("expected persisted config to remain unchanged, got connection_string %q", got)
	}
	if got := ms.service.conf().Core.Resolved.Databases["main"].Path; got != livePath {
		t.Fatalf("expected live path %q to remain unchanged, got %q", livePath, got)
	}
}

func TestNewGraphJinServiceLoadsPlaintextSecretConfigWithoutStore(t *testing.T) {
	dbPath := createSQLiteDBFile(t, "plaintext.sqlite3", true)
	conf := &Config{
		Core: core.Config{
			Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", ConnString: dbPath}},
		},
		Serv: Serv{},
	}
	svc, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatalf("expected plaintext bootstrap config to load without keystore key: %v", err)
	}
	t.Cleanup(func() { closeTestService(svc) })
	if got := svc.runtimeCore().Resolved.Databases["main"].ConnString; got != dbPath {
		t.Fatalf("runtime connection string = %q, want %q", got, dbPath)
	}
}

func TestHandleUpdateCurrentConfig_TransactionalSuccessSwapsRuntime(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)

	oldGJ := ms.service.gj()
	oldDB := ms.service.dbs()["main"]

	res, err := previewAndApply(t, ms, newToolRequest(replaceMainSource(replacementPath)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var out ConfigUpdateResult
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !out.Success {
		t.Fatalf("expected staged update to succeed, got %+v", out)
	}
	if ms.service.gj() == oldGJ {
		t.Fatal("expected transactional update to replace the GraphJin instance")
	}
	if ms.service.dbs()["main"] == oldDB {
		t.Fatal("expected transactional update to replace the database handle")
	}
	if got := ms.service.conf().Core.Resolved.Databases["main"].Path; got != replacementPath {
		t.Fatalf("expected live config path %q, got %q", replacementPath, got)
	}
	if ms.service.gj() == nil || !ms.service.gj().SchemaReady() {
		t.Fatal("expected replacement GraphJin instance to be schema-ready")
	}
	if err := oldDB.Ping(); err == nil {
		t.Fatal("expected superseded database handle to be closed")
	}
}

func TestHandleUpdateCurrentConfig_RuntimeReadDisabledStopsRuntimeStore(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	conf := &Config{
		Core: core.Config{
			Mode: modeAgentic,
			Sources: []core.SourceConfig{
				{Name: "main", Kind: "database", Type: "sqlite", Path: livePath},
			},
			System: core.SystemConfig{Capabilities: map[string]bool{featurecap.KeyRuntimeRead: true}},
		},
		Serv: Serv{},
	}
	svc, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestService(svc) })

	oldStore := &trackingRuntimeStore{name: "tracking"}
	svc.runtimeEvents = oldStore
	ms := &mcpServer{
		service: svc,
		ctx:     context.Background(),
	}

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"sources": []any{
			map[string]any{
				"name": "main",
				"kind": "database",
				"type": "sqlite",
				"path": livePath,
			},
		},
		"system": map[string]any{"capabilities": map[string]any{"runtime.read": false}},
	})
	if !out.Success {
		t.Fatalf("expected runtime.read disable update to succeed, got %+v", out)
	}
	if !oldStore.closed {
		t.Fatal("expected old runtime event store to be closed")
	}
	if svc.runtimeEvents != nil {
		t.Fatalf("expected runtime event store to be disabled, got %#v", svc.runtimeEvents)
	}
}

func TestHandleUpdateCurrentConfig_SourcePatchUsesSourceScopedReload(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	analyticsPath := createSQLiteDBFile(t, "analytics.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{
		"main":      mainPath,
		"analytics": analyticsPath,
	})

	oldGJ := ms.service.gj()
	oldMain := ms.service.dbs()["main"]
	oldAnalytics := ms.service.dbs()["analytics"]

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"update_sources": []any{map[string]any{
			"name": "main",
			"path": replacementPath,
		}},
	})
	assertSourceScopedConfigResult(t, out, "main")
	if out.CatalogRevision == "" {
		t.Fatalf("expected catalog revision in source-scoped result: %+v", out)
	}
	if ms.service.gj() != oldGJ {
		t.Fatal("expected source-scoped config reload to preserve the GraphJin wrapper")
	}
	if ms.service.dbs()["main"] == oldMain {
		t.Fatal("expected changed source database handle to be replaced")
	}
	if ms.service.dbs()["analytics"] != oldAnalytics {
		t.Fatal("expected untouched source database handle to be reused")
	}
	if err := oldMain.Ping(); err == nil {
		t.Fatal("expected old changed-source database handle to be closed")
	}
	if err := oldAnalytics.Ping(); err != nil {
		t.Fatalf("expected untouched source database handle to remain open: %v", err)
	}
	details := latestRuntimeEventDetails(t, ms.service, "config", "reload_mode", "source_scoped")
	changed, _ := details["changed_sources"].([]any)
	if len(changed) != 1 || changed[0] != "main" {
		t.Fatalf("config event changed_sources = %+v", details["changed_sources"])
	}
}

func TestHandleUpdateCurrentConfig_AddSourceUsesSourceScopedReload(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	logsPath := createSQLiteDBFile(t, "logs.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{"main": mainPath})

	oldGJ := ms.service.gj()
	oldMain := ms.service.dbs()["main"]

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"update_sources": []any{map[string]any{
			"name": "logs",
			"kind": sourcecap.KindDatabase,
			"type": "sqlite",
			"path": logsPath,
		}},
	})
	assertSourceScopedConfigResult(t, out, "logs")
	if ms.service.gj() != oldGJ {
		t.Fatal("expected source add to preserve the GraphJin wrapper")
	}
	if ms.service.dbs()["main"] != oldMain {
		t.Fatal("expected existing source database handle to be reused")
	}
	if ms.service.dbs()["logs"] == nil {
		t.Fatal("expected added source database handle")
	}
	if err := oldMain.Ping(); err != nil {
		t.Fatalf("expected existing source database handle to remain open: %v", err)
	}
}

func TestHandleUpdateCurrentConfig_RemoveSourceUsesSourceScopedReload(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	analyticsPath := createSQLiteDBFile(t, "analytics.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{
		"main":      mainPath,
		"analytics": analyticsPath,
	})

	oldGJ := ms.service.gj()
	oldMain := ms.service.dbs()["main"]
	oldAnalytics := ms.service.dbs()["analytics"]

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"remove_sources": []any{"analytics"},
	})
	assertSourceScopedConfigResult(t, out, "analytics")
	if ms.service.gj() != oldGJ {
		t.Fatal("expected source removal to preserve the GraphJin wrapper")
	}
	if ms.service.dbs()["main"] != oldMain {
		t.Fatal("expected untouched source database handle to be reused")
	}
	if _, ok := ms.service.dbs()["analytics"]; ok {
		t.Fatal("expected removed source database handle to be omitted")
	}
	if err := oldMain.Ping(); err != nil {
		t.Fatalf("expected untouched source database handle to remain open: %v", err)
	}
	if err := oldAnalytics.Ping(); err == nil {
		t.Fatal("expected removed source database handle to be closed")
	}
}

func TestHandleUpdateCurrentConfig_MultiSourcePatchUsesSourceScopedReload(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	analyticsPath := createSQLiteDBFile(t, "analytics.sqlite3", true)
	mainReplacement := createSQLiteDBFile(t, "main-replacement.sqlite3", true)
	analyticsReplacement := createSQLiteDBFile(t, "analytics-replacement.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{
		"main":      mainPath,
		"analytics": analyticsPath,
	})

	oldGJ := ms.service.gj()
	oldMain := ms.service.dbs()["main"]
	oldAnalytics := ms.service.dbs()["analytics"]

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"update_sources": []any{
			map[string]any{"name": "main", "path": mainReplacement},
			map[string]any{"name": "analytics", "path": analyticsReplacement},
		},
	})
	assertSourceScopedConfigResult(t, out, "analytics", "main")
	if ms.service.gj() != oldGJ {
		t.Fatal("expected multi-source patch to preserve the GraphJin wrapper")
	}
	if ms.service.dbs()["main"] == oldMain || ms.service.dbs()["analytics"] == oldAnalytics {
		t.Fatal("expected both changed source database handles to be replaced")
	}
	if err := oldMain.Ping(); err == nil {
		t.Fatal("expected old main database handle to be closed")
	}
	if err := oldAnalytics.Ping(); err == nil {
		t.Fatal("expected old analytics database handle to be closed")
	}
}

func TestHandleUpdateCurrentConfig_SourcePatchWithGlobalEditFallsBackToFullReload(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	analyticsPath := createSQLiteDBFile(t, "analytics.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{
		"main":      mainPath,
		"analytics": analyticsPath,
	})

	oldGJ := ms.service.gj()

	out := applySourceModeConfigUpdate(t, ms, map[string]any{
		"update_sources": []any{map[string]any{
			"name": "main",
			"path": replacementPath,
		}},
		"blocklist": []any{"users.name"},
	})
	if !out.Success {
		t.Fatalf("expected mixed config update to succeed via full fallback, got %+v", out)
	}
	if out.Scope != ConfigScopeCore || out.ReloadMode != servReloadHot || out.ReloadStrategy != "full" || !out.ReloadFallback {
		t.Fatalf("reload result = scope %q mode %q strategy %q fallback %v, want core/hot/full with fallback", out.Scope, out.ReloadMode, out.ReloadStrategy, out.ReloadFallback)
	}
	if len(out.ChangedSources) != 1 || out.ChangedSources[0] != "main" {
		t.Fatalf("changed sources = %v, want [main]", out.ChangedSources)
	}
	if ms.service.gj() == oldGJ {
		t.Fatal("expected full fallback to replace the GraphJin wrapper")
	}
	details := latestRuntimeEventDetails(t, ms.service, "config.apply", "reload_strategy", "full")
	if details["scope"] != ConfigScopeCore || details["reload_mode"] != servReloadHot {
		t.Fatalf("expected response event impact core/hot/full, details=%+v", details)
	}
	if details["reload_fallback"] != true {
		t.Fatalf("expected config event reload_fallback=true, details=%+v", details)
	}
}

func TestHandleUpdateCurrentConfig_MixedCoreServImpact(t *testing.T) {
	tests := []struct {
		name     string
		serv     map[string]any
		wantMode string
	}{
		{name: "hot", serv: map[string]any{"agent": map[string]any{"model": "mixed-hot"}}, wantMode: servReloadHot},
		{name: "restart", serv: map[string]any{"rate_limiter": map[string]any{"rate": float64(91)}}, wantMode: servReloadRestart},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mainPath := createSQLiteDBFile(t, tt.name+"-main.sqlite3", true)
			replacementPath := createSQLiteDBFile(t, tt.name+"-replacement.sqlite3", true)
			ms := newSourceModeConfigMCPServer(t, map[string]string{"main": mainPath})

			out := applySourceModeConfigUpdate(t, ms, map[string]any{
				"update_sources": []any{map[string]any{"name": "main", "path": replacementPath}},
				"serv":           tt.serv,
			})
			if out.Scope != ConfigScopeMixed || out.ReloadMode != tt.wantMode || out.ReloadStrategy != "source_scoped" || out.ReloadFallback {
				t.Fatalf("mixed impact = scope %q mode %q strategy %q fallback %v, want mixed/%s/source_scoped/false", out.Scope, out.ReloadMode, out.ReloadStrategy, out.ReloadFallback, tt.wantMode)
			}
			if len(out.ChangedSources) != 1 || out.ChangedSources[0] != "main" {
				t.Fatalf("changed sources = %v, want [main]", out.ChangedSources)
			}
		})
	}
}

func TestHandleUpdateCurrentConfig_SerializesConcurrentUpdates(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)

	ms.service.configMu.Lock()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		res, err := previewAndApply(t, ms, newToolRequest(map[string]any{
			"mcp": map[string]any{"allow_raw_queries": true},
		}))
		if err != nil {
			done <- err
			return
		}
		var out ConfigUpdateResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			done <- err
			return
		}
		if !out.Success {
			done <- fmt.Errorf("expected successful update, got %+v", out)
			return
		}
		done <- nil
	}()

	<-started
	select {
	case err := <-done:
		ms.service.configMu.Unlock()
		t.Fatalf("config update completed while configMu was held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	ms.service.configMu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("config update after unlock: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("config update did not complete after configMu was released")
	}
	if !ms.service.conf().MCP.AllowRawQueries {
		t.Fatal("expected serialized update to apply after configMu was released")
	}
}

func TestHandleUpdateCurrentConfig_MetadataReloadSwitchesCodeDatabasesAndInferDBRefs(t *testing.T) {
	conf := &Config{Core: core.Config{Sources: []core.SourceConfig{{Name: "code", Kind: "database", Type: "codesql", Path: t.TempDir()}}}}
	_, err := newGraphJinService(conf, nil)
	if err == nil || !strings.Contains(err.Error(), "kind: code") {
		t.Fatalf("legacy codesql config error = %v, want migration guidance", err)
	}
}

func createSQLiteDBFile(t *testing.T, name string, withSchema bool) string {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), name)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	if withSchema {
		for _, stmt := range []string{
			`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)`,
			`INSERT INTO users (id, name) VALUES (1, 'Ada')`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("exec %q: %v", stmt, err)
			}
		}
	}

	return dbPath
}

func applyConfigUpdate(t *testing.T, ms *mcpServer, args map[string]any) ConfigUpdateResult {
	t.Helper()

	res, err := ms.handleUpdateCurrentConfig(context.Background(), newToolRequest(args))
	if err != nil {
		t.Fatalf("update_current_config error: %v", err)
	}
	var out ConfigUpdateResult
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return out
}

func assertSourceScopedConfigResult(t *testing.T, out ConfigUpdateResult, expectedSources ...string) {
	t.Helper()
	if !out.Success {
		t.Fatalf("expected source-scoped update to succeed, got %+v", out)
	}
	if out.Scope != ConfigScopeCore || out.ReloadMode != servReloadHot || out.ReloadStrategy != "source_scoped" || out.ReloadFallback {
		t.Fatalf("reload result = scope %q mode %q strategy %q fallback %v, want core/hot/source_scoped without fallback", out.Scope, out.ReloadMode, out.ReloadStrategy, out.ReloadFallback)
	}
	if len(out.ChangedSources) != len(expectedSources) {
		t.Fatalf("changed sources = %v, want %v", out.ChangedSources, expectedSources)
	}
	for i, want := range expectedSources {
		if out.ChangedSources[i] != want {
			t.Fatalf("changed sources = %v, want %v", out.ChangedSources, expectedSources)
		}
	}
}

func newSourceModeConfigMCPServer(t *testing.T, dbPaths map[string]string) *mcpServer {
	t.Helper()

	names := make([]string, 0, len(dbPaths))
	for name := range dbPaths {
		names = append(names, name)
	}
	sort.Strings(names)
	sources := make([]core.SourceConfig, 0, len(names))
	for _, name := range names {
		sources = append(sources, core.SourceConfig{
			Name:    name,
			Kind:    sourcecap.KindDatabase,
			Type:    "sqlite",
			Path:    dbPaths[name],
			Default: name == "main",
		})
	}
	conf := &Config{
		Core: core.Config{
			Mode: modeAgentic,

			Sources: sources,
		},
		Serv: Serv{
			MCP: MCPConfig{},
		},
	}
	svc, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatalf("init source-mode service: %v", err)
	}
	t.Cleanup(func() { closeTestService(svc) })

	return &mcpServer{
		service: svc,
		ctx:     context.Background(),
	}
}

func configUpdateChangesContain(changes []string, needle string) bool {
	for _, change := range changes {
		if strings.Contains(change, needle) {
			return true
		}
	}
	return false
}

func applySourceModeConfigUpdate(t *testing.T, ms *mcpServer, args map[string]any) ConfigUpdateResult {
	t.Helper()

	ctx := context.Background()
	revision := ms.currentConfigCatalogRevision(ctx)
	if revision == "" {
		t.Fatal("expected source-mode catalog revision")
	}
	previewArgs := cloneConfigUpdateArgs(t, args)
	previewArgs["mode"] = "preview"
	previewArgs["expected_catalog_revision"] = revision
	preview := applyConfigUpdate(t, ms, previewArgs)
	if !preview.Success || !preview.Valid || preview.PreviewID == "" {
		t.Fatalf("expected valid preview, got %+v", preview)
	}
	validateArgs := cloneConfigUpdateArgs(t, args)
	validateArgs["mode"] = "validate"
	validateArgs["expected_catalog_revision"] = revision
	validated := applyConfigUpdate(t, ms, validateArgs)
	if !validated.Success || !validated.Valid || validated.Applied {
		t.Fatalf("expected valid dry-run, got %+v", validated)
	}
	if preview.Scope != validated.Scope || preview.ReloadMode != validated.ReloadMode || preview.ReloadStrategy != validated.ReloadStrategy || preview.ReloadFallback != validated.ReloadFallback || strings.Join(preview.ChangedSources, "\x00") != strings.Join(validated.ChangedSources, "\x00") {
		t.Fatalf("preview/validate impact mismatch: preview=%+v validate=%+v", preview, validated)
	}
	applyArgs := cloneConfigUpdateArgs(t, args)
	applyArgs["mode"] = "apply"
	applyArgs["preview_id"] = preview.PreviewID
	applyArgs["expected_catalog_revision"] = revision
	applied := applyConfigUpdate(t, ms, applyArgs)
	if preview.Scope != applied.Scope || preview.ReloadMode != applied.ReloadMode || preview.ReloadStrategy != applied.ReloadStrategy || preview.ReloadFallback != applied.ReloadFallback || strings.Join(preview.ChangedSources, "\x00") != strings.Join(applied.ChangedSources, "\x00") {
		t.Fatalf("preview/apply impact mismatch: preview=%+v apply=%+v", preview, applied)
	}
	return applied
}

func cloneConfigUpdateArgs(t *testing.T, args map[string]any) map[string]any {
	t.Helper()

	data, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal config args: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal config args: %v", err)
	}
	return out
}

func newTransactionalConfigMCPServer(t *testing.T, dbPath string) *mcpServer {
	return newSourceModeConfigMCPServer(t, map[string]string{"main": dbPath})
}

// Changing a source with a global edit exercises the full reload path.
func replaceMainSource(path string) map[string]any {
	return map[string]any{
		"update_sources": []any{map[string]any{"name": "main", "kind": "database", "type": "sqlite", "path": path}},
		"blocklist":      []any{"private_notes"},
	}
}

// Exercise the same two requests as the console, including failures at
// preview time. Tests of the gate itself still send individual requests.
func previewAndApply(t *testing.T, ms *mcpServer, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	t.Helper()
	ctx := context.Background()
	args := req.GetArguments()
	args["expected_catalog_revision"] = ms.currentConfigCatalogRevision(ctx)
	args["mode"] = "preview"
	res, err := ms.handleUpdateCurrentConfig(ctx, req)
	if err != nil || res.IsError {
		return res, err
	}
	var out ConfigUpdateResult
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
		return nil, err
	}
	if !out.Success || !out.Valid || out.PreviewID == "" {
		return res, nil
	}
	args["mode"] = "apply"
	args["preview_id"] = out.PreviewID
	return ms.handleUpdateCurrentConfig(ctx, req)
}

type trackingRuntimeStore struct {
	name   string
	closed bool
}

func (s *trackingRuntimeStore) Name() string {
	return s.name
}

func (s *trackingRuntimeStore) NodeID() string {
	return "tracking-node"
}

func (s *trackingRuntimeStore) Record(context.Context, runtimeEvent) {
}

func (s *trackingRuntimeStore) Rows(context.Context, runtimeStatus) []map[string]any {
	return nil
}

func (s *trackingRuntimeStore) Close() error {
	s.closed = true
	return nil
}

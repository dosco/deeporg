package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/core/v3/sourcecap"
	"go.uber.org/zap/zapcore"
)

func TestStoreBackedGJConfig_ApplyWithReadOnlyDefaultSource(t *testing.T) {
	cases := []struct {
		name        string
		keystoreKey string
		jwtSecret   string
		// staleStore saves another change to the store after the server
		// started, so the apply must not overwrite it.
		staleStore bool
	}{
		{name: "without_keystore"},
		{name: "with_keystore", keystoreKey: testKeystoreKey(3)},
		{name: "with_local_accounts", jwtSecret: "test-local-accounts-jwt-secret-0123456789"},
		{name: "store_changed_since_start", staleStore: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			appPath := createSQLiteDBFile(t, "adventureworks.sqlite3", true)
			storePath := filepath.Join(root, "store.db")

			initialDoc := fmt.Sprintf(`sources:
  - name: adventureworks
    kind: database
    type: sqlite
    path: %q
    default: true
    read_only: true
`, appPath)
			if err := WriteStoredConfig(ctx, storePath, testSealKey, initialDoc); err != nil {
				t.Fatalf("WriteStoredConfig: %v", err)
			}
			initialVer, err := StoredConfigVersion(ctx, storePath)
			if err != nil {
				t.Fatalf("StoredConfigVersion: %v", err)
			}

			extraYAML := ""
			if tc.keystoreKey != "" {
				extraYAML += fmt.Sprintf("\nsecrets:\n  keystore:\n    key: %q\n    path: %q\n",
					tc.keystoreKey, filepath.Join(root, "secrets.enc.yml"))
			}
			if tc.jwtSecret != "" {
				extraYAML += fmt.Sprintf("\nauth:\n  type: jwt\n  jwt:\n    provider: other\n    secret: %q\n", tc.jwtSecret)
			}

			base := fmt.Sprintf(`mode: agentic
host_port: 127.0.0.1:0
discovery_cache:
  enabled: false
system:
  capabilities:
    # Removed settings: a stored config from an older server still loads.
    config.write: true
mcp:
  allow_config_updates: true
sources: []%s
`, extraYAML)

			doc, err := ReadStoredConfig(ctx, storePath, testSealKey)
			if err != nil {
				t.Fatalf("ReadStoredConfig: %v", err)
			}
			merged, ignored, err := MergeStoredConfig(base, doc)
			if err != nil {
				t.Fatalf("MergeStoredConfig: %v", err)
			}
			if len(ignored) != 0 {
				t.Fatalf("unexpected ignored keys: %v", ignored)
			}

			conf, err := NewConfig(merged, "yaml")
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			conf.Serv.ConfigPath = root
			conf.SetStore(storePath, testSealKey)
			conf.SetStoreVersion(initialVer)

			var applierCalls atomic.Int32
			hs, err := NewGraphJinService(
				conf,
				OptionSetLogOutput(zapcore.AddSync(io.Discard)),
				OptionSetConfigApplier(func() error {
					applierCalls.Add(1)
					return nil
				}),
			)
			if err != nil {
				t.Fatalf("NewGraphJinService: %v", err)
			}
			t.Cleanup(func() { _ = hs.Close() })

			svc := hs.Load().(*graphjinService)
			adminCtx := sourceModeAdminTestContext()

			if tc.staleStore {
				// Another copy saves a change after this one started.
				if err := WriteStoredConfig(ctx, storePath, testSealKey, initialDoc+"blocklist: [other_copy]\n"); err != nil {
					t.Fatalf("WriteStoredConfig from another copy: %v", err)
				}
			}

			// Read current catalog revision via gj_config query.
			rev := controlPlaneConfigRevision(t, svc)

			previewQuery := fmt.Sprintf(`mutation {
				gj_config(id: "current", update: {
					mode: "preview",
					expected_catalog_revision: %q,
					blocklist: ["secret", "password", "new_item"]
				}) { valid preview_id change_summary_json errors_json }
			}`, rev)
			previewRes, err := svc.gj().GraphQL(adminCtx, previewQuery, nil, &core.RequestConfig{})
			if err != nil || len(previewRes.Errors) > 0 {
				t.Fatalf("gj_config preview failed: err=%v res=%+v", err, previewRes)
			}
			var previewOut struct {
				GJConfig struct {
					Valid      bool   `json:"valid"`
					PreviewID  string `json:"preview_id"`
					ErrorsJSON string `json:"errors_json"`
				} `json:"gj_config"`
			}
			if err := json.Unmarshal(previewRes.Data, &previewOut); err != nil {
				t.Fatalf("decode preview failed: err=%v data=%s", err, string(previewRes.Data))
			}
			if !previewOut.GJConfig.Valid || previewOut.GJConfig.PreviewID == "" {
				t.Fatalf("expected valid preview, got %+v", previewOut.GJConfig)
			}

			applyQuery := fmt.Sprintf(`mutation {
				gj_config(id: "current", update: {
					mode: "apply",
					preview_id: %q,
					expected_catalog_revision: %q,
					blocklist: ["secret", "password", "new_item"]
				}) { valid applied catalog_revision change_summary_json errors_json }
			}`, previewOut.GJConfig.PreviewID, rev)
			applyRes, err := svc.gj().GraphQL(adminCtx, applyQuery, nil, &core.RequestConfig{})
			if err != nil || len(applyRes.Errors) > 0 {
				t.Fatalf("gj_config apply failed: err=%v errors=%+v data=%s", err, applyRes.Errors, string(applyRes.Data))
			}
			var applyOut struct {
				GJConfig struct {
					Applied    bool   `json:"applied"`
					Valid      bool   `json:"valid"`
					ErrorsJSON string `json:"errors_json"`
				} `json:"gj_config"`
			}
			if err := json.Unmarshal(applyRes.Data, &applyOut); err != nil || !applyOut.GJConfig.Applied {
				t.Fatalf("expected applied=true, got err=%v data=%s", err, string(applyRes.Data))
			}

			if tc.staleStore {
				if !strings.Contains(string(applyRes.Data), "config save warning") {
					t.Fatalf("apply over a newer stored version did not warn: %s", string(applyRes.Data))
				}
				savedDoc, err := ReadStoredConfig(ctx, storePath, testSealKey)
				if err != nil {
					t.Fatalf("ReadStoredConfig after apply: %v", err)
				}
				if strings.Contains(savedDoc, "new_item") || !strings.Contains(savedDoc, "other_copy") {
					t.Fatalf("apply overwrote the other copy's change:\n%s", savedDoc)
				}
				return
			}

			// Stored document must be updated, valid for store reload, and version bumped.
			newVer, err := StoredConfigVersion(ctx, storePath)
			if err != nil {
				t.Fatalf("StoredConfigVersion after apply: %v", err)
			}
			if newVer == initialVer {
				t.Fatalf("stored config version did not advance: still %q", newVer)
			}
			savedDoc, err := ReadStoredConfig(ctx, storePath, testSealKey)
			if err != nil {
				t.Fatalf("ReadStoredConfig after apply: %v", err)
			}
			// Only the section the change touched is written: the source the
			// document already held is not rewritten with every default.
			for _, notSet := range []string{"namespace_column", "port:", "host:", "max_open_conns"} {
				if strings.Contains(savedDoc, notSet) {
					t.Fatalf("stored config gained %q, a default nobody set:\n%s", notSet, savedDoc)
				}
			}
			if !strings.Contains(savedDoc, "new_item") {
				t.Fatalf("stored config missing applied blocklist change:\n%s", savedDoc)
			}
			if err := ValidateStoredConfig(savedDoc); err != nil {
				t.Fatalf("stored config rejected by ValidateStoredConfig: %v\n%s", err, savedDoc)
			}

			// This server already runs the change, so it records the version
			// it wrote and its own check does not restart it; other copies on
			// the store see the new version and load it.
			svc.storeApplyMu.Lock()
			seen := svc.storeSeenVersion
			svc.storeApplyMu.Unlock()
			if seen != newVer {
				t.Fatalf("storeSeenVersion = %q, want the written version %q", seen, newVer)
			}
			svc.applyStoredConfig(ctx)
			if n := applierCalls.Load(); n != 0 {
				t.Fatalf("OptionSetConfigApplier called %d times for a change this server already runs", n)
			}

			// Reloading from store preserves both sources and applied blocklist.
			remerged, ignored2, err := MergeStoredConfig(base, savedDoc)
			if err != nil {
				t.Fatalf("re-MergeStoredConfig: %v", err)
			}
			if len(ignored2) != 0 {
				t.Fatalf("unexpected ignored keys on reload: %v", ignored2)
			}
			reconf, err := NewConfig(remerged, "yaml")
			if err != nil {
				t.Fatalf("re-NewConfig: %v", err)
			}
			hasNewItem := false
			for _, b := range reconf.Core.Blocklist {
				if b == "new_item" {
					hasNewItem = true
					break
				}
			}
			if !hasNewItem {
				t.Fatalf("reloaded config missing new_item in blocklist: %v", reconf.Core.Blocklist)
			}
			if len(reconf.Core.Sources) != 1 || !reconf.Core.Sources[0].ReadOnly {
				t.Fatalf("reloaded config did not preserve read-only source: %+v", reconf.Core.Sources)
			}
		})
	}
}

func TestManagedArtifactStore_SourcePatchesAndUpdatesWithReadOnlyDefaultSource(t *testing.T) {
	appPath := createSQLiteDBFile(t, "adventureworks.sqlite3", true)
	secondPath := createSQLiteDBFile(t, "reporting.sqlite3", true)

	conf, err := NewConfig(fmt.Sprintf(`mode: agentic
host_port: 127.0.0.1:0
discovery_cache:
  enabled: false
sources:
  - name: adventureworks
    kind: database
    type: sqlite
    path: %q
    default: true
    read_only: true
`, appPath), "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	conf.Serv.ConfigPath = t.TempDir()

	hs, err := NewGraphJinService(conf, OptionSetLogOutput(zapcore.AddSync(io.Discard)))
	if err != nil {
		t.Fatalf("NewGraphJinService: %v", err)
	}
	t.Cleanup(func() { _ = hs.Close() })

	svc := hs.Load().(*graphjinService)
	ms := &mcpServer{
		service:         svc,
		ctx:             context.Background(),
		readOnlyDBs:     map[string]bool{"adventureworks": true},
		readOnlySources: map[string]bool{"adventureworks": true},
	}

	// source_patches must not fail with artifacts.source "adventureworks" is read-only.
	patched := applySourceModeConfigUpdate(t, ms, map[string]any{
		"source_patches": []any{
			map[string]any{
				"name": "adventureworks",
				"access": map[string]any{
					"blocked_tables_add": []string{"secret_notes"},
				},
			},
		},
	})
	if !patched.Success || !patched.Applied {
		t.Fatalf("source_patches apply failed: %+v", patched)
	}

	// update_sources must not fail with artifacts.source "adventureworks" is read-only.
	added := applySourceModeConfigUpdate(t, ms, map[string]any{
		"update_sources": []any{
			map[string]any{
				"name": "reporting",
				"kind": sourcecap.KindDatabase,
				"type": "sqlite",
				"path": secondPath,
			},
		},
	})
	if !added.Success || !added.Applied {
		t.Fatalf("update_sources apply failed: %+v", added)
	}
	if _, ok := ms.service.conf().Core.SourceByName("reporting"); !ok {
		t.Fatalf("reporting source missing after apply: %+v", core.Config{Sources: ms.service.conf().Core.Sources})
	}
}

func TestStoredConfigWithAppliedChangesWritesOnlyTouchedSections(t *testing.T) {
	const doc = `sources:
  - name: app
    kind: database
    type: sqlite
    path: /data/app.db
    default: true
roles:
  - name: from_the_store
`
	conf := &core.Config{
		Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Path: "/data/app.db", Default: true, ReadOnly: true}},
		Roles: []core.Role{
			{Name: "from_the_store"},
			{Name: "made_at_runtime", Tables: []core.RoleTable{{Name: "items", Generated: true}}},
		},
		Blocklist: []string{"secret"},
	}

	// A blocklist change leaves sources and roles as the store has them.
	out, err := storedConfigWithAppliedChanges(doc, conf, map[string]any{"blocklist": []any{"secret"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "read_only") || strings.Contains(out, "made_at_runtime") || !strings.Contains(out, "- secret") {
		t.Fatalf("blocklist change rewrote other sections:\n%s", out)
	}

	// A source change writes the running sources, without zero fields.
	out, err = storedConfigWithAppliedChanges(doc, conf, map[string]any{"source_patches": []any{}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "read_only: true") || strings.Contains(out, "port:") || strings.Contains(out, `host: ""`) {
		t.Fatalf("source change not written sparsely:\n%s", out)
	}
	if strings.Contains(out, "blocklist") {
		t.Fatalf("source change wrote the blocklist:\n%s", out)
	}

	// A roles change keeps configured roles and drops ones made at runtime.
	out, err = storedConfigWithAppliedChanges(doc, conf, map[string]any{"roles": []any{}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "from_the_store") || strings.Contains(out, "made_at_runtime") {
		t.Fatalf("roles not written as configured:\n%s", out)
	}
	if err := ValidateStoredConfig(out); err != nil {
		t.Fatal(err)
	}
}

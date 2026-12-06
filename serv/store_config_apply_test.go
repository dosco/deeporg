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
	"time"

	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/core/v3/sourcecap"
	"go.uber.org/zap/zapcore"
)

func TestStoreBackedGJConfig_ApplyWithReadOnlyDefaultSource(t *testing.T) {
	cases := []struct {
		name        string
		keystoreKey string
		jwtSecret   string
	}{
		{name: "without_keystore"},
		{name: "with_keystore", keystoreKey: testKeystoreKey(3)},
		{name: "with_local_accounts", jwtSecret: "test-local-accounts-jwt-secret-0123456789"},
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

			// Read current catalog revision via gj_config query.
			rev := controlPlaneConfigRevision(t, svc)

			previewQuery := fmt.Sprintf(`mutation {
				gj_config(id: "current", update: {
					mode: "preview",
					expected_catalog_revision: %q,
					blocklist: ["secret", "password", "new_item"]
				}) { valid preview_id change_summary_json errors_json }
			}`, rev)
			previewRes, err := svc.gj.GraphQL(adminCtx, previewQuery, nil, &core.RequestConfig{})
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
			applyRes, err := svc.gj.GraphQL(adminCtx, applyQuery, nil, &core.RequestConfig{})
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
			if !strings.Contains(savedDoc, "new_item") {
				t.Fatalf("stored config missing applied blocklist change:\n%s", savedDoc)
			}
			if err := ValidateStoredConfig(savedDoc); err != nil {
				t.Fatalf("stored config rejected by ValidateStoredConfig: %v\n%s", err, savedDoc)
			}

			// OptionSetConfigApplier must be invoked asynchronously after apply.
			deadline := time.Now().Add(3 * time.Second)
			for applierCalls.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(25 * time.Millisecond)
			}
			if applierCalls.Load() == 0 {
				t.Fatal("OptionSetConfigApplier was not called after store-backed gj_config apply")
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
mcp:
  allow_config_updates: true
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
	if _, ok := ms.service.conf.Core.SourceByName("reporting"); !ok {
		t.Fatalf("reporting source missing after apply: %+v", core.Config{Sources: ms.service.conf.Core.Sources})
	}
}

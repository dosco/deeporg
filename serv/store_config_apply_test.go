package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	"go.uber.org/zap/zapcore"
)

func TestStoreBackedGJConfig_ApplyWithReadOnlyDefaultSource(t *testing.T) {
	cases := []struct {
		name      string
		jwtSecret string
		// staleStore saves another change to the store after the server
		// started, so the apply must not overwrite it.
		staleStore bool
	}{
		{name: "without_keystore"},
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
			if tc.jwtSecret != "" {
				extraYAML += fmt.Sprintf("\nauth:\n  type: jwt\n  jwt:\n    provider: other\n    secret: %q\n", tc.jwtSecret)
			}

			base := fmt.Sprintf(`mode: agentic
host_port: 127.0.0.1:0
discovery_cache:
  enabled: false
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
			conf.Serv.DataDir = root
			conf.SetStore(storePath, testSealKey)
			conf.SetStoreVersion(initialVer)

			var applierCalls atomic.Int32
			hs, err := NewGraphJinService(
				conf,
				OptionSetLogOutput(zapcore.AddSync(io.Discard)),
				OptionSetConfigApplier(func() error {
					applierCalls.Add(1)
					if tc.staleStore {
						return errors.New("test reload failure")
					}
					return nil
				}),
			)
			if err != nil {
				t.Fatalf("NewGraphJinService: %v", err)
			}
			t.Cleanup(func() { _ = hs.Close() })

			svc := hs.Load().(*graphjinService)
			adminCtx := sourceModeAdminTestContext()
			store := svc.configStore()
			if store == nil || store.configCache == nil {
				t.Fatal("running configuration store has no data cache")
			}
			hits := svc.cache.Metrics().Snapshot()["hits"]
			for range 2 {
				loaded, version, err := readStoredConfigWithVersion(ctx, store, testSealKey)
				if err != nil || version != initialVer || !sameStoredSettings(initialDoc, loaded) {
					t.Fatalf("running config revision = %s, error = %v", version, err)
				}
			}
			if svc.cache.Metrics().Snapshot()["hits"] <= hits {
				t.Fatal("running configuration store did not reuse its snapshot")
			}

			// Read current catalog revision via gj_config query.
			rev := controlPlaneConfigRevision(t, svc)

			previewQuery := fmt.Sprintf(`mutation {
				gj_config(id: "current", update: {
					mode: "preview",
					expected_catalog_revision: %q,
					expected_config_revision: %q,
					blocklist: ["secret", "password", "new_item"]
				}) { valid preview_id change_summary_json errors_json }
			}`, rev, initialVer)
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
					expected_config_revision: %q,
					blocklist: ["secret", "password", "new_item"]
				}) { valid applied catalog_revision change_summary_json errors_json }
			}`, previewOut.GJConfig.PreviewID, rev, initialVer)
			if tc.staleStore {
				// A second writer commits after preview. This replica sees the
				// version, but fails to activate it before the first editor saves.
				if err := WriteStoredConfig(ctx, storePath, testSealKey, initialDoc+"blocklist: [other_copy]\n"); err != nil {
					t.Fatalf("WriteStoredConfig from another copy: %v", err)
				}
				svc.applyStoredConfig(ctx)
				if applierCalls.Load() != 1 || svc.conf().storeVersion != initialVer {
					t.Fatal("failed reload changed the active revision")
				}
			}
			applyRes, err := svc.gj().GraphQL(adminCtx, applyQuery, nil, &core.RequestConfig{})
			if tc.staleStore {
				if err == nil || !strings.Contains(err.Error(), "stored configuration changed") {
					t.Fatalf("expected a version conflict, got %v", err)
				}
				if len(applyRes.Errors) != 1 || applyRes.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" {
					t.Fatalf("expected a structured conflict, got %+v", applyRes.Errors)
				}
				if res, err := svc.gj().GraphQL(core.WithoutDataCache(adminCtx), previewQuery, nil, &core.RequestConfig{}); err == nil || len(res.Errors) != 1 || res.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" {
					t.Fatalf("a fresh preview on the stale server returned %v", err)
				}
				if slices.Contains(svc.conf().Core.Blocklist, "new_item") {
					t.Fatal("rejected configuration leaked into the running service")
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
			if svc.conf().storeVersion != newVer {
				t.Fatalf("active revision = %q, want %q", svc.conf().storeVersion, newVer)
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
	conf.Serv.DataDir = t.TempDir()

	hs, err := NewGraphJinService(conf, OptionSetLogOutput(zapcore.AddSync(io.Discard)))
	if err != nil {
		t.Fatalf("NewGraphJinService: %v", err)
	}
	t.Cleanup(func() { _ = hs.Close() })

	svc := hs.Load().(*graphjinService)
	ms := &mcpServer{
		service: svc,
		ctx:     context.Background(),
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

func storedConfigTestService(t *testing.T, _ bool) (*graphjinService, string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store := filepath.Join(root, "store.db")
	app := createSQLiteDBFile(t, "shop.db", true)
	doc := fmt.Sprintf(`sources:
  - name: shop
    kind: database
    type: sqlite
    path: %q
    default: true
    read_only: true
identity:
  user_id_claim: subject
  role_mode: union
`, app)
	if err := WriteStoredConfig(ctx, store, testSealKey, doc); err != nil {
		t.Fatal(err)
	}
	cfg, err := NewConfig("mode: agentic\nhost_port: 127.0.0.1:0\ndiscovery_cache: {enabled: false}\n"+doc, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = root
	cfg.SetStore(store, testSealKey)
	hs, err := NewGraphJinService(cfg, OptionSetLogOutput(zapcore.AddSync(io.Discard)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	return hs.Load().(*graphjinService), store
}

func previewAndApplyStoredPatch(t *testing.T, svc *graphjinService, store, patch, secret string) {
	t.Helper()
	ctx := sourceModeAdminTestContext()
	rev := controlPlaneConfigRevision(t, svc)
	version, err := StoredConfigVersion(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	preview := ""
	for _, mode := range []string{"preview", "apply"} {
		query := fmt.Sprintf(`mutation {
			gj_config(id: "current", update: {
				mode: %q, expected_catalog_revision: %q, %s %s
			}) { valid applied preview_id change_summary_json errors_json config_json sources }
		}`, mode, rev, preview, patch)
		res, err := svc.gj().GraphQL(ctx, query, nil, &core.RequestConfig{})
		if err != nil {
			t.Fatalf("%s failed: %v", mode, err)
		}
		if secret != "" && strings.Contains(string(res.Data), secret) {
			t.Fatalf("%s disclosed the password", mode)
		}
		var out struct {
			Config struct {
				Valid     bool
				Applied   bool
				PreviewID string `json:"preview_id"`
			} `json:"gj_config"`
		}
		if err := json.Unmarshal(res.Data, &out); err != nil || !out.Config.Valid || out.Config.Applied != (mode == "apply") {
			t.Fatalf("unexpected %s result: %s (%v)", mode, res.Data, err)
		}
		if mode == "preview" {
			after, err := StoredConfigVersion(ctx, store)
			if err != nil || after != version || out.Config.PreviewID == "" {
				t.Fatalf("preview changed the stored version or returned no id: %v", err)
			}
			preview = fmt.Sprintf("preview_id: %q,", out.Config.PreviewID)
		}
	}
}

func TestStoreBackedGJConfigSecrets(t *testing.T) {
	for _, withKey := range []bool{false} {
		t.Run(fmt.Sprintf("keystore=%t", withKey), func(t *testing.T) {
			svc, store := storedConfigTestService(t, withKey)
			const password = "test-store-only-password"
			previewAndApplyStoredPatch(t, svc, store, fmt.Sprintf(`update_sources: [{name: "shop", password: %q}]`, password), password)
			if !isSecretRef(svc.conf().Sources[0].Password) || svc.runtimeCore().Resolved.Databases["shop"].Password != password {
				t.Fatal("live configuration did not separate references from connector credentials")
			}
			// Reloading one source must keep the private store's table routes.
			ctx := context.Background()
			if err := svc.bumpArtifactRevision(ctx, "artifacts"); err != nil {
				t.Fatal(err)
			}
			if got, err := svc.artifactRevision(ctx, "artifacts"); err != nil || got == 0 {
				t.Fatalf("revision read after source reload = %d, %v", got, err)
			}
			raw, err := svc.configStore().get(ctx, storedConfigKind, storedConfigID)
			if err != nil || raw == nil || strings.Contains(string(raw.data), password) {
				t.Fatalf("expected an encrypted configuration record: %v", err)
			}
			doc, err := ReadStoredConfig(ctx, store, testSealKey)
			if err != nil || strings.Contains(doc, password) || !strings.Contains(doc, secretRefPrefix) {
				t.Fatalf("source password was not stored by reference: %v", err)
			}
			if _, err := os.Stat(filepath.Join(svc.conf().DataDir, "secrets.enc.yml")); !os.IsNotExist(err) {
				t.Fatalf("unexpected keystore file: %v", err)
			}
			reloaded, err := NewConfig(doc, "yaml")
			if err != nil || len(reloaded.Core.Sources) != 1 || !isSecretRef(reloaded.Core.Sources[0].Password) {
				t.Fatalf("stored reference was lost: %v", err)
			}
			if err := svc.hydrateCoreConfigSecrets(&reloaded.Core); err != nil || reloaded.Core.Sources[0].Password != password {
				t.Fatalf("reloading the stored source lost its password: %v", err)
			}
		})
	}
}

func TestStoreBackedGJConfigIdentity(t *testing.T) {
	svc, store := storedConfigTestService(t, false)
	previewAndApplyStoredPatch(t, svc, store, `identity: {
		role_claims: ["teams"], group_claims: ["departments"], admin_roles: ["admin", "ops"]
	}`, "")
	res, err := svc.gj().GraphQL(sourceModeAdminTestContext(), `{ gj_config(id: "current") { identity } }`, nil, nil)
	if err != nil || !strings.Contains(string(res.Data), "departments") {
		t.Fatalf("gj_config identity read failed: %v", err)
	}
	doc, err := ReadStoredConfig(context.Background(), store, testSealKey)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewConfig(doc, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, conf := range []*Config{svc.conf(), reloaded} {
		id := conf.Core.EffectiveIdentityConfig()
		if !slices.Equal(id.RoleClaims, []string{"teams"}) || !slices.Equal(id.GroupClaims, []string{"departments"}) ||
			!slices.Equal(id.AdminRoles, []string{"admin", "ops"}) || id.UserIDClaim != "subject" || id.RoleMode != "union" {
			t.Errorf("identity patch lost settings: %+v", id)
		}
	}
}

func TestStoreBackedGJConfigApprovalSecrets(t *testing.T) {
	store := filepath.Join(t.TempDir(), "store.db")
	svc, rt := configApprovalService(t, func(c *Config) {
		c.SetStore(store, testSealKey)
	})
	const password = "test-pending-password"
	admin := configAdminCtx()
	query := fmt.Sprintf(`mutation { gj_config(id: "current", update: { update_sources: [{name: "main", password: %q}] }) { valid } }`, password)
	_, approval, err := rt.ProposeWrite(withAgentCaller(admin), map[string]any{"query": query})
	if err != nil || approval == nil {
		t.Fatalf("proposal failed: %v", err)
	}
	row, err := svc.approvalRow(admin, approval.ID)
	if err != nil || row == nil {
		t.Fatalf("get held approval: %v", err)
	}
	raw, _ := json.Marshal(row)
	shown, _ := json.Marshal(approval)
	if strings.Contains(string(raw), password) || strings.Contains(string(shown), password) ||
		strings.Contains(string(shown), "sealed_config_patch") || !strings.Contains(string(shown), "[REDACTED]") {
		t.Fatalf("pending credentials must be sealed and hidden from the approval view")
	}
	settled, err := svc.decideApproval(admin, approval.ID, "approve", approval.Hash)
	if err != nil || stringMapValue(settled, "status") != approvalStatusExecuted {
		t.Fatalf("approval failed: %v %s", err, stringMapValue(settled, "error"))
	}
	doc, err := ReadStoredConfig(admin, store, testSealKey)
	if err != nil || strings.Contains(doc, password) || !strings.Contains(doc, secretRefPrefix) || svc.runtimeCore().Sources[0].Password != password {
		t.Fatalf("approval did not apply the original credential: %v", err)
	}
}

func TestStoreBackedGJConfigApprovalKeepsOriginalRevision(t *testing.T) {
	store := filepath.Join(t.TempDir(), "store.db")
	svc, rt := configApprovalService(t, func(c *Config) { c.SetStore(store, testSealKey) })
	admin := configAdminCtx()
	_, approval, err := rt.ProposeWrite(withAgentCaller(admin), map[string]any{
		"query": `mutation { gj_config(id: "current", update: { blocklist: ["from_approval"] }) { valid } }`,
	})
	if err != nil || approval == nil {
		t.Fatalf("proposal failed: %v", err)
	}
	base := svc.conf().storeVersion
	winning, err := WriteStoredConfigIfVersion(admin, store, testSealKey, "blocklist: [other_admin]\n", base)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.decideApproval(admin, approval.ID, "approve", approval.Hash)
	if !errors.Is(err, errStaleConfigApproval) {
		t.Fatalf("approval based on %q after revision %q committed returned %v", base, winning, err)
	}
	saved, version, err := ReadStoredConfigWithVersion(admin, store, testSealKey)
	if err != nil || version != winning || strings.Contains(saved, "from_approval") {
		t.Fatalf("stale approval changed the configuration at %q: %v", version, err)
	}
}

func TestConfigIdentityPatchRejectsInvalidSettings(t *testing.T) {
	for _, patch := range []map[string]any{
		{"query": "SELECT 1"},
		{"user_id_claim": "id"},
		{"admin_roles": "ops"},
		{"group_claims": []string{" "}},
		{"admin_roles": []string{}},
	} {
		if err := applyIdentityConfigPatch(&core.Config{}, patch); err == nil {
			t.Errorf("invalid identity patch accepted: %v", patch)
		}
	}
}

func TestStoreBackedGJConfigIdentityNeedsAdmin(t *testing.T) {
	svc, _ := storedConfigTestService(t, false)
	ms := &mcpServer{service: svc}
	result, err := ms.handleUpdateCurrentConfig(sourceModeUserTestContext(), newToolRequest(map[string]any{
		"mode": "preview", "expected_catalog_revision": controlPlaneConfigRevision(t, svc),
		"identity": map[string]any{"admin_roles": []any{"ops"}},
	}))
	payload := mcpResultPayload(result, err)
	if payload["success"] != false || !strings.Contains(firstPayloadError(payload), "require an admin") {
		t.Fatalf("identity update from non-admin: %v", payload)
	}
}

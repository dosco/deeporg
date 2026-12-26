package serv

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceCredentialLifecycle(t *testing.T) {
	ctx := context.Background()
	store := filepath.Join(t.TempDir(), "install.db")
	const doc = `sources:
  - name: shop
    kind: database
    type: postgres
    host: db.shop.test
    port: 5432
    user: reader
    dbname: orders
    server_cert: test-server-cert
    client_cert: test-client-cert
    client_key: test-client-key
    private_key_pem: test-private-pem
    key_passphrase: test-key-passphrase
    password: test-password
    connection_string: postgres://reader:test-login@db.shop.test/orders
`
	version, err := WriteStoredConfigIfVersion(ctx, store, testSealKey, doc, "")
	if err != nil {
		t.Fatal(err)
	}
	export, err := ReadStoredConfig(ctx, store, testSealKey)
	if err != nil || strings.Contains(export, "test-") || strings.Count(export, secretRefPrefix) != 7 {
		t.Fatalf("expected seven stored references: %v", err)
	}
	c, err := NewConfig(export, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	c.SetStore(store, testSealKey)
	svc := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: c})
	if err := c.NormalizeSources(); err != nil {
		t.Fatal(err)
	}
	copy := cloneCoreConfig(c.Core)
	if err := svc.hydrateCoreConfigSecrets(&copy); err != nil {
		t.Fatal(err)
	}
	db := copy.Resolved.Databases["shop"]
	if db.Password != "test-password" || db.ServerCert != "test-server-cert" || db.ClientCert != "test-client-cert" || db.ClientKey != "test-client-key" || db.PrivateKeyPEM != "test-private-pem" || db.KeyPassphrase != "test-key-passphrase" || !strings.Contains(db.ConnString, "test-login") {
		t.Fatal("connector did not receive its own credentials")
	}
	ref := c.Sources[0].ClientKey
	if !isSecretRef(ref) || !isSecretRef(c.Resolved.Databases["shop"].ClientKey) {
		t.Fatal("runtime changed the administrative document")
	}
	for name, bad := range map[string]string{
		"missing":    strings.Replace(export, ref, secretRefPrefix+"unknown", 1),
		"source":     strings.Replace(export, "name: shop", "name: other", 1),
		"target":     strings.ReplaceAll(export, "db.shop.test", "db.other.test"),
		"connection": strings.Replace(export, c.Sources[0].ConnString, "postgres://db.other.test", 1),
		"field":      strings.Replace(export, ref, c.Sources[0].ServerCert, 1),
	} {
		if _, err := WriteStoredConfigIfVersion(ctx, store, testSealKey, bad, version); err == nil || strings.Contains(err.Error(), ref) {
			t.Fatalf("%s was accepted or disclosed", name)
		}
	}
	if err := WriteStoredConfig(ctx, filepath.Join(t.TempDir(), "other.db"), testSealKey, export); err == nil {
		t.Fatal("reference crossed installations")
	}
	stable, err := WriteStoredConfigIfVersion(ctx, store, testSealKey, export, version)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(export, ref, "rotated-client-key", 1)
	if _, err := WriteStoredConfigIfVersion(ctx, store, testSealKey, next, version); !errors.Is(err, ErrStoredConfigChanged) {
		t.Fatalf("stale rotation: %v", err)
	}
	if got, err := ReadStoredConfig(ctx, store, testSealKey); err != nil || got != export {
		t.Fatal("stale rotation changed data")
	}
	if _, err := WriteStoredConfigIfVersion(ctx, store, testSealKey, next, stable); err != nil {
		t.Fatal(err)
	}
	if err := WriteStoredConfig(ctx, store, testSealKey, export); err == nil {
		t.Fatal("replayed a retired reference")
	}
	st, done, err := openStoreSettings(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	row, err := st.get(ctx, storedConfigKind, storedConfigID)
	if err != nil || row == nil || strings.Contains(string(row.data), "rotated-client-key") || strings.Contains(string(row.data), "test-password") {
		t.Fatal("expected encrypted values in the database")
	}
	var rec storedConfigRecord
	if err := json.Unmarshal(row.data, &rec); err != nil || len(rec.Credentials) != 7 || rec.Credentials[ref] != "" {
		t.Fatal("rotation left stale credentials")
	}
}

func TestStoredAPICredentialReferences(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")
	const doc = `sources:
  - name: support
    kind: api
    specs:
      desk:
        document: '{"openapi":"3.0.3","info":{"title":"Test","version":"1"},"paths":{}}'
        base_url: https://support.example
        auth:
          scheme: token_exchange
          token_url: https://support.example/login
          request:
            headers: {X-Application: test-header}
            body: {credentials: {secretText: test-secret}}
`
	if err := WriteStoredConfig(ctx, path, testSealKey, doc); err != nil {
		t.Fatal(err)
	}
	export, err := ReadStoredConfig(ctx, path, testSealKey)
	if err != nil || strings.Contains(export, "test-header") || strings.Contains(export, "test-secret") {
		t.Fatal("API source exported credentials")
	}
	c, err := NewConfig(export, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	c.SetStore(path, testSealKey)
	svc := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: c})
	if err := c.NormalizeSources(); err != nil {
		t.Fatal(err)
	}
	conn := cloneCoreConfig(c.Core)
	if err := svc.hydrateCoreConfigSecrets(&conn); err != nil {
		t.Fatal(err)
	}
	req := conn.Resolved.OpenAPI["desk"].Auth.Request
	if req == nil || req.Headers["X-Application"] != "test-header" || req.Body["credentials"].(map[string]any)["secretText"] != "test-secret" {
		t.Fatal("API credentials or key casing lost")
	}
	if err := WriteStoredConfig(ctx, path, testSealKey, strings.ReplaceAll(export, "support.example", "changed.example")); err == nil {
		t.Fatal("retargeted API key")
	}
}

func TestSettingsRejectAmbiguousInput(t *testing.T) {
	for _, doc := range []string{"sources: {}\n", "Sources: []", "sources: []\n---\nsources: []", "sources: []\nsources: []", "sources: [{name: test, kind: database, private_key_path: key.pem}]", "system: {capabilities: {catalog: {read: true}}}", "system: {capabilities: {catalog.read: 1}}", "agent: {response_format: json_object}", "unknown_option: true"} {
		if _, err := NewConfig(doc, "yaml"); err == nil {
			t.Errorf("accepted %s", doc)
		}
	}
}

func TestSourceCredentialRedaction(t *testing.T) {
	values := map[string]any{
		"server_cert": "hidden", "client_key": "hidden", "credentials_json": "hidden",
		"auth": map[string]any{"request": map[string]any{"headers": map[string]string{"X-Application": "hidden"}, "body": map[string]string{"custom": "hidden"}}},
	}
	data, err := json.Marshal(redactedConfigValue(values))
	if err != nil || strings.Contains(string(data), "hidden") {
		t.Fatal("configuration disclosed source credentials")
	}
	if redactedConfigValue(make(chan int)) != "[REDACTED]" {
		t.Fatal("unsupported value should be redacted")
	}
	for _, k := range []string{"private_key_path", "specs_dir", "analytics_mode"} {
		if _, err := parseSourceConfigList([]any{map[string]any{"name": "db", k: "legacy"}}); err == nil {
			t.Errorf("accepted %s in update", k)
		}
	}
}

func TestStoredBigQueryCredentials(t *testing.T) {
	ctx := context.Background()
	store := filepath.Join(t.TempDir(), "store.db")
	key := testServiceAccountKey(t)
	doc, err := json.Marshal(map[string]any{"sources": []any{map[string]any{"name": "analytics", "type": "bigquery", "kind": "database", "connection_string": "bigquery://acme-prod/analytics", "credentials_json": key}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteStoredConfig(ctx, store, testSealKey, string(doc)); err != nil {
		t.Fatal(err)
	}
	stored, err := ReadStoredConfig(ctx, store, testSealKey)
	if err != nil || strings.Contains(stored, "private_key") || strings.Count(stored, secretRefPrefix) != 2 {
		t.Fatal("expected protected BigQuery source")
	}
	c, err := NewConfig(stored, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	c.SetStore(store, testSealKey)
	svc := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: c})
	copy := cloneCoreConfig(c.Core)
	if err := svc.hydrateCoreConfigSecrets(&copy); err != nil {
		t.Fatal(err)
	}
	if copy.Resolved.Databases["analytics"].CredentialsJSON != key {
		t.Fatal("lost BigQuery credentials")
	}
}

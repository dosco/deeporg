package serv

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestStoredCompilerPermissionsRoundTripByVersion(t *testing.T) {
	ctx := t.Context()
	st, done, err := openStoreSettings(ctx, filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	const doc = `
sources:
  - name: ops
    kind: database
    type: sqlite
    path: /tmp/sample.sqlite
    access:
      read: account
      public_tables: [countries]
      blocked_tables: [credentials]
      grants:
        - role: analysts
          tables:
            - name: invoices
              filter: '{ amount: { gte: 100 } }'
              blocked_operations: [insert, upsert, delete]
roles:
  - name: analysts
    comment: Reviews invoices
tables:
  - name: invoices
    source: ops
    read_only: true
relationships:
  - from: ops.invoices.customer_id
    to: ops.customers.id
functions:
  - name: revenue
    return_type: numeric
`
	version, err := writeStoredConfigIfVersion(ctx, st, testSealKey, doc, storedConfigNoVersion)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := st.get(ctx, storedConfigKind, storedConfigID)
	if err != nil {
		t.Fatal(err)
	}
	var record storedConfigRecord
	if err := json.Unmarshal(raw.data, &record); err != nil {
		t.Fatal(err)
	}
	if record.Format != storedConfigurationFormat || record.SourceCount != 1 {
		t.Fatal("settings did not reference the relational compiler rules")
	}
	clear, err := openStoredConfig(testSealKey, record.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	config, err := parseStoredConfig(clear)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"roles", "sources", "tables", "relationships", "functions"} {
		if config[section] != nil {
			t.Fatalf("%s was also stored in the general config document", section)
		}
	}
	restored, got, err := readStoredConfigWithVersion(ctx, st, testSealKey)
	if err != nil || got != version {
		t.Fatalf("version %q: %v", got, err)
	}
	before, err := NewConfig(doc, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	after, err := NewConfig(restored, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	equal := func(a, b any) bool { return mustMarshalString(a) == mustMarshalString(b) }
	if !equal(before.Core.Roles, after.Core.Roles) || !equal(before.Core.Sources[0].Access, after.Core.Sources[0].Access) {
		t.Fatalf("compiler rules changed during reconstruction: %s", restored)
	}
	if !sameStoredSettings(doc, restored) {
		t.Fatalf("the exported document lost compiler settings: %s", restored)
	}
	if _, err := writeStoredConfigIfVersion(ctx, st, testSealKey, `roles: []`, "999"); err != ErrStoredConfigChanged {
		t.Fatalf("stale update should not touch policy rules: %v", err)
	}
	again, _, err := readStoredConfigWithVersion(ctx, st, testSealKey)
	if err != nil || again != restored {
		t.Fatalf("stale update changed config: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, st.q("DELETE FROM "+artifactTableName(st.dbType, st.schema, storedCompilerRulesTable)+" WHERE source_name=? AND role_position=? AND table_position=?"), "ops", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readStoredConfigWithVersion(ctx, st, testSealKey); err == nil {
		t.Fatal("a missing permission rule yielded a usable config")
	}

}

func TestStoredConfigurationRequiresFreshAccessFormat(t *testing.T) {
	ctx := t.Context()
	st, closeStore, err := openStoreSettings(ctx, filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore()
	old, err := sealStoredConfig(testSealKey, "agent: {}")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.upsert(ctx, storedConfigKind, storedConfigID, map[string]string{"sealed": old}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := readStoredConfig(ctx, st, testSealKey); !errors.Is(err, errWorkspaceFormat) {
		t.Fatalf("expected fresh store error: %v", err)
	}
	if err := writeStoredConfig(ctx, st, testSealKey, "agent: {}"); !errors.Is(err, errWorkspaceFormat) {
		t.Fatalf("old config was writable: %v", err)
	}
	row, err := st.get(ctx, storedConfigKind, storedConfigID)
	if err != nil || row.version != 0 {
		t.Fatalf("failed write modified the old store: %+v %v", row, err)
	}
}

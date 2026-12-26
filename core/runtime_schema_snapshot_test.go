package core

import (
	"database/sql"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestRuntimeSchemaCacheFirstUsesFullSnapshot(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "app.sqlite3")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT DEFAULT 'unknown')`); err != nil {
		t.Fatal(err)
	}
	conf := &Config{Sources: []SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: "public"}}}}
	fs := testSchemaCache{}
	options := []Option{
		OptionSetSchemaCache(fs),
		OptionSetDBSchemaWatcherDisabled(true),
		OptionSetRuntimeSchemaDDLDir("generation"),
	}
	live, err := NewGraphJin(conf, db, options...)
	if err != nil {
		t.Fatalf("live discovery: %v", err)
	}
	live.Close()
	if ok, err := fs.Exists(filepath.Join("generation", filepath.Base(RuntimeSchemaSnapshotPath(DefaultDBName)))); !ok || err != nil {
		t.Fatalf("full schema snapshot was not written: %v", err)
	}

	if _, err := db.Exec(`CREATE TABLE audit_events (id INTEGER PRIMARY KEY, message TEXT)`); err != nil {
		t.Fatal(err)
	}
	cacheOptions := append(append([]Option{}, options...),
		OptionSetRuntimeSchemaCacheFirst(true),
		OptionSetRuntimeSchemaCacheRequired(true),
	)
	cached, err := NewGraphJin(conf, db, cacheOptions...)
	if err != nil {
		t.Fatalf("cache-first core: %v", err)
	}
	defer cached.Close()
	if tableNamed(cached.GetTables(), "audit_events") {
		t.Fatal("cache-first initialization unexpectedly ran live discovery")
	}
	customers := tableInfoNamed(cached.GetTables(), "customers")
	if customers == nil {
		t.Fatal("cached customers table is missing")
	}
	metadata, err := cached.MetadataSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	columnCount := 0
	for _, column := range metadata.Columns {
		if column.TableName == "customers" {
			columnCount++
		}
	}
	if columnCount != 2 {
		t.Fatalf("cached customers columns = %d, want 2", columnCount)
	}

	refreshed, err := NewGraphJin(conf, db, options...)
	if err != nil {
		t.Fatalf("refreshed live core: %v", err)
	}
	defer refreshed.Close()
	if !tableNamed(refreshed.GetTables(), "audit_events") {
		t.Fatal("live discovery did not observe newly added table")
	}
}

func TestReloadFromRuntimeSchemaCacheIsAtomic(t *testing.T) {
	base := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(base, "reload.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT)`); err != nil {
		t.Fatal(err)
	}
	conf := &Config{Sources: []SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: "public"}}}}
	fs := testSchemaCache{}
	generationOne := filepath.Join(base, "generation-one")
	generationTwo := filepath.Join(base, "generation-two")
	writeGeneration := func(dir string) {
		t.Helper()
		live, err := NewGraphJin(conf, db,
			OptionSetSchemaCache(fs),
			OptionSetDBSchemaWatcherDisabled(true),
			OptionSetRuntimeSchemaDDLDir(dir),
		)
		if err != nil {
			t.Fatalf("write %s: %v", dir, err)
		}
		live.Close()
	}
	writeGeneration(generationOne)
	stable, err := NewGraphJin(conf, db,
		OptionSetSchemaCache(fs),
		OptionSetDBSchemaWatcherDisabled(true),
		OptionSetRuntimeSchemaDDLDir(generationOne),
		OptionSetRuntimeSchemaCacheFirst(true),
		OptionSetRuntimeSchemaCacheRequired(true),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer stable.Close()
	if _, err := db.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers(id))`); err != nil {
		t.Fatal(err)
	}
	writeGeneration(generationTwo)
	if err := stable.ReloadFromRuntimeSchemaCache(generationTwo); err != nil {
		t.Fatalf("reload activated generation: %v", err)
	}
	if !tableNamed(stable.GetTables(), "orders") {
		t.Fatal("atomic reload did not expose the activated generation")
	}

	corruptGeneration := filepath.Join(base, "corrupt-generation")
	if err := fs.Put(filepath.Join(corruptGeneration, filepath.Base(RuntimeSchemaSnapshotPath(DefaultDBName))), []byte("not-json")); err != nil {
		t.Fatal(err)
	}
	if err := stable.ReloadFromRuntimeSchemaCache(corruptGeneration); err == nil {
		t.Fatal("corrupt generation reload unexpectedly succeeded")
	}
	if !tableNamed(stable.GetTables(), "orders") {
		t.Fatal("failed reload replaced the previously active engine")
	}
}

func tableNamed(tables []TableInfo, name string) bool {
	return tableInfoNamed(tables, name) != nil
}

func tableInfoNamed(tables []TableInfo, name string) *TableInfo {
	for n := range tables {
		if tables[n].Name == name {
			return &tables[n]
		}
	}
	return nil
}

func TestRuntimeSchemaReloadRecompilesPhysicalCase(t *testing.T) {
	fs := testSchemaCache{}
	writeGeneration := func(dir, physical string) {
		info := sdata.NewDBInfo("snowflake", 1, "public", "analytics", []sdata.DBColumn{
			{Schema: "public", Table: "da", Name: "id", OrigName: "id", Type: "int", PrimaryKey: true},
			{Schema: "public", Table: "da", Name: "name", OrigName: physical, Type: "text"},
		}, nil, nil)
		data, err := sdata.MarshalDBInfoSnapshot(info)
		if err != nil {
			t.Fatal(err)
		}
		if err = fs.Put(filepath.Join(dir, filepath.Base(RuntimeSchemaSnapshotPath(DefaultDBName))), data); err != nil {
			t.Fatal(err)
		}
	}
	writeGeneration("before", "Name")
	writeGeneration("after", "name")
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "default", Kind: "database", Type: "snowflake", Access: SourceAccessConfig{Read: "public"}}}}, nil,
		OptionSetSchemaCache(fs), OptionSetDBSchemaWatcherDisabled(true),
		OptionSetRuntimeSchemaDDLDir("before"), OptionSetRuntimeSchemaCacheFirst(true), OptionSetRuntimeSchemaCacheRequired(true))
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	query := `query { da { id name } }`
	before, err := gj.ExplainQuery(query, nil, "user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(before.CompiledQuery, `."Name"`) {
		t.Fatalf("initial physical casing missing: %s", before.CompiledQuery)
	}
	if err = gj.ReloadFromRuntimeSchemaCache("after"); err != nil {
		t.Fatal(err)
	}
	after, err := gj.ExplainQuery(query, nil, "user")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after.CompiledQuery, `."Name"`) || !strings.Contains(after.CompiledQuery, `."name"`) {
		t.Fatalf("compiler retained stale physical casing: %s", after.CompiledQuery)
	}
}

type testSchemaCache map[string][]byte

func (m testSchemaCache) Exists(k string) (bool, error) { _, ok := m[k]; return ok, nil }
func (m testSchemaCache) Get(k string) ([]byte, error)  { return m[k], nil }
func (m testSchemaCache) Put(k string, b []byte) error  { m[k] = b; return nil }

package introspection

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// In a LIKE pattern "_" matches any character, so the patterns that skip
// internal tables and spot "_ids" array columns must escape it. Unescaped,
// "sqlite_%" hid a table named sqliteish, "_gj_%" hid agjx_orders, and
// "%_ids" made an integer column named kids an array.
func TestSQLiteDiscoveryMatchesUnderscoresLiterally(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	for _, stmt := range []string{
		`CREATE TABLE agjx_orders (id INTEGER PRIMARY KEY, kids INTEGER)`,
		`CREATE TABLE sqliteish (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE _gj_internal (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE teams (id INTEGER PRIMARY KEY, member_ids TEXT)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	info, err := GetDBInfo(context.Background(), db, "sqlite", nil)
	if err != nil {
		t.Fatalf("GetDBInfo: %v", err)
	}
	tables := map[string]bool{}
	for _, table := range info.Tables {
		tables[table.Name] = true
	}
	for name, want := range map[string]bool{"agjx_orders": true, "sqliteish": true, "teams": true, "_gj_internal": false} {
		if tables[name] != want {
			t.Errorf("table %s discovered=%v, want %v", name, tables[name], want)
		}
	}
	arrays := map[string]bool{}
	for _, table := range info.Tables {
		for _, col := range table.Columns {
			arrays[table.Name+"."+col.Name] = col.Array
		}
	}
	if arrays["agjx_orders.kids"] {
		t.Error("agjx_orders.kids is an array; only a name ending in _ids is")
	}
	if !arrays["teams.member_ids"] {
		t.Error("teams.member_ids is not an array")
	}
}

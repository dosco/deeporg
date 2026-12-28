package introspection

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestSQLiteDiscoveryGeneratedRowID(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "keys.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE implicit_id (id INTEGER PRIMARY KEY);
		CREATE TABLE explicit_id (id INTEGER PRIMARY KEY AUTOINCREMENT);
		CREATE TABLE other_type (id INT PRIMARY KEY);
		CREATE TABLE descending_id (id INTEGER PRIMARY KEY DESC);
		CREATE TABLE no_rowid (id INTEGER PRIMARY KEY) WITHOUT ROWID;
		CREATE TABLE composite_id (id INTEGER, tenant INTEGER, PRIMARY KEY (id, tenant));`)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := DiscoverColumns(t.Context(), db, "sqlite", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 7 {
		t.Fatalf("discovered %d columns, want 7", len(cols))
	}
	for _, col := range cols {
		want := col.Table == "implicit_id" || col.Table == "explicit_id"
		if col.AutoIncrement != want {
			t.Errorf("%s.%s generated = %v, want %v", col.Table, col.Name, col.AutoIncrement, want)
		}
	}
}

func TestSQLiteDiscoveryExternalContentFTS(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "fts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE notes (title TEXT, body TEXT);
		CREATE TABLE articles (title TEXT);
		CREATE VIRTUAL TABLE note_search USING fts5(title, content='notes');`)
	if err != nil && strings.Contains(err.Error(), "no such module: fts5") {
		t.Skip("run with -tags sqlite_fts5")
	}
	if err != nil {
		t.Fatal(err)
	}
	cols, err := DiscoverColumns(context.Background(), db, "sqlite", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 3 {
		t.Fatalf("expected only the three application columns, got %d", len(cols))
	}
	for _, col := range cols {
		if want := col.Table == "notes" && col.Name == "title"; col.FullText != want {
			t.Errorf("%s.%s full text = %v, want %v", col.Table, col.Name, col.FullText, want)
		}
	}
}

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

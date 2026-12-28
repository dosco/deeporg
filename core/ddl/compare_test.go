package ddl_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v4/ddl"
	_ "github.com/mattn/go-sqlite3"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "store.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	return db
}
func exec(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}
func TestCompareDrift(t *testing.T) {
	db := open(t)
	exec(t, db, `CREATE TABLE p_items(id INTEGER PRIMARY KEY, owner TEXT, title TEXT DEFAULT 'old', extra REAL);
 CREATE UNIQUE INDEX by_owner ON p_items(title,owner);
 CREATE TABLE p_other(id TEXT);`)
	diff, err := ddl.Compare(t.Context(), db, "sqlite", "p", []byte(`type items @index(name:"by_owner",columns:"owner,title")
 @foreignKey(columns:"owner",table:"users",references:"id") {
 id: Integer
 owner: Integer!
 title: Text @default(value:"'new'") @unique
 cost: Integer
 }`))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, c := range diff {
		if c.Table != "items" {
			t.Fatal(c)
		}
		kinds[c.Kind] = true
	}
	for _, k := range []string{"required", "default", "type", "index", "foreign_key", "primary_key", "extra_column", "missing_column", "missing_unique"} {
		if !kinds[k] {
			t.Errorf("missing %s: %+v", k, diff)
		}
	}
}

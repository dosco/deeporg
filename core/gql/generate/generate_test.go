package generate_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/core/v4/gql/generate"
	_ "github.com/mattn/go-sqlite3"
)

func TestDDL(t *testing.T) {
	a := []byte(`type notifications @schema(name: "work") {
 id: Bigint @id
 owner_id: Text!
 seen: Boolean @sqlite(type:"INTEGER")
 labels: [Varchar]
 secret: Text @blocked
 }
 type get_total @function { x: Integer @input }`)
	b := []byte(`type orders { amount: Real }`)
	src, err := generate.Generate("example", a, b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := generate.Generate("example", b, a)
	if err != nil || !bytes.Equal(src, again) {
		t.Fatalf("unstable generation: %v", err)
	}
	compact := strings.Join(strings.Fields(string(src)), " ")
	for _, want := range []string{`Name: "notifications", Schema: "work"`, "OwnerID gql.Column[string]", "Seen gql.Column[bool]", "ID gql.Column[int64]", "Labels gql.Column[[]string]", "Amount gql.Column[float64]"} {
		if !strings.Contains(compact, want) {
			t.Errorf("%s missing in %s", want, src)
		}
	}
	if strings.Contains(compact, "Secret") || strings.Contains(compact, "GetTotal") {
		t.Fatal("generated private field or function")
	}
}

func TestDiscoveredSchema(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE orders(id INTEGER PRIMARY KEY, product_name TEXT NOT NULL, quantity INTEGER);`); err != nil {
		t.Fatal(err)
	}
	ddl, err := core.GenerateSchema(db, "sqlite", nil)
	if err != nil {
		t.Fatal(err)
	}
	src, err := generate.Generate("tables", ddl)
	if err != nil || !bytes.Contains(src, []byte("ProductName")) || !bytes.Contains(src, []byte("gql.Column[int64]")) {
		t.Fatalf("generated %s from %s: %v", src, ddl, err)
	}
}

func TestInvalidDDL(t *testing.T) {
	for _, tc := range []struct{ pkg, ddl string }{
		{"type", "type a { id: Int }"},
		{"x", "type a { "},
		{"x", "type a { owner_id: Int owner__id: Int }"},
		{"x", "type a { id: Int } type a { name: Text }"},
		{"x", "type a { id: Int @blocked }"},
	} {
		if _, err := generate.Generate(tc.pkg, []byte(tc.ddl)); err == nil {
			t.Errorf("accepted %s", tc.ddl)
		}
	}
}

func TestFromTables(t *testing.T) {
	raw := []byte(`type items {
  id: Bigint @id
  seen: Boolean @sqlite(type:"INTEGER")
  name: Text @mysql(type:"VARCHAR(191)")
  table_name: Text
  payload: Jsonb
 }`)
	table := ddl.Table("items").Column("id", ddl.Bigint().PrimaryKey()).
		Column("seen", ddl.Boolean().SQLiteInteger()).
		Column("name", ddl.Text().MySQLVarchar(191)).
		Column("table_name", ddl.Text()).
		Column("payload", ddl.JSONB())
	external := []byte(`type reports @schema(name:"work"){ id: Integer hidden: Text @blocked tags: [Text] }`)
	want, err := generate.Generate("tables", raw, external)
	if err != nil {
		t.Fatal(err)
	}
	got, err := generate.FromTables("tables", ddl.Table("reports").FromDDL(external), table)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("different generated bindings: %s %v", got, err)
	}
	for _, bad := range []ddl.TableBuilder{
		ddl.Table("items"),
		ddl.Table("bad").Column("id", ddl.Varchar(0)),
		ddl.Table("bad").Column("owner_id", ddl.Text()).Column("owner__id", ddl.Text()),
		ddl.Table("empty").FromDDL([]byte("type empty @blocked { id: Integer }")),
	} {
		if _, err := generate.FromTables("tables", bad); err == nil {
			t.Fatal("invalid binding input accepted")
		}
	}
}

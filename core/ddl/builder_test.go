package ddl_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
)

func TestBuilderSharesCompiler(t *testing.T) {
	parent := ddl.Table("owners").Column("id", ddl.Bigint().PrimaryKey().Generated())
	items := ddl.Table("items").Column("owner", ddl.Bigint().NotNull()).Column("name", ddl.Varchar(64).Default("it's safe")).Column("seen", ddl.Boolean().Default(false)).
		PrimaryKey("owner", "name").ForeignKey([]string{"owner"}, "owners", []string{"id"}, "cascade").UniqueIndex("by_name", "name", "owner")
	raw := []byte(`type owners {id: Bigint @id @generated}
 type items @primaryKey(columns:"owner,name") @foreignKey(columns:"owner",table:"owners",references:"id",onDelete:"cascade") @index(name:"by_name",columns:"name,owner",unique:true){
 owner: Bigint!
 name: Varchar @type(args:"64") @default(value:"'it''s safe'")
 seen: Boolean @default(value:"FALSE")
 }`)
	for _, kind := range []string{"sqlite", "postgres", "mysql", "mariadb"} {
		want, err := core.CompileStoreDDL(kind, "s", raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ddl.Compile(kind, "s", parent, items)
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("%s: compiler mismatch %v", kind, err)
		}
		only, err := ddl.Compile(kind, "s", ddl.Table("owners").FromDDL(raw))
		if err != nil || !reflect.DeepEqual(only, want[:1]) {
			t.Fatal(kind, err)
		}
	}
}

func TestInvalidDefinitions(t *testing.T) {
	for _, b := range []ddl.TableBuilder{
		ddl.Table("x.y").Column("n", ddl.Integer()),
		ddl.Table("x").Column("n", ddl.Integer().Default("0")),
		ddl.Table("x").Column("n", ddl.Varchar(0)),
		ddl.Table("x").Column("n", ddl.Text().Default("x\\'")),
		ddl.Table("x").Column("n", ddl.Integer().Default(1).Default(2)),
		ddl.Table("x").FromDDL([]byte("type other {n: Integer}")),
	} {
		if _, err := ddl.Compile("sqlite", "", b); err == nil {
			t.Fatalf("accepted %+v", b)
		}
	}
	for _, raw := range []string{`type x {n: Text @default(value:"'a'); DROP TABLE x; --")}`, `type x {n: Varchar @type(args:"4); SELECT 1; --")}`} {
		if _, err := core.CompileStoreDDL("postgres", "", []byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestBatchBackfill(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	exec(t, db, "CREATE TABLE events(a INTEGER NOT NULL,b INTEGER NOT NULL,c INTEGER,PRIMARY KEY(a,b));WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<151) INSERT INTO events SELECT 1,i,NULL FROM seq;UPDATE events SET c=99 WHERE b=2")
	base := ddl.Migrate(db, "sqlite").FromDDL([]byte(`type events @primaryKey(columns:"a,b"){a: Integer! b: Integer! c: Integer}`))
	fill := base.With(ddl.Migration("fill_c").Table("events").Backfill("c", ddl.Value(8)))
	batches := 0
	if err := fill.Apply(ctx, func(c ddl.Change) error {
		if c.Kind == "backfill" {
			batches++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if batches != 3 {
		t.Fatal(batches)
	}
	var n int
	if err := db.QueryRow("SELECT sum(c) FROM events").Scan(&n); err != nil || n != 1299 {
		t.Fatal(n, err)
	}
	exec(t, db, "INSERT INTO events VALUES(2,1,NULL)")
	if err := fill.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM events WHERE c IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := base.With(ddl.Migration("check").Table("events").ValidateNotNull("c")).Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatal(err)
	}
}

func TestCompositeBackfillCoalesce(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	items := ddl.Table("items").
		Column("account", ddl.Integer().NotNull()).
		Column("id", ddl.Integer().NotNull()).
		Column("preferred", ddl.Integer()).
		Column("fallback", ddl.Integer()).
		Column("result", ddl.Integer()).
		PrimaryKey("account", "id")
	base := ddl.Migrate(db, "sqlite").Tables(items)
	if err := base.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	// Two accounts share an ID. Preserve a value from a previous run.
	exec(t, db, "INSERT INTO items VALUES (1,1,9,1,NULL),(2,1,NULL,7,NULL),(1,2,4,5,3)")
	fill := base.With(ddl.Migration("fill_result").Table("items").Backfill("result", ddl.Coalesce("preferred", "fallback")))
	if err := fill.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][3]int{{1, 1, 9}, {2, 1, 7}, {1, 2, 3}} {
		var result int
		if err := db.QueryRow("SELECT result FROM items WHERE account=? AND id=?", row[0], row[1]).Scan(&result); err != nil || result != row[2] {
			t.Fatalf("account %d, item %d: got %d, want %d: %v", row[0], row[1], result, row[2], err)
		}
	}
}

func TestStorageOverrides(t *testing.T) {
	text := ddl.Text().NotNull()
	items := ddl.Table("items").
		Column("id", text.MySQLVarchar(191).PrimaryKey()).
		Column("body", text.MySQLLongText()).
		Column("note", text).
		Column("seen", ddl.Boolean().SQLiteInteger().Default(false)).
		IndexWithMySQLPrefix("by_body", "body", "id", "body")
	raw := []byte(`type items @index(name:"by_body",columns:"id,body",mysqlPrefix:"body"){
 id: Text! @id @mysql(type:"VARCHAR(191)")
 body: Text! @mysql(type:"LONGTEXT")
 note: Text!
 seen: Boolean @sqlite(type:"INTEGER") @default(value:"FALSE")
 }`)
	for _, kind := range []string{"sqlite", "postgres", "mysql", "mariadb"} {
		want, err := core.CompileStoreDDL(kind, "app", raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ddl.Compile(kind, "app", items)
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("%s storage differs from DDL: %v", kind, err)
		}
	}
	info, err := items.Describe()
	if err != nil {
		t.Fatal(err)
	}
	info.Columns[0].Name = "modified"
	again, err := items.Describe()
	if err != nil || again.Columns[0].Name != "id" || again.Columns[3].Type != "Boolean" {
		t.Fatalf("logical schema was mutated: %+v %v", again, err)
	}
	for _, bad := range []ddl.TableBuilder{
		ddl.Table("x").Column("id", ddl.Integer().MySQLVarchar(64)),
		ddl.Table("x").Column("id", ddl.Text().MySQLVarchar(0)),
		ddl.Table("x").Column("id", ddl.Text().MySQLVarchar(64).MySQLLongText()),
		ddl.Table("x").Column("id", ddl.Integer().MySQLLongText()),
		ddl.Table("x").Column("id", ddl.Text().SQLiteInteger()),
		ddl.Table("x").Column("id", ddl.Boolean().Default(2)),
		items.IndexWithMySQLPrefix("invalid", "note", "id"),
	} {
		if _, err := ddl.Compile("sqlite", "", bad); err == nil {
			t.Fatal("invalid override accepted")
		}
	}
}

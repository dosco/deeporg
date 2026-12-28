package core

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
)

func rowCompiler(t *testing.T, kind string) *StoreCompiler {
	t.Helper()
	plans, err := CompileStoreDDL(kind, "priv", []byte(`
 type journal @primaryKey(columns:"kind,id") {
   kind: Varchar! @type(args:"24")
   id: Bigint!
   version: Bigint!
   note: Text!
 }
 type owners {
   id: Bigint @id
   login: Varchar! @type(args:"100") @unique
 }`))
	if err != nil {
		t.Fatal(err)
	}
	return NewStoreCompiler(kind, plans)
}
func TestStoreGraphQLCompiler(t *testing.T) {
	for _, kind := range []string{"postgres", "sqlite", "mysql", "mariadb"} {
		t.Run(kind, func(t *testing.T) {
			c := rowCompiler(t, kind)
			stmt := c.Prepare(`mutation { journal(
   where: {kind:{eq:$v1}, id:{eq:$v2}, version:{eq:$v3}}
   update: {note:$v4}
   update_expr:{version:{add:[version,$v5]}}
 ) { affected_rows } }`)
			if stmt.err != nil {
				t.Fatal(stmt.err)
			}
			args, err := stmt.bind(nil, true, []any{"job", int64(1<<60 + 9), 2, "x' OR 1=1", 1})
			if err != nil || !slices.Equal(args, []any{"x' OR 1=1", 1, "job", int64(1<<60 + 9), 2}) {
				t.Fatalf("bindings %v, %v: %s", args, err, stmt.query)
			}
			if !strings.HasPrefix(stmt.query, "UPDATE ") || strings.Contains(stmt.query, "SELECT") || !strings.Contains(stmt.query, " + ") || strings.Contains(stmt.query, "OR 1=1") {
				t.Fatal(stmt.query)
			}
			if _, err := stmt.bind(nil, true, nil); err == nil {
				t.Fatal("accepted missing arguments")
			}
			exact := c.Prepare(`mutation { journal(where:{kind:{eq:$v1,exact:$v1},note:{exact:$v2}},delete:true){affected_rows} }`)
			comparison := map[string]string{
				"postgres": ` COLLATE "C"`,
				"sqlite":   " COLLATE BINARY",
				"mysql":    "BINARY ",
				"mariadb":  "BINARY ",
			}[kind]
			if exact.err != nil || strings.Count(exact.query, comparison) != 2 {
				t.Fatalf("exact comparisons: %s: %v", exact.query, exact.err)
			}
			conflict := c.Prepare(`mutation { journal(insert:{kind:$v1,id:$v2,version:0,note:$v3},
 on_conflict:{columns:[kind,id],action:ignore}){ affected_rows } }`)
			if conflict.err != nil {
				t.Fatal(conflict.err)
			}
			if kind == "mysql" || kind == "mariadb" {
				if !strings.Contains(conflict.query, "ON DUPLICATE KEY UPDATE") || strings.Contains(conflict.query, "INSERT IGNORE") {
					t.Fatal(conflict.query)
				}
				if c.Prepare(`mutation { owners(insert:{id:1,login:"test"},on_conflict:{columns:[id],action:ignore}){ affected_rows } }`).err == nil {
					t.Fatal("ambiguous conflict target")
				}
			} else if !strings.Contains(conflict.query, "DO NOTHING") {
				t.Fatal(conflict.query)
			}
			lock := c.Prepare(`query { journal(where:{id:{eq:$v1}}, lock:update){ id } }`)
			if kind == "sqlite" {
				if lock.err == nil {
					t.Fatal("accepted unsupported lock")
				}
			} else {
				if lock.err != nil || !strings.HasSuffix(lock.query, " FOR UPDATE") {
					t.Fatalf("%s: %v", lock.query, lock.err)
				}
				if _, err := lock.bind(&sql.DB{}, false, []any{1}); err == nil {
					t.Fatal("accepted lock outside a transaction")
				}
			}
		})
	}
}

func TestStoreGraphQLRejectsInvalidCommands(t *testing.T) {
	c := rowCompiler(t, "postgres")
	for _, doc := range []string{
		`query { app { id } }`,
		`query { journal { secret } }`,
		`query { journal(where:{id:{unknown:$v1}}){ id } }`,
		`query { journal(join:[{table:owners,as:u,on:{u:{id:{eq:{col:"bad.id"}}}}}]){ id } }`,
		`query { journal(where:{id:{eq:$v1},id:{eq:$v2}}){ id } }`,
		`query { journal(where:{id:{eq:$id}}){ id } }`,
		`query { journal { id } owners { id } }`,
		`mutation { journal(delete:true){ affected_rows } }`,
		`mutation { journal(delete:true,where:{}){ affected_rows } }`,
		`mutation { journal(where:{id:{eq:$v1}},update:{missing:1}){ affected_rows } }`,
		`mutation { journal(insert:{kind:$v1},on_conflict:{columns:[kind],action:ignore}){ affected_rows } }`,
		`mutation { journal(where:{id:{eq:$v1}},update_expr:{version:{add:[missing,1]}}){ affected_rows } }`,
	} {
		if s := c.Prepare(doc); s.err == nil {
			t.Errorf("accepted %s => %s", doc, s.query)
		}
	}
}

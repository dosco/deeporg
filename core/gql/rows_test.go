package gql_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestRowDocuments(t *testing.T) {
	id := gql.Column[int64]("id")
	key := gql.Column[string]("kind")
	v := gql.Column[int64]("version")
	journal := gql.Rows("journal")
	owner := gql.Rows("owners").As("u").Where(gql.Match(id, "eq", gql.Param("v1")))
	joined := journal.As("j").Join("inner", "owners", "u", gql.At("u", gql.Match(id, "eq", gql.Ref("j", id))))
	cases := map[string]gql.RowQuery{
		"batch":     journal.InsertBatch(2, id, key, v),
		"increment": journal.Where(gql.Match(id, "eq", gql.Param("v1"))).UpdateExpr(gql.Set(v, gql.Object(gql.Arg("add", gql.List(v, 1))))),
		"clear":     journal.DeleteAll(),
		"from":      journal.InsertFrom(owner, gql.Set(id, gql.Ref("u", id)), gql.Set(key, gql.Param("v2")), gql.Set(v, 0)).IgnoreConflict(key, id),
		"join":      joined.Select(gql.Field(id).Arg("from", gql.Enum("j"))).Where(gql.Exists(owner)).OrderBy(gql.Asc("j.id")).Limit(1),
		"claim":     journal.Where(gql.Match(id, "eq", gql.Param("v1")), gql.Match(key, "exact", gql.Param("v2"))).Update(gql.Set(v, gql.Param("v3"))),
	}
	for _, kind := range []string{"postgres", "mysql", "mariadb", "sqlite"} {
		t.Run(kind, func(t *testing.T) {
			plans, err := core.CompileStoreDDL(kind, "priv", []byte(`type journal @primaryKey(columns:"kind,id") {
 kind: Varchar! @type(args:"24")
 id: Bigint!
 version: Bigint!
 }
 type owners { id: Bigint @id }`))
			if err != nil {
				t.Fatal(err)
			}
			compiler := core.NewStoreCompiler(kind, plans)
			for name, q := range cases {
				doc, err := q.Build()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if err := compiler.PrepareDocument(doc).Err(); err != nil {
					t.Errorf("%s: %s: %v", name, doc.String(), err)
				}
				if name == "batch" && !strings.Contains(doc.String(), "[{id: $v1, kind: $v2, version: $v3}, {id: $v4, kind: $v5, version: $v6}]") {
					t.Fatal(doc.String())
				}
			}
		})
	}
}

func TestRowMutationGuards(t *testing.T) {
	r := gql.Rows("users")
	match := gql.Match("id", "eq", gql.Param("v1"))
	for i, q := range []gql.RowQuery{
		r.As("").Select("id"), r.As("a.b").Select("id"),
		r.Join("cross", gql.Table{Name: "orders", Schema: "other"}, "o").Select("id"),
		r.Join("cross", "orders", "o", match).Select("id"),
		r.Delete(), r.Where(match).DeleteAll(), r.Where().Delete(), r.Where(gql.AnyOf()).Delete(),
		r.UpdateExpr(gql.Set("id", 1)), r.Where(match).Update(), r.Insert(), r.InsertBatch(0, "id"),
		r.InsertBatch(2, "id", "id"), r.InsertBatch(2), r.Delete().DeleteAll(), r.Where(match).Insert(gql.Set("id", 1)),
		r.InsertFrom(r.Limit(1), gql.Set("id", 1)), r.Join("left", "a", "b").Select("id"),
		r.Where(gql.Match("id", "eq", gql.Bind(1))).Select("id"),
	} {
		if _, err := q.Build(); err == nil {
			t.Errorf("accepted invalid statement %d", i)
		}
	}
	if _, _, err := gql.From("users").Arg("all", true).Delete().Returning("id").Build(); err == nil {
		t.Fatal("ordinary delete lost its filter guard")
	}
}

// Compare with the text compiler using separate caches. Repeated predicates
// on the same column must survive, including in a shared query template.
func TestRowRangeAndParameterOrder(t *testing.T) {
	id := gql.Column[int64]("id")
	base := gql.Rows("items").Where(gql.Match(id, "gt", gql.Param("v2")))
	change := base.Where(gql.Match(id, "lte", gql.Param("v3"))).
		Update(gql.Set("state", gql.Param("v1"))).
		UpdateExpr(gql.Set("revision", gql.Object(gql.Arg("add", gql.List(gql.Enum("revision"), 1)))))
	doc, err := change.Build()
	if err != nil {
		t.Fatal(err)
	}
	read, err := base.Select(id).Build()
	if err != nil || strings.Contains(read.String(), "v3") || !read.IsQuery() {
		t.Fatalf("base changed: %s, %v", read, err)
	}
	const raw = `mutation { items(where: {and: [{id: {gt: $v2}}, {id: {lte: $v3}}]},
        update: {state: $v1}, update_expr: {revision: {add: [revision, 1]}}) { affected_rows } }`
	for _, kind := range []string{"sqlite", "postgres", "mysql", "mariadb"} {
		plans, err := core.CompileStoreDDL(kind, "priv", []byte(`type items { id: Bigint @id state: Text revision: Bigint }`))
		if err != nil {
			t.Fatal(err)
		}
		got := core.NewStoreCompiler(kind, plans).PrepareDocument(doc)
		want := core.NewStoreCompiler(kind, plans).Prepare(raw)
		if got.Err() != nil || want.Err() != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: built %#v, parsed %#v", kind, got, want)
		}
	}
}

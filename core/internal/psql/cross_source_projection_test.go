package psql_test

import (
	"strings"
	"testing"
)

func TestOracleLargeJSONProjection(t *testing.T) {
	qc, pc := newDialectCompilers(t, "oracle")
	sql := compileWith(t, qc, pc, `query { products(limit:1024){id name} }`)
	// All three nesting levels can exceed the default VARCHAR2 limit.
	if strings.Count(sql, "RETURNING CLOB") < 3 || !strings.Contains(sql, "TO_CLOB('[]')") {
		t.Fatalf("unbounded row, array and root required: %s", sql)
	}
}

func TestMongoDBProjectedAliasAndCursor(t *testing.T) {
	qc, pc := newDialectCompilers(t, "mongodb")
	plan := compileWith(t, qc, pc, `query { products(first:10, order_by:{id:asc}){key:id label:name} }`)
	for _, want := range []string{`"_id":0`, `"key":"$_id"`, `"label":"$name"`, `"__cursor_id":"$_id"`} {
		if !strings.Contains(plan, want) {
			t.Fatalf("missing %s in %s", want, plan)
		}
	}
}

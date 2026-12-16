package psql_test

import (
	"strings"
	"testing"
)

func TestFilterCastUsesTargetType(t *testing.T) {
	qc, err := qcompile.Compile([]byte(`query { products(where: {name: {cast: {as: "date", gte: $since}}}) { id } }`), nil, "user", "")
	if err != nil {
		t.Fatal(err)
	}
	md, sql, err := pcompile.CompileEx(qc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sql), `"name") :: date`) {
		t.Fatalf("expected a date comparison, got %s", sql)
	}
	if params := md.Params(); len(params) != 1 || params[0].Name != "since" || params[0].Type != "date" {
		t.Fatalf("expected a date parameter, got %+v", params)
	}
}

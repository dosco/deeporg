package psql_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// Promoted methods on an embedded SnowflakeDialect previously emitted
// Snowflake JSON operators even when compiling a BigQuery or Redshift update.
func TestWarehouseBoundUpdate(t *testing.T) {
	for _, tc := range []struct{ kind, typ, extract string }{
		{"bigquery", "STRING", "JSON_VALUE(PARSE_JSON("},
		{"redshift", "character varying", "JSON_EXTRACT_PATH_TEXT("},
		{"redshift", "SUPER", "JSON_PARSE(JSON_EXTRACT_PATH_TEXT("},
		{"snowflake", "VARCHAR", "GET_PATH(PARSE_JSON("},
	} {
		t.Run(tc.kind+"_"+tc.typ, func(t *testing.T) {
			columns := []sdata.DBColumn{
				{Schema: "public", Table: "items", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
				{Schema: "public", Table: "items", Name: "val", Type: tc.typ},
			}
			db := sdata.NewDBInfo(tc.kind, 0, "public", "test", columns, nil, nil)
			schema, err := sdata.NewDBSchema(db, nil)
			if err != nil {
				t.Fatal(err)
			}
			qc, err := qcode.NewCompiler(schema, qcode.Config{DBSchema: schema.DBSchema()})
			if err != nil {
				t.Fatal(err)
			}
			op, err := qc.Compile([]byte(`mutation { items(id:1,update:$patch){id val} }`), map[string]json.RawMessage{"patch": []byte(`{"val":"bound-marker"}`)}, "user", "")
			if err != nil {
				t.Fatal(err)
			}
			pc := psql.NewCompiler(psql.Config{DBType: tc.kind})
			_, raw, err := pc.CompileEx(op)
			if err != nil {
				t.Fatal(err)
			}
			sql := string(raw)
			if !strings.Contains(sql, tc.extract) || strings.Contains(sql, "bound-marker") || tc.kind != "snowflake" && strings.Contains(sql, "GET_PATH(") {
				t.Fatalf("wrong update SQL: %s", sql)
			}
		})
	}
}

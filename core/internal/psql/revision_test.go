package psql_test

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// The database must check both authorization and the previous revision in
// the UPDATE itself, even when the preceding history read saw a match.
func TestRevisionUpdateCarriesWritePredicates(t *testing.T) {
	for _, db := range []string{"postgres", "mysql", "mariadb", "sqlite", "mssql", "oracle", "snowflake", "bigquery", "redshift"} {
		t.Run(db, func(t *testing.T) {
			var cols []sdata.DBColumn
			for _, name := range []string{"id", "owner", "value", "revision"} {
				col := sdata.DBColumn{Schema: "public", Table: "items", Name: name, Type: "text", NotNull: true}
				if name == "id" {
					col.Type = "integer"
					col.PrimaryKey = true
					col.UniqueKey = true
				}
				cols = append(cols, col)
			}
			schema, err := sdata.NewDBSchema(sdata.NewDBInfo(db, 0, "public", "app", cols, nil, nil), nil)
			if err != nil {
				t.Fatal(err)
			}
			qcc, err := qcode.NewCompiler(schema, qcode.Config{DBSchema: "public", Revisions: map[[2]string]qcode.RevisionPolicy{
				{"public", "items"}: {Column: "revision", HistoryColumns: []string{"value"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := qcc.AddRole("user", "public", "items", qcode.TRConfig{Update: qcode.UpdateConfig{Filters: []string{`{owner:{eq:$user_id}}`}}}); err != nil {
				t.Fatal(err)
			}
			qc, err := qcc.Compile([]byte(`mutation {items(id:7,if_revision:"old",update:{value:"new"}){id}}`), nil, "user", "")
			if err != nil {
				t.Fatal(err)
			}
			pc := psql.NewCompiler(psql.Config{DBType: db})
			plan, err := pc.CompileRevision(qc)
			if err != nil {
				t.Fatal(err)
			}
			_, where, ok := strings.Cut(plan.Update.SQL, " WHERE ")
			if !ok {
				t.Fatalf("unguarded UPDATE: %s", plan.Update.SQL)
			}
			d := pc.GetDialect()
			for _, col := range []string{"id", "owner", "revision"} {
				if !strings.Contains(strings.ToLower(where), strings.ToLower(d.QuoteIdentifier(col))) {
					t.Fatalf("missing %s in predicate: %s", col, where)
				}
			}
			binds := map[string]string{}
			for i, p := range plan.Update.Metadata.Params() {
				binds[p.Name] = d.BindVar(i + 1)
			}
			if binds["user_id"] == "" || binds["@match_seen"] == "" || binds["@next"] == "" {
				t.Fatalf("missing update bindings: %v", binds)
			}
			caps, _ := dialect.RevisionSQLFor(db)
			expected := caps.TextPrefix + d.QuoteIdentifier("revision") + caps.TextSuffix + " = " + caps.TextPrefix + binds["@match_seen"] + caps.TextSuffix
			if !strings.HasSuffix(where, expected) {
				t.Fatalf("missing %q in %s", expected, where)
			}
		})
	}
}

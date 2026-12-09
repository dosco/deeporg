package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/serv/v3/internal/mcpcompat/server"
	"github.com/spf13/afero"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap/zaptest"
	_ "modernc.org/sqlite"
)

func TestMCPToolSchemasMatchHandlerContracts(t *testing.T) {
	ms := mockLegacyMcpServerWithConfig(MCPConfig{AllowWorkflowUpdates: true, LegacyDiscovery: true})
	ms.service.conf().Serv.Production = false
	ms.srv = server.NewMCPServer("test", "0.0.0")
	ms.registerTools()

	validateWhere := ms.srv.ListTools()["validate_where_clause"].Tool
	whereSchema, ok := validateWhere.InputSchema.Properties["where"].(map[string]any)
	if !ok {
		t.Fatalf("expected validate_where_clause.where schema to be an object map, got %T", validateWhere.InputSchema.Properties["where"])
	}
	if whereSchema["type"] != "object" {
		t.Fatalf("expected validate_where_clause.where type=object, got %v", whereSchema["type"])
	}

	if _, exists := ms.srv.ListTools()["save_workflow"]; exists {
		t.Fatal("save_workflow should not be registered by MCP")
	}
}

func TestHandleValidateWhereClause_AcceptsObjectAndLegacyJSONString(t *testing.T) {
	ms := newSQLiteReadyMCPServer(t, nil, nil)

	t.Run("object input", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": map[string]any{
				"price":  map[string]any{"gt": 50.0},
				"active": map[string]any{"eq": true},
			},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !out.Valid {
			t.Fatalf("expected where clause to be valid, got errors: %+v", out.Errors)
		}
	})

	t.Run("legacy json string input", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": `{"active":{"eq":true}}`,
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !out.Valid {
			t.Fatalf("expected JSON string where clause to be valid, got errors: %+v", out.Errors)
		}
	})

	t.Run("invalid operator and malformed legacy json", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": map[string]any{
				"active": map[string]any{"gt": true},
			},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Valid || len(out.Errors) == 0 || out.Errors[0].Error != "invalid_operator" {
			t.Fatalf("expected invalid_operator error, got %+v", out.Errors)
		}

		res, err = ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": `{"active":`,
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Valid || len(out.Errors) == 0 || out.Errors[0].Error != "parse_error" {
			t.Fatalf("expected parse_error, got %+v", out.Errors)
		}
	})
}

func TestHandleValidateWhereClause_CompilerBackedValidation(t *testing.T) {
	ms := newSQLiteReadyMCPServer(t, nil, nil)

	t.Run("graphql literal string input", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table":    "users",
			"database": core.DefaultDBName,
			"where":    `{ name: { eq: "Ada" } }`,
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !out.Valid {
			t.Fatalf("expected GraphQL literal where clause to be valid, got errors: %+v", out.Errors)
		}
		if out.ValidatedBy != "compiler" || out.ExampleQuery == "" {
			t.Fatalf("expected compiler validation metadata, got validated_by=%q example=%q", out.ValidatedBy, out.ExampleQuery)
		}
		if !strings.Contains(out.ExampleQuery, `@database(name: "default")`) {
			t.Fatalf("expected database directive in validation query, got %q", out.ExampleQuery)
		}
	})

	t.Run("nested relationship typo rejected by compiler", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": map[string]any{
				"profile": map[string]any{
					"emial": map[string]any{"eq": "admin@example.com"},
				},
			},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Valid || len(out.CompilerErrors) == 0 {
			t.Fatalf("expected compiler rejection for nested typo, got valid=%v compiler=%v errors=%+v", out.Valid, out.CompilerErrors, out.Errors)
		}
	})

	t.Run("invalid logical shape rejected by compiler", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": map[string]any{
				"and": map[string]any{"id": map[string]any{"eq": 1.0}},
			},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Valid || len(out.CompilerErrors) == 0 {
			t.Fatalf("expected compiler rejection for invalid logical shape, got valid=%v compiler=%v errors=%+v", out.Valid, out.CompilerErrors, out.Errors)
		}
	})

	t.Run("compiler supported operator alias", func(t *testing.T) {
		res, err := ms.handleValidateWhereClause(context.Background(), newToolRequest(map[string]any{
			"table": "users",
			"where": map[string]any{
				"id": map[string]any{"equals": 1.0},
			},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var out WhereValidationResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !out.Valid {
			t.Fatalf("expected compiler-supported operator alias to validate, got compiler=%v errors=%+v", out.CompilerErrors, out.Errors)
		}
	})
}

func TestNormalizeColumnType_DialectAwareBooleans(t *testing.T) {
	tests := []struct {
		dbType string
		want   string
	}{
		{dbType: "bool", want: "boolean"},
		{dbType: "boolean", want: "boolean"},
		{dbType: "tinyint(1)", want: "boolean"},
		{dbType: "BIT", want: "boolean"},
		{dbType: "number(1)", want: "boolean"},
		{dbType: "number(1,0)", want: "boolean"},
		{dbType: "numeric(7,2)", want: "numeric"},
		{dbType: "tinyint(4)", want: "numeric"},
		{dbType: "geometry(Point,4326)", want: "geometry"},
		{dbType: "point", want: "geometry"},
		{dbType: "timestamp without time zone", want: "timestamp"},
		{dbType: "double precision", want: "numeric"},
		{dbType: "uniqueidentifier", want: "uuid"},
	}

	for _, tt := range tests {
		if got := normalizeColumnType(tt.dbType); got != tt.want {
			t.Fatalf("normalizeColumnType(%q) = %q, want %q", tt.dbType, got, tt.want)
		}
	}
}

func newSQLiteReadyMCPServer(t *testing.T, queries map[string]string, queryVars map[string]string, fragments ...map[string]string) *mcpServer {
	t.Helper()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.sqlite3")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
	})

	for _, stmt := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, price NUMERIC, active BOOLEAN, created_at TEXT)`,
		`INSERT INTO users (id, name, price, active, created_at) VALUES (1, 'Ada', 75.5, 1, '2026-03-09T00:00:00Z')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	mem := afero.NewMemMapFs()
	fs := newAferoFS(mem, "/")

	for name, query := range queries {
		if err := fs.Put("/queries/"+name+".gql", []byte(query)); err != nil {
			t.Fatalf("write query %s: %v", name, err)
		}
	}
	for name, vars := range queryVars {
		if err := fs.Put("/queries/"+name+".json", []byte(vars)); err != nil {
			t.Fatalf("write query vars %s: %v", name, err)
		}
	}
	if len(fragments) > 0 {
		for name, fragment := range fragments[0] {
			if err := fs.Put("/queries/fragments/"+name+".gql", []byte(fragment)); err != nil {
				t.Fatalf("write fragment %s: %v", name, err)
			}
		}
	}

	conf := &Config{
		Core: core.Config{
			DBType:     "sqlite",
			Production: false,
		},
		Serv: Serv{Production: false},
	}

	svc := seedRuntime(&graphjinService{

		fs:     fs,
		log:    zaptest.NewLogger(t).Sugar(),
		tracer: otel.Tracer("graphjin-serv-test"),
	}, runtimeSnapshot{conf: conf, dbs: map[string]*sql.DB{core.DefaultDBName: db}})

	gj, err := core.NewGraphJin(&conf.Core, db, core.OptionSetFS(fs), core.OptionSetDatabases(svc.dbs()))
	if err != nil {
		t.Fatalf("init graphjin: %v", err)
	}
	t.Cleanup(func() {
		gj.Close()
	})

	svc.setGJ(gj)
	return &mcpServer{service: svc, ctx: context.Background()}
}

func TestClassifyExecError_AllDialects(t *testing.T) {
	cases := []struct {
		name     string
		dbType   string
		errMsg   string
		wantKind string
		wantTbl  string
		wantCol  string
	}{
		// postgres
		{"pg_column", "postgres", `pq: column salesorderdetail_0.salesorderid does not exist`, ExecKindColumnNotFound, "salesorderdetail", "salesorderid"},
		{"pg_table", "postgres", `pq: relation "users" does not exist`, ExecKindTableNotFound, "users", ""},
		{"pg_type", "postgres", `pq: invalid input syntax for type integer: "abc"`, ExecKindTypeMismatch, "", "integer"},
		{"pg_perm", "postgres", `pq: permission denied for relation "secrets"`, ExecKindPermission, "", "secrets"},
		// mysql
		{"my_column", "mysql", `Error 1054: Unknown column 'foo' in 'field list'`, ExecKindColumnNotFound, "", "foo"},
		{"my_table", "mysql", `Error 1146: Table 'shop.orders' doesn't exist`, ExecKindTableNotFound, "orders", ""},
		{"my_type", "mysql", `Error 1366: Incorrect integer value: 'abc' for column 'age' at row 1`, ExecKindTypeMismatch, "", "abc"},
		// mariadb (same patterns as mysql)
		{"maria_col", "mariadb", `Error 1054: Unknown column 'bar' in 'where clause'`, ExecKindColumnNotFound, "", "bar"},
		// sqlite
		{"sl_column", "sqlite", `no such column: orders.total`, ExecKindColumnNotFound, "orders", "total"},
		{"sl_table", "sqlite", `no such table: orders`, ExecKindTableNotFound, "orders", ""},
		{"sl_type", "sqlite", `datatype mismatch`, ExecKindTypeMismatch, "", ""},
		// oracle
		{"or_column", "oracle", `ORA-00904: "FOO": invalid identifier`, ExecKindColumnNotFound, "", "FOO"},
		{"or_table", "oracle", `ORA-00942: table or view does not exist`, ExecKindTableNotFound, "", ""},
		{"or_type", "oracle", `ORA-01722: invalid number`, ExecKindTypeMismatch, "", ""},
		// mssql
		{"ms_column", "mssql", `mssql: Invalid column name 'salesorderid'.`, ExecKindColumnNotFound, "", "salesorderid"},
		{"ms_table", "mssql", `mssql: Invalid object name 'orders'.`, ExecKindTableNotFound, "orders", ""},
		// snowflake
		{"sf_column", "snowflake", `000904 (42000): SQL compilation error: error line 1 at position 7\ninvalid identifier 'NOT_A_COL'`, ExecKindColumnNotFound, "", "NOT_A_COL"},
		{"sf_table", "snowflake", `Object 'PUBLIC.NOPE' does not exist or not authorized.`, ExecKindTableNotFound, "PUBLIC.NOPE", ""},
		// mongodb
		{"mg_field", "mongodb", `field path 'foo.bar' is invalid`, ExecKindColumnNotFound, "foo", "bar"},
		{"mg_ns", "mongodb", `ns not found`, ExecKindTableNotFound, "", ""},
		// unknown / aliases
		{"empty_dbtype_pg_alias", "", `pq: column "x" does not exist`, ExecKindColumnNotFound, "", "x"},
		{"sqlserver_alias", "sqlserver", `mssql: Invalid column name 'y'.`, ExecKindColumnNotFound, "", "y"},
		{"unknown_dialect", "duckdb", `something went wrong`, ExecKindUnknown, "", ""},
		{"empty_msg", "postgres", ``, ExecKindUnknown, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyExecError(tc.dbType, tc.errMsg)
			if got.Kind != tc.wantKind {
				t.Fatalf("kind: got %q want %q (msg=%q)", got.Kind, tc.wantKind, tc.errMsg)
			}
			if !strings.EqualFold(got.Table, tc.wantTbl) {
				t.Errorf("table: got %q want %q", got.Table, tc.wantTbl)
			}
			if !strings.EqualFold(got.Column, tc.wantCol) {
				t.Errorf("column: got %q want %q", got.Column, tc.wantCol)
			}
		})
	}
}

func TestAggregationLimitations(t *testing.T) {
	limits := aggregationLimitations()
	if len(limits) == 0 {
		t.Fatal("expected non-empty aggregation limitations")
	}
	// Each limitation must be a complete sentence pointing at a remedy
	// or a tool — agents read these and need actionable text.
	for i, l := range limits {
		if !strings.HasSuffix(l, ".") {
			t.Errorf("limitation[%d] should end with a period: %q", i, l)
		}
	}
	// The most load-bearing one (matches our Stage 3 compile error)
	// must explicitly reference the metric_by_dimension pattern, since
	// that's the canonical fix.
	joined := strings.Join(limits, "\n")
	for _, want := range []string{
		"order_by",
		"distinct",
		"metric_by_dimension",
		"MongoDB",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("limitations should mention %q; got:\n%s", want, joined)
		}
	}
}

func TestGenerateAggregations_UsageReferencesPatterns(t *testing.T) {
	// Minimal in-memory schema with a numeric column so the aggregation
	// generator emits sum_/avg_ entries.
	schema := &core.TableSchema{
		Name: "purchases",
		Columns: []core.ColumnInfo{
			{Name: "id", Type: "bigint", PrimaryKey: true},
			{Name: "amount", Type: "numeric"},
		},
	}
	agg := generateAggregations(schema)

	if !strings.Contains(agg.Usage, "query_pattern") {
		t.Errorf("Usage should reference query_pattern catalog rows; got: %q", agg.Usage)
	}
	if !strings.Contains(agg.Usage, "graphjin_repair") {
		t.Errorf("Usage should reference graphjin_repair; got: %q", agg.Usage)
	}
	if len(agg.Limitations) == 0 {
		t.Errorf("Limitations should be populated alongside Usage")
	}
}

func TestStripAliasSuffix(t *testing.T) {
	cases := map[string]string{
		"":                    "",
		"orders":              "orders",
		"orders_0":            "orders",
		"salesorderdetail_42": "salesorderdetail",
		"order_items":         "order_items",      // _items isn't numeric — preserved
		"orders_":             "orders_",          // trailing underscore — preserved
		"my_table_5_extra":    "my_table_5_extra", // not a trailing numeric suffix
		"my_table_5":          "my_table",
	}
	for in, want := range cases {
		if got := stripAliasSuffix(in); got != want {
			t.Errorf("stripAliasSuffix(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestDetectFKDisambiguation(t *testing.T) {
	out := detectFKDisambiguation([]RelationshipRef{
		{Table: "users", Column: "user_id"},
		{Table: "products", Column: "product_id"},
	})
	if len(out) != 0 {
		t.Fatalf("expected empty disambiguation, got %+v", out)
	}

	out = detectFKDisambiguation([]RelationshipRef{
		{Table: "users", Column: "customer_id"},
		{Table: "users", Column: "salesperson_id"},
		{Table: "products", Column: "product_id"},
	})
	if len(out) != 1 {
		t.Fatalf("expected 1 disambiguation entry, got %d", len(out))
	}
	entry := out[0]
	if entry.Target != "users" {
		t.Fatalf("expected target=users, got %s", entry.Target)
	}
	if !entry.Ambiguous {
		t.Fatal("expected Ambiguous=true")
	}
	if len(entry.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(entry.Candidates))
	}
	cols := entry.Candidates[0].Column + "," + entry.Candidates[1].Column
	if !strings.Contains(cols, "customer_id") || !strings.Contains(cols, "salesperson_id") {
		t.Fatalf("expected customer_id + salesperson_id, got %s", cols)
	}
	for _, c := range entry.Candidates {
		if !strings.Contains(c.Snippet, "@through(column:") {
			t.Fatalf("snippet missing @through(column:): %s", c.Snippet)
		}
	}
}

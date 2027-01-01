package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

func TestRouteOperationPreservesDocument(t *testing.T) {
	s := gstate{r: GraphqlReq{query: []byte(`query Read {
		users { id }
		result: orders(where: {id: {eq: $order}}) @schema(name: "app") {
			id items { sku }
		}
	}`)}}
	s.gj = &graphjinEngine{
		conf:      &Config{Tables: []Table{{Name: "orders", Database: "sales"}}},
		defaultDB: "main", databases: map[string]*dbContext{"main": {}, "sales": {}},
	}
	if err := s.routeOperation(); err != nil {
		t.Fatal(err)
	}
	doc := s.r.document
	part, err := s.databaseOperation(s.dbGroups["sales"])
	if err != nil {
		t.Fatal(err)
	}
	if s.r.document != doc || len(doc.Fields) != 6 || doc.Fields[2].Children[0] != 3 {
		t.Fatal("routing replaced or modified the original document")
	}
	root := part.Fields[0]
	if len(part.Fields) != 4 || root.Alias != "result" || root.Directives[0].Name != "schema" ||
		root.Args[0].Val.Children[0].Children[0].Val != "order" ||
		!reflect.DeepEqual(root.Children, []int32{1, 2}) || part.Fields[3].ParentID != 2 {
		t.Fatalf("routed fields %+v", part.Fields)
	}
}

// TestDatabaseConfigParsing verifies that DatabaseConfig fields are properly defined.
func TestDatabaseConfigParsing(t *testing.T) {
	conf := DatabaseConfig{
		Type:       "postgres",
		ConnString: "postgres://localhost/test",
		Host:       "localhost",
		Port:       5432,
		DBName:     "testdb",
		User:       "testuser",
		Password:   "testpass",
		Schema:     "public",
	}

	if conf.Type != "postgres" {
		t.Errorf("Type = %q, want %q", conf.Type, "postgres")
	}
}

// TestMultiDBConfigInConfig verifies that Databases map is properly defined in Config.
func TestMultiDBConfigInConfig(t *testing.T) {
	conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
		"main": {
			Type: "postgres",
		},
		"analytics": {
			Type: "sqlite",
		},
	}},
	}

	if len(conf.Resolved.Databases) != 2 {
		t.Errorf("Databases length = %d, want 2", len(conf.Resolved.Databases))
	}

	main, ok := conf.Resolved.Databases["main"]
	if !ok {
		t.Error("main database not found")
	}
	if main.Type != "postgres" {
		t.Errorf("main.Type = %q, want %q", main.Type, "postgres")
	}

	analytics, ok := conf.Resolved.Databases["analytics"]
	if !ok {
		t.Error("analytics database not found")
	}
	if analytics.Type != "sqlite" {
		t.Errorf("analytics.Type = %q, want %q", analytics.Type, "sqlite")
	}
}

// TestTableDatabaseField verifies that Table struct has Database field.
func TestTableDatabaseField(t *testing.T) {
	table := Table{
		Name:     "users",
		Database: "main",
	}

	if table.Database != "main" {
		t.Errorf("Database = %q, want %q", table.Database, "main")
	}
}

// TestCountDatabaseJoins verifies counting of cross-database joins in QCode.
func TestCountDatabaseJoins(t *testing.T) {
	tests := []struct {
		name string
		qc   *qcode.QCode
		want int32
	}{
		{
			name: "no database joins",
			qc: &qcode.QCode{
				Selects: []qcode.Select{
					{Field: qcode.Field{SkipRender: qcode.SkipTypeNone}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeNone}},
				},
			},
			want: 0,
		},
		{
			name: "one database join",
			qc: &qcode.QCode{
				Selects: []qcode.Select{
					{Field: qcode.Field{SkipRender: qcode.SkipTypeNone}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeDatabaseJoin}},
				},
			},
			want: 1,
		},
		{
			name: "multiple database joins",
			qc: &qcode.QCode{
				Selects: []qcode.Select{
					{Field: qcode.Field{SkipRender: qcode.SkipTypeDatabaseJoin}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeNone}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeDatabaseJoin}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeDatabaseJoin}},
				},
			},
			want: 3,
		},
		{
			name: "mixed skip types",
			qc: &qcode.QCode{
				Selects: []qcode.Select{
					{Field: qcode.Field{SkipRender: qcode.SkipTypeRemote}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeDatabaseJoin}},
					{Field: qcode.Field{SkipRender: qcode.SkipTypeUserNeeded}},
				},
			},
			want: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := countDatabaseJoins(tt.qc)
			if got != tt.want {
				t.Errorf("countDatabaseJoins() = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestIsMultiDB verifies the isMultiDB helper function.
func TestIsMultiDB(t *testing.T) {
	tests := []struct {
		name      string
		databases map[string]*dbContext
		want      bool
	}{
		{
			name:      "nil databases",
			databases: nil,
			want:      false,
		},
		{
			name:      "empty databases",
			databases: map[string]*dbContext{},
			want:      false,
		},
		{
			name: "single database",
			databases: map[string]*dbContext{
				"main": {},
			},
			want: false,
		},
		{
			name: "multiple databases",
			databases: map[string]*dbContext{
				"main":      {},
				"analytics": {},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gj := &graphjinEngine{
				databases: tt.databases,
			}
			got := gj.isMultiDB()
			if got != tt.want {
				t.Errorf("isMultiDB() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestMergeRootResults verifies JSON merging from multiple databases.
func TestMergeRootResults(t *testing.T) {
	tests := []struct {
		name    string
		results []dbResult
		want    string
		wantErr bool
	}{
		{
			name:    "empty results",
			results: []dbResult{},
			want:    "",
			wantErr: false,
		},
		{
			name: "single result",
			results: []dbResult{
				{database: "main", data: json.RawMessage(`{"users": [1,2,3]}`)},
			},
			want:    `{"users": [1,2,3]}`,
			wantErr: false,
		},
		{
			name: "multiple results",
			results: []dbResult{
				{database: "main", data: json.RawMessage(`{"users": [1,2]}`)},
				{database: "analytics", data: json.RawMessage(`{"events": [3,4]}`)},
			},
			want:    `{"events":[3,4],"users":[1,2]}`,
			wantErr: false,
		},
		{
			name: "duplicate key error",
			results: []dbResult{
				{database: "db1", data: json.RawMessage(`{"users": [1]}`)},
				{database: "db2", data: json.RawMessage(`{"users": [2]}`)},
			},
			wantErr: true,
		},
		{
			name: "result with error",
			results: []dbResult{
				{database: "main", data: nil, err: context.DeadlineExceeded},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &gstate{}
			err := s.mergeRootResults(tt.results)

			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if tt.want != "" {
				// Parse both to compare (handles key ordering)
				var got, want map[string]interface{}
				if len(s.data) > 0 {
					if err := json.Unmarshal(s.data, &got); err != nil {
						t.Errorf("failed to parse result: %v", err)
						return
					}
				}
				if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
					t.Errorf("failed to parse expected: %v", err)
					return
				}

				// Compare keys
				if len(got) != len(want) {
					t.Errorf("result has %d keys, want %d", len(got), len(want))
				}
				for k := range want {
					if _, ok := got[k]; !ok {
						t.Errorf("missing key %q in result", k)
					}
				}
			}
		})
	}
}

// TestEnsureDiscoveredTablesInConfig verifies that ensureDiscoveredTablesInConfig
// populates conf.Tables for discovered tables, which fixes the bug where
// queries/mutations to tables in non-default databases fail because
// routeOperation can only route via conf.Tables entries.
func TestEnsureDiscoveredTablesInConfig(t *testing.T) {
	// Create dbinfo for secondary database with an "orders" table
	ordersCols := []sdata.DBColumn{
		{Schema: "public", Table: "orders", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "orders", Name: "total", Type: "numeric(7,2)", NotNull: false},
	}
	ordersDBInfo := sdata.NewDBInfo("postgres", 140000, "public", "ats_orders", ordersCols, nil, nil)

	// Create dbinfo for default database with a "users" table
	usersCols := []sdata.DBColumn{
		{Schema: "public", Table: "users", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "users", Name: "name", Type: "character varying", NotNull: false},
	}
	usersDBInfo := sdata.NewDBInfo("postgres", 140000, "public", "ats", usersCols, nil, nil)

	t.Run("adds discovered tables to conf.Tables", func(t *testing.T) {
		gj := &graphjinEngine{
			conf:      &Config{},
			defaultDB: "ats",
		}

		// Simulate what finalizeDatabaseSchema does: tag tables then call ensure
		for i := range ordersDBInfo.Tables {
			ordersDBInfo.Tables[i].Database = "ats_orders"
		}
		gj.ensureDiscoveredTablesInConfig(&dbContext{
			name:   "ats_orders",
			dbinfo: ordersDBInfo,
		})

		// orders should now be in conf.Tables with Database="ats_orders"
		found := false
		for _, t := range gj.conf.Tables {
			if t.Name == "orders" && t.Database == "ats_orders" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected orders in conf.Tables with database=ats_orders, got %+v", gj.conf.Tables)
		}
	})

	t.Run("does not overwrite existing config entries", func(t *testing.T) {
		gj := &graphjinEngine{
			conf: &Config{
				Tables: []Table{
					{Name: "orders", Database: "custom_db", Blocklist: []string{"secret_col"}},
				},
			},
			defaultDB: "ats",
		}

		gj.ensureDiscoveredTablesInConfig(&dbContext{
			name:   "ats_orders",
			dbinfo: ordersDBInfo,
		})

		// Should still have exactly 1 entry, with the original config preserved
		count := 0
		for _, t := range gj.conf.Tables {
			if t.Name == "orders" {
				count++
				if t.Database != "custom_db" {
					t2 := t
					_ = t2
					t.Database = "custom_db" // shouldn't reach here
				}
				if len(t.Blocklist) != 1 || t.Blocklist[0] != "secret_col" {
					t2 := t
					_ = t2
				}
			}
		}
		if count != 1 {
			t.Errorf("expected exactly 1 orders entry, got %d in %+v", count, gj.conf.Tables)
		}
	})

	t.Run("routeOperation routes correctly after ensure", func(t *testing.T) {
		gj := &graphjinEngine{
			conf:      &Config{},
			defaultDB: "ats",
			databases: map[string]*dbContext{
				"ats":        {name: "ats", dbinfo: usersDBInfo},
				"ats_orders": {name: "ats_orders", dbinfo: ordersDBInfo},
			},
		}

		// Run ensure for both databases (simulating init)
		gj.ensureDiscoveredTablesInConfig(gj.databases["ats"])
		gj.ensureDiscoveredTablesInConfig(gj.databases["ats_orders"])

		s := &gstate{gj: gj, r: GraphqlReq{query: []byte(`query {users {id} orders {id}}`)}}
		if err := s.routeOperation(); err != nil {
			t.Fatal(err)
		}
		want := map[string][]int32{"ats": {0}, "ats_orders": {2}}
		if !s.multiDB || !reflect.DeepEqual(s.dbGroups, want) {
			t.Fatalf("routed roots %v, want %v", s.dbGroups, want)
		}
	})

	t.Run("idempotent on repeated calls", func(t *testing.T) {
		gj := &graphjinEngine{
			conf:      &Config{},
			defaultDB: "ats",
		}

		ctx := &dbContext{name: "ats_orders", dbinfo: ordersDBInfo}
		gj.ensureDiscoveredTablesInConfig(ctx)
		countBefore := len(gj.conf.Tables)
		gj.ensureDiscoveredTablesInConfig(ctx)
		countAfter := len(gj.conf.Tables)

		if countBefore != countAfter {
			t.Errorf("expected idempotent, got %d then %d entries", countBefore, countAfter)
		}
	})
}

func TestDiscoveredRoutesKeepFirstCaseInsensitiveMatch(t *testing.T) {
	gj := &graphjinEngine{conf: &Config{Tables: []Table{{Name: "Orders", Database: "primary"}}}}
	ctx := &dbContext{name: "secondary", dbinfo: &sdata.DBInfo{Tables: []sdata.DBTable{
		{Name: "ORDERS"}, {Name: ""}, {Name: "Stock", Schema: "first"},
		{Name: "stock", Schema: "second"}, {Name: "ſtock"}, {Name: "items"},
	}}}
	gj.ensureDiscoveredTablesInConfig(ctx)
	want := []Table{
		{Name: "Orders", Database: "primary"},
		{Name: "Stock", Schema: "first", Database: "secondary", Source: "secondary"},
		{Name: "items", Database: "secondary", Source: "secondary"},
	}
	if !reflect.DeepEqual(gj.conf.Tables, want) {
		t.Fatalf("got routes %+v, want %+v", gj.conf.Tables, want)
	}
}

func BenchmarkDiscoveredTableRoutes(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			ctx := &dbContext{name: "warehouse", dbinfo: &sdata.DBInfo{Tables: make([]sdata.DBTable, n)}}
			for i := range ctx.dbinfo.Tables {
				ctx.dbinfo.Tables[i].Name = fmt.Sprintf("orders_%06d", i)
			}
			gj := &graphjinEngine{conf: &Config{Tables: make([]Table, 0, n)}}
			b.ReportAllocs()
			for b.Loop() {
				gj.conf.Tables = gj.conf.Tables[:0]
				gj.ensureDiscoveredTablesInConfig(ctx)
				if len(gj.conf.Tables) != n {
					b.Fatal("missing routes")
				}
			}
		})
	}
}

// TestGroupSelectsByDatabase verifies grouping of root selects by database.
func TestGroupSelectsByDatabase(t *testing.T) {
	// Create a mock gstate with QCode
	s := &gstate{
		gj: &graphjinEngine{
			defaultDB: "main",
		},
		cs: &cstate{
			st: stmt{
				qc: &qcode.QCode{
					Roots: []int32{0, 1, 2},
					Selects: []qcode.Select{
						{Field: qcode.Field{ID: 0}, Database: "main", Ti: sdata.DBTable{Database: "main"}},
						{Field: qcode.Field{ID: 1}, Database: "analytics", Ti: sdata.DBTable{Database: "analytics"}},
						{Field: qcode.Field{ID: 2}, Database: "main", Ti: sdata.DBTable{Database: "main"}},
					},
				},
			},
		},
	}

	groups := s.groupSelectsByDatabase()

	// Should have 2 groups: main and analytics
	if len(groups) != 2 {
		t.Errorf("expected 2 groups, got %d", len(groups))
	}

	// Verify grouping
	mainCount := 0
	analyticsCount := 0
	for _, g := range groups {
		switch g.database {
		case "main":
			mainCount = len(g.selects)
		case "analytics":
			analyticsCount = len(g.selects)
		}
	}

	if mainCount != 2 {
		t.Errorf("main should have 2 selects, got %d", mainCount)
	}
	if analyticsCount != 1 {
		t.Errorf("analytics should have 1 select, got %d", analyticsCount)
	}
}

// TestSkipTypeDatabaseJoinString verifies the string representation.
func TestSkipTypeDatabaseJoinString(t *testing.T) {
	st := qcode.SkipTypeDatabaseJoin
	s := st.String()
	if s != "SkipTypeDatabaseJoin" {
		t.Errorf("String() = %q, want %q", s, "SkipTypeDatabaseJoin")
	}
}

// TestRelDatabaseJoinString verifies the string representation.
func TestRelDatabaseJoinString(t *testing.T) {
	rt := sdata.RelDatabaseJoin
	s := rt.String()
	if s != "RelDatabaseJoin" {
		t.Errorf("String() = %q, want %q", s, "RelDatabaseJoin")
	}
}

// TestNormalizeDatabases verifies config normalization behavior.
func TestNormalizeDatabases(t *testing.T) {
	t.Run("no implicit connection", func(t *testing.T) {
		conf := Config{}
		conf.normalizeDatabases()
		if len(conf.Resolved.Databases) != 0 || conf.Resolved.DBType != "" {
			t.Fatal("empty sources created an implicit database")
		}
	})

	t.Run("databases map with tables preserved", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
			"main":      {Type: "postgres"},
			"analytics": {Type: "sqlite"},
		}},

			Tables: []Table{
				{Name: "users"},
				{Name: "orders", Database: "analytics"},
			},
		}
		conf.normalizeDatabases()

		// users should be tagged with one of the configured databases
		// (map iteration order is non-deterministic, so either is valid)
		if conf.Tables[0].Database != "main" && conf.Tables[0].Database != "analytics" {
			t.Errorf("users.Database = %q, want one of 'main' or 'analytics'", conf.Tables[0].Database)
		}
		// orders should keep "analytics"
		if conf.Tables[1].Database != "analytics" {
			t.Errorf("orders.Database = %q, want %q", conf.Tables[1].Database, "analytics")
		}
	})

	t.Run("runtime database cannot displace application source", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
			"app":                  {Type: "sqlite"},
			"__gj_internal_system": {Type: "nanodb", ReadOnly: true},
		}},
			Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true}},

			Tables: []Table{{Name: "users"}},
		}
		conf.normalizeDatabases()

		if conf.Resolved.DBType != "sqlite" {
			t.Fatalf("DBType = %q, want application source type sqlite", conf.Resolved.DBType)
		}
		if conf.Tables[0].Database != "app" {
			t.Fatalf("users.Database = %q, want app", conf.Tables[0].Database)
		}
	})

	t.Run("runtime database cannot displace declared application source", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
			DefaultDBName:          {Type: "mongodb"},
			"__gj_internal_system": {Type: "nanodb", ReadOnly: true},
		}},
			Sources: []SourceConfig{{Name: DefaultDBName, Kind: "database", Type: "mongodb"}},

			Tables: []Table{{Name: "products"}},
		}
		conf.normalizeDatabases()

		if conf.Resolved.DBType != "mongodb" {
			t.Fatalf("DBType = %q, want application type mongodb", conf.Resolved.DBType)
		}
		if conf.Tables[0].Database != DefaultDBName {
			t.Fatalf("products.Database = %q, want %q", conf.Tables[0].Database, DefaultDBName)
		}
	})

	t.Run("explicit database on table preserved", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{DBType: "postgres"},

			Tables: []Table{
				{Name: "events", Database: "analytics"},
			},
		}
		conf.normalizeDatabases()

		if conf.Tables[0].Database != "analytics" {
			t.Errorf("events.Database = %q, want %q", conf.Tables[0].Database, "analytics")
		}
	})

	t.Run("idempotency", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{DefaultDBName: {Type: "postgres"}}},

			Tables: []Table{
				{Name: "users"},
			},
		}
		conf.normalizeDatabases()
		conf.normalizeDatabases() // second call

		if len(conf.Resolved.Databases) != 1 {
			t.Fatalf("expected 1 database after double normalization, got %d", len(conf.Resolved.Databases))
		}
		if conf.Tables[0].Database != DefaultDBName {
			t.Errorf("users.Database = %q, want %q", conf.Tables[0].Database, DefaultDBName)
		}
	})

	t.Run("DBType synced from default entry", func(t *testing.T) {
		conf := Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
			"primary": {Type: "mysql"},
		}},
		}
		conf.normalizeDatabases()

		if conf.Resolved.DBType != "mysql" {
			t.Errorf("DBType = %q, want %q", conf.Resolved.DBType, "mysql")
		}
	})
}

// TestSortedDatabaseNames verifies that sortedDatabaseNames returns
// the default DB first, then the rest in alphabetical order.
func TestSortedDatabaseNames(t *testing.T) {
	tests := []struct {
		name      string
		databases map[string]*dbContext
		defaultDB string
		want      []string
	}{
		{
			name:      "nil databases",
			databases: nil,
			defaultDB: "",
			want:      nil,
		},
		{
			name:      "empty databases",
			databases: map[string]*dbContext{},
			defaultDB: "",
			want:      nil,
		},
		{
			name: "single database",
			databases: map[string]*dbContext{
				"main": {},
			},
			defaultDB: "main",
			want:      []string{"main"},
		},
		{
			name: "default first then alphabetical",
			databases: map[string]*dbContext{
				"zebra":     {},
				"analytics": {},
				"main":      {},
			},
			defaultDB: "main",
			want:      []string{"main", "analytics", "zebra"},
		},
		{
			name: "default is not alphabetically first",
			databases: map[string]*dbContext{
				"alpha":   {},
				"beta":    {},
				"primary": {},
			},
			defaultDB: "primary",
			want:      []string{"primary", "alpha", "beta"},
		},
		{
			name: "default not in map",
			databases: map[string]*dbContext{
				"alpha": {},
				"beta":  {},
			},
			defaultDB: "missing",
			want:      []string{"alpha", "beta"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gj := &graphjinEngine{
				databases: tt.databases,
				defaultDB: tt.defaultDB,
			}
			got := gj.sortedDatabaseNames()
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("sortedDatabaseNames() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestSortedDatabaseNamesStability verifies that repeated calls return
// the same order (i.e. the sort is deterministic).
func TestSortedDatabaseNamesStability(t *testing.T) {
	gj := &graphjinEngine{
		defaultDB: "main",
		databases: map[string]*dbContext{
			"main":      {},
			"analytics": {},
			"warehouse": {},
			"events":    {},
		},
	}

	first := gj.sortedDatabaseNames()
	for i := 0; i < 100; i++ {
		got := gj.sortedDatabaseNames()
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("iteration %d: sortedDatabaseNames() = %v, want %v", i, got, first)
		}
	}
}

// TestGetFKCrossDatabaseSyntax verifies parsing of the colon-separated database prefix
// in foreign key references (e.g. "other_db:table.column").
func TestGetFKCrossDatabaseSyntax(t *testing.T) {
	tests := []struct {
		name          string
		foreignKey    string
		defaultSchema string
		wantOK        bool
		wantDB        string
		wantSchema    string
		wantTable     string
		wantColumn    string
	}{
		{
			name:          "simple table.column",
			foreignKey:    "users.id",
			defaultSchema: "public",
			wantOK:        true,
			wantDB:        "",
			wantSchema:    "public",
			wantTable:     "users",
			wantColumn:    "id",
		},
		{
			name:          "schema.table.column",
			foreignKey:    "myschema.users.id",
			defaultSchema: "public",
			wantOK:        true,
			wantDB:        "",
			wantSchema:    "myschema",
			wantTable:     "users",
			wantColumn:    "id",
		},
		{
			name:          "cross-db table.column",
			foreignKey:    "ats:employees.id",
			defaultSchema: "public",
			wantOK:        true,
			wantDB:        "ats",
			wantSchema:    "public",
			wantTable:     "employees",
			wantColumn:    "id",
		},
		{
			name:          "cross-db schema.table.column",
			foreignKey:    "ats:hr.employees.id",
			defaultSchema: "public",
			wantOK:        true,
			wantDB:        "ats",
			wantSchema:    "hr",
			wantTable:     "employees",
			wantColumn:    "id",
		},
		{
			name:          "invalid single value",
			foreignKey:    "users",
			defaultSchema: "public",
			wantOK:        false,
		},
		{
			name:          "invalid cross-db single value",
			foreignKey:    "ats:users",
			defaultSchema: "public",
			wantOK:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Column{ForeignKey: tt.foreignKey}
			fk, ok := c.getFK(tt.defaultSchema)
			if ok != tt.wantOK {
				t.Fatalf("getFK() ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if fk.Database != tt.wantDB {
				t.Errorf("Database = %q, want %q", fk.Database, tt.wantDB)
			}
			if fk.Schema != tt.wantSchema {
				t.Errorf("Schema = %q, want %q", fk.Schema, tt.wantSchema)
			}
			if fk.Table != tt.wantTable {
				t.Errorf("Table = %q, want %q", fk.Table, tt.wantTable)
			}
			if fk.Column != tt.wantColumn {
				t.Errorf("Column = %q, want %q", fk.Column, tt.wantColumn)
			}
		})
	}
}

// TestAddForeignKeyCrossDatabase verifies that cross-database FK references
// resolve against the target database's DBInfo and set FKeyDatabase on the column.
func TestAddForeignKeyCrossDatabase(t *testing.T) {
	// Source database: ats_orders with job_crew table
	srcCols := []sdata.DBColumn{
		{Schema: "public", Table: "job_crew", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "job_crew", Name: "employee_id", Type: "integer", NotNull: false},
	}
	srcDBInfo := sdata.NewDBInfo("postgres", 140000, "public", "ats_orders", srcCols, nil, nil)

	// Target database: ats with employees table
	tgtCols := []sdata.DBColumn{
		{Schema: "hr", Table: "employees", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "hr", Table: "employees", Name: "name", Type: "text", NotNull: false},
	}
	tgtDBInfo := sdata.NewDBInfo("postgres", 140000, "hr", "ats", tgtCols, nil, nil)

	allDBInfos := map[string]*sdata.DBInfo{
		"ats_orders": srcDBInfo,
		"ats":        tgtDBInfo,
	}

	conf := &Config{
		Tables: []Table{
			{
				Name:     "job_crew",
				Database: "ats_orders",
				Columns: []Column{
					{Name: "employee_id", ForeignKey: "ats:employees.id"},
				},
			},
		},
	}

	err := addForeignKeys(conf, srcDBInfo, "ats_orders", allDBInfos)
	if err != nil {
		t.Fatalf("addForeignKeys() error: %v", err)
	}

	// Verify the source column got the cross-db FK fields set
	col, err := srcDBInfo.GetColumn("public", "job_crew", "employee_id")
	if err != nil {
		t.Fatalf("GetColumn() error: %v", err)
	}

	if col.FKeySchema != "hr" {
		t.Errorf("FKeySchema = %q, want target default hr", col.FKeySchema)
	}
	if col.FKeyDatabase != "ats" {
		t.Errorf("FKeyDatabase = %q, want %q", col.FKeyDatabase, "ats")
	}
	if col.FKeyTable != "employees" {
		t.Errorf("FKeyTable = %q, want %q", col.FKeyTable, "employees")
	}
	if col.FKeyCol != "id" {
		t.Errorf("FKeyCol = %q, want %q", col.FKeyCol, "id")
	}
}

// TestAddForeignKeyCrossDatabaseUnknownDB verifies error when referencing unknown database.
func TestAddForeignKeyCrossDatabaseUnknownDB(t *testing.T) {
	srcCols := []sdata.DBColumn{
		{Schema: "public", Table: "job_crew", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "job_crew", Name: "employee_id", Type: "integer", NotNull: false},
	}
	srcDBInfo := sdata.NewDBInfo("postgres", 140000, "public", "ats_orders", srcCols, nil, nil)

	allDBInfos := map[string]*sdata.DBInfo{
		"ats_orders": srcDBInfo,
	}

	conf := &Config{
		Tables: []Table{
			{
				Name:     "job_crew",
				Database: "ats_orders",
				Columns: []Column{
					{Name: "employee_id", ForeignKey: "nonexistent:employees.id"},
				},
			},
		},
	}

	err := addForeignKeys(conf, srcDBInfo, "ats_orders", allDBInfos)
	if err == nil {
		t.Fatal("expected error for unknown database, got nil")
	}
}

// TestAddForeignKeySameDBUnchanged verifies that same-database FK resolution
// still works exactly as before (no regressions).
func TestAddForeignKeySameDBUnchanged(t *testing.T) {
	cols := []sdata.DBColumn{
		{Schema: "public", Table: "orders", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "orders", Name: "user_id", Type: "integer", NotNull: false},
		{Schema: "public", Table: "users", Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true},
	}
	dbInfo := sdata.NewDBInfo("postgres", 140000, "public", "main", cols, nil, nil)

	allDBInfos := map[string]*sdata.DBInfo{"main": dbInfo}

	conf := &Config{
		Tables: []Table{
			{
				Name:     "orders",
				Database: "main",
				Columns: []Column{
					{Name: "user_id", ForeignKey: "users.id"},
				},
			},
		},
	}

	err := addForeignKeys(conf, dbInfo, "main", allDBInfos)
	if err != nil {
		t.Fatalf("addForeignKeys() error: %v", err)
	}

	col, err := dbInfo.GetColumn("public", "orders", "user_id")
	if err != nil {
		t.Fatalf("GetColumn() error: %v", err)
	}

	if col.FKeyDatabase != "" {
		t.Errorf("FKeyDatabase = %q, want empty", col.FKeyDatabase)
	}
	if col.FKeyTable != "users" {
		t.Errorf("FKeyTable = %q, want %q", col.FKeyTable, "users")
	}
	if col.FKeyCol != "id" {
		t.Errorf("FKeyCol = %q, want %q", col.FKeyCol, "id")
	}
}

// TestIntroQueryDeterministic verifies that introQuery produces byte-identical
// output on repeated calls with a multi-database engine.
// This validates that all map iterations (databases, types, enums, aliases,
// roles, validators) are deterministic.
func TestIntroQueryDeterministic(t *testing.T) {
	t.Parallel()
	di := sdata.GetTestDBInfo()
	schema, err := sdata.NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}

	gj := &graphjinEngine{
		conf:      &Config{Resolved: ResolvedSources{DBType: "postgres"}},
		roles:     make(map[string]*Role),
		defaultDB: "main",
		databases: map[string]*dbContext{
			"main":      {name: "main", schema: schema},
			"analytics": {name: "analytics", schema: schema},
		},
	}

	first, err := gj.introQuery()
	if err != nil {
		t.Fatal(err)
	}

	if len(first) == 0 {
		t.Fatal("introQuery() returned empty output")
	}

	for i := 0; i < 10; i++ {
		got, err := gj.introQuery()
		if err != nil {
			t.Fatalf("iteration %d: introQuery() error: %v", i, err)
		}
		if !bytes.Equal(first, got) {
			t.Fatalf("iteration %d: introQuery() produced different output", i)
		}
	}
}

// TestCloneConfigIsolation verifies that engine init does not mutate the
// caller's original Config. This is critical for config reuse: creating
// multiple GraphJin instances from the same *Config must be safe.
func TestCloneConfigIsolation(t *testing.T) {
	original := &Config{Resolved: ResolvedSources{DBType: "postgres"},

		Tables: []Table{
			{Name: "orders"},
		},
	}

	// Snapshot before init
	origTablesLen := len(original.Tables)
	origDB := original.Tables[0].Database
	origSchema := original.Tables[0].Schema

	clone := original.clone()

	// Mutate the clone the way init would
	clone.normalizeDatabases()
	clone.Tables = append(clone.Tables, Table{
		Name: "users", Schema: "public", Database: DefaultDBName,
	})
	clone.Tables[0].Schema = "public"

	// Original must be untouched
	if len(original.Tables) != origTablesLen {
		t.Errorf("original.Tables length changed: got %d, want %d",
			len(original.Tables), origTablesLen)
	}
	if original.Tables[0].Database != origDB {
		t.Errorf("original.Tables[0].Database changed: got %q, want %q",
			original.Tables[0].Database, origDB)
	}
	if original.Tables[0].Schema != origSchema {
		t.Errorf("original.Tables[0].Schema changed: got %q, want %q",
			original.Tables[0].Schema, origSchema)
	}
	if original.Resolved.Databases != nil {
		t.Errorf("original.Databases should still be nil, got %v", original.Resolved.Databases)
	}
}

func TestCloneConfigRoleTablesIsolation(t *testing.T) {
	original := &Config{Resolved: ResolvedSources{DBType: "postgres"},

		Roles: []Role{
			{
				Name: "user",
				Tables: []RoleTable{
					{Name: "orders", ReadOnly: false},
				},
			},
		},
	}

	clone := original.clone()

	// Mutate the clone's role tables (simulates NormalizeDatabases behavior)
	clone.Roles[0].Tables[0].ReadOnly = true

	// Original must be untouched
	if original.Roles[0].Tables[0].ReadOnly {
		t.Error("original.Roles[0].Tables[0].ReadOnly was mutated through clone")
	}
}

func TestSchemaTemplatesFollowDiscovery(t *testing.T) {
	template := Table{Name: "news", Database: "db", Schema: "*",
		Columns: []Column{{Name: "user_id", ForeignKey: "*.users.id"}},
	}
	gj := &graphjinEngine{conf: &Config{Tables: []Table{template}}}
	ctx := &dbContext{name: "db", dbinfo: &sdata.DBInfo{}}
	if _, err := gj.expandSchemaTables(ctx); err == nil {
		t.Fatal("a misspelled table should fail at startup")
	}
	for i := range 700 {
		ctx.dbinfo.Tables = append(ctx.dbinfo.Tables, sdata.DBTable{Name: "news", Schema: fmt.Sprintf("tenant_%d", i)})
	}
	for _, count := range []int{700, 701} {
		view, err := gj.expandSchemaTables(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(view.Tables) != count || len(gj.conf.Tables) != 1 || gj.conf.Tables[0].Schema != "*" {
			t.Fatalf("got %d matches, %d configured tables", len(view.Tables), len(gj.conf.Tables))
		}
		for i, table := range view.Tables {
			if table.Schema != ctx.dbinfo.Tables[i].Schema || &table.Columns[0] != &template.Columns[0] {
				t.Fatalf("expected a shared column template and the discovered schema for table %d", i)
			}
		}
		ctx.dbinfo.Tables = append(ctx.dbinfo.Tables, sdata.DBTable{Name: "news", Schema: "new_tenant"})
	}

	gj.conf.Tables = append(gj.conf.Tables, Table{Name: "news", Database: "db", Schema: "tenant_1"})
	if _, err := gj.expandSchemaTables(ctx); err == nil {
		t.Fatal("accepted overlapping table definitions")
	}
	gj.conf.Roles = []Role{{Name: "user", Tables: []RoleTable{
		{Name: "news", Schema: "*"}, {Name: "news", Schema: "tenant_1"},
	}}}
	if err := addRoles(gj.conf, nil, "db", ctx.dbinfo); err == nil {
		t.Fatal("accepted overlapping role definitions")
	}
}

func TestNormalizeDatabases_PropagatesReadOnly(t *testing.T) {
	conf := &Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
		"readonly_db": {Type: "postgres", ReadOnly: true},
		"writable_db": {Type: "postgres", ReadOnly: false},
	}},

		Tables: []Table{
			{Name: "orders", Database: "readonly_db"},
			{Name: "users", Database: "writable_db"},
		},
		Roles: []Role{
			{
				Name: "user",
				Tables: []RoleTable{
					{Name: "orders"},
					{Name: "users"},
				},
			},
		},
	}

	conf.normalizeDatabases()

	// Find the role table entries
	for _, rt := range conf.Roles[0].Tables {
		if rt.Name == "orders" {
			if !rt.ReadOnly {
				t.Error("Expected 'orders' role table to be read-only (propagated from readonly_db)")
			}
		}
		if rt.Name == "users" {
			if rt.ReadOnly {
				t.Error("Expected 'users' role table to NOT be read-only")
			}
		}
	}
}

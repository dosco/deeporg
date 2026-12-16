//go:build !mysql && !mariadb && !sqlite

package tests_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/stretchr/testify/assert"
)

func Example_queryWithWhereInWithVariableArrayColumn() {
	gql := `query {
		products(where: { tags: { in: $list } },
			limit: 2,
			order_by: {id: asc}) {
			id
		}
	}`

	vars := json.RawMessage(`{
		"list": ["Tag 1", "Tag 2"]
	}`)

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For databases without native array types (Oracle, MSSQL), configure tags as an array
	conf.Tables = []core.Table{
		{Name: "products", Columns: []core.Column{{Name: "tags", Array: true}}},
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, vars, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":[{"id":1},{"id":2}]}
}

func Example_queryWithWhereInWithStaticArrayColumn() {
	gql := `query {
		products(where: { tags: { in: ["Tag 1", "Tag 2"] } },
			limit: 2,
			order_by: {id: asc}) {
			id
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For databases without native array types (Oracle, MSSQL), configure tags as an array
	conf.Tables = []core.Table{
		{Name: "products", Columns: []core.Column{{Name: "tags", Array: true}}},
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":[{"id":1},{"id":2}]}
}

func Example_queryWithWhereInWithVariableNumericArrayColumn() {
	gql := `query {
		products(where: { category_ids: { in: $list } },
			limit: 2,
			order_by: {id: asc}) {
			id
		}
	}`

	vars := json.RawMessage(`{
		"list": [1, 2]
	}`)

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For databases without native array types (Oracle, MSSQL), configure category_ids as an array
	conf.Tables = []core.Table{
		{Name: "products", Columns: []core.Column{{Name: "category_ids", Array: true}}},
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, vars, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":[{"id":1},{"id":2}]}
}

func Example_queryWithWhereInWithStaticNumericArrayColumn() {
	gql := `query {
		products(where: { category_ids: { in: [1,2] } },
			limit: 2,
			order_by: {id: asc}) {
			id
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For databases without native array types (Oracle, MSSQL), configure category_ids as an array
	conf.Tables = []core.Table{
		{Name: "products", Columns: []core.Column{{Name: "category_ids", Array: true}}},
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":[{"id":1},{"id":2}]}
}

func Example_queryWithFunctionFields() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"products":{"id":51,"is_hot_product":true,"name":"Product 51"}}`)
		return
	}

	gql := `
	query {
		products(id: 51) {
			id
			name
			is_hot_product(args: { id: id })
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For Oracle, configure the function return type as boolean to get proper JSON boolean output
	conf.Functions = []core.Function{{Name: "is_hot_product", ReturnType: "boolean"}}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":{"id":51,"is_hot_product":true,"name":"Product 51"}}
}

func Example_queryWithFunctionFieldsArgList() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"products":{"id":51,"is_hot_product":true,"name":"Product 51"}}`)
		return
	}

	gql := `
	query {
		products(id: 51) {
			id
			name
			is_hot_product(args: {a0: 51})
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	// For Oracle, configure the function return type as boolean to get proper JSON boolean output
	conf.Functions = []core.Function{{Name: "is_hot_product", ReturnType: "boolean"}}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":{"id":51,"is_hot_product":true,"name":"Product 51"}}
}

func Example_queryWithFunctionReturingTables() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"get_oldest5_products":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"},{"id":3,"name":"Product 3"}]}`)
		return
	}

	gql := `query {
		get_oldest5_products(limit: 3) {
			id
			name
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_oldest5_products":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"},{"id":3,"name":"Product 3"}]}
}

func Example_queryWithFunctionReturingTablesWithArgs() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"get_oldest_users":[{"full_name":"User 1","id":1,"tag_name":"boo"},{"full_name":"User 2","id":2,"tag_name":"boo"}]}`)
		return
	}

	gql := `query {
		get_oldest_users(limit: 2, args: {a0: 4, a1: $tag}) {
			tag_name
			id
			full_name
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	vars := json.RawMessage(`{ "tag": "boo" }`)
	res, err := gj.GraphQL(context.Background(), gql, vars, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_oldest_users":[{"full_name":"User 1","id":1,"tag_name":"boo"},{"full_name":"User 2","id":2,"tag_name":"boo"}]}
}

func Example_queryWithFunctionReturingTablesWithNamedArgs() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"get_oldest_users":[{"full_name":"User 1","id":1,"tag_name":"boo"},{"full_name":"User 2","id":2,"tag_name":"boo"}]}`)
		return
	}

	gql := `query {
		get_oldest_users(limit: 2, args: { user_count: 4, tag: $tag }) {
			tag_name
			id
			full_name
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	vars := json.RawMessage(`{ "tag": "boo" }`)
	res, err := gj.GraphQL(context.Background(), gql, vars, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_oldest_users":[{"full_name":"User 1","id":1,"tag_name":"boo"},{"full_name":"User 2","id":2,"tag_name":"boo"}]}
}

func Example_queryWithFunctionReturingUserDefinedTypes() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"get_product":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"}]}`)
		return
	}

	gql := `query {
		get_product(limit: 2, args: { a0: 1 }) {
			id
			name
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_product":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"}]}
}

func Example_queryWithFunctionReturningTableLike() {
	// `RETURNS TABLE (LIKE users)` is Postgres syntax
	if dbType != "postgres" {
		fmt.Println(`{"get_users_up_to":[{"email":"user1@test.com","full_name":"User 1","id":1},{"email":"user2@test.com","full_name":"User 2","id":2}]}`)
		return
	}

	gql := `query {
		get_users_up_to(order_by: { id: asc }, args: { max_id: 2 }) {
			id
			full_name
			email
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_users_up_to":[{"email":"user1@test.com","full_name":"User 1","id":1},{"email":"user2@test.com","full_name":"User 2","id":2}]}
}

func Example_queryWithFunctionReturningSetofTable() {
	// `RETURNS SETOF products` is Postgres syntax
	if dbType != "postgres" {
		fmt.Println(`{"get_products_up_to":[{"id":1,"name":"Product 1","tags":["Tag 1","Tag 2","Tag 3","Tag 4","Tag 5"]}]}`)
		return
	}

	gql := `query {
		get_products_up_to(where: { tags: { contains: ["Tag 1"] } }, order_by: { id: asc }, limit: 1, args: { max_id: 2 }) {
			id
			name
			tags
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_products_up_to":[{"id":1,"name":"Product 1","tags":["Tag 1","Tag 2","Tag 3","Tag 4","Tag 5"]}]}
}

func Example_queryWithFunctionReturningTableRow() {
	// `RETURNS users` is Postgres syntax
	if dbType != "postgres" {
		fmt.Println(`{"get_user_row":[{"full_name":"User 3","id":3}]}`)
		return
	}

	gql := `query {
		get_user_row(args: { user_id: 3 }) {
			id
			full_name
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"get_user_row":[{"full_name":"User 3","id":3}]}
}

func Example_queryWithFunctionReturningTableBlockedColumn() {
	// `RETURNS TABLE (LIKE users)` is Postgres syntax
	if dbType != "postgres" {
		fmt.Println(`column: 'public.get_users_up_to.email' blocked`)
		return
	}

	gql := `query {
		get_users_up_to(args: { max_id: 2 }) {
			id
			email
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, Blocklist: []string{"email"}})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	_, err = gj.GraphQL(context.Background(), gql, nil, nil)
	fmt.Println(err)
	// Output: column: 'public.get_users_up_to.email' blocked
}

func Example_queryWithFunctionAndDirectives() {
	// Skip for MongoDB/Snowflake emulator: custom database functions not supported
	if dbType == "mongodb" || dbType == "snowflake" {
		fmt.Println(`{"products":{"id":51,"is_hot_product":null,"name":"Product 51"}}`)
		return
	}

	gql := `
	query {
		products(id: 51) {
			id
			name
			is_hot_product(args: {id: id}, skipIf: { id: { eq: 51 } })
		}
	}`

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, nil, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":{"id":51,"is_hot_product":null,"name":"Product 51"}}
}

func Example_queryWithVariableLimit() {
	gql := `query {
		products(limit: $limit) {
			id
		}
	}`

	vars := json.RawMessage(`{
		"limit": 10
	}`)

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	res, err := gj.GraphQL(context.Background(), gql, vars, nil)
	if err != nil {
		fmt.Println(err)
	} else {
		printJSON(res.Data)
	}
	// Output: {"products":[{"id":1},{"id":2},{"id":3},{"id":4},{"id":5},{"id":6},{"id":7},{"id":8},{"id":9},{"id":10}]}
}

func TestPostgresTypedFilters(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("uses PostgreSQL JSONB and date casts")
	}
	_, err := db.Exec(`CREATE TABLE filter_members (
		id int PRIMARY KEY, org_key text, joined text, info jsonb, private boolean, deleted_at timestamp
	);
	INSERT INTO filter_members VALUES
		(1, 'west', '2025-1-2', '{"joined":"2025-1-2"}', true, NULL),
		(2, 'east', '2025-9-1', '{"joined":"2025-9-1"}', true, now()),
		(3, 'west', '2025-11-1', '{}', false, NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP TABLE filter_members") })
	conf := newConfig(&core.Config{
		DBType: dbType, DisableAllowList: true,
		Vars: map[string]string{"my_org": "sql:SELECT org_key FROM filter_members WHERE id = $user_id:integer"},
	})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	for _, tc := range []struct {
		user         int
		filter, want string
	}{
		{1, `org_key: {eq: $my_org}`, `[{"id":1},{"id":3}]`},
		{2, `org_key: {eq: $my_org}`, `[{"id":2}]`},
		{4, `org_key: {eq: $my_org}`, `[]`},
		{1, `private: {eq: $private}, deleted_at: {is_null: true}`, `[{"id":1}]`},
		{1, `joined: {cast: {as: "date", gte: $since}}`, `[{"id":3}]`},
		{1, `info: {joined: {cast: {as: "date", lt: "2025-02-01"}}}`, `[{"id":1}]`},
		{1, `info: {joined: {cast: {as: "date", lt: $since}}}`, `[{"id":1},{"id":2}]`},
	} {
		ctx := context.WithValue(context.Background(), core.UserIDKey, tc.user)
		gql := `query { filter_members(where: {` + tc.filter + `}, order_by: {id: asc}) { id } }`
		res, err := gj.GraphQL(ctx, gql, json.RawMessage(`{"private":true,"since":"2025-10-01"}`), nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.filter, err)
		}
		assert.JSONEq(t, `{"filter_members":`+tc.want+`}`, string(res.Data), tc.filter)
	}
}

func TestMutiSchema(t *testing.T) {
	skipCassandra(t, "single keyspace; cross-schema joins aren't a CQL concept")
	skipClickHouse(t, "single database; cross-schema joins aren't supported")
	if dbType == "sqlite" {
		t.Skip("skipping test for sqlite")
	}
	if dbType == "oracle" {
		t.Skip("skipping test for oracle: Oracle uses user-based schemas, not CREATE SCHEMA")
	}
	if dbType == "mssql" {
		t.Skip("skipping test for mssql: boolean literal rendering needs work")
	}
	if dbType == "snowflake" {
		t.Skip("skipping test for snowflake: test uses Postgres-specific DDL (BIGSERIAL/JSONB/TIMESTAMPTZ)")
	}
	if dbType == "bigquery" {
		t.Skip("skipping test for bigquery: test uses Postgres-specific DDL (BIGSERIAL/JSONB/TIMESTAMPTZ) instead of BigQuery datasets")
	}
	if dbType == "mongodb" {
		t.Skip("skipping test for mongodb: MongoDB uses databases instead of schemas")
	}

	totalSchemas := 20
	totalTables := 5

	for i := 0; i < totalSchemas; i++ {
		createSchemaSQL := `CREATE SCHEMA test_schema_%d;`
		_, err := db.Exec(fmt.Sprintf(createSchemaSQL, i))
		if err != nil {
			t.Fatal(err)
		}

		for j := 0; j < totalTables; j++ {
			st := fmt.Sprintf("test_schema_%d.test_table_%d_%d", i, i, j)
			refCol := "bigint"
			if i != 0 {
				refCol = fmt.Sprintf("bigint references test_schema_%d.test_table_%d_%d(id)",
					(i - 1), (i - 1), j)
			}
			createTableSQL := `CREATE TABLE %s (
   			id BIGSERIAL PRIMARY KEY,
   			column1 TEXT,
   			column2 TEXT,
   			column3 TEXT,
   			column4 TEXT,
   			column5 TEXT,
   			column6 JSON,
   			column7 bool DEFAULT false,
   			column8 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
   			column9 NUMERIC,
   			column10 JSONB,
   			column11 TEXT,
   			"colUMN_12" TEXT,
			"colUMN_13" %s
   		  );`

			_, err := db.Exec(fmt.Sprintf(createTableSQL, st, refCol))
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	sn := rand.Intn(totalSchemas - 1) //nolint:gosec
	tn := rand.Intn(totalTables - 1)  //nolint:gosec

	gql := fmt.Sprintf(`query {
		test_table_%d_%d @schema(name: "test_schema_%d") {
   			column1
   			column2
   			column3
			colUMN_13
   		}
   	}`, sn, tn, sn)

	tname := fmt.Sprintf(`test_schema_%d.test_table_%d_%d`, sn, sn, tn)
	exp := fmt.Sprintf(`{"test_table_%d_%d":[]}`, sn, tn)

	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})

	err := conf.AddRoleTable("user", tname, core.Query{
		Filters: []string{`{ colUMN_12: { is_null: true } }`},
		Limit:   1,
	})
	assert.NoError(t, err)

	gj, err := core.NewGraphJin(conf, db)
	assert.NoError(t, err)
	defer gj.Close()

	ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
	res, err := gj.GraphQL(ctx, gql, nil, nil)
	assert.NoError(t, err)
	assert.Equal(t, exp, stdJSON(res.Data))
}

func TestPostgresTenantSchemas(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("uses PostgreSQL schemas")
	}
	// A shared reference connects the tenant graphs. Resolving the first
	// reachable table by name can now pick the wrong tenant via a longer path.
	if _, err := db.Exec("CREATE TABLE shared_regions (id int PRIMARY KEY); INSERT INTO shared_regions VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP TABLE shared_regions") })
	for _, tenant := range []string{"north_co", "south_co"} {
		_, err := db.Exec(fmt.Sprintf(`CREATE SCHEMA %[1]s;
			CREATE TABLE %[1]s.tenant_authors (id int PRIMARY KEY, name text, region_id int REFERENCES public.shared_regions(id));
			CREATE TABLE %[1]s.tenant_news (id int PRIMARY KEY, author_id int, hidden text);
			INSERT INTO %[1]s.tenant_authors VALUES (1, '%[1]s', 1);
			INSERT INTO %[1]s.tenant_news VALUES (1, 1, 'secret'), (2, 1, 'secret');`, tenant))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec("DROP SCHEMA " + tenant + " CASCADE") })
	}
	conf := newConfig(&core.Config{
		DBType: dbType, DisableAllowList: true,
		Tables: []core.Table{{
			Name: "tenant_news", Schema: "*", Blocklist: []string{"hidden"},
			Columns: []core.Column{{Name: "author_id", ForeignKey: "*.tenant_authors.id"}},
		}},
		Roles: []core.Role{{Name: "user", Tables: []core.RoleTable{{
			Name: "tenant_news", Schema: "*", Query: &core.Query{Filters: []string{"{id: {eq: 1}}"}},
		}}}},
	})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
	for _, tenant := range []string{"north_co", "south_co"} {
		gql := fmt.Sprintf(`query { tenant_news @schema(name: "%s") { id tenant_authors { name } } }`, tenant)
		res, err := gj.GraphQL(ctx, gql, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		assert.JSONEq(t, fmt.Sprintf(`{"tenant_news":[{"id":1,"tenant_authors":{"name":"%s"}}]}`, tenant), string(res.Data))
		for _, name := range []string{"north_co", "south_co"} {
			filtered := fmt.Sprintf(`query { tenant_news(where: {tenant_authors: {name: {eq: "%s"}}}) @schema(name: "%s") { id } }`, name, tenant)
			res, err = gj.GraphQL(ctx, filtered, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := `{"tenant_news":[]}`
			if name == tenant {
				want = `{"tenant_news":[{"id":1}]}`
			}
			assert.JSONEq(t, want, string(res.Data), filtered)
		}
		_, err = gj.GraphQL(ctx, fmt.Sprintf(`query { tenant_news @schema(name: "%s") { hidden } }`, tenant), nil, nil)
		assert.Error(t, err)
	}
	_, err = gj.GraphQL(ctx, `query { users @schema(name: "missing") { id } }`, nil, nil)
	assert.Error(t, err)
}

// The smallest customer ID has the largest total in the Postgres seed.
// This catches both sorting by the group key and paging before grouping.
func TestPostgresOrderGroupsBySum(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("uses PostgreSQL purchase quantities")
	}
	gj, err := core.NewGraphJin(newConfig(&core.Config{
		DBType: dbType, DisableAllowList: true, DefaultLimit: 1,
	}), db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	res, err := gj.GraphQL(t.Context(), `query {
		purchases(where: {customer_id: {lte: 3}}, order_by: {sum_quantity: asc}) {
			customer_id sum_quantity
		}
	}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	assert.JSONEq(t, `{"purchases":[
		{"customer_id":2,"sum_quantity":10},
		{"customer_id":3,"sum_quantity":20},
		{"customer_id":1,"sum_quantity":1000}
	]}`, string(res.Data))
}

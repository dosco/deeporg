package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
	_ "github.com/mattn/go-sqlite3"
)

func TestApplySourceAccessRulesGeneratesAccountFiltersAndClassifications(t *testing.T) {
	conf := &Config{
		Sources: []SourceConfig{{
			Name: "app",
			Kind: "database",
			Access: SourceAccessConfig{
				Read:                   "account",
				Write:                  "account",
				Delete:                 "blocked",
				NamespaceColumn:        "account_id",
				MissingNamespaceColumn: "block",
				PublicTables:           []string{"countries"},
				AdminTables:            []string{"audit_logs"},
				BlockedTables:          []string{"internal_events"},
			},
		}},
		Identity: IdentityConfig{AdminRoles: []string{"admin"}},
		Roles:    []Role{{Name: "support"}},
	}
	if err := conf.NormalizeSources(); err != nil {
		t.Fatalf("NormalizeSources: %v", err)
	}
	di := sdata.NewDBInfo("postgres", 0, "public", "app", []sdata.DBColumn{
		{Schema: "public", Table: "orders", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "orders", Name: "account_id", Type: "bigint"},
		{Schema: "public", Table: "countries", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "audit_logs", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "audit_logs", Name: "account_id", Type: "bigint"},
		{Schema: "public", Table: "internal_events", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "invoices", Name: "id", Type: "bigint", PrimaryKey: true},
	}, nil, nil)
	for i := range di.Tables {
		di.Tables[i].Database = "app"
	}
	gj := &graphjinEngine{conf: conf}
	if err := gj.applySourceAccessRules(di, "app"); err != nil {
		t.Fatalf("applySourceAccessRules: %v", err)
	}

	userOrders := roleTable(t, conf, "user", "orders")
	if userOrders.Query == nil || len(userOrders.Query.Filters) != 1 || userOrders.Query.Filters[0] != "{ account_id: { eq: $account_id } }" {
		t.Fatalf("user orders query filters not generated: %+v", userOrders.Query)
	}
	if userOrders.Insert == nil || userOrders.Insert.Presets["account_id"] != "$account_id" {
		t.Fatalf("user orders insert preset not generated: %+v", userOrders.Insert)
	}
	if userOrders.Delete == nil || !userOrders.Delete.Block {
		t.Fatalf("delete should be blocked by default: %+v", userOrders.Delete)
	}

	anonCountries := roleTable(t, conf, "anon", "countries")
	if anonCountries.Query == nil || anonCountries.Query.Block {
		t.Fatalf("public table should be queryable by anon: %+v", anonCountries.Query)
	}
	if !anonCountries.Insert.Block || !anonCountries.Update.Block || !anonCountries.Delete.Block {
		t.Fatalf("public table should be read-only: %+v", anonCountries)
	}

	userAudit := roleTable(t, conf, "user", "audit_logs")
	adminAudit := roleTable(t, conf, "admin", "audit_logs")
	if userAudit.Query == nil || !userAudit.Query.Block {
		t.Fatalf("admin table should block user reads: %+v", userAudit.Query)
	}
	if adminAudit.Query == nil || adminAudit.Query.Block {
		t.Fatalf("admin table should allow admin reads: %+v", adminAudit.Query)
	}

	if table, err := di.GetTable("public", "internal_events"); err != nil || !table.Blocked {
		t.Fatalf("blocked table not marked blocked: table=%+v err=%v", table, err)
	}
	userInvoices := roleTable(t, conf, "user", "invoices")
	if userInvoices.Query == nil || !userInvoices.Query.Block {
		t.Fatalf("table missing account_id should block account read: %+v", userInvoices.Query)
	}
}

func TestApplySourceAccessRulesMissingNamespaceAllowIsUnscopedAuthenticated(t *testing.T) {
	conf := &Config{
		Sources: []SourceConfig{{
			Name: "app",
			Kind: "database",
			Access: SourceAccessConfig{
				Read:                   AccessModeAccount,
				NamespaceColumn:        "account_id",
				MissingNamespaceColumn: MissingNamespaceAllow,
			},
		}},
	}
	if err := conf.NormalizeSources(); err != nil {
		t.Fatalf("NormalizeSources: %v", err)
	}
	di := sdata.NewDBInfo("postgres", 0, "public", "app", []sdata.DBColumn{
		{Schema: "public", Table: "invoices", Name: "id", Type: "bigint", PrimaryKey: true},
	}, nil, nil)
	for i := range di.Tables {
		di.Tables[i].Database = "app"
	}
	gj := &graphjinEngine{conf: conf}
	if err := gj.applySourceAccessRules(di, "app"); err != nil {
		t.Fatalf("applySourceAccessRules: %v", err)
	}
	userInvoices := roleTable(t, conf, "user", "invoices")
	if userInvoices.Query == nil || userInvoices.Query.Block || len(userInvoices.Query.Filters) != 0 {
		t.Fatalf("missing namespace allow should become authenticated unscoped read: %+v", userInvoices.Query)
	}
	anonInvoices := roleTable(t, conf, "anon", "invoices")
	if anonInvoices.Query == nil || !anonInvoices.Query.Block {
		t.Fatalf("missing namespace allow should still block anon account reads: %+v", anonInvoices.Query)
	}
}

func roleTable(t *testing.T, conf *Config, role, table string) RoleTable {
	t.Helper()
	for _, r := range conf.Roles {
		if r.Name != role {
			continue
		}
		for _, rt := range r.Tables {
			if rt.Name == table {
				return rt
			}
		}
	}
	t.Fatalf("role table not found: %s.%s in %+v", role, table, conf.Roles)
	return RoleTable{}
}

func TestSourceModeBlockedTableReadsAsMissing(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE internal_events (id INTEGER PRIMARY KEY, account_id TEXT)`); err != nil {
		t.Fatal(err)
	}

	conf := &Config{
		Sources: []SourceConfig{{
			Name:    "main",
			Kind:    "database",
			Type:    "sqlite",
			Default: true,
			Access: SourceAccessConfig{
				Read:          AccessModeAccount,
				BlockedTables: []string{"internal_events"},
			},
		}},
	}
	gj, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(context.Background(), UserIDKey, "user_1")
	ctx = context.WithValue(ctx, IdentityVarsKey, map[string]interface{}{"account_id": "acct_1"})
	_, err = gj.GraphQL(ctx, `query { internal_events { id } }`, nil, nil)
	const want = "table not found: main.internal_events"
	if err == nil || err.Error() != want {
		t.Fatalf("blocked-table error = %v, want %q", err, want)
	}
}

func TestSourceModeAccountVariableMustComeFromIdentity(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, account_id TEXT);
INSERT INTO users (id, account_id) VALUES (1, 'acct_1'), (2, 'acct_2')`); err != nil {
		t.Fatal(err)
	}

	conf := &Config{
		Sources: []SourceConfig{{
			Name:    "main",
			Kind:    "database",
			Type:    "sqlite",
			Default: true,
			Access: SourceAccessConfig{
				Read:            AccessModeAccount,
				NamespaceColumn: "account_id",
			},
		}},
	}
	gj, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(context.Background(), UserIDKey, "user_1")
	_, err = gj.GraphQL(ctx, `query { users { id account_id } }`, json.RawMessage(`{"account_id":"acct_1"}`), nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "identity variable 'account_id' is required") {
		t.Fatalf("expected trusted identity variable error, got %v", err)
	}

	ctx = context.WithValue(ctx, IdentityVarsKey, map[string]interface{}{"account_id": "acct_1"})
	res, err := gj.GraphQL(ctx, `query { users { id account_id } }`, json.RawMessage(`{"account_id":"acct_2"}`), nil)
	if err != nil {
		t.Fatalf("GraphQL with trusted account_id: %v", err)
	}
	var out struct {
		Users []struct {
			ID        int    `json:"id"`
			AccountID string `json:"account_id"`
		} `json:"users"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode users: %v\n%s", err, string(res.Data))
	}
	if len(out.Users) != 1 || out.Users[0].ID != 1 || out.Users[0].AccountID != "acct_1" {
		t.Fatalf("expected trusted account filter to override client variable, got %s", string(res.Data))
	}
}

func TestNestedSourceUpdateRespectsTargetAccount(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE projects (id INTEGER PRIMARY KEY, account_id TEXT, status TEXT);
		CREATE TABLE tickets (id INTEGER PRIMARY KEY, project_id INTEGER REFERENCES projects(id), account_id TEXT, status TEXT);
		INSERT INTO projects VALUES (1, 'acct_1', 'open');
		INSERT INTO tickets VALUES (1, 1, 'acct_1', 'open'), (2, 1, 'acct_2', 'open');
	`); err != nil {
		t.Fatal(err)
	}
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{{
		Name: "main", Kind: "database", Type: "sqlite", Default: true,
		Access: SourceAccessConfig{Read: AccessModeAccount, Write: AccessModeAccount, NamespaceColumn: "account_id"},
	}}}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(t.Context(), UserIDKey, "1")
	ctx = context.WithValue(ctx, IdentityVarsKey, map[string]any{"account_id": "acct_1"})
	ctx = WithRequestAccess(ctx, RequestAccess{Role: "user", Sources: map[string]bool{"main": true}})
	const update = `mutation { projects(id: 1, update: { status: "triaged", tickets: {
		where: {id: {gt: 0}}, status: "triaged", account_id: "acct_2"
	}}) { id } }`
	if _, err := gj.GraphQL(ctx, update, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct{ status, account string }{{"triaged", "acct_1"}, {"open", "acct_2"}} {
		var status, account string
		if err := db.QueryRow(`SELECT status, account_id FROM tickets WHERE id = ?`, i+1).Scan(&status, &account); err != nil {
			t.Fatal(err)
		}
		if status != want.status || account != want.account {
			t.Fatalf("ticket %d is %s in %s, want %s in %s", i+1, status, account, want.status, want.account)
		}
	}
}

func TestStoreTablesAreBlockedInAnyDatabase(t *testing.T) {
	// The store is a different source here and artifacts are off: tables it
	// left in this database are still DeepORG's, so they are blocked.
	conf := &Config{
		Sources:   []SourceConfig{{Name: "app", Kind: "database", Access: SourceAccessConfig{Read: "authenticated"}}},
		Artifacts: ArtifactsConfig{Source: "store"},
		Identity:  IdentityConfig{AdminRoles: []string{"admin"}},
	}
	if err := conf.NormalizeSources(); err != nil {
		t.Fatalf("NormalizeSources: %v", err)
	}
	di := sdata.NewDBInfo("postgres", 0, "public", "app", []sdata.DBColumn{
		{Schema: "public", Table: "orders", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "_graphjin", Table: "auth_sessions", Name: "id", Type: "text", PrimaryKey: true},
		{Schema: "_graphjin", Table: "threads", Name: "id", Type: "text", PrimaryKey: true},
		{Schema: "public", Table: "_graphjin_messages", Name: "id", Type: "text", PrimaryKey: true},
	}, nil, nil)
	for i := range di.Tables {
		di.Tables[i].Database = "app"
	}
	gj := &graphjinEngine{conf: conf}
	gj.hideStoreTables(di)
	if err := gj.applySourceAccessRules(di, "app"); err != nil {
		t.Fatalf("applySourceAccessRules: %v", err)
	}
	for _, table := range di.Tables {
		store := table.Schema == "_graphjin" || strings.HasPrefix(table.Name, "_graphjin_")
		if table.Blocked != store {
			t.Errorf("%s.%s blocked=%v, want %v", table.Schema, table.Name, table.Blocked, store)
		}
	}
}

func TestDynamicQueriesRequireDeclaredSourcesAndUseCurrentIdentity(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, account_id INTEGER, total INTEGER, user_id INTEGER);
	INSERT INTO orders VALUES(1,10,15,4294967305), (2,20,35,4294967305)`); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []*Config{nil, {}, {Mode: "dev"}, {Mode: "prod"}} {
		if engine, err := NewGraphJin(cfg, db); err == nil {
			engine.Close()
			t.Fatal("undeclared database was accepted")
		}
	}
	if err := os.MkdirAll("config/queries", 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("config", "queries", "Orders.gql")
	const stale = "query Orders { missing { id } }"
	if err := os.WriteFile(path, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	conf := &Config{Sources: []SourceConfig{{Name: "shop", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: AccessModeAccount}}}}
	engine, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	for _, tc := range []struct {
		account     int64
		query, want string
	}{
		{10, "query Orders { orders { id } }", `{"orders":[{"id":1}]}`},
		{20, "query Orders { orders { id } }", `{"orders":[{"id":2}]}`},
		{10, "query Orders { orders { total } }", `{"orders":[{"total":15}]}`},
		{20, "query Another { orders(where:{user_id:{eq:$user_id}}) { total } }", `{"orders":[{"total":35}]}`},
	} {
		ctx := context.WithValue(context.Background(), UserIDKey, int64(4294967305))
		ctx = context.WithValue(ctx, IdentityVarsKey, map[string]any{"account_id": tc.account})
		result, err := engine.GraphQL(ctx, tc.query, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if string(result.Data) != tc.want {
			t.Fatalf("account %d got %s, want %s", tc.account, result.Data, tc.want)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != stale {
		t.Fatalf("changed old query file: %v", err)
	}
	if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
		t.Fatalf("unexpected query files: %v %v", files, err)
	}
}

func TestEmptySourcesDoNotCreateAPrimaryDatabase(t *testing.T) {
	gj, err := NewGraphJin(&Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	if gj.DefaultDatabase() != "" || len(gj.DatabaseNames()) != 0 {
		t.Fatalf("implicit database: %v", gj.DatabaseNames())
	}
	if _, err := gj.Subscribe(context.Background(), "subscription { orders { id } }", nil, nil); err == nil {
		t.Fatal("subscription without a source succeeded")
	}
}

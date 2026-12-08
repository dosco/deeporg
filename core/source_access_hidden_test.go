package core

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// hiddenTablesEngine opens a sources-mode engine over a SQLite database built
// from ddl. orders is in blocked_tables, customers is admin-only, and
// _graphjin_messages is one of DeepORG's own store tables.
func hiddenTablesEngine(t *testing.T, ddl ...string) *GraphJin {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for _, stmt := range ddl {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	conf := &Config{
		DBType:           "sqlite",
		DisableAllowList: true,
		Identity:         IdentityConfig{AdminRoles: []string{"admin"}},
		Roles:            []Role{{Name: "admin"}},
		Sources: []SourceConfig{{
			Name:    "main",
			Kind:    "database",
			Type:    "sqlite",
			Default: true,
			Access: SourceAccessConfig{
				Read:          AccessModeAuthenticated,
				BlockedTables: []string{"orders"},
				AdminTables:   []string{"customers"},
			},
		}},
	}
	gj, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	return gj
}

func hiddenTablesUser() context.Context {
	return context.WithValue(context.Background(), UserIDKey, "sam")
}

func hiddenTablesAdmin() context.Context {
	ctx := context.WithValue(context.Background(), UserIDKey, "ada")
	return context.WithValue(ctx, UserRoleKey, "admin")
}

func graphQLError(t *testing.T, gj *GraphJin, ctx context.Context, query string) string {
	t.Helper()
	_, err := gj.GraphQL(ctx, query, nil, nil)
	if err == nil {
		t.Fatalf("%s: expected an error", query)
	}
	return err.Error()
}

// A table the caller may not read must be answered exactly as a table that
// does not exist: the same message, so the same repair, and hints built only
// from the tables the caller can read.
func TestHiddenTablesReadAsMissing(t *testing.T) {
	invoices := `CREATE TABLE invoices (id INTEGER PRIMARY KEY, order_id INTEGER, customer_id INTEGER)`
	full := hiddenTablesEngine(t,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE customers (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE _graphjin_messages (id TEXT PRIMARY KEY)`,
		`CREATE TABLE invoices (id INTEGER PRIMARY KEY,
			order_id INTEGER REFERENCES orders(id),
			customer_id INTEGER REFERENCES customers(id))`,
	)
	// The same database with only the table the user may read.
	bare := hiddenTablesEngine(t, invoices)

	user := hiddenTablesUser()
	for _, query := range []string{
		`query { orders { id } }`,
		`query { customers { id } }`,
		`query { _graphjin_messages { id } }`,
		`query { invoices { id orders { id } } }`,
		`query { invoices { id customers { id } } }`,
		`query { orders_aggregate { aggregate { count } } }`,
		`query { customers_aggregate { aggregate { count } } }`,
		`query { nosuch { id } }`,
		`query { order { id } }`,
		`query { customer { id } }`,
	} {
		got := graphQLError(t, full, user, query)
		want := graphQLError(t, bare, user, query)
		if got != want {
			t.Errorf("%s\n got: %s\nwant: %s", query, got, want)
		}
		if gotRepair, wantRepair := BuildGraphJinErrorRepair(query, got), BuildGraphJinErrorRepair(query, want); gotRepair.Kind != wantRepair.Kind || gotRepair.Diagnosis != wantRepair.Diagnosis {
			t.Errorf("%s: repair %+v, want %+v", query, gotRepair, wantRepair)
		}
		// The error echoes the name the caller asked for, as it would for any
		// missing table; the hint after it must name only readable tables.
		if _, hint, ok := strings.Cut(got, "; "); ok {
			for _, hidden := range []string{"orders", "customers", "_graphjin"} {
				if strings.Contains(hint, hidden) {
					t.Errorf("%s: hint names a hidden table (%s): %s", query, hidden, got)
				}
			}
		}
	}

	if got, want := graphQLError(t, full, user, `query { orders { id } }`), "table not found: main.orders; available tables: invoices"; got != want {
		t.Errorf("hidden table error = %q, want %q", got, want)
	}
	// A visible table's typo still gets the right name.
	if got := graphQLError(t, full, user, `query { invoice { id } }`); !strings.Contains(got, `did you mean "invoices"?`) {
		t.Errorf("visible typo lost its suggestion: %s", got)
	}

	// The admin reads customers, but blocked and store tables stay hidden.
	admin := hiddenTablesAdmin()
	if _, err := full.GraphQL(admin, `query { customers { id } }`, nil, nil); err != nil {
		t.Fatalf("admin customers: %v", err)
	}
	if got, want := graphQLError(t, full, admin, `query { nosuch { id } }`), "table not found: main.nosuch; available tables: customers, invoices"; got != want {
		t.Errorf("admin hint = %q, want %q", got, want)
	}
	if got, want := graphQLError(t, full, admin, `query { orders { id } }`), "table not found: main.orders; available tables: customers, invoices"; got != want {
		t.Errorf("admin blocked table = %q, want %q", got, want)
	}

	// An anonymous caller may read nothing here (read needs a signed-in
	// caller), so to it every table reads as missing and no hint names one.
	anon := context.Background()
	for _, query := range []string{
		`query { invoices { id } }`,
		`query { customers { id } }`,
		`query { orders { id } }`,
		`query { invoice { id } }`,
	} {
		got := graphQLError(t, full, anon, query)
		want := graphQLError(t, bare, anon, query)
		if got != want || strings.Contains(got, ";") {
			t.Errorf("anon %s\n got: %s\nwant: %s with no hint", query, got, want)
		}
	}
	if got, want := full.TableHintFor(anon, "invoice"), ""; got != want {
		t.Errorf("anon TableHintFor(invoice) = %q, want %q", got, want)
	}

	// Schema lookups for tools answer the same way.
	for _, table := range []string{"orders", "customers", "_graphjin_messages"} {
		_, gotErr := full.GetTableSchemaFor(user, "", table)
		_, wantErr := bare.GetTableSchemaFor(user, "", table)
		if gotErr == nil || wantErr == nil || gotErr.Error() != wantErr.Error() {
			t.Errorf("GetTableSchemaFor(%s) = %v, want %v", table, gotErr, wantErr)
		}
		gotHint, wantHint := full.TableHintFor(user, table), bare.TableHintFor(user, table)
		if gotHint != wantHint {
			t.Errorf("TableHintFor(%s) = %q, want %q", table, gotHint, wantHint)
		}
	}
	if _, err := full.GetTableSchemaFor(admin, "", "customers"); err != nil {
		t.Errorf("admin GetTableSchemaFor(customers): %v", err)
	}
	if got := full.TableHintFor(user, "invoice"); got != `; did you mean "invoices"?` {
		t.Errorf("TableHintFor(invoice) = %q", got)
	}
}

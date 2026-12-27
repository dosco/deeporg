package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

func TestCatalogAndSchemaUseCallerPermissions(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Roles = []Role{{Name: "ticket_reader"}}
		c.Sources[0].Access.Grants = []SourceAccessGrant{{
			Role: "ticket_reader", Tables: []SourceAccessGrantTable{{Name: "tickets", Columns: []string{"id"}}},
		}}
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}}}
	})
	user := context.WithValue(t.Context(), UserIDKey, "casey")
	scoped := WithRequestAccess(user, RequestAccess{Role: "ticket_reader", Sources: map[string]bool{"app": false}})
	full := WithRequestAccess(user, RequestAccess{Role: "user", Sources: map[string]bool{"app": false, "ledger": false}})
	base, err := e.gj.MetadataSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := e.gj.getEngine()
	if err != nil {
		t.Fatal(err)
	}
	encode := func(value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		hide bool
	}{
		{"full scope", full, false},
		{"restricted scope", scoped, true},
		{"full scope again", full, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opts CatalogBuildOptions
			e.gj.ApplyCatalogVisibility(tc.ctx, &opts)
			catalog := BuildCatalogSnapshotWithOptions(base, engine.conf, opts)
			if _, ok := catalog.Card("source:ledger"); ok == tc.hide {
				t.Fatalf("unexpected ledger source visibility: %t", ok)
			}
			expectedColumns := 2
			if tc.hide {
				expectedColumns = 1
			}
			if count := len(catalog.Query(CatalogQuery{Kind: "column", Table: "tickets"})); count != expectedColumns {
				t.Fatalf("unexpected ticket column count: %d", count)
			}
			schema, err := e.gj.GetTableSchemaFor(tc.ctx, "app", "tickets")
			if err != nil {
				t.Fatal(err)
			}
			intro, err := e.gj.GraphQL(tc.ctx, `query IntrospectionQuery { __schema { types { name } } }`, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.hide {
				var cards []CatalogCard
				for _, card := range catalog.Cards {
					switch card.Kind {
					case "source", "table", "column", "relationship", "function", "index":
						cards = append(cards, card)
					}
				}
				for name, surface := range map[string]string{
					"cards": encode(cards), "edges": encode(catalog.Edges), "source revisions": encode(catalog.SourceRevisions),
					"table schema": encode(schema), "introspection": string(intro.Data),
				} {
					for _, hidden := range []string{"ledger", `"notes"`, `"status"`} {
						if strings.Contains(surface, hidden) {
							t.Errorf("%s exposed %s", name, hidden)
						}
					}
				}
				_, denied := e.gj.GetTableSchemaFor(tc.ctx, "ledger", "notes")
				_, missing := e.gj.GetTableSchemaFor(tc.ctx, "missing", "notes")
				if denied == nil || missing == nil || denied.Error() != strings.Replace(missing.Error(), "missing", "ledger", 1) {
					t.Fatalf("denied source behaves differently from a missing source: %v vs %v", denied, missing)
				}
				miss := graphQLError(t, e.gj, tc.ctx, `query { tickets { statu } }`)
				if strings.Contains(miss, `"status"`) {
					t.Fatalf("the compiler suggested a restricted column: %s", miss)
				}
			}
		})
	}
}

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
		Identity: IdentityConfig{AdminRoles: []string{"admin"}},
		Roles:    []Role{{Name: "admin"}},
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

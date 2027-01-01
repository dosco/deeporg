package core

import (
	"context"
	"database/sql"
	"testing"
)

func TestSharedAuditScope(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE sales(id INTEGER PRIMARY KEY, account_id INTEGER, owner_id INTEGER, total INTEGER);
    INSERT INTO sales VALUES(1, 7, 6, 40);
    CREATE VIEW projected AS SELECT * FROM sales;`); err != nil {
		t.Fatal(err)
	}
	ctx := func(role, account string) context.Context {
		c := context.WithValue(t.Context(), UserIDKey, "6")
		c = context.WithValue(c, IdentityVarsKey, map[string]any{"user_id": "6", "account_id": account})
		return WithRequestAccess(c, RequestAccess{Role: role, Sources: map[string]bool{"app": false}})
	}
	for _, mode := range []string{AccessModeAuthenticated, AccessModeAccount, AccessModeOwner} {
		t.Run(mode, func(t *testing.T) {
			conf := &Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true, Access: SourceAccessConfig{
				Read: mode, NamespaceColumn: "account_id", OwnerColumn: "owner_id",
				Grants: []SourceAccessGrant{
					{Role: "limited", Tables: []SourceAccessGrantTable{{Name: "sales", Columns: []string{"id", "account_id"}}}},
					{Role: "blocked", Tables: []SourceAccessGrantTable{{Name: "sales", Block: true}}},
					{Role: "filtered", Tables: []SourceAccessGrantTable{{Name: "sales", Filter: "{ total: { gt: 12 } }"}}},
				},
			}}}, Roles: []Role{{Name: "analyst"}, {Name: "limited"}, {Name: "blocked"}, {Name: "filtered"}}}
			g, err := NewGraphJin(conf, db)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			caller := ctx("analyst", "7")
			denied := WithSharedReadAudience(caller, ctx("blocked", "7"))
			for _, scoped := range []context.Context{
				WithSharedReadAudience(caller),
				WithSharedReadAudience(denied, caller),
				WithReportRead(denied, "app"),
				WithSharedReadAudience(WithReportRead(caller, "other"), caller),
			} {
				if _, err := g.GraphQL(scoped, "query { sales(limit:1) { id } }", nil, nil); err == nil {
					t.Fatal("missing or overridden read restriction")
				}
			}
			// A forbidden selection, including filter-only dependencies, must
			// stop before any rows are dispatched to the requesting agent.
			for _, tc := range []struct {
				viewer  context.Context
				query   string
				allowed bool
			}{
				{ctx("limited", "7"), "query { sales { id } }", mode != AccessModeOwner},
				{ctx("limited", "7"), "query { sales { amount: sum_total } }", false},
				{ctx("limited", "7"), "query { sales(where:{total:{gt:10}}) { id } }", false},
				{ctx("limited", "7"), "query { sales(order_by:{total:asc}) { id } }", false},
				{ctx("blocked", "7"), "query { sales { id } }", false},
				{ctx("filtered", "7"), "query { sales { id } }", false},
				{ctx("analyst", "9"), "query { sales { id } }", false},
				{caller, "query { projected { id } }", false},
			} {
				var a ExecutionAudit
				check := WithExecutionAudit(WithSharedReadAudience(caller, caller, tc.viewer), func(_ context.Context, got ExecutionAudit) { a = got })
				_, err := g.GraphQL(check, tc.query, nil, nil)
				if (err == nil) != tc.allowed || !tc.allowed && len(a.Fragments) != 0 {
					t.Fatalf("audience check for %s: err=%v audit=%+v", tc.query, err, a)
				}
			}
			a := captureExecution(t, g, caller, `query { purchases:sales { amount:sum_total } }`, false)
			if got := g.CanReadSharedAudit(caller, a.Fragments, true); got != (mode != AccessModeOwner) {
				t.Fatalf("expected eligible only for shared scopes, got %v: %+v", got, a)
			}
			for _, role := range []string{"limited", "blocked", "filtered"} {
				if g.CanReadSharedAudit(ctx(role, "7"), a.Fragments, false) {
					t.Fatalf("role %s read %+v", role, a)
				}
			}
			if mode == AccessModeAuthenticated {
				for role, kind := range map[string]string{"limited": "column", "blocked": "table", "filtered": "rule"} {
					issue := g.SharedReadCheck(ctx(role, "7"), false)(a.Fragments)
					if issue == nil || issue.Kind != kind || issue.Source != "app" || issue.Table != "sales" || (kind == "column" && issue.Column != "total") {
						t.Fatalf("reason for %s: %+v", role, issue)
					}
				}
			}
			if mode == AccessModeAccount && g.CanReadSharedAudit(ctx("analyst", "9"), a.Fragments, false) {
				t.Fatal("account changed")
			}
			v := captureExecution(t, g, caller, `query { projected { id } }`, false)
			if g.CanReadSharedAudit(caller, v.Fragments, true) {
				t.Fatal("opaque view allowed")
			}
			a.Fragments[0].Uses[0].Scope = ""
			if g.CanReadSharedAudit(caller, a.Fragments, false) {
				t.Fatal("no evidence")
			}
		})
	}
}

func TestSharedThreadProtectedSources(t *testing.T) {
	c := Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true}}}
	c.Threads.NoDisclosure = []string{"app.sales", "app", "*"}
	if err := c.ValidateSources(); err != nil {
		t.Fatal(err)
	}
	copy := c.Threads.clone()
	copy.NoDisclosure[0] = "other"
	if c.Threads.NoDisclosure[0] != "app.sales" {
		t.Fatal("shared protection list")
	}
	for _, key := range []string{"", "unknown", "app.", " app.sales", "app.*", "app.schema.table"} {
		c.Threads.NoDisclosure = []string{key}
		if err := c.ValidateSources(); err == nil {
			t.Fatalf("accepted invalid key %q", key)
		}
	}
}

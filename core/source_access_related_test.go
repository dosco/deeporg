package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

// relatedRulesDB is a small SaaS database: accounts on two plans, their
// subscriptions, invoices and payments, the people of each account and the
// tickets they open and are assigned.
func relatedRulesDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
CREATE TABLE accounts (id INTEGER PRIMARY KEY, name TEXT, plan TEXT);
CREATE TABLE people (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts(id), email TEXT);
CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts(id), seats INTEGER);
CREATE TABLE invoices (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts(id), subscription_id INTEGER REFERENCES subscriptions(id), amount INTEGER);
CREATE TABLE payments (id INTEGER PRIMARY KEY, invoice_id INTEGER REFERENCES invoices(id), amount INTEGER);
CREATE TABLE tickets (id INTEGER PRIMARY KEY, opened_by_id INTEGER REFERENCES people(id), assignee_id INTEGER REFERENCES people(id), subject TEXT);
CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT);
INSERT INTO accounts VALUES (1, 'Acme', 'enterprise'), (2, 'Bolt', 'starter'), (3, 'Cora', 'enterprise');
INSERT INTO people VALUES (1, 1, 'ann@acme.example'), (2, 2, 'bo@bolt.example'), (3, 3, 'cy@cora.example');
INSERT INTO subscriptions VALUES (1, 1, 10), (2, 2, 3), (3, 3, 7);
INSERT INTO invoices VALUES
	(1, 1, 1, 100), (2, 2, 2, 200), (3, 3, 3, 300),
	(4, 1, 1, 400), (5, 2, 2, 500), (6, NULL, NULL, 600);
INSERT INTO payments VALUES (1, 1, 100), (2, 2, 200), (3, 5, 500), (4, 4, 400);
INSERT INTO tickets VALUES (1, 1, 2, 'opened by ann'), (2, 2, 1, 'assigned to ann'), (3, 2, 3, 'not ann''s'), (4, 3, NULL, 'unassigned');
INSERT INTO notes VALUES (1, 'a note')`); err != nil {
		t.Fatal(err)
	}
	return db
}

func relatedRulesEngine(t *testing.T, db *sql.DB, grants ...SourceAccessGrant) *GraphJin {
	t.Helper()
	conf := &Config{
		Roles:    []Role{{Name: "enterprise_team"}, {Name: "admin"}},
		Identity: IdentityConfig{AdminRoles: []string{"admin"}},
		Sources: []SourceConfig{{
			Name: "main", Kind: "database", Type: "sqlite", Default: true,
			Access: SourceAccessConfig{Read: AccessModeAuthenticated, Grants: grants},
		}},
	}
	gj, err := NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gj.Close() })
	return gj
}

func relatedRulesCaller(role, email string) context.Context {
	ctx := context.WithValue(context.Background(), UserIDKey, "u1")
	ctx = context.WithValue(ctx, IdentityRolesKey, []string{role})
	return context.WithValue(ctx, IdentityVarsKey, map[string]interface{}{"user_email": email})
}

func relatedRulesQuery(t *testing.T, gj *GraphJin, ctx context.Context, query string) string {
	t.Helper()
	res, err := gj.GraphQL(ctx, query, nil, nil)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return string(res.Data)
}

// relatedIDs reads the ids of the rows a query returns under its one root.
func relatedIDs(t *testing.T, data string) string {
	t.Helper()
	var out map[string][]struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	var ids []string
	for _, rows := range out {
		for _, row := range rows {
			ids = append(ids, string(rune('0'+row.ID)))
		}
	}
	return strings.Join(ids, ",")
}

func enterpriseAccounts(more ...SourceAccessGrantTable) SourceAccessGrant {
	return SourceAccessGrant{Role: "enterprise_team", Tables: append([]SourceAccessGrantTable{
		{Name: "accounts", Filter: `{ plan: { eq: "enterprise" } }`},
	}, more...)}
}

func TestPreviewRelatedAccessUsesStagedRules(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, enterpriseAccounts())
	draft := &Config{
		Roles: []Role{{Name: "enterprise_team"}},
		Sources: []SourceConfig{{
			Name: "main", Kind: "database", Type: "sqlite", Default: true,
			Access: SourceAccessConfig{Read: AccessModeAuthenticated, Grants: []SourceAccessGrant{enterpriseAccounts()}},
		}},
	}
	check := func(want map[string]string) {
		t.Helper()
		limits, err := gj.PreviewRelatedAccess(t.Context(), draft, "enterprise_team")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, limit := range limits {
			got[limit.Table] = strings.Join(limit.From, ",")
			if limit.Blocked || limit.Database != "main" {
				t.Fatalf("unexpected limit: %+v", limit)
			}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("related rules = %v, want %v", got, want)
		}
	}
	check(map[string]string{"invoices": "accounts,subscriptions", "payments": "invoices", "people": "accounts", "subscriptions": "accounts", "tickets": "people"})
	draft.Sources[0].Access.Grants = []SourceAccessGrant{enterpriseAccounts(SourceAccessGrantTable{Name: "invoices", IgnoreRelatedLimits: true})}
	check(map[string]string{"people": "accounts", "subscriptions": "accounts", "tickets": "people"})
	team := relatedRulesCaller("enterprise_team", "")
	if got := relatedIDs(t, relatedRulesQuery(t, gj, team, `query { invoices(order_by: { id: asc }) { id } }`)); got != "1,3,4" {
		t.Fatalf("draft changed running query: %s", got)
	}
}

// A role that reads only some accounts reads only the invoices,
// subscriptions and payments of those accounts, in lists and in totals.
func TestRowRulesCarryToRelatedTables(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, enterpriseAccounts())
	team := relatedRulesCaller("enterprise_team", "")
	everyone := relatedRulesCaller("user", "")

	for _, tc := range []struct{ query, team, everyone string }{
		{`query { accounts(order_by: { id: asc }) { id } }`, "1,3", "1,2,3"},
		{`query { subscriptions(order_by: { id: asc }) { id } }`, "1,3", "1,2,3"},
		// Invoice 6 has no account, so it is not an invoice of an account
		// the role sees.
		{`query { invoices(order_by: { id: asc }) { id } }`, "1,3,4", "1,2,3,4,5,6"},
		// Two foreign keys away: payments of invoices of enterprise accounts.
		{`query { payments(order_by: { id: asc }) { id } }`, "1,4", "1,2,3,4"},
		// A filter the person adds cannot widen the rows.
		{`query { invoices(where: { or: [{ amount: { gt: 0 } }, { account_id: { eq: 2 } }] }, order_by: { id: asc }) { id } }`, "1,3,4", "1,2,3,4,5,6"},
	} {
		if got := relatedIDs(t, relatedRulesQuery(t, gj, team, tc.query)); got != tc.team {
			t.Fatalf("the role reads %s of %s, want %s", got, tc.query, tc.team)
		}
		if got := relatedIDs(t, relatedRulesQuery(t, gj, everyone, tc.query)); got != tc.everyone {
			t.Fatalf("a role without rules reads %s of %s, want %s", got, tc.query, tc.everyone)
		}
	}

	// Totals count only the rows the role reads.
	if got := relatedRulesQuery(t, gj, team, `query { invoices { count_id sum_amount } }`); !strings.Contains(got, `"count_id":3`) || !strings.Contains(got, `"sum_amount":800`) {
		t.Fatalf("invoice totals counted rows the role may not read: %s", got)
	}
	if got := relatedRulesQuery(t, gj, team, `query { subscriptions { count_id sum_seats } }`); !strings.Contains(got, `"count_id":2`) || !strings.Contains(got, `"sum_seats":17`) {
		t.Fatalf("subscription totals counted rows the role may not read: %s", got)
	}
	if got := relatedRulesQuery(t, gj, team, `query { payments { sum_amount } }`); !strings.Contains(got, `"sum_amount":500`) {
		t.Fatalf("payment totals counted rows the role may not read: %s", got)
	}
	// No invoice comes back with its account missing.
	if got := relatedRulesQuery(t, gj, team, `query { invoices { id account { plan } } }`); strings.Contains(got, "null") || strings.Contains(got, "starter") {
		t.Fatalf("the role read invoices of accounts it cannot see: %s", got)
	}
	// Reached from an account, the invoices are those of that account.
	if got := relatedRulesQuery(t, gj, team, `query { accounts(order_by: { id: asc }) { id invoices(order_by: { id: asc }) { id } } }`); !strings.Contains(got, `{"id":1,"invoices":[{"id":1},{"id":4}]}`) {
		t.Fatalf("an account's invoices: %s", got)
	}

	// The carried filter is GraphJin's own related-table filter.
	invoices := roleTableOf(t, gj, "enterprise_team", "invoices")
	want := `{ and: [{ account: { plan: { eq: "enterprise" } } }, { subscription: { account: { plan: { eq: "enterprise" } } } }] }`
	if !reflect.DeepEqual(invoices.Query.Filters, []string{want}) {
		t.Fatalf("invoices carry %q, want %q", invoices.Query.Filters, want)
	}
	if notes := roleTableOf(t, gj, "enterprise_team", "notes"); len(notes.Query.Filters) != 0 {
		t.Fatalf("a table that points at nothing limited took a filter: %q", notes.Query.Filters)
	}
}

// A table can opt out, so the role reads every row of it again, and passes
// no limit on to the tables that point at it.
func TestRowRulesOptOut(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, enterpriseAccounts(SourceAccessGrantTable{Name: "invoices", IgnoreRelatedLimits: true}))
	team := relatedRulesCaller("enterprise_team", "")
	if got := relatedIDs(t, relatedRulesQuery(t, gj, team, `query { invoices(order_by: { id: asc }) { id } }`)); got != "1,2,3,4,5,6" {
		t.Fatalf("an opted-out table reads %s", got)
	}
	if got := relatedRulesQuery(t, gj, team, `query { invoices { count_id sum_amount } }`); !strings.Contains(got, `"count_id":6`) || !strings.Contains(got, `"sum_amount":2100`) {
		t.Fatalf("an opted-out table's totals: %s", got)
	}
	if got := relatedIDs(t, relatedRulesQuery(t, gj, team, `query { payments(order_by: { id: asc }) { id } }`)); got != "1,2,3,4" {
		t.Fatalf("payments of an opted-out table read %s", got)
	}
	// The other tables keep their limit.
	if got := relatedIDs(t, relatedRulesQuery(t, gj, team, `query { subscriptions(order_by: { id: asc }) { id } }`)); got != "1,3" {
		t.Fatalf("subscriptions read %s after invoices opted out", got)
	}
	// The accounts themselves stay limited: an invoice of a hidden account
	// shows, and its account does not.
	if got := relatedRulesQuery(t, gj, team, `query { invoices(where: { id: { eq: 2 } }) { id account { plan } } }`); !strings.Contains(got, `"account":null`) {
		t.Fatalf("an opted-out invoice showed its hidden account: %s", got)
	}
}

// A table the role reads none of stays hidden: it reads as missing, whatever
// the tables it points at allow. Hiding a table limits nothing that points
// at it.
func TestRowRulesKeepHiddenTablesHidden(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, enterpriseAccounts(SourceAccessGrantTable{Name: "invoices", Block: true}))
	team := relatedRulesCaller("enterprise_team", "")
	if _, err := gj.GraphQL(team, `query { invoices { id } }`, nil, nil); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("a hidden table did not read as missing: %v", err)
	}
	if _, err := gj.GraphQL(team, `query { invoices { count_id } }`, nil, nil); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("a hidden table's total did not read as missing: %v", err)
	}
	// Payments point at the hidden invoices, which limit nothing.
	if got := relatedIDs(t, relatedRulesQuery(t, gj, team, `query { payments(order_by: { id: asc }) { id } }`)); got != "1,2,3,4" {
		t.Fatalf("payments of a hidden table read %s", got)
	}

	hiddenAccounts := relatedRulesEngine(t, db, SourceAccessGrant{Role: "enterprise_team", Tables: []SourceAccessGrantTable{{Name: "accounts", Block: true}}})
	if got := relatedIDs(t, relatedRulesQuery(t, hiddenAccounts, team, `query { invoices(order_by: { id: asc }) { id } }`)); got != "1,2,3,4,5,6" {
		t.Fatalf("hiding accounts hid invoices: %s", got)
	}
}

// A row rule on the email of the signed-in person carries too. A table that
// points at the limited one through two columns shows a row when either
// reaches a row the role sees.
func TestRowRulesCarryAnEmailRule(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, SourceAccessGrant{Role: "enterprise_team", Tables: []SourceAccessGrantTable{
		{Name: "people", Filter: `{ email: { eq: $user_email } }`},
	}})
	ann := relatedRulesCaller("enterprise_team", "ann@acme.example")
	if got := relatedIDs(t, relatedRulesQuery(t, gj, ann, `query { tickets(order_by: { id: asc }) { id } }`)); got != "1,2" {
		t.Fatalf("ann reads tickets %s, want the one she opened and the one assigned to her", got)
	}
	if got := relatedRulesQuery(t, gj, ann, `query { tickets { count_id } }`); !strings.Contains(got, `"count_id":2`) {
		t.Fatalf("ann's ticket total: %s", got)
	}
	tickets := roleTableOf(t, gj, "enterprise_team", "tickets")
	want := `{ or: [{ assignee: { email: { eq: $user_email } } }, { opened_by: { email: { eq: $user_email } } }] }`
	if !reflect.DeepEqual(tickets.Query.Filters, []string{want}) {
		t.Fatalf("tickets carry %q, want %q", tickets.Query.Filters, want)
	}
	// Accounts point at nothing, so a rule on people leaves them alone.
	if got := relatedIDs(t, relatedRulesQuery(t, gj, ann, `query { accounts(order_by: { id: asc }) { id } }`)); got != "1,2,3" {
		t.Fatalf("a rule on people limited accounts: %s", got)
	}
}

// Admins read everything, whatever a role's rules carry.
func TestRowRulesLeaveAdminsAlone(t *testing.T) {
	db := relatedRulesDB(t)
	gj := relatedRulesEngine(t, db, enterpriseAccounts())
	if got := relatedIDs(t, relatedRulesQuery(t, gj, relatedRulesCaller("admin", ""), `query { invoices(order_by: { id: asc }) { id } }`)); got != "1,2,3,4,5,6" {
		t.Fatalf("an admin reads invoices %s", got)
	}
}

func TestValidateIgnoreRelatedLimits(t *testing.T) {
	blocked := grantsConfig(SourceAccessConfig{Grants: []SourceAccessGrant{
		financeGrant(SourceAccessGrantTable{Name: "orders", Block: true, IgnoreRelatedLimits: true}),
	}})
	if err := blocked.NormalizeSources(); err == nil || !strings.Contains(err.Error(), "ignore_related_limits") {
		t.Fatalf("a grant that blocks a table and opts out of related limits was accepted: %v", err)
	}
	optOut := grantsConfig(SourceAccessConfig{Grants: []SourceAccessGrant{
		financeGrant(SourceAccessGrantTable{Name: "orders", IgnoreRelatedLimits: true}),
	}})
	if err := optOut.NormalizeSources(); err != nil {
		t.Fatalf("an opt-out grant was refused: %v", err)
	}
}

func roleTableOf(t *testing.T, gj *GraphJin, role, table string) RoleTable {
	t.Helper()
	e := gj.Load().(*graphjinEngine)
	for _, r := range e.conf.Roles {
		if !strings.EqualFold(r.Name, role) {
			continue
		}
		for _, rt := range r.Tables {
			if strings.EqualFold(rt.Name, table) && rt.Query != nil {
				return rt
			}
		}
	}
	t.Fatalf("role %s has no rule for %s", role, table)
	return RoleTable{}
}

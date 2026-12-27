package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
	"go.uber.org/zap/zapcore"
)

// On a server set up in the browser an admin makes roles, gives each a rule
// for the tables everyone reads (only some rows, or none), and gives people
// those roles. The engine enforces the rules for every query, the running
// server takes them without a restart, and they hold after one.
func TestAdminMakesRolesThatLimitRows(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	_, home := inEmptyDir(t)
	const setupToken = "roles-setup-token"
	t.Setenv("DEEPORG_SETUP_TOKEN", setupToken)

	sc, err := loadStartConfig()
	if err == nil {
		err = sc.storeWritable()
	}
	if err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(home, "crm.sqlite3")
	seedRolesDatabase(t, appPath)
	doc := fmt.Sprintf("sources:\n  - name: crm\n    kind: database\n    default: true\n    type: sqlite\n    path: %q\n", appPath)
	if err := serv.WriteStoredConfig(context.Background(), sc.Store, sc.sealKey(), doc); err != nil {
		t.Fatalf("store the configuration: %v", err)
	}

	var restarts atomic.Int32
	boot := func() (base string, stop func()) {
		t.Helper()
		conf, err := loadStartFlowConfig(sc)
		if err != nil {
			t.Fatalf("load from the store: %v", err)
		}
		hs, err := serv.NewGraphJinService(conf,
			serv.OptionSetLogOutput(zapcore.AddSync(&lockedBuffer{})),
			serv.OptionSetConfigApplier(func() error { restarts.Add(1); return nil }))
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		mux := http.NewServeMux()
		if err := hs.Attach(mux); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(mux)
		return server.URL, func() { server.Close(); hs.Close() } //nolint:errcheck
	}

	base, stop := boot()
	status, body, ada := accountsPost(t, base+"/api/v1/setup/admin", "", map[string]any{"token": setupToken, "email": "ada@example.com", "password": "a long enough password"})
	if status != http.StatusOK || ada == "" {
		t.Fatalf("creating the admin answered %d: %s", status, body)
	}
	join := func(email, role string) string {
		t.Helper()
		status, body, _ := accountsPost(t, base+"/api/v1/setup/invites", ada, map[string]any{"email": email, "role": role})
		if status != http.StatusOK {
			t.Fatalf("inviting %s as %q answered %d: %s", email, role, status, body)
		}
		var invite struct {
			Link string `json:"link"`
		}
		connectJSON(t, body, &invite)
		status, body, cookie := accountsPost(t, base+"/api/v1/setup/invite", "", map[string]any{"token": invite.Link[strings.Index(invite.Link, "token=")+len("token="):], "password": email + " long password"})
		if status != http.StatusOK || cookie == "" {
			t.Fatalf("%s accepting the invite answered %d: %s", email, status, body)
		}
		grantFixtureAccount(t, base, ada, cookie)
		return cookie
	}
	roles := base + "/api/v1/setup/roles"

	// A role only exists once it is made, so an invite cannot name one
	// before that.
	if status, body, _ := accountsPost(t, base+"/api/v1/setup/invites", ada, map[string]any{"email": "sam@example.com", "role": "emea_sales"}); status != http.StatusBadRequest {
		t.Fatalf("an invite named a role that does not exist (%d): %s", status, body)
	}

	// emea_sales reads only the EMEA deals, and not salaries. reps read only
	// the deals that carry their own email.
	save := func(cookie string, role map[string]any) (int, string) {
		t.Helper()
		status, body, _ := accountsPost(t, roles, cookie, role)
		return status, body
	}
	emeaSales := map[string]any{"name": "emea_sales", "rules": []map[string]any{
		{"database": "crm", "table": "deals", "access": "matching", "column": "region", "equals": "value", "value": "EMEA"},
		{"database": "crm", "table": "salaries", "access": "hidden"},
	}}
	reps := map[string]any{"name": "reps", "rules": []map[string]any{
		{"database": "crm", "table": "deals", "access": "matching", "column": "owner_email", "equals": "email"},
	}}
	lee := join("lee@example.com", "")
	if status, body := save(lee, emeaSales); status != http.StatusForbidden {
		t.Fatalf("a teammate made a role (%d): %s", status, body)
	}
	for name, tc := range map[string]map[string]any{
		"a built-in name":          {"name": "admin"},
		"a name with spaces":       {"name": "EMEA sales"},
		"a column the table lacks": {"name": "bad", "rules": []map[string]any{{"database": "crm", "table": "deals", "access": "matching", "column": "country", "equals": "value", "value": "DE"}}},
		"a word for a number":      {"name": "bad", "rules": []map[string]any{{"database": "crm", "table": "deals", "access": "matching", "column": "amount", "equals": "value", "value": "lots"}}},
		"a quote in the value":     {"name": "bad", "rules": []map[string]any{{"database": "crm", "table": "deals", "access": "matching", "column": "region", "equals": "value", "value": `EMEA" } } }`}}},
		"a table nobody has":       {"name": "bad", "rules": []map[string]any{{"database": "crm", "table": "invoices", "access": "hidden"}}},
	} {
		if status, body := save(ada, tc); status != http.StatusBadRequest {
			t.Fatalf("%s was accepted (%d): %s", name, status, body)
		}
	}
	for _, role := range []map[string]any{emeaSales, reps} {
		if status, body := save(ada, role); status != http.StatusOK || !strings.Contains(body, `"restarting":false`) {
			t.Fatalf("saving the role %v answered %d: %s", role["name"], status, body)
		}
	}
	sam := join("sam@example.com", "emea_sales")
	kim := join("kim@example.com", "reps")

	// Whose deals each person reads, by id, and whether they read salaries.
	dealIDs := func(base, cookie string) string {
		t.Helper()
		body := accountsGraphQL(t, base, cookie, `query { deals(order_by: { id: asc }) { id } }`)
		var out struct {
			Data struct {
				Deals []struct {
					ID int `json:"id"`
				} `json:"deals"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("decode deals: %v\n%s", err, clip(body))
		}
		var ids []string
		for _, d := range out.Data.Deals {
			ids = append(ids, fmt.Sprint(d.ID))
		}
		return strings.Join(ids, ",")
	}
	readsSalaries := func(base, cookie string) bool {
		return strings.Contains(accountsGraphQL(t, base, cookie, `query { salaries { id amount } }`), `"amount"`)
	}
	check := func(when, base string) {
		t.Helper()
		for who, tc := range map[string]struct {
			cookie, deals string
			salaries      bool
		}{
			"the admin":        {ada, "1,2,3,4", true},
			"an ordinary user": {lee, "1,2,3,4", true},
			"emea_sales":       {sam, "1,3", false},
			"a rep":            {kim, "2,4", true},
		} {
			if got := dealIDs(base, tc.cookie); got != tc.deals {
				t.Fatalf("%s: %s reads deals %q, want %q", when, who, got, tc.deals)
			}
			if got := readsSalaries(base, tc.cookie); got != tc.salaries {
				t.Fatalf("%s: %s reads salaries: %v, want %v", when, who, got, tc.salaries)
			}
		}
		// A total is counted over the rows the role may read, and a filter
		// the person adds cannot widen them.
		if got := accountsGraphQL(t, base, sam, `query { deals { count_id sum_amount } }`); !strings.Contains(got, `"count_id":2`) || !strings.Contains(got, `"sum_amount":400`) {
			t.Fatalf("%s: emea_sales totals counted rows it may not read: %s", when, clip(got))
		}
		if got := accountsGraphQL(t, base, kim, `query { deals(where: { region: { eq: "EMEA" } }) { id } }`); strings.Contains(got, `"id":1`) || strings.Contains(got, `"id":3`) {
			t.Fatalf("%s: a rep's own filter widened their rows: %s", when, clip(got))
		}
		// A table hidden from a role reads as missing, and its catalog
		// leaves it out. Another role's catalog keeps it.
		catalog := func(cookie string) string {
			return accountsGraphQL(t, base, cookie, `query { gj_catalog(where: {kind: {eq: "table"}}, limit: 50) { id } }`)
		}
		if got := catalog(sam); !strings.Contains(got, "deals") || strings.Contains(got, "salaries") {
			t.Fatalf("%s: emea_sales's catalog: %s", when, clip(got))
		}
		if got := catalog(lee); !strings.Contains(got, "salaries") {
			t.Fatalf("%s: an ordinary user's catalog lost a table hidden from another role: %s", when, clip(got))
		}
		if got := accountsGraphQL(t, base, lee, `mutation { gj_task(insert: { goal: "users keep tasks" }) { id status } }`); !strings.Contains(got, `"status":"open"`) {
			t.Fatalf("%s: an ordinary user cannot keep a task after the engine reloaded: %s", when, clip(got))
		}
		// DeepORG's own features still work for a role an admin made.
		if got := accountsGraphQL(t, base, sam, `mutation { gj_task(insert: { goal: "roles keep tasks" }) { id status } }`); !strings.Contains(got, `"status":"open"`) {
			t.Fatalf("%s: a person with a made role cannot keep a task: %s", when, clip(got))
		}
	}
	check("on the running server", base)
	if n := restarts.Load(); n != 0 {
		t.Fatalf("saving roles asked for %d restarts", n)
	}

	// The admin's page lists the roles, who has them and their rules. An
	// invite nobody has accepted yet is counted apart from the people.
	if status, body, _ := accountsPost(t, base+"/api/v1/setup/invites", ada, map[string]any{"email": "pat@example.com", "role": "reps"}); status != http.StatusOK {
		t.Fatalf("inviting pat as reps answered %d: %s", status, body)
	}
	details := accountsGet(t, base+"/api/v1/setup/details", ada)
	var page struct {
		Roles []struct {
			Name    string           `json:"name"`
			People  int              `json:"people"`
			Invites int              `json:"invites"`
			Rules   []map[string]any `json:"rules"`
		} `json:"roles"`
		Databases []struct {
			TableList []struct {
				Name    string   `json:"name"`
				Columns []string `json:"columns"`
			} `json:"table_list"`
		} `json:"databases"`
	}
	connectJSON(t, details, &page)
	if len(page.Roles) != 2 || page.Roles[0].Name != "emea_sales" || page.Roles[0].People != 1 || len(page.Roles[0].Rules) != 2 ||
		page.Roles[1].Name != "reps" || page.Roles[1].Rules[0]["equals"] != "email" || page.Roles[1].Rules[0]["column"] != "owner_email" {
		t.Fatalf("the admin's page does not show the roles: %s", clip(details))
	}
	if page.Roles[1].People != 1 || page.Roles[1].Invites != 1 || page.Roles[0].Invites != 0 {
		t.Fatalf("a pending invite is counted as a person: %s", clip(details))
	}
	if rule := page.Roles[0].Rules[0]; rule["table"] != "deals" || rule["value"] != "EMEA" || rule["column"] != "region" {
		t.Fatalf("the EMEA rule does not read back as it was saved: %v", rule)
	}
	var dealColumns []string
	for _, table := range page.Databases[0].TableList {
		if table.Name == "deals" {
			dealColumns = table.Columns
		}
	}
	sort.Strings(dealColumns)
	if strings.Join(dealColumns, ",") != "amount,id,owner_email,region" {
		t.Fatalf("the page does not list a table's columns for the rules: %v", dealColumns)
	}

	// The rules are kept in the store and hold after a restart.
	stop()
	base, stop = boot()
	check("after a restart", base)

	// A role someone has cannot be removed. Once nobody has it, it can, and
	// its rules go with it.
	if status, body := deleteRole(t, base, ada, "emea_sales"); status != http.StatusConflict {
		t.Fatalf("a role someone has was removed (%d): %s", status, body)
	}
	if status, body, _ := accountsPost(t, base+"/api/v1/setup/people", ada, map[string]any{"email": "sam@example.com", "role": "user"}); status != http.StatusOK {
		t.Fatalf("giving sam the user role answered %d: %s", status, body)
	}
	if status, body := deleteRole(t, base, ada, "emea_sales"); status != http.StatusOK {
		t.Fatalf("removing a role nobody has answered %d: %s", status, body)
	}
	if got := dealIDs(base, sam); got != "1,2,3,4" {
		t.Fatalf("an ordinary user reads deals %q after the role was removed", got)
	}

	// A standalone visibility edit must preserve the role's rules. Changing
	// them together requires an explicit configuration change.
	if status, body, _ := accountsPost(t, base+"/api/v1/setup/access", ada, map[string]any{"database": "crm", "tables": map[string]string{"deals": "admins"}}); status != http.StatusBadRequest || !strings.Contains(body, "has data-role rules") {
		t.Fatalf("conflicting visibility edit answered %d: %s", status, body)
	}
	if got := dealIDs(base, kim); got != "2,4" {
		t.Fatalf("the rejected edit changed the rep's access to deals: %q", got)
	}
	stop()
	base, stop = boot()
	defer stop()
	if got := dealIDs(base, kim); got != "2,4" {
		t.Fatalf("after a restart the rep reads deals %q", got)
	}
	stored, err := serv.ReadStoredConfig(context.Background(), sc.Store, sc.sealKey())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "emea_sales") {
		t.Fatalf("a removed role was left in the stored configuration:\n%s", stored)
	}
	if !strings.Contains(stored, "reps") || !strings.Contains(stored, "owner_email") {
		t.Fatalf("the reps role or its row rule was lost:\n%s", stored)
	}
}

func deleteRole(t *testing.T, base, cookie, name string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, base+"/api/v1/setup/roles?name="+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", cookie)
	res, err := firstBootClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close() //nolint:errcheck
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

// seedRolesDatabase makes a small sales database: deals in two regions owned
// by two reps, and salaries.
func seedRolesDatabase(t *testing.T, path string) {
	t.Helper()
	app, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close() //nolint:errcheck
	for _, stmt := range []string{
		`CREATE TABLE deals (id INTEGER PRIMARY KEY, region TEXT, owner_email TEXT, amount INTEGER)`,
		`INSERT INTO deals (id, region, owner_email, amount) VALUES
			(1, 'EMEA', 'jo@example.com', 100),
			(2, 'APAC', 'kim@example.com', 200),
			(3, 'EMEA', 'jo@example.com', 300),
			(4, 'AMER', 'kim@example.com', 400)`,
		`CREATE TABLE salaries (id INTEGER PRIMARY KEY, person TEXT, amount INTEGER)`,
		`INSERT INTO salaries (id, person, amount) VALUES (1, 'jo', 5000)`,
	} {
		if _, err := app.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
}

// A role that reads only some accounts reads only the invoices and
// subscriptions of those accounts, totals included, on a server set up in
// the browser. A table the admin sets to every row shows all its rows again,
// a table set to none of it stays missing, and both survive a restart.
func TestAdminRoleRulesCarryToLinkedTables(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	_, home := inEmptyDir(t)
	const setupToken = "linked-roles-setup-token"
	t.Setenv("DEEPORG_SETUP_TOKEN", setupToken)

	sc, err := loadStartConfig()
	if err == nil {
		err = sc.storeWritable()
	}
	if err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(home, "saas.sqlite3")
	seedLinkedRolesDatabase(t, appPath)
	doc := fmt.Sprintf("sources:\n  - name: saas\n    kind: database\n    default: true\n    type: sqlite\n    path: %q\n", appPath)
	if err := serv.WriteStoredConfig(context.Background(), sc.Store, sc.sealKey(), doc); err != nil {
		t.Fatalf("store the configuration: %v", err)
	}
	boot := func() (base string, stop func()) {
		t.Helper()
		conf, err := loadStartFlowConfig(sc)
		if err != nil {
			t.Fatalf("load from the store: %v", err)
		}
		hs, err := serv.NewGraphJinService(conf,
			serv.OptionSetLogOutput(zapcore.AddSync(&lockedBuffer{})),
			serv.OptionSetConfigApplier(func() error { return nil }))
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		mux := http.NewServeMux()
		if err := hs.Attach(mux); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(mux)
		return server.URL, func() { server.Close(); hs.Close() } //nolint:errcheck
	}
	base, stop := boot()
	status, body, ada := accountsPost(t, base+"/api/v1/setup/admin", "", map[string]any{"token": setupToken, "email": "ada@example.com", "password": "a long enough password"})
	if status != http.StatusOK || ada == "" {
		t.Fatalf("creating the admin answered %d: %s", status, body)
	}
	saveRole := func(rules ...map[string]any) {
		t.Helper()
		status, body, _ := accountsPost(t, base+"/api/v1/setup/roles", ada, map[string]any{"name": "enterprise_team", "rules": rules})
		if status != http.StatusOK || !strings.Contains(body, `"restarting":false`) {
			t.Fatalf("saving the role answered %d: %s", status, body)
		}
	}
	enterprise := map[string]any{"database": "saas", "table": "accounts", "access": "matching", "column": "plan", "equals": "value", "value": "enterprise"}
	saveRole(enterprise)

	status, body, _ = accountsPost(t, base+"/api/v1/setup/invites", ada, map[string]any{"email": "dana@example.com", "role": "enterprise_team"})
	if status != http.StatusOK {
		t.Fatalf("inviting dana answered %d: %s", status, body)
	}
	var invite struct {
		Link string `json:"link"`
	}
	connectJSON(t, body, &invite)
	status, body, dana := accountsPost(t, base+"/api/v1/setup/invite", "", map[string]any{"token": invite.Link[strings.Index(invite.Link, "token=")+len("token="):], "password": "dana's long password"})
	if status != http.StatusOK || dana == "" {
		t.Fatalf("dana accepting the invite answered %d: %s", status, body)
	}

	grantFixtureAccount(t, base, ada, dana)

	expect := func(when, base, query string, want ...string) {
		t.Helper()
		got := accountsGraphQL(t, base, dana, query)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("%s: %s answered %s, want %s", when, query, clip(got), w)
			}
		}
	}
	limited := func(when, base string) {
		t.Helper()
		expect(when, base, `query { invoices(order_by: { id: asc }) { id account { plan } } }`,
			`"invoices":[{"id":1,"account":{"plan":"enterprise"}},{"id":3,"account":{"plan":"enterprise"}}]`)
		expect(when, base, `query { invoices { count_id sum_amount } }`, `"count_id":2`, `"sum_amount":400`)
		expect(when, base, `query { subscriptions { count_id } }`, `"count_id":1`)
	}
	limited("on the running server", base)

	// The admin's page lists each table's foreign keys for the role form.
	details := accountsGet(t, base+"/api/v1/setup/details", ada)
	if !strings.Contains(details, `"links":[{"column":"account_id","table":"accounts"}]`) {
		t.Fatalf("the page does not list a table's foreign keys: %s", clip(details))
	}

	// Every row of invoices again; subscriptions stay limited. Then
	// subscriptions are hidden, and read as missing.
	saveRole(enterprise,
		map[string]any{"database": "saas", "table": "invoices", "access": "every"},
		map[string]any{"database": "saas", "table": "subscriptions", "access": "hidden"})
	opted := func(when, base string) {
		t.Helper()
		expect(when, base, `query { invoices { count_id sum_amount } }`, `"count_id":3`, `"sum_amount":700`)
		if got := accountsGraphQL(t, base, dana, `query { subscriptions { count_id } }`); !strings.Contains(got, "not found") {
			t.Fatalf("%s: a hidden table did not read as missing: %s", when, clip(got))
		}
		details := accountsGet(t, base+"/api/v1/setup/details", ada)
		if !strings.Contains(details, `{"database":"saas","table":"invoices","access":"every"}`) {
			t.Fatalf("%s: the every-row rule does not read back: %s", when, clip(details))
		}
	}
	opted("after the change", base)
	stop()
	base, stop = boot()
	defer stop()
	opted("after a restart", base)
	stored, err := serv.ReadStoredConfig(context.Background(), sc.Store, sc.sealKey())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored, "ignore_related_limits: true") {
		t.Fatalf("the every-row rule is not stored as a grant:\n%s", stored)
	}
}

// seedLinkedRolesDatabase makes accounts on two plans with their
// subscriptions and invoices.
func seedLinkedRolesDatabase(t *testing.T, path string) {
	t.Helper()
	app, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close() //nolint:errcheck
	for _, stmt := range []string{
		`CREATE TABLE accounts (id INTEGER PRIMARY KEY, name TEXT, plan TEXT)`,
		`CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts(id), seats INTEGER)`,
		`CREATE TABLE invoices (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES accounts(id), amount INTEGER)`,
		`INSERT INTO accounts (id, name, plan) VALUES (1, 'Acme', 'enterprise'), (2, 'Bolt', 'starter')`,
		`INSERT INTO subscriptions (id, account_id, seats) VALUES (1, 1, 10), (2, 2, 3)`,
		`INSERT INTO invoices (id, account_id, amount) VALUES (1, 1, 100), (2, 2, 300), (3, 1, 300)`,
	} {
		if _, err := app.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
}

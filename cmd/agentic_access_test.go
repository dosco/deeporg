package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v3"
	"go.uber.org/zap/zapcore"
)

// On a server set up in the browser everyone who signs in reads every table.
// An admin narrows that one table at a time: for everyone, for admins only,
// or for nobody. The running server takes the choice at once, without
// restarting, and it is kept in the store, so it holds after a restart.
func TestAdminChoosesWhoCanReadEachTable(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	_, home := inEmptyDir(t)
	const setupToken = "access-setup-token"
	t.Setenv("DEEPORG_SETUP_TOKEN", setupToken)

	file, ok := usesStartConfig(nil)
	if !ok {
		t.Fatal("an empty directory did not take the new flow")
	}
	sc, err := loadStartConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(home, "app.sqlite3")
	seedFirstBootDatabase(t, appPath)
	doc := fmt.Sprintf("sources:\n  - name: shop\n    kind: database\n    default: true\n    type: sqlite\n    path: %q\n", appPath)
	if err := serv.WriteStoredConfig(context.Background(), sc.Store, sc.sealKey(), doc); err != nil {
		t.Fatalf("store the configuration: %v", err)
	}

	// A restart the server asks for is counted here. Taking a change while
	// running means it never asks.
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
	_, body, _ = accountsPost(t, base+"/api/v1/setup/invites", ada, map[string]any{"email": "sam@example.com"})
	var invite struct {
		Link string `json:"link"`
	}
	connectJSON(t, body, &invite)
	status, body, sam := accountsPost(t, base+"/api/v1/setup/invite", "", map[string]any{"token": invite.Link[strings.Index(invite.Link, "token=")+len("token="):], "password": "sam's long password"})
	if status != http.StatusOK || sam == "" {
		t.Fatalf("accepting the invite answered %d: %s", status, body)
	}

	const ordersQuery = `query { orders(order_by: { id: asc }) { id total } }`
	const customersQuery = `query { customers(order_by: { id: asc }) { id name } }`
	reads := func(base, cookie, query, field string) bool {
		t.Helper()
		return strings.Contains(accountsGraphQL(t, base, cookie, query), field)
	}
	// To begin with everyone reads both tables, and the admin's page says so.
	if !reads(base, sam, ordersQuery, `"total"`) || !reads(base, sam, customersQuery, `"name"`) {
		t.Fatal("a teammate could not read the tables before any were hidden")
	}
	if got := accountsGraphQL(t, base, ada, `query { gj_catalog(where: {kind: {eq: "table"}}, limit: 50) { id } }`); !strings.Contains(got, "orders") {
		t.Fatalf("the catalog does not offer a table open to everyone: %s", clip(got))
	}
	details := accountsGet(t, base+"/api/v1/setup/details", ada)
	if !strings.Contains(details, `"table_list":[{"access":"everyone","columns":["account_id","id","name"],"name":"customers"},{"access":"everyone","columns":["customer_id","id","total"],"links":[{"column":"customer_id","table":"customers"}],"name":"orders"}]`) {
		t.Fatalf("the tables are not listed as open to everyone: %s", clip(details))
	}

	// The address changes with each restart, so it is worked out when used.
	const accessPath = "/api/v1/setup/access"
	access := base + accessPath
	// Only an admin changes this, and only for tables that exist.
	if status, body, _ := accountsPost(t, access, sam, map[string]any{"database": "shop", "tables": map[string]string{"customers": "nobody"}}); status != http.StatusForbidden {
		t.Fatalf("a teammate changed who can read a table (%d): %s", status, body)
	}
	for name, tc := range map[string]struct {
		body map[string]any
		want int
	}{
		"a database that is not connected": {map[string]any{"database": "warehouse", "tables": map[string]string{"orders": "admins"}}, http.StatusNotFound},
		"a table that does not exist":      {map[string]any{"database": "shop", "tables": map[string]string{"invoices": "admins"}}, http.StatusBadRequest},
		"a choice that does not exist":     {map[string]any{"database": "shop", "tables": map[string]string{"orders": "managers"}}, http.StatusBadRequest},
	} {
		if status, body, _ := accountsPost(t, access, ada, tc.body); status != tc.want {
			t.Fatalf("%s answered %d, want %d: %s", name, status, tc.want, body)
		}
	}

	// Orders become admins only. The running server enforces it at once.
	saved := time.Now()
	status, body, _ = accountsPost(t, access, ada, map[string]any{"database": "Shop", "tables": map[string]string{"orders": "admins"}})
	if status != http.StatusOK || !strings.Contains(body, `"restarting":false`) {
		t.Fatalf("hiding a table answered %d: %s", status, body)
	}
	if reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a teammate still reads a table that is for admins only, before any restart")
	}
	if !reads(base, ada, ordersQuery, `"total"`) {
		t.Fatal("the admin cannot read a table that is for admins only, before any restart")
	}
	if !reads(base, sam, customersQuery, `"name"`) {
		t.Fatal("hiding one table hid another, before any restart")
	}
	if details := accountsGet(t, base+"/api/v1/setup/details", ada); !strings.Contains(details, `{"access":"everyone","columns":["account_id","id","name"],"name":"customers"},{"access":"admins","columns":["customer_id","id","total"],"links":[{"column":"customer_id","table":"customers"}],"name":"orders"}`) {
		t.Fatalf("the admin's page does not show the change before any restart: %s", clip(details))
	}
	// To the teammate the hidden table is not there at all.
	assertReadsAsMissing(t, base, sam, "orders")
	// The catalog the agent reads leaves the table out, for whoever asks.
	catalog := func(cookie string) string {
		return accountsGraphQL(t, base, cookie, `query { gj_catalog(where: {kind: {eq: "table"}}, limit: 50) { id } }`)
	}
	if got := catalog(ada); !strings.Contains(got, "customers") || strings.Contains(got, "orders") {
		t.Fatalf("the catalog still offers a table that is for admins only: %s", clip(got))
	}
	// DeepORG's own tables still work after the engine took the change.
	if got := accountsGraphQL(t, base, sam, `mutation { gj_task(insert: { goal: "tasks survive a reload" }) { id status } }`); !strings.Contains(got, `"status":"open"`) {
		t.Fatalf("a task cannot be kept after the engine reloaded: %s", clip(got))
	}
	// The server's own check for a newer stored configuration runs every few
	// seconds. It finds the version it already runs and leaves it alone.
	time.Sleep(time.Until(saved.Add(6 * time.Second)))
	if n := restarts.Load(); n != 0 {
		t.Fatalf("the server asked for %d restarts for a change it had already taken", n)
	}

	// The change is kept in the store and holds after a restart.
	stop()
	base, stop = boot()
	if reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a teammate still reads a table that is for admins only")
	}
	if !reads(base, ada, ordersQuery, `"total"`) {
		t.Fatal("the admin cannot read a table that is for admins only")
	}
	if !reads(base, sam, customersQuery, `"name"`) {
		t.Fatal("hiding one table hid another")
	}
	details = accountsGet(t, base+"/api/v1/setup/details", ada)
	if !strings.Contains(details, `{"access":"everyone","columns":["account_id","id","name"],"name":"customers"},{"access":"admins","columns":["customer_id","id","total"],"links":[{"column":"customer_id","table":"customers"}],"name":"orders"}`) {
		t.Fatalf("the admin's page does not show the change: %s", clip(details))
	}
	// A hidden table is still counted and listed for the admin, so it can be
	// opened again.
	if !strings.Contains(details, `"tables":2`) {
		t.Fatalf("a hidden table is no longer counted: %s", clip(details))
	}

	// For nobody means the admin too.
	if status, body, _ := accountsPost(t, base+accessPath, ada, map[string]any{"database": "shop", "tables": map[string]string{"orders": "nobody"}}); status != http.StatusOK {
		t.Fatalf("closing a table answered %d: %s", status, body)
	}
	if reads(base, ada, ordersQuery, `"total"`) || reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a table that is for nobody can still be read, before any restart")
	}
	if details := accountsGet(t, base+"/api/v1/setup/details", ada); !strings.Contains(details, `{"access":"nobody","name":"orders"}`) {
		t.Fatalf("the admin's page does not show a closed table before any restart: %s", clip(details))
	}
	assertReadsAsMissing(t, base, ada, "orders")
	assertReadsAsMissing(t, base, sam, "orders")
	stop()
	base, stop = boot()
	if reads(base, ada, ordersQuery, `"total"`) || reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a table that is for nobody can still be read")
	}
	if details := accountsGet(t, base+"/api/v1/setup/details", ada); !strings.Contains(details, `{"access":"nobody","name":"orders"}`) {
		t.Fatalf("the admin's page does not show a closed table: %s", clip(details))
	}

	// Leaving every table out opens them all again, and nothing about access
	// is left in the stored configuration.
	if status, body, _ := accountsPost(t, base+accessPath, ada, map[string]any{"database": "shop", "tables": map[string]string{}}); status != http.StatusOK {
		t.Fatalf("opening the tables again answered %d: %s", status, body)
	}
	if !reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a teammate cannot read a table that was opened again, before any restart")
	}
	stop()
	base, stop = boot()
	defer stop()
	if !reads(base, sam, ordersQuery, `"total"`) {
		t.Fatal("a teammate cannot read a table that was opened again")
	}
	stored, err := serv.ReadStoredConfig(context.Background(), sc.Store, sc.sealKey())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "access") || strings.Contains(stored, "admin_tables") || strings.Contains(stored, "blocked_tables") {
		t.Fatalf("an access setting was left behind:\n%s", stored)
	}
}

// assertReadsAsMissing checks that a table the caller may not read is answered
// byte for byte as a table that does not exist, and that no hint names it: not
// the list of tables, and not the "did you mean" for a near miss.
func assertReadsAsMissing(t *testing.T, base, cookie, table string) {
	t.Helper()
	hidden := accountsGraphQL(t, base, cookie, `query { `+table+` { id } }`)
	missing := accountsGraphQL(t, base, cookie, `query { nosuch { id } }`)
	if !strings.Contains(hidden, `"kind":"table_not_found"`) {
		t.Fatalf("a hidden table did not read as missing: %s", clip(hidden))
	}
	if strings.ReplaceAll(hidden, table, "nosuch") != missing {
		t.Fatalf("a hidden table answers unlike a missing one:\n hidden: %s\nmissing: %s", clip(hidden), clip(missing))
	}
	if strings.Contains(missing, table) {
		t.Fatalf("a missing table's hint names the hidden table: %s", clip(missing))
	}
	nearMiss := strings.TrimSuffix(table, "s")
	if body := accountsGraphQL(t, base, cookie, `query { `+nearMiss+` { id } }`); strings.Contains(body, `\"`+table+`\"`) || strings.Contains(body, " "+table) {
		t.Fatalf("a near miss suggests the hidden table: %s", clip(body))
	}
}

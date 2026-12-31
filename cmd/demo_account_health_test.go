package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4"
	"go.uber.org/zap"
)

// demoAccountHealthRow is one account as the accounts → account_health join
// returns it.
type demoAccountHealthRow struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Health *struct {
		Health        string `json:"health"`
		Owner         string `json:"executive_owner"`
		OpenRiskCount int    `json:"open_risk_count"`
	} `json:"account_health"`
}

// bootPlainDemo boots a demo project the way `deeporg serve --demo` does —
// setup reads the config, StartDemo provisions, the service runs over the
// databases StartDemo opened — and returns the base URL it answers on. No eval
// harness is involved, so nothing here serves the account-health API except
// what demo boot itself starts.
func bootPlainDemo(t *testing.T, project string, overrides ...string) string {
	t.Helper()
	originalPath, originalConf, originalDB, originalLog := cpath, conf, db, log
	t.Cleanup(func() {
		cpath, conf, db, log = originalPath, originalConf, originalDB, originalLog
	})
	t.Setenv("GO_ENV", "dev")
	log = zap.NewNop().Sugar()

	// StartDemo reads the command globals, so it takes the same lock every
	// other provisioning path in this package takes.
	demoBootMu.Lock()
	cpath, conf = project, nil
	var err error
	conf, err = demoConfig(cpath)
	if err != nil {
		demoBootMu.Unlock()
		t.Fatal(err)
	}
	if len(overrides) > 0 {
		setDemoAccountHealthBaseURL(conf, overrides[0], false)
	}
	demo, err := StartDemo(context.Background(), nil, io.Discard)
	bootConf := conf
	demoBootMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAll(context.Background(), demo.Cleanups) })

	service, err := serv.NewGraphJinService(bootConf, demoAssets(bootConf),
		demoSignInOption(demo, project),
		serv.OptionSetDatabases(demo.Databases),
		serv.OptionSetRuntimeSchemaDDLDir(demoRuntimeSchemaDDLDir()),
		serv.OptionSetZapLogger(zap.NewNop()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	mux := http.NewServeMux()
	if err := service.Attach(mux); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL
}

// queryDemoAccountHealth runs a query against a booted demo and returns the
// accounts rows together with the raw body, which carries any error.
func queryDemoAccountHealth(t *testing.T, baseURL, query string) ([]demoAccountHealthRow, string) {
	t.Helper()
	raw := queryPlainDemo(t, baseURL, map[string]any{"query": query})
	var decoded struct {
		Data struct {
			Accounts []demoAccountHealthRow `json:"accounts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("undecodable response: %s", raw)
	}
	return decoded.Data.Accounts, string(raw)
}

func queryPlainDemo(t *testing.T, baseURL string, args map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/graphql", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+signFirstBootToken(t, "saas-ops-demo-jwt-secret", "demo-user", "user"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestGoalPlainSaaSDemo(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	url := bootPlainDemo(t, project)
	doc, vars, err := gql.Goal(
		gql.From("support_tickets").As("alreadyUrgent").ByID(1).Want(gql.Values{"severity": "urgent"}),
		gql.From("support_tickets").As("fromNormal").ByID(3).Want(gql.Values{"severity": "urgent"}),
	).Build()
	if err != nil {
		t.Fatal(err)
	}
	raw := queryPlainDemo(t, url, map[string]any{"query": doc.String(), "variables": vars})
	var result struct {
		Data struct {
			Goal core.GoalPlan `json:"goal"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("undecodable goal preview: %s", raw)
	}
	p := result.Data.Goal
	if p.Status != "found" || p.Cost != 2 || len(p.Steps) != 2 ||
		p.Steps[0].Action != "raiseOpenTicketToHigh" || p.Steps[1].Action != "raiseOpenTicketToUrgent" ||
		p.Steps[0].Target != "fromNormal" || p.Steps[1].Target != "fromNormal" {
		t.Fatalf("unexpected SaaS ticket route: %s", raw)
	}
	doc, vars, err = gql.From("support_tickets").ByID(3).Select("severity").Build()
	if err != nil {
		t.Fatal(err)
	}
	if got := queryPlainDemo(t, url, map[string]any{"query": doc.String(), "variables": vars}); !bytes.Contains(got, []byte(`"severity":"normal"`)) {
		t.Fatalf("preview changed the ticket: %s", got)
	}
}

// TestPlainDemoServesAccountHealthAPI pins that a demo booted outside the eval
// harness can read the API source its own config lists.
//
// It could not: only the eval harness served the account-health fixture, so
// under `deeporg serve --demo` the join failed with "remote field
// account_health: openapi: GET getAccountHealth transport error" while the
// catalog went on advertising the table. An agent shown that table for a
// question queried it and failed, in 12 of 43 runs of one measurement.
//
// The values are written out rather than read from the fixture on purpose: the
// benchmark's cross-source tasks are graded against them, so a change to the
// fixture should have to be made twice.
func TestPlainDemoServesAccountHealthAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	baseURL := bootPlainDemo(t, project)

	// The query the benchmark's own oracle runs for account 1.
	rows, raw := queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {eq: 1}}, limit: 1) { name account_health { health executive_owner open_risk_count } } }`)
	if strings.Contains(raw, `"errors"`) {
		t.Fatalf("the plain demo cannot read its own account-health API: %s", raw)
	}
	if len(rows) != 1 || rows[0].Health == nil {
		t.Fatalf("account 1 came back without account_health: %s", raw)
	}
	if rows[0].Name != "Meridian Robotics" || rows[0].Health.Health != "red" || rows[0].Health.OpenRiskCount != 4 || rows[0].Health.Owner != "Avery Chen" {
		t.Fatalf("account 1 should be Meridian Robotics, red, 4 open risks, owned by Avery Chen: %s", raw)
	}

	rows, raw = queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {in: [1, 2, 3, 4]}}, order_by: {id: asc}) { id account_health { health open_risk_count } } }`)
	if strings.Contains(raw, `"errors"`) {
		t.Fatalf("reading all four fixture accounts failed: %s", raw)
	}
	want := []struct {
		health string
		risks  int
	}{{"red", 4}, {"green", 0}, {"yellow", 1}, {"red", 3}}
	if len(rows) != len(want) {
		t.Fatalf("want %d accounts, got %d: %s", len(want), len(rows), raw)
	}
	for index, expected := range want {
		row := rows[index]
		if row.ID != index+1 || row.Health == nil || row.Health.Health != expected.health || row.Health.OpenRiskCount != expected.risks {
			t.Fatalf("account %d should be %s with %d open risks: %s", index+1, expected.health, expected.risks, raw)
		}
	}
}

// TestPlainDemoKeepsOperatorAccountHealthAPI pins the other half: the demo
// serves the fixture only while the config still names the shipped address. An
// operator who points base_url at their own server keeps getting their own
// server's answers.
func TestPlainDemoKeepsOperatorAccountHealthAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"account_id": 1, "health": "blue", "executive_owner": "Operator Own", "open_risk_count": 9}`)
	}))
	defer own.Close()

	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	baseURL := bootPlainDemo(t, project, own.URL)
	rows, raw := queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {eq: 1}}, limit: 1) { name account_health { health executive_owner open_risk_count } } }`)
	if len(rows) != 1 || rows[0].Health == nil {
		t.Fatalf("account 1 came back without account_health: %s", raw)
	}
	if rows[0].Health.Health != "blue" || rows[0].Health.OpenRiskCount != 9 {
		t.Fatalf("the demo answered from its fixture instead of the operator's server: %s", raw)
	}
}

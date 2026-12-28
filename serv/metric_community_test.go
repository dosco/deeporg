package serv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func metricMember(user, account string, teams ...string) context.Context {
	return context.WithValue(approvalUserCtx(user), core.IdentityVarsKey, map[string]any{
		"account_id": account, core.UserGroupsVar: teams,
	})
}

// Give direct fixture calls the same numeric grant as the signed HTTP client.
func scopedMetricMember(t *testing.T, s *graphjinService, user, account string, teams ...string) context.Context {
	t.Helper()
	if s.workspaceDirectory == nil {
		return metricMember(user, account, teams...)
	}
	claims := jwt.MapClaims{"sub": user, "account_id": account, "departments": teams}
	ctx := verifiedSourceModeContext(t, s, claims)
	accountID := seedAccountMemberFixture(t, s, ctx)
	claims["account_id"] = strconv.FormatInt(accountID, 10)
	ctx = context.WithValue(verifiedSourceModeContext(t, s, claims), workspaceRequestedKey{}, accountID)
	req := httptest.NewRequest("GET", routeAgentMetrics, nil)
	w := httptest.NewRecorder()
	r, ok := s.authorizeWorkspaceRequest(w, req.WithContext(ctx))
	if !ok {
		t.Fatalf("membership: %s", w.Body.String())
	}
	return r.Context()
}

func verifiedSourceModeContext(t *testing.T, s *graphjinService, claims jwt.MapClaims) context.Context {
	t.Helper()
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", routeAgentMetrics, nil)
	req.Header.Set("Authorization", "Bearer "+signSourceModeJWT(t, claims))
	ctx, err := ah(httptest.NewRecorder(), req)
	if err != nil {
		t.Fatal(err)
	}
	return s.applyIdentityContext(ctx)
}

// Register a real numeric membership for each signed fixture login.
func seedAccountMemberFixture(t *testing.T, s *graphjinService, ctx context.Context) int64 {
	t.Helper()
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil || p.id == 0 {
		t.Fatalf("fixture login: %+v %v", p, err)
	}
	d := s.workspaceDirectory
	var account int64
	key := workspaceKey("fixture-account", p.sourceNamespace)
	err = storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
		if _, err := d.gql(`mutation { workspace_accounts(
    insert: {account_key: $v1, name: $v2, description: ""},
    on_conflict: {columns: [account_key], action: ignore}
  ) { affected_rows } }`).Exec(ctx, tx, key, p.sourceNamespace); err != nil {
			return err
		}
		if err := d.gql(`query { workspace_accounts(where: {account_key: {eq: $v1}}) { id } }`).Row(ctx, tx, key).Scan(&account); err != nil {
			return err
		}
		_, err := d.gql(`mutation { workspace_members(
    insert: {user_id: $v1, account_id: $v2, role: "member", active: 1},
    on_conflict: {columns: [user_id,account_id,active], action: ignore}
  ) { affected_rows } }`).Exec(ctx, tx, p.id, account)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var membership int64
	if err := d.gql(`query { workspace_members(where: {user_id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}}) { id } }`).Row(ctx, d.db, p.id, account).Scan(&membership); err != nil {
		t.Fatal(err)
	}
	grantFixtureWorkspaceLabel(t, s, account, strconv.FormatInt(membership, 10))
	return account
}

func grantFixtureWorkspaceLabel(t *testing.T, s *graphjinService, account int64, membership string) {
	t.Helper()
	ctx := t.Context()
	d := s.workspaceDirectory
	p, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	const label = "fixture_access"
	if len(p.Labels) == 0 {
		for _, source := range s.conf().Core.Sources {
			p.SourceCeiling[source.Name] = !source.ReadOnly
		}
		p.LabelRoles = append([]string{"user", workspaceIdentityRole}, s.customRoles()...)
		p.Labels = []workspaceAccessLabel{{ID: label, Name: "Fixture access", Role: workspaceIdentityRole, Sources: p.SourceCeiling}}
	}
	p.Assignments[membership] = label
	if _, err := d.savePolicy(ctx, account, 0, p); err != nil {
		t.Fatal(err)
	}
}

func contributeMetric(t *testing.T, s *graphjinService, ctx context.Context, team, formula string) metricRevision {
	t.Helper()
	m, _, err := s.learnMetric(ctx, "", "What's our MRR?", formula)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.metricCommand(ctx, "", metricCommand{Action: "share", Team: team, ID: m.ID}); err != nil {
		t.Fatalf("share: %v", err)
	}
	return m
}

func suggestionsFor(t *testing.T, s *graphjinService, ctx context.Context, ns string, n int) []metricSuggestion {
	t.Helper()
	b, err := s.metricBook(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.metricSuggestions(ctx, ns, b, "")
	if err != nil || len(items) != n {
		t.Fatalf("expected %d suggestions, got %+v: %v", n, items, err)
	}
	return items
}

const activeMetricFormula = "sum mrr_cents on subscriptions where status = active"

func TestCommunityMetricLifecycle(t *testing.T) {
	s, _, _ := newMetricService(t)
	first := metricMember("first", "org", "Finance", "Sales")
	other := metricMember("other", "org", "Finance")
	third := metricMember("third", "org", "Finance")
	viewer := metricMember("viewer", "org", "Finance")
	m := contributeMetric(t, s, first, "Finance", activeMetricFormula)
	for _, team := range []string{"Finance", "Sales"} {
		if _, err := s.metricCommand(first, "", metricCommand{Action: "share", Team: team, ID: m.ID}); err != nil {
			t.Fatal(err)
		}
	}
	contributeMetric(t, s, other, "Finance", "sum of mrr_cents on subscriptions where status = \"active\"")
	// The same number on a different source must not count as agreement.
	contributeMetric(t, s, metricMember("same total", "org", "Finance"), "Finance", "sum mrr_cents on accounts where status = active")
	private, _, err := s.learnMetric(third, "", "MRR", activeMetricFormula)
	if err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, viewer, "", 0)
	contributeMetric(t, s, third, "Finance", activeMetricFormula)
	items := suggestionsFor(t, s, viewer, "", 1)
	item := items[0]
	if item.Contributors != 3 || item.Team != "Finance" || item.Name != "MRR" {
		t.Fatal(item)
	}
	for _, outsider := range []context.Context{
		metricMember("fourth", "org", "Sales"), metricMember("fourth", "org"), metricMember("viewer", "other", "Finance"),
		contextWithUserRole(metricMember("admin", "org"), "admin"),
	} {
		suggestionsFor(t, s, outsider, "", 0)
		if _, err := s.metricCommand(outsider, "", metricCommand{Action: "adopt", ID: item.ID}); !errors.Is(err, errSuggestionChanged) {
			t.Fatalf("outside adoption: %v", err)
		}
	}
	suggestionsFor(t, s, viewer, "other", 0)
	if _, err := s.metricCommand(first, "", metricCommand{Action: "share", Team: "IT", ID: m.ID}); !errors.Is(err, errMetricDisabled) {
		t.Fatalf("outsider share: %v", err)
	}
	r, ok := s.answerPersonalMetric(viewer, gjagent.Request{Instruction: "What is my MRR?"})
	if !ok || r.Status != gjagent.StatusNeedsClarification || r.Actions != nil || strings.Contains(r.Answer, "14,600") {
		t.Fatalf("suggestions were treated as defaults: %+v", r)
	}
	if _, ok := s.answerPersonalMetric(viewer, gjagent.Request{Instruction: "MRR by plan"}); ok {
		t.Fatal("intercepted a breakdown")
	}
	result, err := s.metricCommand(viewer, "", metricCommand{Action: "preview", ID: item.ID})
	if err != nil || result.(map[string]string)["preview"] != "$14,600.00" {
		t.Fatalf("preview: %+v %v", result, err)
	}
	result, err = s.metricCommand(viewer, "", metricCommand{Action: "adopt", ID: item.ID})
	if err != nil {
		t.Fatal(err)
	}
	saved := result.(metricView)
	if !saved.Adopted || saved.Value != "$14,600.00" || saved.ID == item.ID || saved.ID == m.ID {
		t.Fatal(saved)
	}
	if _, err = s.metricCommand(viewer, "", metricCommand{Action: "share", Team: "Finance", ID: saved.ID}); !errors.Is(err, errMetricDisabled) {
		t.Fatalf("adoption counted as independent: %v", err)
	}
	if checked, err := s.metricCommand(viewer, "", metricCommand{Action: "check", ID: saved.ID}); err != nil || checked.(map[string]string)["verdict"] != "passed" {
		t.Fatalf("check: %v %v", checked, err)
	}
	suggestionsFor(t, s, viewer, "", 0)
	newMember := metricMember("new", "org", "Finance")
	if got := suggestionsFor(t, s, newMember, "", 1)[0].Contributors; got != 3 {
		t.Fatal(got)
	}
	if _, err = s.metricCommand(third, "", metricCommand{Action: "withdraw", Team: "Finance", ID: private.ID}); err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, newMember, "", 0)
	if _, err = s.metricCommand(newMember, "", metricCommand{Action: "adopt", ID: item.ID}); !errors.Is(err, errSuggestionChanged) {
		t.Fatalf("stale adoption: %v", err)
	}
	if r, _ := s.answerPersonalMetric(viewer, gjagent.Request{Instruction: "MRR"}); !strings.Contains(r.Answer, "$14,600.00") {
		t.Fatal(r.Answer)
	}
	if err = s.undoMetric(viewer, "", saved.ID); err != nil {
		t.Fatal(err)
	}
	contributeMetric(t, s, third, "Finance", activeMetricFormula)
	if _, err = s.metricCommand(viewer, "", metricCommand{Action: "dismiss", ID: item.ID}); err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, viewer, "", 0)
	if _, ok := s.answerPersonalMetric(viewer, gjagent.Request{Instruction: "MRR"}); ok {
		t.Fatal("dismissed suggestion returned")
	}
	suggestionsFor(t, s, newMember, "", 1)
	edit, _, err := s.learnMetric(first, "", "MRR", "sum mrr_cents on accounts")
	if err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, newMember, "", 0)
	if err = s.undoMetric(first, "", edit.ID); err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, newMember, "", 0)
}

func TestCommunityMetricJWTAndHTTP(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Memory.MetricTeams = []string{"Finance", "Sales"}
		c.Memory.MetricSuggestionThreshold = 2
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	})
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	request := func(user string, groups []string, cmd metricCommand, status int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(cmd)
		method := "POST"
		if cmd.Action == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, routeAgentMetrics, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Groups", "Finance")
		claims := jwt.MapClaims{"sub": user, "account_id": "org", "departments": groups, "groups": []string{"Finance"}}
		account := seedAccountMemberFixture(t, s, verifiedSourceModeContext(t, s, claims))
		claims["account_id"] = strconv.FormatInt(account, 10)
		req = req.WithContext(context.WithValue(req.Context(), workspaceRequestedKey{}, account))
		req.Header.Set("Authorization", "Bearer "+signSourceModeJWT(t, claims))
		w := httptest.NewRecorder()
		hs.AgentMetrics(ah, nil).ServeHTTP(w, req)
		var data map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &data) != nil || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: %d %s", user, w.Code, w.Body.String())
		}
		return data
	}
	for _, user := range []string{"member-a", "member-b"} {
		groups := []string{"Finance", "Other", "Finance"}
		m := request(user, groups, metricCommand{Action: "learn", Correction: "Define MRR as " + activeMetricFormula}, 200)
		request(user, groups, metricCommand{Action: "share", ID: stringMapValue(m, "id"), Team: "Finance"}, 200)
	}
	for _, groups := range [][]string{nil, {"Other"}, {"Sales"}} {
		data := request("visitor", groups, metricCommand{}, 200)
		if len(anySliceFrom(data["suggestions"])) != 0 || data["can_share"] != slices.Contains(groups, "Sales") {
			t.Fatal(data)
		}
	}
	data := request("visitor", []string{"Finance", "Other"}, metricCommand{}, 200)
	raw, _ := json.Marshal(data)
	for _, secret := range []string{"member-a", "member-b", "book_id", "What is my", "revision", "1460000"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("leak: %s", raw)
		}
	}
	if !slices.Equal(anySliceFrom(data["teams"]), []any{"Finance"}) || len(anySliceFrom(data["suggestions"])) != 1 {
		t.Fatal(data)
	}
	item := mapFromAny(anySliceFrom(data["suggestions"])[0])
	cmd := metricCommand{Action: "adopt", ID: stringMapValue(item, "id")}
	request("visitor", nil, cmd, 409)
	request("visitor", []string{"Finance"}, cmd, 200)
	s.conf().Agent.ReadOnly = true
	request("new", []string{"Finance"}, cmd, 403)
	if res, err := s.gj().GraphQL(approvalUserCtx("member-a"), `query { _graphjin_metric_contributions { id calculation } }`, nil, nil); err == nil && len(res.Errors) == 0 && strings.Contains(string(res.Data), "mrr_cents") {
		t.Fatalf("contribution table visible: %s", res.Data)
	}
}

func TestCommunityMetricMembershipAndCompetingDefinitions(t *testing.T) {
	s, _, _ := newMetricService(t)
	s.conf().Memory.MetricSuggestionThreshold = 2
	reader := metricMember("reader", "a", "Finance", "Sales")
	for _, user := range []string{"a", "b"} {
		contributeMetric(t, s, metricMember(user, "a", "Finance"), "Finance", activeMetricFormula)
		contributeMetric(t, s, metricMember("sales-"+user, "a", "Sales"), "Sales", "sum mrr_cents on accounts")
	}
	items := suggestionsFor(t, s, reader, "", 2)
	if items[0].Team != "Finance" || items[1].Team != "Sales" {
		t.Fatal(items)
	}
	r, ok := s.answerPersonalMetric(reader, gjagent.Request{Instruction: "MRR"})
	ids, _ := mapFromAny(r.Evidence)["metric_suggestions"].([]string)
	if !ok || r.Status != gjagent.StatusNeedsClarification || !slices.Equal(ids, []string{items[0].ID, items[1].ID}) {
		t.Fatalf("conflicting suggestions: %+v", r)
	}
	limited := contextWithUserRole(reader, "limited")
	if got := suggestionsFor(t, s, limited, "", 1)[0].Team; got != "Finance" {
		t.Fatal(got)
	}
	if _, err := s.metricCommand(limited, "", metricCommand{Action: "preview", ID: items[1].ID}); !errors.Is(err, errSuggestionChanged) {
		t.Fatal(err)
	}
	if _, err := s.metricCommand(limited, "", metricCommand{Action: "adopt", ID: items[1].ID}); !errors.Is(err, errSuggestionChanged) {
		t.Fatal(err)
	}
	// The owner presents a new identity without Finance. A later rejoin
	// must not silently re-enroll them.
	dropped := metricMember("a", "a", "Sales")
	b, err := s.metricBook(dropped, "")
	if err != nil || len(b.Active) != 1 || len(b.Active[0].Shared) != 0 {
		t.Fatal(err, b)
	}
	suggestionsFor(t, s, metricMember("a", "a", "Finance"), "", 0)
	if got := suggestionsFor(t, s, reader, "", 1)[0].Team; got != "Sales" {
		t.Fatal(got)
	}
	if _, err := s.metricCommand(reader, "", metricCommand{Action: "adopt", ID: items[0].ID}); !errors.Is(err, errSuggestionChanged) {
		t.Fatal(err)
	}
	result, err := s.metricCommand(reader, "", metricCommand{Action: "adopt", ID: items[1].ID})
	if err != nil || result.(metricView).Value != "$19,800.00" {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestCommunityMetricRequiresVisibleColumnsAndCommittedShares(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Memory.MetricSuggestionThreshold = 2
		c.Core.Roles = append(c.Core.Roles, core.Role{Name: "no_status"})
		c.Core.Sources[0].Access.Grants = append(c.Core.Sources[0].Access.Grants, core.SourceAccessGrant{Role: "no_status", Tables: []core.SourceAccessGrantTable{
			{Name: "subscriptions", Columns: []string{"id", "mrr_cents"}},
		}})
	})
	first := metricMember("u1", "org", "Finance")
	second := metricMember("u2", "org", "Finance")
	reader := metricMember("reader", "org", "Finance")
	contributeMetric(t, s, first, "Finance", "sum mrr_cents on subscriptions where status = active and plan = pro")
	m, _, err := s.learnMetric(second, "", "MRR", "sum mrr_cents on subscriptions where plan = pro and status = active")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.metricBook(second, "")
	if err != nil {
		t.Fatal(err)
	}
	// A failed index write must also roll back consent and the book version.
	if _, err = db.Exec(`CREATE TRIGGER fail_share BEFORE INSERT ON _graphjin_metric_contributions
		BEGIN SELECT RAISE(ABORT, 'index unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.metricCommand(second, "", metricCommand{Action: "share", ID: m.ID, Team: "Finance"}); err == nil {
		t.Fatal("share succeeded with a failing index")
	}
	if _, err = db.Exec("DROP TRIGGER fail_share"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.metricBook(second, ""); err != nil || got.version != b.version || len(got.Active[0].Shared) != 0 {
		t.Fatal("partial share", got, err)
	}
	suggestionsFor(t, s, reader, "", 0)
	if _, err = s.metricCommand(second, "", metricCommand{Action: "share", ID: m.ID, Team: "Finance"}); err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, reader, "", 1)
	suggestionsFor(t, s, contextWithUserRole(reader, "no_status"), "", 0)
	if err = s.writeMetricBook(second, "", b); !errors.Is(err, errMetricConflict) {
		t.Fatal("stale book", err)
	}
	if got := suggestionsFor(t, s, reader, "", 1)[0].Contributors; got != 2 {
		t.Fatal(got)
	}
	if err = s.undoMetric(second, "", m.ID); err != nil {
		t.Fatal(err)
	}
	suggestionsFor(t, s, reader, "", 0)
}

func TestCommunityMetricConfig(t *testing.T) {
	c, err := NewConfig("memory:\n  metric_suggestion_threshold: 4\n  metric_teams: [Finance, Sales]\n", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Memory.MetricSuggestionThreshold != 4 || !slices.Equal(c.Memory.MetricTeams, []string{"Finance", "Sales"}) {
		t.Fatal(c.Memory)
	}
	for _, n := range []string{"-1", "0", "1"} {
		if _, err := NewConfig("memory:\n  metric_suggestion_threshold: "+n+"\n", "yaml"); err == nil {
			t.Fatalf("accepted invalid contributor threshold %s", n)
		}
	}
	c, err = NewConfig("memory:\n  enabled: true\n", "yaml")
	if err != nil || c.Memory.MetricSuggestionThreshold != 3 {
		t.Fatalf("default contributor threshold: %v %v", c, err)
	}
}

func TestCommunityMetricProtectsPersonalAliases(t *testing.T) {
	s, _, _ := newMetricService(t)
	s.conf().Memory.MetricSuggestionThreshold = 2
	for _, user := range []string{"a", "b"} {
		contributeMetric(t, s, metricMember(user, "org", "Finance"), "Finance", "sum mrr_cents on accounts")
	}
	reader := metricMember("reader", "org", "Finance")
	offer := suggestionsFor(t, s, reader, "", 1)[0]
	// Another tab saves a personal rule that already answers "MRR".
	personal, _, err := s.learnMetric(reader, "", "What's our MRR?", "Define monthly recurring revenue as "+activeMetricFormula)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.metricCommand(reader, "", metricCommand{Action: "adopt", ID: offer.ID}); !errors.Is(err, errSuggestionChanged) {
		t.Errorf("adoption displaced a personal acronym: %v", err)
	}
	if verdict := s.checkPersonalMetric(reader, "", personal); verdict != "passed" {
		t.Errorf("personal rule after adoption: %s", verdict)
	}
	suggestionsFor(t, s, reader, "", 0)
	if !conflictsWithPersonalMetric([]metricRevision{personal}, metricDefinition{Name: "Monthly renewal revenue"}) {
		t.Error("a second meaning for MRR would make the existing question ambiguous")
	}
}

func TestCommunityMetricRequiresAccountWhenConfigured(t *testing.T) {
	unscoped, _, _ := newMetricService(t)
	if got := unscoped.metricTeams(metricMember("reader", "", "Finance")); !slices.Equal(got, []string{"Finance"}) {
		t.Fatalf("single-tenant membership: %v", got)
	}
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Core.System.RootAccess = map[string]string{"gj_artifacts": core.AccessModeAccount}
	})
	member := metricMember("reader", "org", "Finance")
	if got := s.metricTeams(member); !slices.Equal(got, []string{"Finance"}) {
		t.Fatalf("valid member: %v", got)
	}
	for _, account := range []string{"", " "} {
		missing := metricMember("reader", account, "Finance")
		if teams := s.metricTeams(missing); len(teams) != 0 {
			t.Errorf("missing required account still eligible: %v", teams)
		}
		if _, err := s.metricCommand(missing, "", metricCommand{Action: "share", Team: "Finance", ID: "unknown"}); !errors.Is(err, errMetricDisabled) {
			t.Errorf("missing account: %v", err)
		}
	}
}

func TestCommunityMetricPreviewUsesReaderRows(t *testing.T) {
	s, _, _ := newMetricService(t)
	s.conf().Memory.MetricSuggestionThreshold = 2
	for _, user := range []string{"a", "b"} {
		contributeMetric(t, s, metricMember(user, "org", "Finance"), "Finance", "sum mrr_cents on subscriptions")
	}
	reader := contextWithUserRole(metricMember("reader", "org", "Finance"), "limited")
	item := suggestionsFor(t, s, reader, "", 1)[0]
	value, err := s.metricCommand(reader, "", metricCommand{Action: "preview", ID: item.ID})
	if err != nil || value.(map[string]string)["preview"] != "$14,600.00" {
		t.Fatalf("preview: %v %v", value, err)
	}
	saved, err := s.metricCommand(reader, "", metricCommand{Action: "adopt", ID: item.ID})
	if err != nil || saved.(metricView).Value != "$14,600.00" {
		t.Fatalf("adopt: %v %v", saved, err)
	}
}

func TestCommunityMetricLargeIntegerFilters(t *testing.T) {
	s, db, _ := newMetricService(t)
	s.conf().Memory.MetricSuggestionThreshold = 2
	if _, err := db.Exec("INSERT INTO accounts VALUES (9007199254740992,'active',40000),(9007199254740993,'active',75000)"); err != nil {
		t.Fatal(err)
	}
	for user, id := range map[string]string{"a": "9007199254740992", "b": "9007199254740993", "c": "9007199254740993"} {
		contributeMetric(t, s, metricMember(user, "org", "Finance"), "Finance", "sum mrr_cents on accounts where id = "+id)
	}
	reader := metricMember("reader", "org", "Finance")
	item := suggestionsFor(t, s, reader, "", 1)[0]
	if item.Contributors != 2 || !strings.Contains(item.Calculation, "9007199254740993") {
		t.Fatal(item)
	}
	result, err := s.metricCommand(reader, "", metricCommand{Action: "preview", ID: item.ID})
	if err != nil || result.(map[string]string)["preview"] != "$750.00" {
		t.Fatalf("%v %v", result, err)
	}
}

// Two replicas withdraw consent for different teams from the same initial
// revision. Only the winner's private list and public index may survive.
func TestCommunityMetricConcurrentWithdrawal(t *testing.T) {
	dsn := "file:" + t.TempDir() + "/app.db"
	one, _ := openMetricStore(t, dsn, `CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, status TEXT, mrr_cents INTEGER);
		INSERT INTO subscriptions VALUES (1,'active',1460000);`)
	two, _ := openMetricStore(t, dsn, "")
	for _, user := range []string{"a", "b", "c"} {
		member := metricMember(user, "org", "Finance", "Sales")
		rule := contributeMetric(t, one, member, "Finance", activeMetricFormula)
		if _, err := one.metricCommand(member, "", metricCommand{Action: "share", ID: rule.ID, Team: "Sales"}); err != nil {
			t.Fatal(err)
		}
	}
	reader := metricMember("reader", "org", "Finance", "Sales")
	suggestionsFor(t, two, reader, "", 2)
	actor := metricMember("a", "org", "Finance", "Sales")
	start := make(chan struct{})
	type outcome struct {
		retained string
		err      error
	}
	results := make(chan outcome, 2)
	for i, service := range []*graphjinService{one, two} {
		b, err := service.metricBook(actor, "")
		if err != nil {
			t.Fatal(err)
		}
		team := b.Active[0].Shared[i]
		b.Active[0].Shared = []string{team}
		go func() {
			<-start
			results <- outcome{team, service.writeMetricBook(actor, "", b)}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, errMetricConflict) {
		t.Fatalf("expected one winner and one conflict, got %v / %v", winner.err, loser.err)
	}
	for _, service := range []*graphjinService{one, two} {
		b, err := service.metricBook(actor, "")
		if err != nil || !slices.Equal(b.Active[0].Shared, []string{winner.retained}) {
			t.Fatal("unexpected consent", b, err)
		}
		if item := suggestionsFor(t, service, reader, "", 1)[0]; item.Team != winner.retained || item.Contributors != 3 {
			t.Fatal("unexpected team", item)
		}
	}
}

func TestCommunityMetricOldThreadRechecksMembership(t *testing.T) {
	s, _, _ := newMetricService(t)
	s.conf().Memory.MetricSuggestionThreshold = 2
	for _, user := range []string{"a", "b"} {
		contributeMetric(t, s, metricMember(user, "org", "Finance"), "Finance", activeMetricFormula)
	}
	reader := metricMember("reader", "org", "Finance")
	offer := suggestionsFor(t, s, reader, "", 1)[0]
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
	thread, err := s.createThread(reader, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": "What's our MRR?"})
	first := postThreadTurn(t, hs, reader, string(body), false)
	if first.Code != 200 || !strings.Contains(first.Body.String(), offer.ID) {
		t.Fatalf("offer: %d %s", first.Code, first.Body.String())
	}
	former := metricMember("reader", "org", "Sales")
	messages, errText := threadGraphQL(t, s, former, `query { gj_thread_message { id content response } }`)
	if errText != "" {
		t.Fatal(errText)
	}
	raw, _ := json.Marshal(messages)
	if !strings.Contains(string(raw), offer.ID) {
		t.Fatalf("lost reference: %s", raw)
	}
	for _, private := range []string{"subscriptions", "mrr_cents", "Finance", "14,600"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("thread retained %q", private)
		}
	}
	suggestionsFor(t, s, former, "", 0)
	for _, action := range []string{"preview", "adopt", "dismiss"} {
		if _, err := s.metricCommand(former, "", metricCommand{Action: action, ID: offer.ID}); !errors.Is(err, errSuggestionChanged) {
			t.Errorf("%s: %v", action, err)
		}
	}
	next := postThreadTurn(t, hs, former, string(body), false)
	if next.Code != 200 || !strings.Contains(next.Body.String(), "fallback") || strings.Contains(next.Body.String(), offer.ID) {
		t.Fatalf("repeated offer: %d %s", next.Code, next.Body.String())
	}
}

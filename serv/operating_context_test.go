package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestOperatingScopesAndRecovery(t *testing.T) {
	s, _, ctx := newMetricService(t)
	ctx = context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 5, MembershipID: 42})
	other := context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 7, MembershipID: 43})
	reenrolled := context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 5, MembershipID: 44})
	for scope, v := range map[string]map[string]string{
		"installation": {"zone": "Europe/Paris", "units": "metric"},
		"account":      {"zone": "America/New_York", "currency_target": "USD", "week_start": "Sunday", "fiscal_start": "April"},
		"personal":     {"zone": "America/Los_Angeles", "locale": "fr-CA"},
	} {
		l := operatingLayer{operatingSettings: operatingSettings{Values: v}}
		if err := s.validateOperating(ctx, scope, l.operatingSettings); err != nil {
			t.Fatal(err)
		}
		if err := s.saveOperating(ctx, scope, l); err != nil {
			t.Fatal(err)
		}
		if err := s.saveOperating(ctx, scope, l); !errors.Is(err, errOperatingConflict) {
			t.Fatal("stale setting", err)
		}
	}
	for _, x := range []struct {
		ctx                 context.Context
		reporting, personal string
	}{{ctx, "America/New_York", "America/Los_Angeles"}, {other, "Europe/Paris", "Europe/Paris"}, {reenrolled, "America/New_York", "America/New_York"}} {
		var req gjagent.Request
		if err := s.ensureOperating(x.ctx, &req); err != nil || req.Operating.Reporting.Zone != x.reporting || req.Operating.Personal["zone"] != x.personal {
			t.Fatalf("%+v %v", req.Operating, err)
		}
	}
	var req gjagent.Request
	if err := s.ensureOperating(ctx, &req); err != nil {
		t.Fatal(err)
	}
	applyRoutineClock(&req, watchDeliveryEvent{EvidenceJSON: `{"schedule":{"scheduled_for":"2026-03-09T04:30:00Z","timezone":"Asia/Tokyo"}}`}, false)
	week, err := calendarMetricTime("week", req.Operating.AsOf, time.UTC, req.Operating.Reporting.WeekStart)
	if err != nil || week.Format(time.DateOnly) != "2026-03-08" {
		t.Fatalf("scheduled week start: %v %v", week, err)
	}
	raw, _ := json.Marshal(chatInput{Request: req, Operating: req.Operating})
	var recovered chatInput
	if err := json.Unmarshal(raw, &recovered); err != nil || recovered.Operating.Reporting.Zone != "Asia/Tokyo" || recovered.Operating.AsOf.Format(time.RFC3339) != "2026-03-09T04:30:00Z" {
		t.Fatal(err, string(raw))
	}
	job, _ := json.Marshal(workerInput{Operating: recovered.Operating.Worker()})
	if strings.Contains(string(job), "Los_Angeles") || !strings.Contains(string(job), "Asia/Tokyo") {
		t.Fatal(string(job))
	}
	for k, v := range map[string]string{"zone": "Local", "currency_target": "123", "week_start": "Funday", "fiscal_start": "0", "holidays": "2026-02-29", "workdays": "Friday,Friday", "junk": "abc"} {
		if s.validateOperating(ctx, "account", operatingSettings{Values: map[string]string{k: v}}) == nil {
			t.Error(k)
		}
	}
}

func TestOperatingHTTPPermissions(t *testing.T) {
	s, _, ctx := newMetricService(t)
	hs := &HttpService{}
	hs.Store(s)
	s.workspaceDirectory = nil
	patch := func(scope, values string, setup bool) int {
		path := routeOperating
		if setup {
			path = setupOperating
		}
		r := httptest.NewRequest("PATCH", path, strings.NewReader(`{"scope":"`+scope+`","revision":0,"values":`+values+`}`))
		w := httptest.NewRecorder()
		hs.operatingHTTP(nil, setup).ServeHTTP(w, r.WithContext(ctx))
		return w.Code
	}
	if got := patch("personal", `{"zone":"UTC"}`, false); got != 200 {
		t.Fatalf("personal: %d", got)
	}
	if got := patch("personal", `{"zone":"UTC"}`, false); got != 409 {
		t.Fatal(got)
	}
	if got := patch("personal", `{"currency_target":"USD"}`, false); got != 400 {
		t.Fatal(got)
	}
	if got := patch("account", `{}`, false); got != 403 {
		t.Fatal(got)
	}
	if got := patch("installation", `{}`, true); got != 403 {
		t.Fatal(got)
	}
	ctx = context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 1, MembershipID: 1, Role: "admin"})
	if got := patch("account", `{"currency_target":"EUR"}`, false); got != 200 {
		t.Fatal(got)
	}
	if got := patch("installation", `{}`, true); got != 403 {
		t.Fatalf("account admin changed installation defaults: %d", got)
	}
	ctx = contextWithUserRole(approvalUserCtx("admin"), "admin")
	if got := patch("installation", `{"week_start":"Saturday"}`, true); got != 200 {
		t.Fatalf("setup admin edit: %d", got)
	}
	ctx = withAgentCaller(ctx)
	if got := patch("installation", `{}`, true); got != 403 {
		t.Fatalf("agent edited settings: %d", got)
	}
}

func TestOperatingMeasureBinding(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m := measureBinding{Database: "app", Schema: "main", Table: "subscriptions", Column: "mrr_cents", Currency: "CAD", Scale: 2, Unit: "cents"}
	l := operatingLayer{operatingSettings: operatingSettings{Measures: []measureBinding{m}}}
	if err := s.validateOperating(ctx, "installation", l.operatingSettings); err != nil {
		t.Fatal(err)
	}
	if err := s.saveOperating(ctx, "installation", l); err != nil {
		t.Fatal(err)
	}
	if err := s.validateOperating(ctx, "account", l.operatingSettings); err == nil {
		t.Fatal("account declared source semantics")
	}
	d, err := s.bindMetric(ctx, metricDefinition{Name: "MRR", Operation: "sum", Table: "subscriptions", Column: "mrr_cents"})
	if err != nil || d.display("9007199254740993", "") != "CAD 90,071,992,547,409.93" {
		t.Fatal(d, err)
	}
	hidden := m
	hidden.Table = "accounts"
	if !s.visibleMeasure(ctx, hidden) || s.visibleMeasure(contextWithUserRole(ctx, "limited"), hidden) {
		t.Fatal("source bindings must follow table visibility")
	}
	comparison, err := s.compareReview(ctx, humanReview{Question: "Compare the sum of mrr_cents for each option", Options: []string{"Only active subscriptions", "Active and past_due subscriptions"}})
	if err != nil || !strings.Contains(comparison, "1980000 (CAD 19,800.00)") {
		t.Fatalf("lost verified currency in review: %s %v", comparison, err)
	}
	rt := &serviceAgentRuntime{service: s}
	out, err := rt.QueryCatalog(ctx, map[string]any{"id": "table:app:main.subscriptions"})
	if err != nil || !strings.Contains(mustMarshalString(out), "CAD") {
		t.Fatalf("catalog missing binding %v", err)
	}
	if err := s.saveOperating(ctx, "installation", operatingLayer{Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.bindMetric(ctx, d); err == nil {
		t.Fatal("accepted obsolete measure")
	}
	old, err := s.operatingLayer(ctx, "installation", 1)
	if err != nil || len(old.Measures) != 1 {
		t.Fatal("missing pinned binding", err)
	}
}

func TestOperatingMixedMoney(t *testing.T) {
	db, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) { c.Core.Threads.Enabled = true; c.Memory.Enabled = true })
	_, err := db.Exec(`CREATE TABLE payments (id INTEGER PRIMARY KEY, amount_cents INTEGER, currency TEXT); INSERT INTO payments VALUES (1,12345,'USD'),(2,100,'CAD');`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	s.setMetadataDB("")
	ctx := approvalUserCtx("alice")
	fixed := measureBinding{Database: "app", Schema: "main", Table: "payments", Column: "amount_cents", Unit: "cents", Scale: 2, Currency: "USD"}
	if s.visibleMeasure(ctx, fixed) {
		t.Fatal("fixed declaration overrode the row currency")
	}
	for _, x := range []struct {
		query   string
		allowed bool
	}{
		{`{payments{sum_amount_cents}}`, false},
		{`{payments{total:sum(column:amount_cents)}}`, false},
		{`{payments{currency sum_amount_cents}}`, true},
		{`{payments(where:{currency:{eq:"CAD"}}){sum_amount_cents}}`, true},
		{`{payments(where:{or:[{currency:{eq:"CAD"}},{currency:{eq:"USD"}}]}){sum_amount_cents}}`, false},
	} {
		result, e := s.gj().GraphQL(core.WithMeasureDimensions(ctx, nil, false), x.query, nil, nil)
		if ok := e == nil && len(result.Errors) == 0; ok != x.allowed {
			t.Errorf("%s %v %v", x.query, e, result.Errors)
		}
	}
	if _, err := s.runWatchMetricQuery(ctx, `{payments{currency sum_amount_cents}}`, "", time.Now(), time.UTC, true); err == nil {
		t.Error("scalar watch accepted a currency group")
	}
	d, err := s.bindMetric(ctx, metricDefinition{Name: "Sales", Table: "payments", Column: "amount_cents", Operation: "sum"})
	if err != nil {
		t.Fatal(err)
	}
	call := func() gjagent.Response {
		return s.executeSelectedMetric(ctx, gjagent.Request{}, metricRevision{Rule: d}, metricOrigin{})
	}
	if r := call(); r.Status == "answered" {
		t.Fatal("mixed metric", r.Answer)
	}
	if _, err := db.Exec("UPDATE payments SET currency='USD'"); err != nil {
		t.Fatal(err)
	}
	if r := call(); !strings.Contains(r.Answer, "USD 124.45") {
		t.Fatal(r.Answer, d)
	}
}

// Directory-free consoles receive verified claims from the session cookie.
// Resolve the account and role even when the middleware has no membership to bind.
func TestOperatingConsoleSessionClaims(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Auth.Type = "jwt"
		c.Auth.JWT.Secret = consoleTestSecret
		c.Core.Identity.RoleClaims = []string{"roles"}
		c.Core.Identity.NamespaceClaim = "tenant"
	})
	s.workspaceDirectory = nil
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	request := func(account, role, path, body string, want int) operatingView {
		t.Helper()
		token, _, err := s.mintDemoSession(DemoSignIn{UserID: "operator", AccountID: account, Role: role})
		if err != nil {
			t.Fatal(err)
		}
		method := "GET"
		if body != "" {
			method = "PATCH"
		}
		r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: consoleSessionCookie, Value: token})
		r.Header.Set("Origin", "http://console.test")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		hs.operatingHTTP(withConsoleSession(ah), path == setupOperating).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s %s %d: %s", account, role, path, w.Code, w.Body.String())
		}
		var result operatingView
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	request("a", "admin", setupOperating, "", 200)
	request("a", "user", setupOperating, "", 403)
	const edit = `{"scope":"account","revision":0,"values":{"zone":"Asia/Tokyo"}}`
	request("a", "user", routeOperating, edit, 403)
	request("a", "admin", routeOperating, edit, 200)
	request("a", "user", routeOperating, `{"scope":"personal","revision":0,"values":{"zone":"America/Los_Angeles"}}`, 200)
	const org = `{"scope":"organization","revision":0,"values":{"industry":"Design"},"sections":{"teams":[{"name":"Studio","description":"Research"}]}}`
	request("a", "user", routeOperating, org, 403)
	request("a", "admin", setupOperating, org, 403)
	request("a", "admin", routeOperating, org, 200)
	request("a", "admin", routeOperating, org, 409)
	setup := request("a", "admin", setupOperating, "", 200)
	if setup.Layers["organization"].Revision != 0 || setup.Effective["organization"] != nil || setup.OrganizationFields != nil {
		t.Fatalf("setup exposed organization: %+v", setup)
	}
	a := request("a", "user", routeOperating, "", 200)
	b := request("b", "user", routeOperating, "", 200)
	orgA := a.Layers["organization"]
	if orgA.Revision != 1 || orgA.Values["industry"] != "Design" || len(orgA.Sections["teams"]) != 1 || b.Effective["organization"] != nil || b.Layers["organization"].Revision != 0 {
		t.Fatalf("bad organization scopes %+v %+v", a, b)
	}
	if a.Layers["account"].Values["zone"] != "Asia/Tokyo" || a.Layers["personal"].Values["zone"] != "America/Los_Angeles" || b.Layers["account"].Revision != 0 || b.Layers["personal"].Revision != 0 {
		t.Fatalf("unexpected layers %v %v", a.Layers, b.Layers)
	}
}

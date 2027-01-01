package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
)

func revenueFixture(t *testing.T, table string, extra ...string) (*graphjinService, *sql.DB, context.Context, standingMapping) {
	t.Helper()
	s, db, _ := newMetricFixture(t, func(c *Config) {
		workMetricConfig(c)
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
		c.storeSealKey = "test"
	}, fmt.Sprintf(`CREATE TABLE %s(id INTEGER PRIMARY KEY,customer_id INTEGER,due_date DATE,balance_cents INTEGER,currency TEXT,status TEXT);
 INSERT INTO %s VALUES(1,10,'2026-05-08',10000,'EUR','open'),(2,11,'2026-05-09',10000,'USD','open');
 CREATE TABLE balances(id INTEGER PRIMARY KEY,invoice_id INTEGER,currency TEXT,status TEXT,amount_cents INTEGER);
 CREATE TABLE customer_checks(id INTEGER PRIMARY KEY,customer_id INTEGER,dispute TEXT,support TEXT);
 INSERT INTO customer_checks VALUES(3,10,'clear','clear'),(4,11,'clear','clear');
 CREATE TABLE quotes(id INTEGER PRIMARY KEY,base TEXT,quote TEXT,rate NUMERIC,day DATE);
 INSERT INTO quotes VALUES (1,'EUR','USD',1.125,'2026-06-08'),(2,'EUR','USD',9,'2026-06-09'),(3,'EUR','USD',8,'2026-06-07');`, table, table)+strings.Join(extra, ""))
	customers := "app.customer_checks"
	if table == "receivables" {
		path := "file:" + t.TempDir() + "/crm.db"
		crm, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { crm.Close() })
		revenueSQL(t, crm, `CREATE TABLE risk(id INTEGER PRIMARY KEY,customer_id INTEGER,dispute TEXT,support TEXT);
 INSERT INTO risk VALUES(11,10,'open','clear'),(12,11,'clear','clear');`)
		s.conf().Core.Sources = append(s.conf().Core.Sources, core.SourceConfig{Name: "crm", Kind: "database", Type: "sqlite", Path: path, Access: core.SourceAccessConfig{Read: core.AccessModeAuthenticated}})
		if err = s.conf().Core.RenormalizeSources(); err != nil {
			t.Fatal(err)
		}
		s.setDBs(map[string]*sql.DB{"app": db, "crm": crm})
		startSQLiteWatchCore(t, s, db)
		s.setMetadataDB("")
		customers = "crm.risk"
	}
	store, kind, _, _ := s.artifactDB()
	st, err := initSQLAuthStore(t.Context(), store, kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	owner := scopedMetricMember(t, s, "billing", "org")
	a := blueprintBot(t, s, owner)
	actor := protocolActor{a.Profile, a.Skill}
	w, err := newWatchControlPlane(s).mutateRow(owner, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{"name": "Collections", "lifecycle": "ephemeral", "lease_expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "schedule": map[string]any{"cron": "*/5 * * * *", "timezone": "UTC"}, "enabled": true}})
	if err != nil {
		t.Fatal(err)
	}
	return s, db, owner, standingMapping{Billing: actor, Accounts: actor, Collections: actor, Invoices: "app." + table, Customers: customers, Payments: "app.balances", Rates: "app.quotes", Zone: "UTC", Currency: "USD", Days: 30, Percent: 5, Watch: stringMapValue(w, "id"), Mode: "draft"}
}

var billingDate = time.Date(2026, 6, 8, 15, 0, 0, 0, time.UTC)

func TestBlueprintRevenueRead(t *testing.T) {
	s, _, ctx, m := revenueFixture(t, "bills")
	r, err := s.measureRevenue(ctx, m, billingDate)
	if err != nil || r.Total != "212.50" || r.Overdue != "112.50" || len(r.Drafts) != 1 || r.Drafts[0].Invoice != "1" {
		t.Fatal(r, err)
	}
}

func revenueActivate(t *testing.T, s *graphjinService, owner context.Context, m standingMapping, now time.Time) standingView {
	t.Helper()
	cmd := blueprintCommand{Action: "preview", Revenue: &m}
	trial, err := s.revenueCommand(owner, cmd, now, time.Time{})
	if err != nil {
		t.Fatal("preview", err, s.standingAllowed(owner))
	}
	work, ok := standingWorkflowFor(revenueRelease)
	if !ok {
		t.Fatal("missing revenue workflow")
	}
	checkStandingRequirements(t, work, m, trial)
	cmd.Action = "activate"
	cmd.Review = trial.Review
	result, err := s.revenueCommand(owner, cmd, now, time.Time{})
	if err != nil {
		t.Fatal("activate", err)
	}
	return result
}

func revenueSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestBlueprintRevenueLifecycle(t *testing.T) {
	s, db, ctx, m := revenueFixture(t, "bills")
	options, err := s.revenueOptions(ctx)
	if err != nil || len(options["watches"].([]blueprintChoice)) != 1 {
		t.Fatal(options, err)
	}
	first := revenueActivate(t, s, ctx, m, billingDate)
	if first.Case == "" || first.Cases != 1 || first.State != "investigating" {
		t.Fatal(first)
	}
	next := first
	check := func() {
		t.Helper()
		var e error
		next, e = s.revenueCommand(ctx, blueprintCommand{Action: "check", Expected: next.Revision}, billingDate.Add(time.Hour), time.Time{})
		if e != nil {
			t.Fatal(e)
		}
	}
	check()
	if next.Case != first.Case {
		t.Fatal("reopened", next)
	}
	revenueSQL(t, db, "UPDATE quotes SET rate=0 WHERE id=1")
	if _, err := s.revenueCommand(ctx, blueprintCommand{Action: "check", Expected: next.Revision}, billingDate.Add(time.Hour), time.Time{}); err == nil {
		t.Fatal("accepted missing conversion")
	}
	unknown, revision, err := s.loadRevenue(ctx)
	next = unknown.view(revision, nil)
	if err != nil || next.State != "unknown" || next.Case != first.Case || next.Pending != 1 {
		t.Fatal(next, err)
	}
	revenueSQL(t, db, "UPDATE quotes SET rate=1.125 WHERE id=1")
	check()
	if _, err := s.revenueCommand(ctx, blueprintCommand{Action: "stop", Expected: first.Revision}, billingDate, time.Time{}); err == nil {
		t.Fatal("stale stop")
	}
	revenueSQL(t, db, "UPDATE customer_checks SET dispute='open' WHERE customer_id=10")
	check()
	if next.Reading.Blocked != 1 || len(next.Reading.Drafts) != 0 {
		t.Fatal(next.Reading)
	}
	revenueSQL(t, db, "UPDATE bills SET balance_cents=0,status='paid' WHERE id=1")
	check()
	if next.Pending != 1 || next.Case == "" || next.Verified != 0 {
		t.Fatal("payment without evidence", next)
	}
	revenueSQL(t, db, "INSERT INTO balances VALUES(1,1,'EUR','settled',10000)")
	check()
	if next.Case != "" || next.State != "monitoring" || next.Verified != 1 || next.Recovered != 1 {
		t.Fatal(next)
	}
	revenueSQL(t, db, "UPDATE bills SET due_date='2025-01-01' WHERE id=2")
	check()
	if next.Case == first.Case || next.Case == "" || next.Cases != 2 {
		t.Fatal(next)
	}
	if _, err := s.revenueCommand(ctx, blueprintCommand{Action: "stop", Expected: next.Revision}, time.Now(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	clock, err := s.revenueCommand(ctx, blueprintCommand{Action: "clock", Name: "UTC"}, time.Now(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	m.Watch = clock.Clock
	rebound := m
	rebound.Percent = 99
	if _, err := s.revenueCommand(ctx, blueprintCommand{Action: "preview", Revenue: &rebound}, billingDate.Add(2*time.Hour), time.Time{}); err == nil {
		t.Fatal("changed target during incident")
	}
	if restarted := revenueActivate(t, s, ctx, m, billingDate.Add(2*time.Hour)); restarted.Case != next.Case || restarted.Pending != 1 || restarted.Cases != 2 {
		t.Fatal(restarted)
	}

	other := scopedMetricMember(t, s, "someone", "org")
	if m, _, e := s.loadRevenue(other); e != nil || m.Active {
		t.Fatal("other owner", e)
	}
}

func TestBlueprintRevenueWatch(t *testing.T) { exerciseRevenueWatch(t) }

func exerciseRevenueWatch(t *testing.T) {
	t.Helper()
	s, db, ctx, m := revenueFixture(t, "receivables")
	m.Percent = 80
	now := time.Now().UTC()
	revenueSQL(t, db, "UPDATE receivables SET currency='USD',due_date=? WHERE id=2", now.Format(time.DateOnly))
	revenueSQL(t, db, "UPDATE receivables SET currency='USD',due_date='2000-01-01' WHERE id=1")
	v := revenueActivate(t, s, ctx, m, now.Add(-time.Minute))
	if v.Case != "" || v.Reading.Blocked != 1 {
		t.Fatal(v)
	}
	revenueSQL(t, db, "UPDATE receivables SET due_date='2000-01-01' WHERE id=2")
	store, kind, _, _ := s.artifactDB()
	st, err := initSQLAuthStore(t.Context(), store, kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	row, err := s.internalWatchStoreRow(ctx, m.Watch)
	if err != nil {
		t.Fatal(err)
	}
	def := watchScheduleDefinition(s, row)
	schedule, _ := parseWatchSchedule("*/5 * * * *", "UTC")
	due := now.Truncate(5 * time.Minute)
	inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, now, nil, nil)
	if !inserted || err != nil {
		t.Fatal(err)
	}
	eventID, _ := watchScheduleEventID(def.ID, due)
	event, err := s.internalWatchEventStoreRow(ctx, eventID)
	if err != nil || event == nil {
		t.Fatal(err)
	}
	if err := s.processWatchDeliveryRow(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	state, rev, err := s.loadRevenue(ctx)
	if err != nil || state.Cases != 1 || state.Case == "" {
		bg := s.watchOwnerContext(t.Context(), def)
		pin, e := s.revenuePin(bg, m)
		t.Fatal("wake", state.Cases, err, pin == state.Pin, e, s.runStandingWatches(t.Context(), row, watchDeliveryEventFromRow(event)))
	}
	if err := s.runStandingWatches(t.Context(), row, watchDeliveryEventFromRow(event)); err != nil {
		t.Fatal(err)
	}
	if again, r, _ := s.loadRevenue(ctx); again.Case != state.Case || rev != r {
		t.Fatal("duplicate event")
	}
}

func TestBlueprintRevenueDelivery(t *testing.T) {
	t.Run("new", func(t *testing.T) { testRevenueDelivery(t, false, false) })
	t.Run("recover reservation", func(t *testing.T) { testRevenueDelivery(t, true, false) })
	t.Run("shared Blueprint", func(t *testing.T) { testRevenueDelivery(t, false, true) })
}

func testRevenueDelivery(t *testing.T, interrupted, shared bool) {
	s, db, ctx, m := revenueFixture(t, "bills")
	workflow, _ := standingWorkflowFor(revenueRelease)
	ctx, connector, calls := standingApprovalFixture(t, s, ctx, workflow)
	directory := s.workspaceDirectory
	m.Mode, m.Limit, m.Connector = "approval", 1, connector
	revenueSQL(t, db, "UPDATE bills SET currency='USD',due_date='2000-01-01'")
	options, err := s.revenueOptions(ctx)
	if err != nil || len(options["connectors"].([]blueprintChoice)) != 1 {
		t.Fatal("missing billing connector", err)
	}
	var act standingView
	if shared {
		publisher := scopedMetricMember(t, s, "publisher", "org")
		pub := publisher.Value(workspaceContextKey{}).(workspaceMembership)
		grant, err := directory.grant(publisher, pub.owner(), pub.account())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := directory.setMember(t.Context(), pub.ID, grant.principal.id, "admin", 0); err != nil {
			t.Fatal(err)
		}
		publisher = scopedMetricMember(t, s, "publisher", "org")
		ctx = scopedMetricMember(t, s, "billing", "org")
		drafts := standingRevenueMapping(t, s, publisher, m, "0 8 * * *", "UTC")
		drafts.Mode, drafts.Limit, drafts.Connector = "draft", 0, ""
		now := time.Now().UTC()
		revenueActivate(t, s, publisher, drafts, now)
		offer := standingRevenueRelease(t, s, publisher, drafts, blueprintAudience{AccountWide: true})
		cmd := blueprintCommand{Action: "preview", Revenue: &m, TeamShare: &blueprintTeamAction{ID: offer.ID, Version: offer.Version}}
		trial, err := s.revenueCommand(ctx, cmd, now, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		cmd.Action, cmd.Review = "activate", trial.Review
		act, err = s.revenueCommand(ctx, cmd, now, time.Time{})
		if err != nil || act.Blueprint == nil || act.Blueprint.Origin == nil || *act.Blueprint.Origin != offer || *calls != 0 {
			t.Fatal(act, err, calls)
		}
	} else {
		act = revenueActivate(t, s, ctx, m, time.Now().UTC())
	}
	if interrupted {
		// Simulate stopping between the allowance reservation and Inbox insert.
		mon, rev, err := s.loadRevenue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		id := connectorApprovalPrefix + taskRandomHex()
		mon.Requests["1"] = standingRequest{ID: id, Evidence: act.Reading.Evidence}
		mon.Used = 1
		mon.Outcomes[0].Requests = 1
		if err := s.saveRevenue(ctx, mon, rev); err != nil {
			t.Fatal(err)
		}
		act, err = s.revenueCommand(ctx, blueprintCommand{Action: "check", Expected: mon.view(rev+1, nil).Revision}, time.Now().UTC(), time.Time{})
		if err != nil || act.Reading.Drafts[0].Status != "reserved" || act.Used != 1 {
			t.Fatal(err, act)
		}
	}
	cmd := blueprintCommand{Action: "request", Expected: act.Revision, Review: act.Review, Name: "1"}
	proposed, err := s.revenueCommand(ctx, cmd, time.Now().UTC(), time.Time{})
	if err != nil || proposed.Used != 1 || proposed.Outcomes[0].Requests != 1 || *calls != 0 {
		t.Fatal(err, proposed, calls)
	}
	cmd.Expected, cmd.Review, cmd.Name = proposed.Revision, proposed.Review, "2"
	if _, err := s.revenueCommand(ctx, cmd, time.Now().UTC(), time.Time{}); err == nil {
		t.Fatal("exceeded allowance")
	}
	id := proposed.Reading.Drafts[0].Approval
	row, err := s.approvalRow(ctx, id)
	if err != nil || row == nil {
		t.Fatal(err, id)
	}
	if interrupted {
		// Retiring a private definition cannot invalidate or migrate an
		// unrelated pending send, even when both use this owner's bot.
		testPendingRelease(t, s, ctx)
		pending, e := s.approvalRow(ctx, id)
		if e != nil || documentHash(row) != documentHash(pending) {
			t.Fatal("approval changed", e)
		}
	}
	decide := func() (map[string]any, error) {
		return s.decideApproval(ctx, id, "approve", stringMapValue(row, "hash"))
	}
	revenueSQL(t, db, "UPDATE customer_checks SET support='open'")
	if _, err := decide(); err == nil || *calls != 0 {
		t.Fatal("stale send", err, calls)
	}
	revenueSQL(t, db, "UPDATE customer_checks SET support='clear'")
	result, err := decide()
	if err != nil || result["status"] != approvalStatusExecuted || *calls != 1 {
		t.Fatal(result, err, calls)
	}
	if _, err := decide(); err == nil || *calls != 1 {
		t.Fatal("duplicate send")
	}
	mon, _, _ := s.loadRevenue(ctx)
	if mon.Case == "" || mon.Verified != 0 {
		t.Fatal("delivery credited as payment")
	}
}

func standingApprovalFixture(t *testing.T, s *graphjinService, ctx context.Context, workflow standingWorkflow) (context.Context, string, *int) {
	t.Helper()
	s.conf().Core.System.Capabilities = map[string]bool{featurecap.KeyConnectorWrite: true}
	old := connectorHTTP
	t.Cleanup(func() { connectorHTTP = old })
	calls := 0
	connectorHTTP = &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		if r.URL.Host != "billing.example" || json.NewDecoder(r.Body).Decode(&req) != nil {
			return nil, errConnector
		}
		result := ""
		switch req["method"] {
		case "server/discover":
			return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"error":{"code":-32601,"message":"unknown"}}`, req["id"])), nil
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"local","version":"1"}}`
		case "notifications/initialized":
			return extensionResponse(r, ""), nil
		case "tools/list":
			result = fmt.Sprintf(`{"tools":[{"name":%q,"description":"Send a request","inputSchema":{"type":"object","properties":{%q:{"type":"string"},"message":{"type":"string"}}},"annotations":{"readOnlyHint":false}}]}`, workflow.Tool, workflow.RecordField)
		case "tools/call":
			calls++
			params := mapFromAny(req["params"])
			if params["name"] != workflow.Tool || mapFromAny(params["arguments"])[workflow.RecordField] != "1" {
				t.Error("wrong tool", params)
			}
			result = `{"content":[{"type":"text","text":"sent"}]}`
		default:
			return nil, errConnector
		}
		return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":%s}`, req["id"], result)), nil
	})}
	send := func(c context.Context, cmd extensionCommand, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.serveExtensions(c, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(mustMarshalString(cmd))), connectorHTTP)
		if w.Code != want {
			t.Fatal(cmd.Action, w.Code, w.Body)
		}
	}
	member := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	directory := s.workspaceDirectory
	grant, e := directory.grant(ctx, member.owner(), member.account())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = directory.setMember(ctx, member.ID, grant.principal.id, "admin", 0); e != nil {
		t.Fatal(e)
	}
	grant, e = directory.grant(ctx, member.owner(), member.account())
	if e != nil {
		t.Fatal(e)
	}
	ctx = s.workspaceContext(ctx, grant.principal, grant.member)
	send(ctx, extensionCommand{Action: "create", Scope: "account", AccessRevision: workspaceScope(ctx).version, extensionDefinition: extensionDefinition{Kind: "mcp", Name: "Billing", Auth: "none", URL: "https://billing.example/mcp", Target: "all", WriteMode: "approval"}}, 201)
	st, _ := s.extensionStore(ctx)
	current := func() extensionView {
		rows, err := st.definitions(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatal(err, rows)
		}
		v := rows[0]
		if _, err := st.grant(ctx, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := current()
	send(ctx, extensionCommand{Action: "connect", ID: v.ID, Version: v.Version}, 204)
	send(ctx, extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: current().Revision, Tools: []string{workflow.Tool}}, 204)
	return ctx, v.ID, &calls
}

func TestBlueprintRevenueEvidence(t *testing.T) {
	s, db, ctx, m := revenueFixture(t, "bills")
	created, e := s.revenueCommand(ctx, blueprintCommand{Action: "clock", Name: "America/Los_Angeles"}, time.Now().UTC(), time.Time{})
	if e != nil || created.Clock == "" {
		t.Fatal("clock", created, e)
	}
	watch, e := s.internalWatchStoreRow(ctx, created.Clock)
	if e != nil || !permissionClock(watch) {
		t.Fatal("clock never fires", e)
	}
	m.Zone = "America/Los_Angeles"
	before := time.Date(2026, 6, 8, 6, 59, 59, 0, time.UTC)
	read := func(at time.Time) standingReading {
		t.Helper()
		r, err := s.measureRevenue(ctx, m, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := read(before); r.Day != "2026-06-07" || r.Total != "900.00" || r.Breach {
		t.Fatal("local boundary", r)
	}
	if r := read(before.Add(time.Second)); r.Day != "2026-06-08" || r.Total != "212.50" || !r.Breach {
		t.Fatal("local day", r)
	}
	cmd := blueprintCommand{Action: "preview", Revenue: &m}
	view, err := s.revenueCommand(ctx, cmd, billingDate, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Action, cmd.Review = "activate", view.Review
	revenueSQL(t, db, "UPDATE bills SET balance_cents=9000 WHERE id=1; UPDATE quotes SET rate=1.25 WHERE id=1")
	if r := read(billingDate); r.Total != "212.50" {
		t.Fatal(r)
	}
	if _, err = s.revenueCommand(ctx, cmd, billingDate, time.Time{}); err == nil {
		t.Fatal("stale quote with identical totals")
	}
	invalid := func(q string) {
		t.Helper()
		revenueSQL(t, db, q)
		if _, err := s.measureRevenue(ctx, m, billingDate); err == nil {
			t.Fatal(q)
		}
	}
	invalid("INSERT INTO quotes VALUES(4,'EUR','USD',1.25,'2026-06-08')")
	invalid("DELETE FROM quotes WHERE id=4;UPDATE quotes SET rate=0 WHERE id=1")
	invalid("DELETE FROM quotes WHERE id=1")
	invalid("UPDATE bills SET currency='USD'; INSERT INTO customer_checks VALUES(12,10,'clear','clear')")
	revenueSQL(t, db, "DELETE FROM customer_checks WHERE customer_id=10")
	if r := read(billingDate); r.Blocked != 1 || len(r.Drafts) > 0 {
		t.Fatal("ambiguous join", r)
	}
	revenueSQL(t, db, "DELETE FROM bills")
	if r := read(billingDate); r.Percent != "" || r.Breach {
		t.Fatal("empty population", r)
	}
	invalid(`WITH RECURSIVE ids(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM ids WHERE x<501)
 INSERT INTO bills SELECT x,10,'2026-05-08',10000,'USD','open' FROM ids`)
}

func TestBlueprintRevenueAllowance(t *testing.T) {
	m := standingMonitor{Used: 1, BudgetDay: "2026-06-08"}
	if m.observe(standingReading{Day: "2026-06-08"}, billingDate) != nil || m.Used != 1 {
		t.Fatal("reset within day")
	}
	if m.observe(standingReading{Day: "2026-06-09"}, billingDate.Add(24*time.Hour)) != nil || m.Used != 0 {
		t.Fatal("no renewal")
	}
	if m.observe(standingReading{Day: "2026-06-08"}, billingDate) == nil {
		t.Fatal("backdated allowance")
	}
}
func TestBlueprintRevenuePaymentReversal(t *testing.T) {
	s, db, ctx, m := revenueFixture(t, "bills")
	revenueSQL(t, db, "UPDATE bills SET due_date='2025-01-01' WHERE id=2")
	view := revenueActivate(t, s, ctx, m, billingDate)
	first := view.Case
	check := func(q string, pending, verified int) {
		t.Helper()
		revenueSQL(t, db, q)
		var err error
		view, err = s.revenueCommand(ctx, blueprintCommand{Action: "check", Expected: view.Revision}, billingDate, time.Time{})
		if err != nil || view.Pending != pending || view.Verified != verified || pending > 0 && view.Case != first {
			t.Fatal(view, err)
		}
	}
	check("UPDATE bills SET status='paid',balance_cents=0 WHERE id=1; INSERT INTO balances VALUES(1,1,'EUR','settled',10000)", 1, 1)
	check("UPDATE balances SET status='reversed'; UPDATE bills SET status='paid',balance_cents=0 WHERE id=2; INSERT INTO balances VALUES(2,2,'USD','settled',10000); INSERT INTO bills VALUES(3,12,'2026-06-08',10000,'USD','open')", 1, 1)
	check("UPDATE balances SET status='settled' WHERE id=1", 0, 2)
	if view.Case != "" || view.Recovered != 1 {
		t.Fatal(view)
	}
}

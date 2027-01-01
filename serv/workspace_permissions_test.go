package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func permissionMember(m workspaceMembership) permissionActor {
	return permissionActor{workspaceAdministration: workspaceAdministration{account: m.ID, membership: m.MembershipID}}
}

func applyPermission(t *testing.T, s *graphjinService, ctx context.Context, a permissionActor, c permissionCommand) permissionView {
	t.Helper()
	c.Request = taskRandomHex()
	preview, err := s.changePermission(ctx, a, c, true)
	if err != nil {
		t.Fatalf("%s preview: %v", c.Action, err)
	}
	c.Review = preview.Review
	result, err := s.changePermission(ctx, a, c, false)
	if err != nil {
		t.Fatalf("%s commit: %v", c.Action, err)
	}
	again, err := s.changePermission(ctx, a, c, false)
	if err != nil || !again.Duplicate || again.Grant.ID != result.Grant.ID {
		t.Fatalf("%s retry: %+v %v", c.Action, again, err)
	}
	return result.Grant
}

func TestPermissionRecordScopeAndLastUse(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	ctx := f.scope(t.Context(), f.ops)
	a := permissionMember(f.ops)
	scope := recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}
	c := permissionCommand{Action: "delegate", Name: "Track ticket", Request: taskRandomHex(), Limit: 1, Expires: time.Now().Add(time.Hour).Unix(), Scope: &scope}
	for _, invalid := range []recordScope{
		{Source: "ops", Table: "tickets", Record: "43", Fields: []string{"status"}},
		{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"private_note"}},
		{Source: "ops", Table: "tickets", Record: "44", Fields: []string{"status"}},
	} {
		draft := c
		draft.Scope = &invalid
		if _, err := s.changePermission(ctx, a, draft, true); err == nil {
			t.Fatal("invalid record accepted")
		}
	}
	preview, err := s.changePermission(ctx, a, c, true)
	if err != nil {
		t.Fatal(err)
	}
	c.Review = preview.Review
	c.Limit = 3
	if _, err := s.changePermission(ctx, a, c, false); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatal(err)
	}
	c.Limit = 1
	c.Review = ""
	p := applyPermission(t, s, ctx, a, c)
	use := permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}
	if _, err := s.usePermission(f.scope(t.Context(), f.finance), permissionMember(f.finance), use); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("other account: %v", err)
	}
	type outcome struct {
		result permissionResult
		err    error
		u      permissionUse
	}
	results := make(chan outcome, 8)
	for range 8 {
		go func() {
			u := use
			u.Request = taskRandomHex()
			r, e := s.usePermission(ctx, a, u)
			results <- outcome{r, e, u}
		}()
	}
	successes := 0
	for range 8 {
		got := <-results
		if got.err != nil {
			if !errors.Is(got.err, errPermissionEnded) {
				t.Error(got.err)
			}
			continue
		}
		if len(got.result.Data) != 1 || got.result.Data["status"] != "open" || got.result.Grant.State != "exhausted" {
			t.Fatalf("result %+v", got.result)
		}
		successes++
		again, err := s.usePermission(ctx, a, got.u)
		if err != nil || !again.Duplicate || again.Data != nil {
			t.Fatalf("duplicate: %+v %v", again, err)
		}
	}
	if successes != 1 {
		t.Fatalf("%d successful uses", successes)
	}
	p = applyPermission(t, s, ctx, a, permissionCommand{Action: "delegate", Name: "Renew me", Limit: 3, Expires: c.Expires, Scope: &scope})
	use = permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}
	opened, err := s.usePermission(ctx, a, use)
	if err != nil {
		t.Fatal(err)
	}
	p = applyPermission(t, s, ctx, a, permissionCommand{Action: "renew", ID: p.ID, Revision: opened.Grant.Revision, Expires: c.Expires + 3600})
	if p.Used != 1 || p.Limit != 3 || p.Authority == use.Authority {
		t.Fatal(p)
	}
	use.Request = taskRandomHex()
	if _, err := s.usePermission(ctx, a, use); !errors.Is(err, errPermissionEnded) {
		t.Fatal("stale revision", err)
	}
	applyPermission(t, s, ctx, a, permissionCommand{Action: "revoke", ID: p.ID, Revision: p.Revision})
	use.Authority = p.Authority
	if _, err := s.usePermission(ctx, a, use); !errors.Is(err, errPermissionEnded) {
		t.Fatal("revoked", err)
	}
}

func TestPermissionTemporaryReport(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	ctx := t.Context()
	policy, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Assignments = map[string]string{}
	if _, err = d.savePolicy(ctx, f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	members, err := d.members(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	admin := permissionActor{workspaceAdministration: workspaceAdministration{installation: true, account: f.ops.ID}, manage: true}
	for _, m := range members {
		if m.Role == "admin" {
			admin.membership, _ = positiveWorkspaceID(m.ID)
			admin.user = m.UserID
		}
	}
	a := permissionMember(f.ops)
	ctx = f.scope(ctx, f.ops)
	if core.SourceAccessAllowed(ctx, "ops", false) {
		t.Fatal("recipient already has source access")
	}
	scope := recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}
	def := permissionCommand{Action: "define", Name: "Daily status", Role: "user", MaxHours: 24, Scope: &scope, Request: taskRandomHex()}
	manager := admin
	manager.installation = false
	if _, err = s.changePermission(ctx, manager, def, true); err == nil {
		t.Fatal("account admin created a definition")
	}
	hidden := def
	hidden.Scope = &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"private_note"}}
	if _, err = s.changePermission(ctx, admin, hidden, true); err == nil {
		t.Fatal("accepted a hidden report field")
	}
	report := applyPermission(t, s, ctx, admin, def)
	issue := permissionCommand{Action: "issue", Report: report.ID, Recipient: f.ops.owner(), Limit: 4, Expires: time.Now().Add(time.Hour).Unix(), Request: taskRandomHex()}
	invalid := issue

	invalid.Recipient = (workspaceMembership{MembershipID: admin.membership}).owner()
	if _, err = s.changePermission(ctx, manager, invalid, true); !errors.Is(err, errPermissionSelf) {
		t.Fatal("self issue", err)
	}
	invalid = issue
	invalid.Expires += 86400
	if _, err = s.changePermission(ctx, manager, invalid, true); err == nil {
		t.Fatal("longer than definition")
	}
	p := applyPermission(t, s, ctx, manager, issue)
	use := permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}
	opened, err := s.usePermission(ctx, a, use)
	if err != nil || len(opened.Data) != 1 || opened.Data["status"] != "open" {
		t.Fatalf("temporary report: %+v %v", opened, err)
	}
	if opened.Grant.Scope.Table != "" || opened.Grant.Role != "" || core.SourceAccessAllowed(ctx, "ops", false) {
		t.Fatal("report authority escaped")
	}
	if _, err = s.gj().GetTableSchemaFor(ctx, "ops", "tickets"); err == nil {
		t.Fatal("report changed discovery")
	}
	request := applyPermission(t, s, ctx, manager, permissionCommand{Action: "review", ID: p.ID, Revision: opened.Grant.Revision, Decision: &permissionDecision{Choice: "ask", Reason: "Admin only"}})
	stored, err := d.permission(ctx, d.db, a.account, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	v := s.viewPermission(ctx, a, stored, stored.Config, time.Now())
	if !v.Requested || v.Decision != nil {
		t.Fatal("missing request or private reason exposed")
	}
	reply := applyPermission(t, s, ctx, a, permissionCommand{Action: "respond", ID: p.ID, Revision: request.Revision, Decision: &permissionDecision{Choice: "finished"}})
	if reply.Requested || reply.Decision != nil || reply.Authority != p.Authority || reply.State != "active" {
		t.Fatal(reply)
	}
	decision := applyPermission(t, s, ctx, manager, permissionCommand{Action: "review", ID: p.ID, Revision: reply.Revision, Decision: &permissionDecision{Choice: "prepare", Reason: "Check with Casey"}})
	if decision.Authority != p.Authority || decision.Decision == nil || decision.State != "active" || decision.Observation != "claimed" {
		t.Fatalf("review changed authority: %+v", decision)
	}
	applyPermission(t, s, ctx, admin, permissionCommand{Action: "revoke", ID: report.ID, Revision: report.Revision})
	use.Request = taskRandomHex()
	if _, err = s.usePermission(ctx, a, use); !errors.Is(err, errPermissionEnded) {
		t.Fatal("retired definition", err)
	}
}

func newPermissionOwner(t *testing.T) (*sql.DB, *graphjinService, context.Context, permissionActor) {
	t.Helper()
	db, s, _ := newApprovalService(t)
	d := &workspaceDirectory{db: db, dbType: "sqlite", schema: "_graphjin"}
	s.workspaceDirectory = d
	ctx := t.Context()
	if err := d.init(ctx); err != nil {
		t.Fatal(err)
	}
	user, err := d.register(ctx, workspacePrincipal{key: "casey"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.create(ctx, user, "Test")
	if err != nil {
		t.Fatal(err)
	}
	members, err := d.memberships(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	m := members[0]
	policy, err := d.currentPolicy(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels = []workspaceAccessLabel{{ID: "ops", Name: "Ops", Sources: map[string]bool{"app": true}, Role: "user"}}
	policy.LabelRoles = []string{"user"}
	policy.SourceCeiling = map[string]bool{"app": true}
	policy.Assignments[m.owner()] = "ops"
	if _, err = d.savePolicy(ctx, id, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = s.workspaceContext(ctx, user, m)
	return db, s, ctx, permissionMember(m)
}

func TestPermissionScheduledCheck(t *testing.T) { exercisePermissionSchedule(t) }

func exercisePermissionSchedule(t *testing.T) {
	t.Helper()
	db, s, ctx, a := newPermissionOwner(t)
	end := time.Now().UTC().Add((7*24 + 1) * time.Hour)
	save := func(enabled bool) map[string]any {
		t.Helper()
		w, err := newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
			"name": "Order clock", "lifecycle": "ephemeral", "lease_expires_at": end.Format(time.RFC3339),
			"schedule": map[string]any{"cron": "*/5 * * * *", "timezone": "UTC"}, "enabled": enabled,
		}})
		if err != nil {
			t.Fatal(err)
		}
		row, err := s.internalWatchStoreRow(ctx, stringMapValue(w, "id"))
		if err != nil || row == nil {
			t.Fatal(err)
		}
		return row
	}
	row := save(true)
	def := watchScheduleDefinition(s, row)
	draft := permissionCommand{Action: "delegate", Trigger: def.ID, Name: "Review order", Scope: &recordScope{Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}}, Expires: end.Add(-time.Hour).Unix(), Limit: 7}
	read := applyPermission(t, s, ctx, a, draft)
	if read.CanUse || read.Reading != "" || read.TriggerPin != "" {
		t.Fatal("exposed private state")
	}
	if _, err := s.usePermission(ctx, a, permissionUse{read.ID, read.Authority, taskRandomHex(), "open"}); err == nil {
		t.Fatal("manual use")
	}
	draft.Scope.From, draft.Scope.To = "open", "closed"
	update := applyPermission(t, s, ctx, a, draft)
	schedule, err := parseWatchSchedule("*/5 * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Truncate(5 * time.Minute)
	inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, time.Now().Add(2*time.Second), nil, nil)
	if err != nil || !inserted {
		t.Fatal("event", err)
	}
	eventID, _ := watchScheduleEventID(def.ID, due)
	event, err := s.internalWatchEventStoreRow(ctx, eventID)
	if err != nil || event == nil {
		t.Fatal("load event", err)
	}
	if err = s.processWatchDeliveryRow(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	check := func(id string) permission {
		t.Helper()
		p, err := s.workspaceDirectory.permission(ctx, s.workspaceDirectory.db, a.account, id)
		if err != nil || p.Used != 1 {
			t.Fatalf("check %s: %v uses, %v event %+v", id, p.Used, err, watchDeliveryEventFromRow(event))
		}
		return p
	}
	check(read.ID)
	if err = s.runPermissionTasks(t.Context(), row, watchDeliveryEventFromRow(event)); err != nil {
		t.Fatal(err)
	}
	check(read.ID)
	p := check(update.ID)
	tick := watchDeliveryEventFromRow(event)
	for i := 0; i < 7; i++ {
		tick.ID = taskRandomHex()
		if err := s.runPermissionTasks(t.Context(), row, tick); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := s.workspaceDirectory.permission(ctx, s.workspaceDirectory.db, a.account, read.ID)
	if err != nil || stored.Used != 7 || stored.state(time.Now()) != "exhausted" || stored.Expires != end.Add(-time.Hour).Unix() {
		t.Fatal("scheduled read allowance", stored.Used, err)
	}
	check(update.ID)
	approval, err := s.approvalRow(ctx, p.Proposal)
	if err != nil || approval == nil || orderStatus(t, db, 1) != "open" {
		t.Fatal("expected a held proposal", err)
	}
	save(false)
	save(true)
	if _, err = s.decideApproval(ctx, p.Proposal, "approve", stringMapValue(approval, "hash")); err == nil || orderStatus(t, db, 1) != "open" {
		t.Fatal("paused and resumed schedule revived proposal")
	}
}

func TestPermissionTransitionRequiresOwner(t *testing.T) { exercisePermissionTransition(t) }

func exercisePermissionTransition(t *testing.T) {
	t.Helper()
	db, s, ctx, a := newPermissionOwner(t)
	cfg := *s.conf()
	cfg.AccessUsageDays = 90
	s.setConf(&cfg)
	for _, revoke := range []bool{true, false} {
		p := applyPermission(t, s, ctx, a, permissionCommand{Action: "delegate", Name: "Close order", Scope: &recordScope{Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}, From: "open", To: "closed"}, Expires: time.Now().Add(time.Hour).Unix(), Limit: 1})
		result, err := s.usePermission(ctx, a, permissionUse{p.ID, p.Authority, taskRandomHex(), "propose"})
		if err != nil {
			t.Fatalf("proposal: %v", err)
		}
		if orderStatus(t, db, 1) != "open" {
			t.Fatal("executed before owner decision")
		}
		row, err := s.approvalRow(ctx, result.Grant.Proposal)
		if err != nil || row == nil {
			t.Fatalf("approval: %v", err)
		}
		if revoke {
			applyPermission(t, s, ctx, a, permissionCommand{Action: "revoke", ID: p.ID, Revision: result.Grant.Revision})
		} else {
			// An unrelated policy change should not strand a pending proposal
			// even if its one permitted claim has been spent.
			d := s.workspaceDirectory
			before, err := d.currentPolicy(ctx, a.account)
			if err != nil {
				t.Fatal(err)
			}
			before.Description = "New account description"
			if _, err = d.savePolicy(ctx, a.account, 0, before); err != nil {
				t.Fatal(err)
			}
			member := ctx.Value(workspaceContextKey{}).(workspaceMembership)
			ctx = s.scopeWorkspacePolicy(ctx, member, false)
		}
		decided, err := s.decideApproval(ctx, result.Grant.Proposal, "approve", stringMapValue(row, "hash"))
		if revoke {
			if err == nil || orderStatus(t, db, 1) != "open" {
				t.Fatal("revoked proposal applied")
			}
			continue
		}
		if err != nil || orderStatus(t, db, 1) != "closed" || orderStatus(t, db, 2) != "open" {
			t.Fatalf("decision: %v %#v", err, decided)
		}
		d := s.workspaceDirectory
		people, err := d.members(ctx, a.account)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := d.currentPolicy(ctx, a.account)
		if err != nil {
			t.Fatal(err)
		}
		var review workspaceStandingReview
		s.addStandingUsage(ctx, a.account, policy, people, &review)
		if len(review.Usage) != 1 || review.Usage[0].Write == "" {
			t.Fatalf("approved change omitted: %+v", review)
		}
		for _, action := range review.Usage[0].Activity {
			if action.Write != "" && (action.Actor != "Person" || action.Via != "approval") {
				t.Fatalf("incorrect attribution for a person's task: %+v", action)
			}
		}
		if _, err = s.decideApproval(ctx, result.Grant.Proposal, "approve", stringMapValue(row, "hash")); err == nil {
			t.Fatal("repeated decision")
		}
	}
}

func TestPermissionHTTP(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	handler := hs.permissionHTTP(ah)
	for _, path := range []string{routePermissions, routeManagePermissions, routePermissions + "/preview", routePermissions + "/use"} {
		mux.Handle(path, handler)
	}
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, workspaceAccessFixtureClaims()).SignedString([]byte(accountsTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	prefix := routeAccounts + "/" + f.ops.account()
	url := prefix + "/access/grants"
	call("GET", prefix+"/account-access/grants", "", 404)
	call("POST", url+"/use", `{"id":"bad","role":"admin"}`, 400)
	cmd := permissionCommand{Action: "delegate", Name: "Check 42", Request: taskRandomHex(), Limit: 2, Expires: time.Now().Add(time.Hour).Unix(), Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}}
	var res permissionResult
	if err := json.Unmarshal([]byte(call("POST", url+"/preview", mustMarshalString(cmd), 200)), &res); err != nil {
		t.Fatal(err)
	}
	cmd.Review = res.Review
	call("POST", url, mustMarshalString(cmd), 200)
	if !strings.Contains(call("GET", url, "", 200), "Check 42") {
		t.Fatal("grant missing")
	}
	call("POST", url+"/use", mustMarshalString(permissionUse{res.Grant.ID, res.Grant.Authority, taskRandomHex(), "open"}), 200)
}

func TestPermissionUsageEvidence(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	conf := *s.conf()
	conf.AccessUsageDays = parsedPermissionConfig(t, "access_usage_days: 0").AccessUsageDays
	s.setConf(&conf)
	ctx := f.scope(t.Context(), f.ops)
	if _, err := s.gj().GraphQL(ctx, `query { tickets(id:42){id status} }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	var disabled workspaceStandingReview
	s.addStandingUsage(ctx, f.ops.ID, workspacePolicy{}, nil, &disabled)
	if disabled.UsageCoverage != "disabled" || disabled.UsageDays != 0 {
		t.Fatal("opted-out review still active", disabled)
	}
	enabled := conf
	enabled.AccessUsageDays = parsedPermissionConfig(t, "").AccessUsageDays
	s.setConf(&enabled)
	ctx = f.scope(t.Context(), f.ops)
	read := func() workspaceStandingReview {
		policy, err := d.currentPolicy(ctx, f.ops.ID)
		if err != nil {
			t.Fatal(err)
		}
		members, err := d.members(ctx, f.ops.ID)
		if err != nil {
			t.Fatal(err)
		}
		var report workspaceStandingReview
		s.addStandingUsage(ctx, f.ops.ID, policy, members, &report)
		if report.UsageDays != 30 || report.UsageCoverage != "observed" || len(report.Usage) != 1 {
			t.Fatalf("report: %+v", report)
		}
		return report
	}
	run := func(query string) {
		t.Helper()
		result, err := s.gj().GraphQL(ctx, query, nil, nil)
		if err != nil || result == nil || len(result.Errors) > 0 {
			t.Fatal(result, err)
		}
	}
	if read().Usage[0].Read != "" {
		t.Fatal("observed a read while collection was disabled")
	}
	run(`query { tickets(id:42){id status} }`)
	run(`mutation { tickets(where:{id:{eq:999}},update:{status:"pending"}) {id} }`)
	first := read().Usage[0]
	if first.Read == "" || first.Write != "" {
		t.Fatalf("empty mutation counted or read missing: %+v", first)
	}
	run(`mutation { tickets(where:{id:{eq:42}},update:{status:"pending"}) {id} }`)
	if read().Usage[0].Write == "" {
		t.Fatal("no evidence for committed write")
	}

	if _, err := d.setMember(ctx, f.ops.ID, f.principal.id, "admin", 0); err != nil {
		t.Fatal(err)
	}
	if got := read().Usage[0]; got.Write == "" || got.Read == "" {
		t.Fatal("unrelated role edit erased history", got)
	}
	now := time.Now()
	p := permission{Starts: now.AddDate(0, 0, -12).Unix(), Expires: now.Add(time.Hour).Unix(), Limit: 10}
	if coverage, observation := permissionUsage(p, p.state(now), now, 90); coverage != "partial" || observation != "insufficient" {
		t.Fatal(coverage, observation)
	}
	p.Starts = now.Add(-90 * 24 * time.Hour).Unix()
	if coverage, observation := permissionUsage(p, p.state(now), now, 90); coverage != "complete" || observation != "unused" {
		t.Fatal(coverage, observation)
	}
	if p.state(time.Unix(p.Expires, 0)) != "expired" || p.state(time.Unix(p.Starts, 0)) != "active" {
		t.Fatal("boundary")
	}
}

func TestPermissionTeammateAndReenrollment(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	ctx := t.Context()
	policy, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	people, err := d.members(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	var owner string
	for _, person := range people {
		if person.Role == "admin" {
			owner = person.ID
		}
	}
	policy.Assignments[owner] = "support"
	if _, err = d.savePolicy(ctx, f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	issuer := s.runOwnerContext(ctx, owner, "user", f.ops.account(), "")
	m, ok := issuer.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok {
		t.Fatal("issuer missing")
	}
	draft := permissionCommand{Action: "delegate", Name: "Check 42", Recipient: f.ops.owner(), Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}, Limit: 4, Expires: time.Now().Add(time.Hour).Unix()}
	p := applyPermission(t, s, issuer, permissionMember(m), draft)
	stored, err := d.permission(ctx, d.db, f.ops.ID, p.ID)
	if err != nil || stored.RecipientRole != "user" || p.RecipientRole != "" {
		t.Fatal("recipient role should be bound privately", err)
	}
	u := permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}
	if _, err = s.usePermission(issuer, permissionMember(m), u); err == nil {
		t.Fatal("wrong recipient")
	}
	result, err := s.usePermission(f.scope(ctx, f.ops), permissionMember(f.ops), u)
	if err != nil || result.Data["status"] != "open" || result.Grant.CanEdit {
		t.Fatal(result, err)
	}
	draft.Request = taskRandomHex()
	preview, err := s.changePermission(issuer, permissionMember(m), draft, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"", "member"} {
		if ok, err := d.setMember(ctx, f.ops.ID, f.principal.id, role, 0); !ok || err != nil {
			t.Fatal(err)
		}
	}
	draft.Review = preview.Review
	if _, err = s.changePermission(issuer, permissionMember(m), draft, false); err == nil {
		t.Fatal("applied pre-removal draft")
	}
	ms, err := d.memberships(ctx, f.principal)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range ms {
		if member.ID == f.ops.ID {
			u.Request = taskRandomHex()
			if _, err = s.usePermission(f.scope(ctx, member), permissionMember(member), u); err == nil {
				t.Fatal("inherited old task")
			}
			return
		}
	}
	t.Fatal("missing new membership")
}

func TestPermissionReportFiltersAndIssuerLoss(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	ctx := t.Context()
	other, err := d.register(ctx, workspacePrincipal{key: "second-admin"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := d.setMember(ctx, f.ops.ID, other.id, "admin", 0); !ok || err != nil {
		t.Fatal(err)
	}
	members, err := d.memberships(ctx, other)
	if err != nil || len(members) != 1 {
		t.Fatal(err)
	}
	admin := permissionActor{workspaceAdministration: workspaceAdministration{account: f.ops.ID, installation: true, user: other.id, membership: members[0].MembershipID}, manage: true}
	manager := admin
	manager.installation = false
	author := s.workspaceContext(ctx, other, members[0])
	applicant := permissionMember(f.ops)
	makeReport := func(id string) permissionView {
		t.Helper()
		r := applyPermission(t, s, author, admin, permissionCommand{Action: "define", Name: "Ticket", Scope: &recordScope{Source: "ops", Table: "tickets", Record: id, Fields: []string{"status"}}, Role: "user", MaxHours: 3})
		return applyPermission(t, s, author, manager, permissionCommand{Action: "issue", Report: r.ID, Recipient: f.ops.owner(), Expires: time.Now().Add(time.Hour).Unix(), Limit: 4})
	}
	open := func(p permissionView) error {
		_, err := s.usePermission(f.scope(ctx, f.ops), applicant, permissionUse{p.ID, p.Authority, taskRandomHex(), "open"})
		return err
	}
	for _, id := range []string{"43", "44", "999"} {
		p := makeReport(id)
		if err = open(p); !errors.Is(err, errAccessResourceUnavailable) {
			t.Fatalf("record %s: %v", id, err)
		}
		stored, err := d.permission(ctx, d.db, f.ops.ID, p.ID)
		if err != nil || stored.Used != 0 {
			t.Fatal("failed read used allowance", err)
		}
	}
	p := makeReport("42")
	if err = open(p); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"member", "admin"} {
		if ok, err := d.setMember(ctx, f.ops.ID, other.id, role, 0); !ok || err != nil {
			t.Fatal(err)
		}
		if err = open(p); !errors.Is(err, errPermissionEnded) {
			t.Fatalf("issuer became %s: %v", role, err)
		}
	}
}

func TestPermissionUnexpectedTransitionRollsBack(t *testing.T) {
	db, s, ctx, a := newPermissionOwner(t)
	p := applyPermission(t, s, ctx, a, permissionCommand{Action: "delegate", Name: "Update order", Limit: 1, Expires: time.Now().Add(time.Hour).Unix(),
		Scope: &recordScope{Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}, From: "open", To: "closed"}})
	result, err := s.usePermission(ctx, a, permissionUse{p.ID, p.Authority, taskRandomHex(), "propose"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.approvalRow(ctx, result.Grant.Proposal)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	// A business rule introduced after preview rewrites the selected value.
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER rewrite_order AFTER UPDATE OF status ON orders WHEN NEW.status='closed'
	BEGIN UPDATE orders SET status='other' WHERE id=NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	decision, err := s.decideApproval(ctx, result.Grant.Proposal, "approve", stringMapValue(row, "hash"))
	if err == nil && stringMapValue(decision, "status") != "failed" {
		t.Fatalf("reported success: %v", decision)
	}
	if got := orderStatus(t, db, 1); got != "open" {
		t.Fatalf("unexpected effect persisted: %s", got)
	}
}

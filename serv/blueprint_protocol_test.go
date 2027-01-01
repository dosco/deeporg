package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

type protocolFixture struct {
	s                 *graphjinService
	db                *sql.DB
	ship, finance     context.Context
	request, response protocolInput
}

func newProtocolFixture(t *testing.T, live, linked bool, configure ...func(*Config)) *protocolFixture {
	t.Helper()
	extra, values := "", ""
	if linked {
		extra = ", dispatch_id INTEGER"
		values = ",7002"
	}
	s, db, _ := newMetricFixture(t, func(c *Config) {
		workMetricConfig(c)
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Access.Grants[0].Tables = append(c.Core.Sources[0].Access.Grants[0].Tables, core.SourceAccessGrantTable{Name: "invoices", Block: true}, core.SourceAccessGrantTable{Name: "dispatches"})
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		c.GoalPlanning.Actions = []GoalActionConfig{{Name: "holdSouth", GoalTableConfig: GoalTableConfig{Source: "app", Table: "dispatches"}, Require: map[string]any{"region": "south", "status": "queued"}, Set: map[string]any{"status": "held"}}}
		for _, fn := range configure {
			fn(c)
		}
		if live {
			liveReviewConfig(c)
		}
	}, `CREATE TABLE tickets(id INTEGER PRIMARY KEY, priority TEXT,status TEXT,dispatch_id INTEGER,region TEXT,queue TEXT); INSERT INTO tickets VALUES(41,'normal','open',7001,'west','support'); CREATE TABLE dispatches(id INTEGER PRIMARY KEY,region TEXT,status TEXT,packing TEXT);
 INSERT INTO dispatches VALUES(7001,'south','queued','packed'),(7002,'east','queued','pending');
 CREATE TABLE invoices(id INTEGER PRIMARY KEY,status TEXT,secret TEXT`+extra+`);
 INSERT INTO invoices VALUES(7001,'unpaid','sensitive'`+values+`),(8111,'paid','sensitive'`+values+`);`)
	member := func(name string) context.Context { return scopedMetricMember(t, s, name, "org") }
	member("stranger")
	ship, finance := member("shipping"), member("finance")
	id, _ := strconv.ParseInt(workAccountID(ship), 10, 64)
	p, err := s.workspaceDirectory.currentPolicy(ship, id)
	if err != nil {
		t.Fatal(err)
	}
	p.SourceCeiling = map[string]bool{"app": true}
	p.Teams = []workspaceTeam{{ID: "checks", Name: "Checks", Members: map[string]workspaceTeamRights{workspaceScope(finance).membership: {Review: true}}}}
	if _, err = s.workspaceDirectory.savePolicy(ship, id, 0, p); err != nil {
		t.Fatal(err)
	}
	ship, finance = member("shipping"), member("finance")
	actor := func(c context.Context) protocolActor {
		m := blueprintBot(t, s, c)
		return protocolActor{m.Profile, m.Skill}
	}
	r := protocolRequest{actor(ship), "app", "7001", "payment", "team:checks"}
	f := &protocolFixture{s: s, db: db, ship: ship, finance: finance, request: protocolInput{protocolRequest: r}, response: protocolInput{protocolRequest: protocolRequest{protocolActor: actor(finance), Subject: r.Subject}}}
	if !s.protocolsAllowed(ship) || s.protocolBinding(ship, "", r) == "" {
		row, err := s.permissionData(ship, permission{Scope: dispatchScope("app", "7001")})
		t.Fatal("binding", s.protocolsAllowed(ship), s.protocolOptions(ship), s.protocolAuthority(ship, "", r.protocolActor), row, err)
	}
	return f
}

func (f *protocolFixture) call(t *testing.T, ctx context.Context, action, proof string, in protocolInput) protocolResult {
	t.Helper()
	cmd := blueprintCommand{Protocol: &in, Action: action, Review: proof}
	w := httptest.NewRecorder()
	h := &HttpService{}
	h.Store(f.s)
	req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints?view=protocols", strings.NewReader(mustMarshalString(cmd))).WithContext(ctx)
	h.apiV1AgentProfiles("").ServeHTTP(w, req)
	var out protocolResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		_, err := f.s.coordinateBlueprint(ctx, "", action, proof, in)
		t.Fatal(action, w.Code, w.Body.String(), err)
	}
	return out
}
func (f *protocolFixture) ask(t *testing.T) {
	t.Helper()
	preview := f.call(t, f.ship, "prepare", "", f.request)
	q := f.call(t, f.ship, "ask", preview.Review, f.request)
	if q.Decision != "sent" || f.call(t, f.ship, "ask", preview.Review, f.request).Decision != "existing" {
		t.Fatal(q)
	}
	rows, err := f.s.questionRows(f.finance, "", "", "")
	if err != nil || len(rows) != 1 || rows[0]["id"] != q.ID || strings.Contains(mustMarshalString(rows), f.request.Profile) {
		t.Fatal("incoming", rows, err)
	}
	f.response.ID = q.ID
	f.response.Version = stringMapValue(rows[0], "version")
}

// A generated ID, digest or timestamp may contain the digits of the private
// fixture reference. Look for the reference as a number, string or in prose.
var privateInvoiceRef = regexp.MustCompile(`(^|[^[:alnum:]])8111([^[:alnum:]]|$)`)

func TestBlueprintPrivateInvoiceReference(t *testing.T) {
	for visible, want := range map[string]bool{
		`{"id":8111}`: true, `{"id":"8111"}`: true, "invoice #8111.": true,
		`{"hash":"f8111e4"}`: false, `{"time":1734811152}`: false,
	} {
		if privateInvoiceRef.MatchString(visible) != want {
			t.Errorf("unexpected reference match for %s", visible)
		}
	}
}

func (f *protocolFixture) answer(t *testing.T, want string) protocolResult {
	t.Helper()
	in := f.response
	preview := f.call(t, f.finance, "evaluate", "", in)
	if preview.Decision != want {
		t.Fatal(preview)
	}
	f.call(t, f.finance, "answer", preview.Review, in)
	if _, err := f.s.coordinateBlueprint(f.finance, "", "answer", preview.Review, in); err == nil {
		t.Fatal("accepted replay")
	}
	rows, err := f.s.questionRows(f.ship, "", "", "")
	if err != nil || len(rows) != 1 || rows[0]["status"] != "ready" {
		t.Fatal(rows, err)
	}
	f.response.Version = stringMapValue(rows[0], "version")
	check := protocolInput{ID: in.ID, Version: f.response.Version, protocolRequest: protocolRequest{Subject: in.Subject}}
	result := f.call(t, f.ship, "check", "", check)
	if result.Decision != want {
		t.Fatal(result)
	}
	tasks, err := f.s.internalStoreAllRows(f.ship, f.s.storeQuery("tasks", taskStoreFields))
	if err != nil || len(tasks) != 2 {
		t.Fatal("task count", len(tasks), err)
	}
	visible := mustMarshalString([]any{rows, result})
	if privateInvoiceRef.MatchString(visible) {
		t.Fatal("private answer leaked the invoice reference")
	}
	for _, secret := range []string{"unpaid", "sensitive", in.Profile, "invoice"} {
		if strings.Contains(visible, secret) {
			t.Fatal("private answer leaked", secret)
		}
	}
	return result
}
func TestBlueprintProtocols(t *testing.T) {
	for _, tc := range []struct {
		name, ref, want   string
		confirmed, linked bool
	}{
		{"equal numbers", "7001", "missing_link", false, false},
		{"wrong subject", "8111", "missing_link", true, true},
		{"unavailable", "9191", "unknown", true, false},
		{"unpaid", "7001", "blocked", true, false},
		{"paid", "8111", "cleared", true, false},
		{"packing", "", "cleared", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProtocolFixture(t, false, tc.linked)
			if tc.name == "packing" {
				f.request.Check = "packing"
			}
			f.ask(t)
			f.response.Reference, f.response.Confirmed = tc.ref, tc.confirmed
			f.answer(t, tc.want)
			f.call(t, f.finance, "withdraw", "", f.response)
			if _, err := f.s.coordinateBlueprint(f.ship, "", "check", "", f.response); err == nil {
				t.Fatal("withdrawn verdict accepted")
			}
		})
	}
}
func TestBlueprintProtocolPrimaryBots(t *testing.T) {
	f := newProtocolFixture(t, false, false)
	f.request.Profile, f.response.Profile = "default", "default"
	if participantBotID(f.ship, "default") == participantBotID(f.finance, "default") {
		t.Fatal("shared primary identity")
	}
	f.ask(t)
	f.response.Reference, f.response.Confirmed = "8111", true
	f.answer(t, "cleared")
	f.call(t, f.finance, "withdraw", "", f.response)
	if _, err := f.s.coordinateBlueprint(f.ship, "", "check", "", f.response); err == nil {
		t.Fatal("withdrawn result survived")
	}
}

func TestBlueprintProtocolGuards(t *testing.T) {
	cycle := blueprintProtocols[0]
	cycle.Role = "Shipping"
	if validProtocolCatalog([]blueprintProtocol{cycle}) {
		t.Fatal("cycle allowed")
	}
	f := newProtocolFixture(t, false, false)
	f.ask(t)
	in := f.response
	in.Reference, in.Confirmed = "8111", true
	deny := func(ctx context.Context, action, proof string, in protocolInput) {
		t.Helper()
		if _, err := f.s.coordinateBlueprint(ctx, "", action, proof, in); err == nil {
			t.Fatal(action)
		}
	}
	deny(f.ship, "evaluate", "", in)
	deny(withAgentCaller(f.finance), "evaluate", "", in)
	wrongRegion := f.request
	wrongRegion.Subject = "7002"
	deny(f.ship, "prepare", "", wrongRegion)
	wrongRegion.Subject = "7001"
	wrongRegion.Question = "Hold south dispatch 17001 for an inspection."
	if out, err := f.s.coordinateBlueprint(f.ship, "", "suggest", "", wrongRegion); err != nil || out.Decision != "clarify" {
		t.Fatal(out, err)
	}
	deny(scopedMetricMember(t, f.s, "stranger", "org"), "evaluate", "", in)
	deny(scopedMetricMember(t, f.s, "finance", "other"), "evaluate", "", in)
	proof := f.call(t, f.finance, "evaluate", "", in).Review
	bad := in
	bad.Subject = "7002"
	deny(f.finance, "answer", proof, bad)
	bad = in
	bad.Reference = "7001"
	deny(f.finance, "answer", proof, bad)
	if _, err := f.s.reviewDecision(f.finance, "", reviewCommand{ID: in.ID, Version: in.Version, Action: "answer", Value: "cleared"}); err == nil {
		t.Fatal("free text accepted")
	}
	f.response = in
	f.answer(t, "cleared")
	if _, err := f.db.Exec("UPDATE invoices SET status='unpaid' WHERE id=8111"); err != nil {
		t.Fatal(err)
	}
	deny(f.ship, "check", "", f.response)
	if err := f.s.sweepReviews(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	q, err := f.s.loadReview(t.Context(), in.ID)
	if err != nil || q.Status != reviewExpired {
		t.Fatal("expiry", err)
	}
}
func TestBlueprintSeparateRoles(t *testing.T) {
	f := newProtocolFixture(t, false, false)
	s := f.s
	account := workAccountID(f.ship)
	id, _ := strconv.ParseInt(account, 10, 64)
	p, err := s.workspaceDirectory.currentPolicy(f.ship, id)
	if err != nil {
		t.Fatal(err)
	}
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "shipping", Name: "Shipping", Role: "limited", Sources: map[string]bool{"app": true}})
	ship, finance := workspaceScope(f.ship).membership, workspaceScope(f.finance).membership
	p.Assignments[ship] = "shipping"
	p, err = s.workspaceDirectory.savePolicy(f.ship, id, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	fresh := func(actor string) context.Context {
		return s.ownerContext(t.Context(), actor, accountRoleUser, account)
	}
	f.ship, f.finance = fresh(ship), fresh(finance)
	// A bot from the previous access label cannot follow the owner.
	if s.protocolAuthority(f.ship, "", f.request.protocolActor) != "" {
		t.Fatal("original bot crossed labels")
	}
	m := blueprintBot(t, s, f.ship)
	f.request.protocolActor = protocolActor{m.Profile, m.Skill}
	if _, err := s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "invoices", Record: "8111", Fields: []string{"status"}}}); err == nil {
		t.Fatal("shipping had invoice access")
	}
	if row, err := s.permissionData(f.ship, permission{Scope: dispatchScope("app", "7001")}); err != nil || row["region"] != "south" || s.protocolBinding(f.ship, "", f.request.protocolRequest) == "" {
		t.Fatal("dispatch access", row, err, s.protocolsAllowed(f.ship), s.protocolOptions(f.ship), s.protocolAuthority(f.ship, "", f.request.protocolActor))
	}
	f.ask(t)
	f.response.Reference, f.response.Confirmed = "8111", true
	f.answer(t, "cleared")
	p.Teams[0].Members[finance] = workspaceTeamRights{}
	if _, err = s.workspaceDirectory.savePolicy(f.finance, id, 0, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.coordinateBlueprint(fresh(ship), "", "check", "", f.response); err == nil {
		t.Fatal("revoked reviewer used")
	}
}

func TestBlueprintProtocolRevision(t *testing.T) {
	for _, which := range []string{"shipping", "provider", "rollback"} {
		t.Run(which, func(t *testing.T) {
			f := newProtocolFixture(t, false, false)
			f.ask(t)
			f.response.Reference, f.response.Confirmed = "8111", true
			if which == "rollback" {
				proof := f.call(t, f.finance, "evaluate", "", f.response).Review
				q, _ := f.s.loadReview(f.ship, f.response.ID)
				f.call(t, f.ship, "withdraw", "", f.response)
				q.Status = reviewReady
				q.Blueprint.Provider = f.response.protocolActor
				if proof == "" || f.s.commitProtocolTask(f.finance, *q, true) == nil {
					t.Fatal("stale write accepted")
				}
				rows, err := f.s.internalStoreAllRows(f.ship, f.s.storeQuery("tasks", "id"))
				if err != nil || len(rows) != 1 {
					t.Fatal(rows, err)
				}
				return
			}
			f.answer(t, "cleared")
			q, _ := f.s.loadReview(f.ship, f.response.ID)
			id := q.TaskID
			if which == "provider" {
				id = q.Blueprint.Child
			}
			if _, err := f.s.internalStoreRows(f.ship, f.s.storeQuery("tasks", "id").Where(gql.Eq("id", id)).Update(map[string]any{"goal": "Different work"})); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.coordinateBlueprint(f.ship, "", "check", "", f.response); err == nil {
				t.Fatal("accepted edited task")
			}
		})
	}
}
func TestBlueprintStoredInvoiceLink(t *testing.T) {
	f := newProtocolFixture(t, false, true)
	f.change(t, "invoices", 8111, gql.Values{"dispatch_id": 7001})
	f.ask(t)
	f.response.Reference = "8111"
	f.answer(t, "cleared")
	f.change(t, "invoices", 8111, gql.Values{"dispatch_id": 7002})
	if _, err := f.s.coordinateBlueprint(f.ship, "", "check", "", f.response); err == nil {
		t.Fatal("moved invoice still cleared the dispatch")
	}
}

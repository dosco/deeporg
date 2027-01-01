package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	jwt "github.com/golang-jwt/jwt/v5"
)

type workspaceAccessFixture struct {
	service      *graphjinService
	principal    workspacePrincipal
	ops, finance workspaceMembership
}

func newWorkspaceAccessFixture(t *testing.T) workspaceAccessFixture {
	t.Helper()
	ctx := t.Context()
	s := testWorkspaceDirectory(t)
	d := s.workspaceDirectory
	admin, err := d.register(ctx, workspacePrincipal{key: "access-fixture-admin"})
	if err != nil {
		t.Fatal(err)
	}
	login := externalWorkspaceContext(t, s, workspaceAccessFixtureClaims())
	casey, _, err := s.workspaceMemberships(login)
	if err != nil {
		t.Fatal(err)
	}
	business, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { business.Close() })
	for _, stmt := range []string{
		"CREATE TABLE customers (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, region TEXT NOT NULL)",
		"CREATE TABLE tickets (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, customer_id INTEGER NOT NULL REFERENCES customers(id), status TEXT NOT NULL, private_note TEXT NOT NULL)",
		"CREATE TABLE secrets (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL)",
	} {
		if _, err := business.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	conf := *s.conf()
	conf.Core.Sources = []core.SourceConfig{{
		Name: "ops", Kind: "database", Type: "sqlite", Default: true,
		Access: core.SourceAccessConfig{
			Read: core.AccessModeAccount, Write: core.AccessModeAccount, NamespaceColumn: "account_id",
			Grants: []core.SourceAccessGrant{{Role: "user", Tables: []core.SourceAccessGrantTable{
				{Name: "customers", Filter: `{region: {eq: "west"}}`},
				{Name: "tickets", Columns: []string{"id", "status"}, BlockedOperations: []string{"insert", "upsert", "delete"}},
				{Name: "secrets", Block: true},
			}}},
		},
	}}
	s.setConf(&conf)
	enroll := func(name string, write bool) workspaceMembership {
		t.Helper()
		id, err := d.create(ctx, admin, name)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := d.setMember(ctx, id, casey.id, "member", 0); !ok || err != nil {
			t.Fatalf("enroll Casey: %v, %v", ok, err)
		}
		members, err := d.memberships(ctx, casey)
		if err != nil {
			t.Fatal(err)
		}
		var member workspaceMembership
		for _, m := range members {
			if m.ID == id {
				member = m
			}
		}
		policy, err := d.currentPolicy(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		policy.SourceCeiling = map[string]bool{"ops": write}
		policy.LabelRoles = []string{"user"}
		policy.Labels = []workspaceAccessLabel{{ID: "support", Name: "Support", Role: "user", Sources: map[string]bool{"ops": write}}}
		policy.Assignments[member.owner()] = "support"
		policy.Teams = []workspaceTeam{{ID: "support", Name: "Support", Members: map[string]workspaceTeamRights{member.owner(): {Review: write}}}}
		if _, err := d.savePolicy(ctx, id, 0, policy); err != nil {
			t.Fatal(err)
		}
		return member
	}
	ops, finance := enroll("Operations", true), enroll("Finance", false)
	if _, err := business.ExecContext(ctx, "INSERT INTO customers VALUES (1, ?, 'west'), (2, ?, 'east'), (3, ?, 'west')", ops.ID, ops.ID, finance.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := business.ExecContext(ctx, "INSERT INTO tickets VALUES (42, ?, 1, 'open', 'private'), (43, ?, 2, 'open', 'private'), (44, ?, 3, 'open', 'private')", ops.ID, ops.ID, finance.ID); err != nil {
		t.Fatal(err)
	}
	engine, err := core.NewGraphJin(&conf.Core, business)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	s.setGJ(engine)
	return workspaceAccessFixture{s, casey, ops, finance}
}

func workspaceAccessFixtureClaims() jwt.MapClaims {
	return jwt.MapClaims{"iss": "https://id.example", "sub": "access-fixture-casey"}
}

func (f workspaceAccessFixture) scope(ctx context.Context, member workspaceMembership) context.Context {
	return f.service.workspaceContext(ctx, f.principal, member)
}

func TestWorkspaceReadVerificationCurrentScope(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	t.Run("scope_changed_during_read", func(t *testing.T) {
		// Use a controlled scope check so the counter measures the business
		// read independently of the authorization store.
		scope, calls := core.WithDatabaseCallCounter(f.scope(t.Context(), f.ops))
		scope = core.WithRequestAccess(scope, core.RequestAccess{
			Role: "user", Sources: map[string]bool{"ops": false},
			Current: func(context.Context, string) bool { return calls() == 0 },
		})
		view, err := f.service.checkWorkspaceRead(scope, "ops", "tickets")
		if !errors.Is(err, errWorkspacePolicyConflict) || view != nil || calls() != 1 {
			t.Fatalf("a read released a result after the scope changed: %v, dispatches %d, %v", view, calls(), err)
		}
	})
}

func TestWorkspaceEffectiveAccessHTTP(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(routeMyAccess, hs.workspaceEffectiveAccessHTTP(ah))
	mux.Handle(routeExplainAccess, hs.workspaceEffectiveAccessHTTP(ah))
	mux.Handle(routeWorkspacePolicy, hs.workspacePolicyHTTP(ah))
	mux.Handle(routeWorkspacePreview, hs.workspacePolicyHTTP(ah))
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
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	accountPath := func(m workspaceMembership) string { return routeAccounts + "/" + m.account() + "/access" }
	var me myWorkspaceAccess
	if err := json.Unmarshal([]byte(call("GET", accountPath(f.ops)+"/me", "", 200)), &me); err != nil {
		t.Fatal(err)
	}
	if me.Membership != f.ops.owner() || me.Profile != "Support" || len(me.Sources) != 1 || !me.Sources[0].WriteEligible || len(me.Teams) != 1 || !me.Teams[0].Review {
		t.Fatalf("unexpected account scope: %+v", me)
	}
	check := func(m workspaceMembership, action, table, id string, status int) string {
		t.Helper()
		args, err := json.Marshal(rowAccessQuestion{action, "ops", table, id})
		if err != nil {
			t.Fatal(err)
		}
		return call("POST", accountPath(m)+"/explain", string(args), status)
	}
	update := check(f.ops, "update", "tickets", "42", 200)
	if !strings.Contains(update, `"status":"allowed"`) || !strings.Contains(update, `"status"]`) || strings.Contains(update, "private") {
		t.Fatalf("unexpected update explanation: %s", update)
	}
	deleted := check(f.ops, "delete", "tickets", "42", 200)
	if !strings.Contains(deleted, `"status":"denied"`) {
		t.Fatalf("unexpected delete explanation: %s", deleted)
	}
	if got := check(f.finance, "update", "tickets", "44", 200); !strings.Contains(got, "source_read_only") {
		t.Fatalf("unexpected read-only explanation: %s", got)
	}
	missing := check(f.ops, "update", "tickets", "999", 404)
	for _, got := range []string{
		check(f.ops, "update", "tickets", "43", 404),
		check(f.finance, "update", "tickets", "42", 404),
		check(f.ops, "update", "secrets", "1", 404),
		check(f.ops, "update", "missing", "1", 404),
	} {
		if got != missing {
			t.Fatalf("hidden target disclosed by %q versus %q", got, missing)
		}
	}
	call("POST", accountPath(f.ops)+"/explain", `{"action":"update","role":"admin","database":"ops","table":"tickets","id":"42"}`, 400)
	policyPath := func(m workspaceMembership) string { return routeAccounts + "/" + m.account() + "/account-access" }
	call("GET", policyPath(f.ops)+"?source=ops", "", 404)
	call("GET", policyPath(f.ops)+"?review=standing", "", 404)
	call("POST", policyPath(f.ops)+"/preview", `{"version":"stale"}`, 404)
	if ok, err := s.workspaceDirectory.setMember(t.Context(), f.ops.ID, f.principal.id, "admin", 0); !ok || err != nil {
		t.Fatalf("promote member: %v, %v", ok, err)
	}
	page := call("GET", policyPath(f.ops)+"?source=ops", "", 200)
	if !strings.Contains(page, `"membership_id":"`+f.ops.owner()+`"`) || !strings.Contains(page, `"write_eligible":true`) {
		t.Fatalf("source access page: %s", page)
	}
	call("GET", policyPath(f.ops)+"?source=ops&after_user=1&revision=older", "", 409)
	call("GET", policyPath(f.finance)+"?source=ops", "", 404)
	policy, err := s.workspaceDirectory.currentPolicy(t.Context(), f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	patch := workspaceAccessPatch{
		Version: policy.Version, Assignments: map[string]*string{f.ops.owner(): nil},
		Labels: []workspaceAccessLabel{{ID: "other_support", Name: "Other Support", Role: "user", Sources: map[string]bool{"ops": true}}},
	}
	sendPatch := func(method, path string, status int) string {
		t.Helper()
		body, err := json.Marshal(patch)
		if err != nil {
			t.Fatal(err)
		}
		return call(method, path, string(body), status)
	}
	var draft workspaceAccessPreview
	if err := json.Unmarshal([]byte(sendPatch("POST", policyPath(f.ops)+"/preview", 200)), &draft); err != nil ||
		draft.Review == "" || draft.AffectedMembers != 1 || draft.Members[0].TeamChanged {
		t.Fatalf("unexpected preview: %+v, %v", draft, err)
	}
	patch.Review = draft.Review
	sendPatch("PATCH", policyPath(f.ops), 200)
	sendPatch("PATCH", policyPath(f.ops), 409)
	call("GET", policyPath(f.ops)+"?source=ops", "", 200)
	var review workspaceStandingReview
	if err := json.Unmarshal([]byte(call("GET", policyPath(f.ops)+"?review=standing", "", 200)), &review); err != nil ||
		len(review.Similar) != 1 || len(review.Similar[0]) != 2 || len(review.TeamRights) != 1 ||
		review.TeamRights[0].Membership != f.ops.owner() || !review.TeamRights[0].Review {
		t.Fatalf("unexpected standing access review: %+v, %v", review, err)
	}
	call("GET", policyPath(f.finance)+"?review=standing", "", 404)
	call("GET", policyPath(f.ops)+"?review=standing&after_user=1&revision=older", "", 409)
	if ok, err := s.workspaceDirectory.setMember(t.Context(), f.ops.ID, f.principal.id, "", 0); !ok || err != nil {
		t.Fatalf("remove member: %v, %v", ok, err)
	}
	call("GET", accountPath(f.ops)+"/me", "", 404)
	call("GET", accountPath(f.finance)+"/me", "", 200)
}

func TestWorkspaceAccessParity(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	ops, finance := f.scope(t.Context(), f.ops), f.scope(t.Context(), f.finance)
	if !core.SourceAccessAllowed(ops, "ops", true) || core.SourceAccessAllowed(finance, "ops", true) ||
		!core.SourceAccessAllowed(finance, "ops", false) || !reviewGroup(ops, "team:support") || reviewGroup(finance, "team:support") {
		t.Fatal("source scope or team rights crossed accounts")
	}
	read := func(ctx context.Context, id, want string) {
		t.Helper()
		got, err := gql.From("tickets").ByID(gql.Bind(id)).Select("id", "status").Run(ctx, s.gj())
		if err != nil || len(got.Errors) != 0 || !strings.Contains(string(got.Data), want) {
			t.Fatalf("ticket %s results = %+v, %v", id, got, err)
		}
	}
	read(ops, "42", `"status":"open"`)
	read(ops, "43", `:null`)
	read(finance, "42", `:null`)
	read(finance, "44", `"status":"open"`)
	update := func(ctx context.Context, id string) error {
		_, err := gql.From("tickets").ByID(gql.Bind(id)).Update(gql.Arg("status", "pending")).RequireOne().Returning("id").Run(ctx, s.gj())
		return err
	}
	if err := update(ops, "42"); err != nil {
		t.Fatalf("eligible update: %v", err)
	}
	if err := update(finance, "44"); err == nil {
		t.Fatal("read-only profile allowed an update")
	}
	if _, err := gql.From("tickets").ByID(gql.Bind("42")).Delete().Returning("id").Run(ops, s.gj()); err == nil {
		t.Fatal("update-only role could delete")
	}
	if _, err := gql.From("tickets").ByID(gql.Bind("42")).Select("private_note").Run(ops, s.gj()); err == nil {
		t.Fatal("restricted column was selectable")
	}
	d := s.workspaceDirectory
	if ok, err := d.setMember(t.Context(), f.ops.ID, f.principal.id, "", 0); !ok || err != nil {
		t.Fatalf("remove member: %v, %v", ok, err)
	}
	if core.SourceAccessStillCurrent(ops) || !core.SourceAccessStillCurrent(finance) {
		t.Fatal("revocation failed to invalidate only the original account grant")
	}
}

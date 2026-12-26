package serv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func testWorkspaceDirectory(t *testing.T) *graphjinService {
	t.Helper()
	s := newAccountsTestService(t)
	db := s.accounts.store.db
	db.SetMaxOpenConns(1)
	s.workspaceDirectory = &workspaceDirectory{db: db, dbType: "sqlite", schema: "_graphjin"}
	if err := s.workspaceDirectory.init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func externalWorkspaceContext(t *testing.T, s *graphjinService, claims jwt.MapClaims) context.Context {
	t.Helper()
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(accountsTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	ctx, err := ah(httptest.NewRecorder(), request)
	if err != nil {
		t.Fatal(err)
	}
	return s.applyIdentityContext(ctx)
}

func TestWorkspaceVerifiedLoginIsolatesIssuers(t *testing.T) {
	s := testWorkspaceDirectory(t)
	login := func(issuer, subject, email string) context.Context {
		return externalWorkspaceContext(t, s, jwt.MapClaims{"iss": issuer, "sub": subject, "email": email})
	}
	a := login("https://id-a.example", "same-subject", "person@example.com")
	p, memberships, err := s.workspaceMemberships(a)
	if err != nil || p.id < 1 || len(memberships) != 1 || !memberships[0].Home {
		t.Fatalf("first login: %v %+v %v", p.id, memberships, err)
	}
	again, _, err := s.workspaceMemberships(login("https://id-a.example", "same-subject", "new-email@example.com"))
	if err != nil || again.id != p.id {
		t.Fatalf("email change changed numeric identity: %v %v", again.id, err)
	}
	b := login("https://id-b.example", "same-subject", "person@example.com")
	other, accounts, err := s.workspaceMemberships(b)
	if err != nil || other.id == p.id || len(accounts) != 1 || accounts[0].ID == memberships[0].ID {
		t.Fatalf("issuer collision: %v %+v %v", other.id, accounts, err)
	}
	_, accounts, err = s.workspaceMemberships(a)
	if err != nil || len(accounts) != 1 || accounts[0].ID != memberships[0].ID {
		t.Fatalf("first issuer lost its account: %+v %v", accounts, err)
	}
	_, accounts, err = s.workspaceMemberships(login("https://id-a.example", "other-subject", "person@example.com"))
	if err != nil || len(accounts) != 1 {
		t.Fatalf("second user could not access their home account: %+v %v", accounts, err)
	}
}

func TestWorkspaceSourceBindingRequiresTheRegisteredOwner(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "original"})
	otherCtx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "different"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.workspaceMemberships(otherCtx)
	if err != nil {
		t.Fatal(err)
	}
	p.sourceUser = other.sourceUser
	rows, err := s.workspaceDirectory.memberships(ctx, p, "user")
	if err != nil || len(rows) != 0 {
		t.Fatalf("a changed owner claim selected another registered owner's account: %+v, %v", rows, err)
	}
}

func TestWorkspaceKeepsNonAdminRoleCandidates(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := context.WithValue(context.Background(), core.IdentityRolesKey, []string{"finance", "admin", "anon", "audit"})
	scoped := s.workspaceContext(ctx, workspacePrincipal{id: 1}, workspaceMembership{ID: 2, MembershipID: 1})
	got, _ := scoped.Value(core.IdentityRolesKey).([]string)
	if !slices.Equal(got, []string{"finance", "anon", "audit"}) {
		t.Fatalf("managed account changed non-admin role candidates: %v", got)
	}
}

func TestWorkspaceBuiltInOIDCLoginWithoutLocalIssuer(t *testing.T) {
	s := testWorkspaceDirectory(t)
	s.conf().AuthLogin.Enabled = true
	s.conf().AuthLogin.OIDC.IssuerURL = "https://identity.example"
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "https://identity.example#person#123"})
	p, accounts, err := s.workspaceMemberships(ctx)
	if err != nil || len(accounts) != 1 || p.key != workspaceKey("oidc", "https://identity.example", "person#123") {
		t.Fatalf("built-in login mapping: %+v %v", accounts, err)
	}
}

func TestWorkspaceRegistrationBusyCommitRollsBack(t *testing.T) {
	ctx := t.Context()
	dir := testWorkspaceDirectory(t).workspaceDirectory
	dir.db.SetMaxOpenConns(2)
	// Hold a read lock on connection one so that connection two can
	// insert the grant but cannot commit it.
	reader, err := dir.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	countSQL := dir.bind("SELECT count(*) FROM {members}")
	var count int
	if err := reader.QueryRowContext(ctx, countSQL).Scan(&count); err != nil {
		t.Fatal(err)
	}
	p := workspacePrincipal{key: workspaceKey("test"), authority: workspaceKey("local"), localID: "test"}
	if _, err := dir.registerOnce(ctx, p); !isInternalStoreSQLiteBusyError(err) {
		t.Fatalf("expected a busy transaction, got %v", err)
	}
	// The next borrower of connection two must never see uncommitted work.
	if err := dir.db.QueryRowContext(ctx, countSQL).Scan(&count); err != nil || count != 0 {
		t.Fatalf("an uncommitted grant survived: %d, %v", count, err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.register(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := dir.db.QueryRowContext(ctx, countSQL).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one committed grant, got %d, %v", count, err)
	}
}

func TestWorkspaceMembershipGenerationAndConcurrentEnrollment(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "stable"})
	dir := s.workspaceDirectory
	var wg sync.WaitGroup
	const logins = 6
	dir.db.SetMaxOpenConns(logins)
	ids := make(chan int64, logins)
	for i := 0; i < logins; i++ {
		wg.Go(func() {
			p, rows, err := s.workspaceMemberships(ctx)
			if err != nil || len(rows) != 1 || p.id == 0 {
				t.Errorf("login: %v %+v %v", p.id, rows, err)
			}
			ids <- p.id
		})
	}
	wg.Wait()
	close(ids)
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id := range ids {
		if id != p.id {
			t.Fatalf("enrollment returned %d, want %d", id, p.id)
		}
	}
	memberCtx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "member"})
	member, _, err := s.workspaceMemberships(memberCtx)
	if err != nil {
		t.Fatal(err)
	}
	account, err := dir.create(ctx, p, "Second account")
	if err != nil {
		t.Fatal(err)
	}
	set := func(add bool) {
		t.Helper()
		if ok, err := dir.setMember(ctx, account, member.id, add); !ok || err != nil {
			t.Fatalf("membership update: %v %v", ok, err)
		}
	}
	set(true)
	_, rows, err := s.workspaceMemberships(memberCtx)
	if err != nil || len(rows) != 2 || rows[1].ID != account {
		t.Fatalf("second account: %+v %v", rows, err)
	}
	scoped := s.workspaceContext(memberCtx, member, rows[1])
	owner, _ := artifactUserID(scoped)
	scope := workAccountID(scoped)
	if !s.backgroundWorkspaceMember(ctx, owner, scope, "user") {
		t.Fatal("initial membership was not active")
	}
	q := humanReview{Owner: owner, Account: scope}
	if owner == fmt.Sprint(member.id) {
		t.Fatal("fixture requires different membership and user IDs")
	}
	s.conf().ReviewDelegations = []ReviewDelegation{{UserID: owner, AccountID: scope, Role: "user"}}
	if s.delegatedReviewRole(ctx, q) != "" {
		t.Fatal("delegation accepted a membership number as a user ID")
	}
	s.conf().ReviewDelegations[0].UserID = fmt.Sprint(member.id)
	if s.delegatedReviewRole(ctx, q) != "user" {
		t.Fatal("delegation failed for the active user")
	}
	set(false)
	set(true)
	if s.delegatedReviewRole(ctx, q) != "" {
		t.Fatal("a new grant reactivated an old delegated review")
	}
	for _, account := range []string{scope, "", "01"} {
		if s.backgroundWorkspaceMember(ctx, owner, account, "user") {
			t.Fatal("a missing or inactive grant enabled background work")
		}
		for _, serviceID := range []string{"", "123"} {
			stale := s.runOwnerContext(scoped, owner, "user", account, serviceID)
			if _, ok := artifactUserID(stale); stale.Err() == nil || auth.IsAuth(stale) || ok || workAccountID(stale) != "" {
				t.Fatal("a missing or inactive grant ran as a source user")
			}
		}
	}
	if s.backgroundWorkspaceMember(ctx, owner, scope, "user") {
		t.Fatal("an old membership generation gained background access again")
	}
}

func TestWorkspaceRouteRejectsInstallationPaths(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/graphql", func(w http.ResponseWriter, r *http.Request) {
		if id := r.Context().Value(workspaceRequestedKey{}); id != int64(42) || r.URL.RawQuery != "a=3" {
			t.Errorf("unexpected scoped request: %v %s", id, r.URL.String())
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := workspaceRoute(mux)
	for path, want := range map[string]int{
		"42/graphql?a=3": 204, "042/graphql": 404, "42/setup/people": 404,
		"42//graphql": 404, "42/agent/../graphql": 404, "42/agent": 404,
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, routeAccounts+"/"+path, nil))
		if w.Code != want {
			t.Errorf("%s returned %d, want %d", path, w.Code, want)
		}
	}
}

func TestWorkspaceRejectsOldStoreBeforeProvisioning(t *testing.T) {
	for name, fixture := range map[string]string{
		"local credentials": `INSERT INTO _graphjin_auth_sessions(kind, id, data) VALUES ('account','old','{}')`,
		"pending invite":    `INSERT INTO _graphjin_auth_sessions(kind, id, data) VALUES ('invite','old','{}')`,
		"numeric source owner": `CREATE TABLE _graphjin_threads (owner_id TEXT, account_id TEXT);
			INSERT INTO _graphjin_threads VALUES ('1','1')`,
		"partial directory": `CREATE TABLE _graphjin_workspace_users (id INTEGER PRIMARY KEY, login_key TEXT, legacy_owner TEXT NOT NULL, local_id TEXT)`,
		"old directory": `CREATE TABLE _graphjin_workspace_users (id INTEGER PRIMARY KEY, legacy_owner TEXT);
			CREATE TABLE _graphjin_workspace_accounts (id INTEGER PRIMARY KEY, legacy INTEGER);
			CREATE TABLE _graphjin_workspace_members (user_id INTEGER, account_id INTEGER, version INTEGER)`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newAccountsTestService(t)
			db := s.accounts.store.db
			db.SetMaxOpenConns(1)
			if _, err := db.Exec(fixture); err != nil {
				t.Fatal(err)
			}
			d := workspaceDirectory{db: db, dbType: "sqlite", schema: "_graphjin"}
			state := func() string {
				var fingerprint string
				if err := db.QueryRow("SELECT group_concat(sql) || ':' || total_changes() FROM sqlite_master").Scan(&fingerprint); err != nil {
					t.Fatal(err)
				}
				return fingerprint
			}
			before := state()
			if err := d.init(t.Context()); !errors.Is(err, errWorkspaceFormat) {
				t.Fatalf("unexpected result: %v", err)
			}
			if after := state(); after != before {
				t.Fatal("startup modified a v3 store")
			}
		})
	}
}

func TestWorkspaceLoginAndSourceIdentitiesAreIndependent(t *testing.T) {
	s := testWorkspaceDirectory(t)
	login := func(scope string) context.Context {
		return externalWorkspaceContext(t, s, jwt.MapClaims{
			"sub": "employee-47", "iss": "https://login.example", "account_id": scope,
		})
	}
	first := login("east")
	p, rows, err := s.workspaceMemberships(first)
	if err != nil || len(rows) != 1 {
		t.Fatalf("first login: %v %+v", err, rows)
	}
	home := rows[0]
	check := func(ctx context.Context) {
		t.Helper()
		owner, _ := artifactUserID(ctx)
		source, _ := identityVarString(ctx, "account_id")
		if owner != home.owner() || workAccountID(ctx) != home.account() || source != "east" || auth.UserID(ctx) != "employee-47" {
			t.Fatalf("work owner %s/%s, source %v/%s", owner, workAccountID(ctx), auth.UserID(ctx), source)
		}
	}
	check(s.workspaceContext(first, p, home))
	service := s.runOwnerContext(first, home.owner(), "user", home.account(), home.owner())
	source, _ := identityVarString(service, "account_id")
	if source != "east" || auth.UserID(service) != home.owner() || workAccountID(service) != home.account() {
		t.Fatal("service ID was resolved as a membership or lost its owner's source namespace")
	}
	if err := s.workspaceDirectory.init(t.Context()); err != nil {
		t.Fatalf("v4 restart: %v", err)
	}
	again, rows, err := s.workspaceMemberships(first)
	if err != nil || again.id != p.id || len(rows) != 1 || rows[0] != home {
		t.Fatalf("reopening changed membership: %v %+v", err, rows)
	}
	second := login("west")
	other, rows, err := s.workspaceMemberships(second)
	if err != nil || other.id != p.id || len(rows) != 1 || rows[0].ID == home.ID || rows[0].MembershipID == home.MembershipID {
		t.Fatalf("namespace change: %v %+v", err, rows)
	}
	check(s.ownerContext(s.workspaceContext(second, other, rows[0]), home.owner(), "user", home.account()))
	req := httptest.NewRequest(http.MethodGet, routeGraphQL, nil)
	req = req.WithContext(context.WithValue(second, workspaceRequestedKey{}, home.ID))
	if _, ok := s.authorizeWorkspaceRequest(httptest.NewRecorder(), req); ok {
		t.Fatal("previous namespace still available")
	}
}

func TestWorkspaceInstallationJWTIsSeparateFromExternalIssuer(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "employee"})
	p, homes, err := s.workspaceMemberships(ctx)
	if err != nil || p.id == 0 || len(homes) != 1 {
		t.Fatalf("installation JWT: %v %+v", err, homes)
	}
	other := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "employee", "iss": "installation-jwt"})
	q, rows, err := s.workspaceMemberships(other)
	if err != nil || p.id == q.id || len(rows) != 1 || homes[0].ID == rows[0].ID {
		t.Fatalf("issuer collision: %v %+v", err, rows)
	}
	bad := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "employee", "iss": ""})
	if _, ok, err := s.workspacePrincipal(bad); err != nil || ok {
		t.Fatalf("accepted an invalid issuer: %v", err)
	}
}

func TestWorkspaceLocalLoginLifetime(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := t.Context()
	const email = "alex@example.com"
	create := func() (*localAccount, workspacePrincipal, workspaceMembership) {
		t.Helper()
		a, err := s.accounts.create(ctx, email, "a long enough password", "user")
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.workspaceDirectory.register(ctx, s.localPrincipal(a))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.workspaceDirectory.memberships(ctx, p, "user")
		if err != nil || len(rows) != 1 || !rows[0].Home {
			t.Fatalf("local membership: %v %+v", err, rows)
		}
		return a, p, rows[0]
	}
	a, p, grant := create()
	initial, err := s.localWorkLogin(ctx, grant.owner(), grant.account())
	if err != nil || initial == nil || initial.ID != a.ID || initial.ID == grant.owner() {
		t.Fatalf("home login was not mapped: %v", err)
	}
	reset, err := s.accounts.setPassword(ctx, email, "a different long password")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.workspaceDirectory.register(ctx, s.localPrincipal(reset))
	if err != nil || again.id != p.id {
		t.Fatalf("password reset changed the user: %v", err)
	}
	if err := s.accounts.remove(ctx, email, ""); err != nil {
		t.Fatal(err)
	}
	_, q, replacement := create()
	if q.id == p.id || grant.MembershipID == replacement.MembershipID || grant.ID != replacement.ID {
		t.Fatal("re-inviting the address reused an identity or changed the home account")
	}
	if s.backgroundWorkspaceMember(ctx, grant.owner(), grant.account(), "user") {
		t.Fatal("re-invitation restored an earlier background grant")
	}
	if stale := s.ownerContext(ctx, grant.owner(), "user", grant.account()); stale.Err() == nil {
		t.Fatal("the old owner's background context was still active")
	}
	if person, err := s.localWorkLogin(ctx, grant.owner(), grant.account()); err != nil || person != nil {
		t.Fatalf("old work resolved to a new login: %v", err)
	}
}

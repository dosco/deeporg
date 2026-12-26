package serv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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
	if err != nil || p.id < 1 || len(memberships) != 0 {
		t.Fatalf("first login: %v %+v %v", p.id, memberships, err)
	}
	again, _, err := s.workspaceMemberships(login("https://id-a.example", "same-subject", "new-email@example.com"))
	if err != nil || again.id != p.id {
		t.Fatalf("email change changed numeric identity: %v %v", again.id, err)
	}
	b := login("https://id-b.example", "same-subject", "person@example.com")
	other, accounts, err := s.workspaceMemberships(b)
	if err != nil || other.id == p.id || len(accounts) != 0 {
		t.Fatalf("issuer collision: %v %+v %v", other.id, accounts, err)
	}
	_, accounts, err = s.workspaceMemberships(a)
	if err != nil || len(accounts) != 0 {
		t.Fatalf("first issuer lost its account: %+v %v", accounts, err)
	}
	_, accounts, err = s.workspaceMemberships(login("https://id-a.example", "other-subject", "person@example.com"))
	if err != nil || len(accounts) != 0 {
		t.Fatalf("sign-in granted an account: %+v %v", accounts, err)
	}
}

func TestWorkspaceKeepsNonAdminRoleCandidates(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := context.WithValue(context.Background(), core.IdentityRolesKey, []string{"finance", "admin", "anon", "audit"})
	p, err := s.workspaceDirectory.register(ctx, workspacePrincipal{key: "verified-operator"})
	if err != nil {
		t.Fatal(err)
	}
	account, err := s.workspaceDirectory.create(ctx, p, "Account", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspaceDirectory.setMember(ctx, account, p.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	members, err := s.workspaceDirectory.memberships(ctx, p)
	if err != nil || len(members) != 1 {
		t.Fatalf("memberships: %v, %v", members, err)
	}
	scoped := s.workspaceContext(ctx, p, members[0])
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
	if err != nil || len(accounts) != 0 || p.key != workspaceKey("oidc", "https://identity.example", "person#123") {
		t.Fatalf("built-in login mapping: %+v %v", accounts, err)
	}
}

func TestWorkspaceRegistrationBusyCommitRollsBack(t *testing.T) {
	ctx := t.Context()
	dir := testWorkspaceDirectory(t).workspaceDirectory
	dir.db.SetMaxOpenConns(2)
	// Hold a read lock on connection one so that connection two can
	// insert the login but cannot commit it.
	reader, err := dir.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	countSQL := dir.bind("SELECT count(*) FROM {users}")
	var count int
	if err := reader.QueryRowContext(ctx, countSQL).Scan(&count); err != nil {
		t.Fatal(err)
	}
	p := workspacePrincipal{key: workspaceKey("test"), localID: "test"}
	if _, err := dir.registerOnce(ctx, p); !isInternalStoreSQLiteBusyError(err) {
		t.Fatalf("expected a busy transaction, got %v", err)
	}
	// The next borrower of connection two must never see uncommitted work.
	if err := dir.db.QueryRowContext(ctx, countSQL).Scan(&count); err != nil || count != 0 {
		t.Fatalf("an uncommitted login survived: %d, %v", count, err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.register(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := dir.db.QueryRowContext(ctx, countSQL).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one committed login, got %d, %v", count, err)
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
			if err != nil || len(rows) != 0 || p.id == 0 {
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
	account, err := dir.create(ctx, p, "Second account", false)
	if err != nil {
		t.Fatal(err)
	}
	set := func(add bool) {
		t.Helper()
		role := ""
		if add {
			role = "member"
		}
		if ok, err := dir.setMember(ctx, account, member.id, role, 0); !ok || err != nil {
			t.Fatalf("membership update: %v %v", ok, err)
		}
	}
	if _, err := dir.create(ctx, p, "First account", false); err != nil {
		t.Fatal(err)
	}
	set(true)
	_, rows, err := s.workspaceMemberships(memberCtx)
	if err != nil || len(rows) != 1 || rows[0].ID != account {
		t.Fatalf("second account: %+v %v", rows, err)
	}
	if rows[0].MembershipID == member.id {
		set(false)
		set(true)
		_, rows, err = s.workspaceMemberships(memberCtx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("renew fixture membership: %+v %v", rows, err)
		}
	}
	scoped := s.workspaceContext(memberCtx, member, rows[0])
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
	if err != nil || len(rows) != 0 {
		t.Fatalf("first login: %v %+v", err, rows)
	}

	dir := s.workspaceDirectory
	account, err := dir.create(t.Context(), p, "East", false)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = dir.memberships(t.Context(), p)
	if err != nil || len(rows) != 1 {
		t.Fatalf("account grant: %+v %v", rows, err)
	}
	original := rows[0]
	check := func(ctx context.Context, wantSource string) {
		t.Helper()
		owner, _ := artifactUserID(ctx)
		sourceAccount, _ := identityVarString(ctx, "account_id")
		if owner != original.owner() || workAccountID(ctx) != original.account() || sourceAccount != original.account() || auth.UserID(ctx) != wantSource {
			t.Fatalf("work owner %s/%s, source %v/%s", owner, workAccountID(ctx), auth.UserID(ctx), sourceAccount)
		}
	}
	check(s.workspaceContext(first, p, original), strconv.FormatInt(p.id, 10))
	check(s.runOwnerContext(first, original.owner(), "user", original.account(), original.owner()), original.owner())
	if err := dir.init(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := login("west")
	other, rows, err := s.workspaceMemberships(second)
	if err != nil || other.id != p.id || len(rows) != 1 || rows[0] != original {
		t.Fatalf("provider namespace changed a DeepORG grant: %+v %v", rows, err)
	}
	if ok, err := dir.setMember(t.Context(), account, p.id, "", 0); !ok || err != nil {
		t.Fatalf("revoke grant: %v", err)
	}
	after, rows, err := s.workspaceMemberships(first)
	if err != nil || after.id != p.id || len(rows) != 0 {
		t.Fatalf("login restored revoked grant: %+v %v", rows, err)
	}
}

func TestWorkspaceInstallationJWTIsSeparateFromExternalIssuer(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "employee"})
	p, initial, err := s.workspaceMemberships(ctx)
	if err != nil || p.id == 0 || len(initial) != 0 {
		t.Fatalf("installation JWT: %v %+v", err, initial)
	}
	other := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "employee", "iss": "installation-jwt"})
	q, rows, err := s.workspaceMemberships(other)
	if err != nil || p.id == q.id || len(rows) != 0 {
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
	dir := s.workspaceDirectory
	admin, err := dir.register(ctx, workspacePrincipal{key: workspaceKey("admin")})
	if err != nil {
		t.Fatal(err)
	}
	account, err := dir.create(ctx, admin, "Operations", false)
	if err != nil {
		t.Fatal(err)
	}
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
		if ok, err := dir.setMember(ctx, account, p.id, "member", 0); !ok || err != nil {
			t.Fatalf("grant: %v", err)
		}
		rows, err := dir.memberships(ctx, p)
		if err != nil || len(rows) != 1 {
			t.Fatalf("local membership: %v %+v", err, rows)
		}
		return a, p, rows[0]
	}
	a, p, grant := create()
	initial, role, err := s.localWorkLogin(ctx, grant.owner(), grant.account())
	if err != nil || initial == nil || initial.ID != a.ID || initial.ID == grant.owner() || role != "user" {
		t.Fatalf("login was not mapped: %v", err)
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
		t.Fatal("re-inviting the address reused an identity or changed the account")
	}
	if s.backgroundWorkspaceMember(ctx, grant.owner(), grant.account(), "user") {
		t.Fatal("re-invitation restored an earlier background grant")
	}
	if stale := s.ownerContext(ctx, grant.owner(), "user", grant.account()); stale.Err() == nil {
		t.Fatal("the old owner's background context was still active")
	}
	if person, _, err := s.localWorkLogin(ctx, grant.owner(), grant.account()); err != nil || person != nil {
		t.Fatalf("old work resolved to a new login: %v", err)
	}
}

func TestWorkspaceLocalWorkUsesTheCurrentGrantAndScopedRole(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := t.Context()
	const email = "owner@example.com"
	person, err := s.accounts.create(ctx, email, "a long enough password", accountRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.workspaceDirectory.register(ctx, s.localPrincipal(person))
	if err != nil {
		t.Fatal(err)
	}
	creator, err := s.accounts.create(ctx, "creator@example.com", "a long enough password", accountRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := s.workspaceDirectory.register(ctx, s.localPrincipal(creator))
	if err != nil {
		t.Fatal(err)
	}
	account, err := s.workspaceDirectory.create(ctx, registered, "Finance", false)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.workspaceDirectory.setMember(ctx, account, p.id, "member", 0); err != nil || !ok {
		t.Fatalf("initial membership: %v, %v", ok, err)
	}
	memberships, err := s.workspaceDirectory.memberships(ctx, p)
	if err != nil || len(memberships) != 1 || memberships[0].ID != account {
		t.Fatalf("Finance membership: %+v, %v", memberships, err)
	}
	old := memberships[0]
	scoped := s.workspaceContext(ctx, p, old)
	got, id, role, err := s.localRecipient(scoped, email)
	if err != nil || !got.matchesInstance(person.CreatedAt, person.InstanceID) || id != old.owner() || role != accountRoleUser {
		t.Fatalf("recipient grant mismatch: id %q, role %q, %v", id, role, err)
	}
	got, role, err = s.localWorkLogin(ctx, old.owner(), old.account())
	if err != nil || !got.matchesInstance(person.CreatedAt, person.InstanceID) || role != accountRoleUser {
		t.Fatalf("background grant mismatch: role %q, %v", role, err)
	}
	for _, add := range []bool{false, true} {
		role := ""
		if add {
			role = "member"
		}
		ok, err := s.workspaceDirectory.setMember(ctx, account, p.id, role, 0)
		if err != nil || !ok {
			t.Fatalf("membership update: %v, %v", ok, err)
		}
	}
	if stale, _, err := s.localWorkLogin(ctx, old.owner(), old.account()); err != nil || stale != nil {
		t.Fatalf("old work resolved after rejoining: %v, %v", stale != nil, err)
	}
	_, renewed, _, err := s.localRecipient(scoped, email)
	if err != nil || renewed == "" || renewed == old.owner() {
		t.Fatalf("expected a new recipient membership after rejoining: id %q, %v", renewed, err)
	}
}

func TestWorkspaceRevokingTheFirstAccountKeepsOtherGrants(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "operator"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := s.workspaceDirectory
	first, err := dir.create(ctx, p, "First", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := dir.create(ctx, p, "Second", false)
	if err != nil {
		t.Fatal(err)
	}
	_, before, err := s.workspaceMemberships(ctx)
	if err != nil || len(before) != 2 {
		t.Fatalf("memberships: %+v %v", before, err)
	}
	old := before[0]
	if ok, err := dir.setMember(ctx, first, p.id, "", old.MembershipID); !ok || err != nil {
		t.Fatalf("remove the account creator: %v", err)
	}
	signIn, after, err := s.workspaceMemberships(ctx)
	if err != nil || signIn.id != p.id || len(after) != 1 || after[0] != before[1] || after[0].ID != second {
		t.Fatalf("removal changed the login or its other membership: %+v %v", after, err)
	}
	request := httptest.NewRequest(http.MethodPost, routeGraphQL, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	if _, ok := s.authorizeWorkspaceRequest(rec, request); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("unprefixed request moved to another account, status %d", rec.Code)
	}
	request = request.WithContext(context.WithValue(ctx, workspaceRequestedKey{}, second))
	if _, ok := s.authorizeWorkspaceRequest(httptest.NewRecorder(), request); !ok {
		t.Fatal("the other account is unavailable")
	}
	if _, err := dir.setMember(ctx, first, p.id, "admin", old.MembershipID); !errors.Is(err, errWorkspaceAdmin) {
		t.Fatalf("a revoked admin could add themselves back: %v", err)
	}
	if ok, err := dir.setMember(ctx, first, p.id, "admin", 0); !ok || err != nil {
		t.Fatalf("installation admin could not regrant membership: %v", err)
	}
	_, after, err = s.workspaceMemberships(ctx)
	if err != nil || len(after) != 2 || after[0].MembershipID == old.MembershipID {
		t.Fatalf("rejoining reused the old membership: %+v %v", after, err)
	}
	request = request.WithContext(context.WithValue(ctx, workspaceRequestedKey{}, first))
	scoped, ok := s.authorizeWorkspaceRequest(httptest.NewRecorder(), request)
	row := map[string]any{"owner_id": old.owner(), "account_id": old.account()}
	if !ok || s.workOwnerAllowed(scoped.Context(), row, after[0].owner()) {
		t.Fatal("the replacement membership can read the previous owner's private work")
	}
}

func TestWorkspaceVerifiedGroupsAreScopedToAnExplicitAccount(t *testing.T) {
	s := testWorkspaceDirectory(t)
	login := func(claim string) context.Context {
		return externalWorkspaceContext(t, s, jwt.MapClaims{
			"iss": "https://id.example", "sub": "operator", "account_id": claim, "groups": []string{"Finance"},
		})
	}
	p, _, err := s.workspaceMemberships(login(""))
	if err != nil {
		t.Fatal(err)
	}
	dir := s.workspaceDirectory
	first, err := dir.create(t.Context(), p, "First", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dir.create(t.Context(), p, "Second", false); err != nil {
		t.Fatal(err)
	}
	ctx := login(fmt.Sprint(first))
	current, memberships, err := s.workspaceMemberships(ctx)
	if err != nil || len(memberships) != 2 {
		t.Fatalf("memberships: %+v %v", memberships, err)
	}
	if !reviewGroup(s.workspaceContext(ctx, current, memberships[0]), "Finance") {
		t.Fatal("a verified group was lost in its account")
	}
	if reviewGroup(s.workspaceContext(ctx, current, memberships[1]), "Finance") || reviewGroup(s.workspaceContext(login(""), p, memberships[0]), "Finance") {
		t.Fatal("a group was allowed outside its verified account")
	}
}

func TestWorkspaceRejectsOldHomeAccountSchema(t *testing.T) {
	s := testWorkspaceDirectory(t)
	d := s.workspaceDirectory
	if _, err := d.db.ExecContext(t.Context(), d.bind(`ALTER TABLE {accounts} ADD COLUMN home INTEGER NOT NULL DEFAULT 1`)); err != nil {
		t.Fatal(err)
	}
	if err := d.init(t.Context()); !errors.Is(err, errWorkspaceFormat) {
		t.Fatalf("expected fresh store requirement: %v", err)
	}
}

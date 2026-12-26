package serv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/dosco/graphjin/auth/v3"
	"github.com/dosco/graphjin/core/v3"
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

func TestWorkspaceVerifiedLoginAndAmbiguousLegacyAlias(t *testing.T) {
	s := testWorkspaceDirectory(t)
	login := func(issuer, subject, email string) context.Context {
		return externalWorkspaceContext(t, s, jwt.MapClaims{"iss": issuer, "sub": subject, "email": email})
	}
	a := login("https://id-a.example", "same-subject", "person@example.com")
	p, memberships, err := s.workspaceMemberships(a)
	if err != nil || p.id < 1 || len(memberships) != 1 || !memberships[0].Legacy {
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
		t.Fatalf("ambiguous ownership was exposed: %+v %v", accounts, err)
	}
	_, accounts, err = s.workspaceMemberships(login("https://id-a.example", "other-subject", "person@example.com"))
	if err != nil || len(accounts) != 1 {
		t.Fatalf("unique alias could not access legacy account: %+v %v", accounts, err)
	}
}

func TestWorkspaceLegacyAccessRequiresTheRegisteredOwner(t *testing.T) {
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
	p.owner = other.owner
	rows, err := s.workspaceDirectory.memberships(ctx, p, "user")
	if err != nil || len(rows) != 0 {
		t.Fatalf("a changed owner claim selected another registered owner's account: %+v, %v", rows, err)
	}
}

func TestWorkspaceKeepsNonAdminRoleCandidates(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := context.WithValue(context.Background(), core.IdentityRolesKey, []string{"finance", "admin", "anon", "audit"})
	scoped := s.workspaceContext(ctx, workspacePrincipal{id: 1}, workspaceMembership{ID: 2, Version: 1})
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

func TestWorkspaceMembershipGenerationAndConcurrentEnrollment(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "stable"})
	dir := s.workspaceDirectory
	var wg sync.WaitGroup
	const logins = 6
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
	set(false)
	set(true)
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

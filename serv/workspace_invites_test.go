package serv

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func TestWorkspaceAccessPreviewBindsAffectedInvitations(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	d, ctx := s.workspaceDirectory, t.Context()
	issue := func(email string) string {
		t.Helper()
		_, token, err := s.issueWorkspaceInvite(ctx, admin, workspaceInvite{Email: email, Role: "member"}, "")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	original := issue("first@example.test")
	policy, err := d.currentPolicy(ctx, admin.account)
	if err != nil {
		t.Fatal(err)
	}
	patch := workspaceAccessPatch{
		Version:     policy.Version,
		Memberships: []workspaceMembershipEdit{{User: strconv.FormatInt(admin.user, 10), Role: "member"}},
	}
	actor := accessAuditActor{userID: admin.user, membershipID: admin.membership}
	review := func(want int) {
		t.Helper()
		patch.Review = ""
		once, err := s.previewWorkspaceAccess(ctx, admin.account, actor, patch)
		if err != nil || once.InvitesLost != want {
			t.Fatalf("invitation impact: %+v, %v", once, err)
		}
		patch.Review = once.Review
	}
	review(1)
	replacement := issue("first@example.test")
	if _, err := s.applyAccessPatch(ctx, admin.account, actor, patch); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("review accepted different invitation with same count: %v", err)
	}
	added := issue("second@example.test")
	review(2)
	for _, token := range []string{replacement, added} {
		if _, err := d.loadWorkspaceInvite(ctx, d.db, token); err != nil {
			t.Fatalf("preview retired an invitation: %v", err)
		}
	}
	if _, err := s.applyAccessPatch(ctx, admin.account, actor, patch); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{original, replacement, added} {
		if _, err := d.loadWorkspaceInvite(ctx, d.db, token); !errors.Is(err, errWorkspaceInvite) {
			t.Fatalf("demotion left invitation usable: %v", err)
		}
	}
}

const inviteTestPassword = "correct horse battery staple"

func workspaceInviteFixture(t *testing.T) (*graphjinService, workspaceAdministration) {
	t.Helper()
	s := testWorkspaceDirectory(t)
	ctx := context.Background()
	login, err := s.accounts.create(ctx, "account-admin@example.test", inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	p, err := d.register(ctx, s.localPrincipal(login))
	if err != nil {
		t.Fatal(err)
	}
	account, err := d.create(ctx, p, "Finance")
	if err != nil {
		t.Fatal(err)
	}
	memberships, err := d.memberships(ctx, p)
	if err != nil || len(memberships) != 1 {
		t.Fatalf("account membership: %v, %v", memberships, err)
	}
	return s, workspaceAdministration{account: account, user: p.id, membership: memberships[0].MembershipID}
}

func TestWorkspaceInviteAcceptanceAndRollback(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	ctx := context.Background()
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, admin.account)
	if err != nil {
		t.Fatal(err)
	}
	policy.SourceCeiling = map[string]bool{"app": false}
	policy.LabelRoles = []string{"user"}
	policy.Labels = []workspaceAccessLabel{{ID: "reader", Name: "Reader", Role: "user", Sources: map[string]bool{"app": false}}}
	policy.Teams = []workspaceTeam{{ID: "finance", Name: "Finance"}}
	policy.DefaultLabel = "reader"
	if _, err := d.savePolicy(ctx, admin.account, 0, policy); err != nil {
		t.Fatal(err)
	}
	invite, token, err := s.issueWorkspaceInvite(ctx, admin,
		workspaceInvite{Email: "new@example.test", Role: "admin", Label: "reader", Team: "finance"}, "Add Finance teammate")
	if err != nil {
		t.Fatal(err)
	}
	record, err := d.loadWorkspaceInvite(ctx, d.db, token)
	if err != nil || record.ID != invite.ID {
		t.Fatalf("invitation: %+v, %v", record, err)
	}
	login, err := newLocalAccount(record.Email, inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.ExecContext(ctx, d.bind(`CREATE TRIGGER fail_audit BEFORE INSERT ON {accessAudit}
		WHEN NEW.action='account_invite_accepted' BEGIN SELECT RAISE(ABORT, 'test audit failure'); END`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.acceptWorkspaceInvite(ctx, token, record, workspacePrincipal{}, login); err == nil {
		t.Fatal("acceptance without an audit must fail")
	}
	if person, err := s.accounts.current(ctx, login.ID); person != nil || err != nil {
		t.Fatalf("failed acceptance created a login: %v, %v", person != nil, err)
	}
	if _, err := d.user(ctx, s.localPrincipal(login).key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed acceptance created a user: %v", err)
	}
	if _, err := s.recoverWorkspaceInvite(ctx, s.localPrincipal(login), admin.account, invite.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rolled back acceptance left a receipt: %v", err)
	}
	if _, err := d.db.ExecContext(ctx, "DROP TRIGGER fail_audit"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := s.acceptWorkspaceInvite(ctx, token, record, workspacePrincipal{}, login)
			results <- err
		})
	}
	wg.Wait()
	close(results)
	var successes, used int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, errWorkspaceInvite):
			used++
		default:
			t.Fatalf("unexpected acceptance error: %v", err)
		}
	}
	if successes != 1 || used != 1 {
		t.Fatalf("accepted %d times, single-use errors %d", successes, used)
	}
	person, err := s.accounts.current(ctx, login.ID)
	if err != nil || person == nil || person.Role != accountRoleUser {
		t.Fatalf("an account admin invite must create a regular installation login: %v", err)
	}
	p := s.localPrincipal(person)
	p.id, err = d.user(ctx, p.key)
	if err != nil {
		t.Fatal(err)
	}
	memberships, err := d.memberships(ctx, p)
	if err != nil || len(memberships) != 1 || memberships[0].Role != "admin" {
		t.Fatalf("accepted membership: %v, %v", memberships, err)
	}
	current, err := d.currentPolicy(ctx, admin.account)
	if err != nil {
		t.Fatal(err)
	}
	member := memberships[0].owner()
	if user, err := s.recoverWorkspaceInvite(ctx, p, admin.account, invite.ID); err != nil || user != strconv.FormatInt(p.id, 10) {
		t.Fatalf("committed acceptance recovery: %q, %v", user, err)
	}
	rights, ok := current.Teams[0].Members[member]
	if current.Assignments[member] != "reader" || !ok || rights.Review || rights.Publish {
		t.Fatalf("invite did not assign the label and ordinary team membership: %v, %v", current.Assignments, current.Teams)
	}
	history, err := d.accessHistory(ctx, admin.account, 0, 2)
	if err != nil || len(history) != 2 || history[0].Action != "account_invite_accepted" ||
		history[0].MembershipID != member || history[1].Comment != "Add Finance teammate" {
		t.Fatalf("invitation audit: %v, %v", history, err)
	}
}

func TestWorkspaceInviteAcceptanceRacesWithdrawal(t *testing.T) {
	for _, action := range []string{"replace", "revoke"} {
		t.Run(action, func(t *testing.T) {
			s, admin := workspaceInviteFixture(t)
			ctx := t.Context()
			d := s.workspaceDirectory
			choices := workspaceInvite{Email: "race@example.test", Role: "member"}
			issued, token, err := s.issueWorkspaceInvite(ctx, admin, choices, "")
			if err != nil {
				t.Fatal(err)
			}
			record, err := d.loadWorkspaceInvite(ctx, d.db, token)
			if err != nil {
				t.Fatal(err)
			}
			login, err := newLocalAccount(choices.Email, inviteTestPassword, accountRoleUser)
			if err != nil {
				t.Fatal(err)
			}
			withdrawn := make(chan error, 1)
			start := make(chan struct{})
			go func() {
				<-start
				if action == "replace" {
					_, _, err := s.issueWorkspaceInvite(ctx, admin, choices, "Replace link")
					withdrawn <- err
					return
				}
				withdrawn <- d.revokeWorkspaceInvite(ctx, admin, issued.ID, "Revoke link")
			}()
			close(start)
			user, accepted := s.acceptWorkspaceInvite(ctx, token, record, workspacePrincipal{}, login)
			withdrawal := <-withdrawn
			recovered, recoveryErr := s.recoverWorkspaceInvite(ctx, s.localPrincipal(login), admin.account, issued.ID)
			switch {
			case accepted == nil:
				expected := errWorkspaceInvite
				if action == "replace" {
					expected = errInviteMember
				}
				if !errors.Is(withdrawal, expected) || recoveryErr != nil || recovered != user {
					t.Fatalf("accepted invitation: withdrawal %v, recovery %q (%v)", withdrawal, recovered, recoveryErr)
				}
			case withdrawal == nil:
				if !errors.Is(accepted, errWorkspaceInvite) || !errors.Is(recoveryErr, sql.ErrNoRows) {
					t.Fatalf("withdrawn invitation: acceptance %v, recovery %v", accepted, recoveryErr)
				}
				if person, err := s.accounts.current(ctx, login.ID); person != nil || err != nil {
					t.Fatalf("withdrawn invitation created a login: %v, %v", person != nil, err)
				}
			default:
				t.Fatalf("neither operation committed: acceptance %v, withdrawal %v", accepted, withdrawal)
			}
		})
	}
}

func TestWorkspaceInviteExpiryReplacementAndRevocation(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	ctx := context.Background()
	d := s.workspaceDirectory
	issue := func() (workspaceInvite, string) {
		t.Helper()
		invite, token, err := s.issueWorkspaceInvite(ctx, admin, workspaceInvite{Email: "casey@example.test", Role: "member"}, "")
		if err != nil {
			t.Fatal(err)
		}
		return invite, token
	}
	gone := func(token string) {
		t.Helper()
		if _, err := d.loadWorkspaceInvite(ctx, d.db, token); !errors.Is(err, errWorkspaceInvite) {
			t.Fatalf("invitation should be unavailable: %v", err)
		}
	}
	_, old := issue()
	current, token := issue()
	gone(old)
	if err := d.revokeWorkspaceInvite(ctx, admin, current.ID, "Withdraw Finance access"); err != nil {
		t.Fatal(err)
	}
	gone(token)
	expired, token := issue()
	if _, err := d.db.ExecContext(ctx, d.bind(`UPDATE {invites} SET expires_at=? WHERE id=?`), time.Now().Unix()-1, expired.ID); err != nil {
		t.Fatal(err)
	}
	gone(token)
	_, token = issue()
	for _, role := range []string{"member", "admin"} {
		if _, err := d.setMember(ctx, admin.account, admin.user, role, 0); err != nil {
			t.Fatal(err)
		}
	}
	gone(token)
}

func TestWorkspaceInviteAuthorityDoesNotReturnWithInstallationAdminRole(t *testing.T) {
	s, accountAdmin := workspaceInviteFixture(t)
	ctx := context.Background()
	d := s.workspaceDirectory
	issuer, err := s.accounts.create(ctx, "issuer@example.test", inviteTestPassword, accountRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := s.accounts.create(ctx, "operator@example.test", inviteTestPassword, accountRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.register(ctx, s.localPrincipal(issuer))
	if err != nil {
		t.Fatal(err)
	}
	admin := workspaceAdministration{account: accountAdmin.account, user: p.id, installation: true}
	invite := workspaceInvite{Email: "casey@example.test", Role: "member"}
	_, oldToken, err := s.issueWorkspaceInvite(ctx, admin, invite, "")
	if err != nil {
		t.Fatal(err)
	}
	record, err := d.loadWorkspaceInvite(ctx, d.db, oldToken)
	if err != nil || record.IssuerMember != 0 {
		t.Fatalf("expected an invitation authorized by the installation role: %+v, %v", record, err)
	}
	for _, role := range []string{accountRoleUser, accountRoleAdmin} {
		if _, err := s.accounts.setRole(ctx, issuer.Email, role, operator.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.checkWorkspaceInvite(ctx, d.db, record); !errors.Is(err, errWorkspaceInvite) {
			t.Fatalf("old invitation was available after assigning role %q: %v", role, err)
		}
	}
	_, freshToken, err := s.issueWorkspaceInvite(ctx, admin, invite, "")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := d.loadWorkspaceInvite(ctx, d.db, freshToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.checkWorkspaceInvite(ctx, d.db, fresh); err != nil {
		t.Fatalf("a fresh invitation from the restored admin was refused: %v", err)
	}
}

func TestWorkspaceInviteEarlierExternalDirectoryEntryRequiresAdmission(t *testing.T) {
	s, _ := workspaceInviteFixture(t)
	s.conf().storePath = "test.sqlite3"
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{
		"iss": "https://login.example.test", "sub": "previously-observed", "email": "casey@example.test", "email_verified": true,
	})
	p, ok, err := s.workspacePrincipal(ctx)
	if !ok || err != nil {
		t.Fatalf("identify the earlier login: %v, %v", ok, err)
	}
	if p, err = s.workspaceDirectory.register(ctx, p); err != nil || p.id == 0 {
		t.Fatalf("seed an entry from before invite-only admission: %v, %v", p.id, err)
	}
	if err := s.admitWorkspaceLogin(ctx, p.key, "casey@example.test", true); !errors.Is(err, errInviteRequired) {
		t.Fatalf("directory entry allowed sign-in without an invitation: %v", err)
	}
	if caller, _, err := s.workspaceMemberships(ctx); err != nil || caller.id != 0 {
		t.Fatalf("directory entry allowed account access without admission: %v, %v", caller.id, err)
	}
}

func TestWorkspaceInviteVerifiedExternalIdentityDoesNotSelfEnroll(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	s.conf().storePath = "test.sqlite3"
	ctx := context.Background()
	d := s.workspaceDirectory
	email := "existing-oidc@example.test"
	claims := func(verified bool) jwt.MapClaims {
		return jwt.MapClaims{
			"iss": "https://login.example.test", "sub": "immutable-id", "email": strings.ToUpper(email), "email_verified": verified,
		}
	}
	login := func(verified bool) context.Context {
		return externalWorkspaceContext(t, s, claims(verified))
	}
	verifySession := func(verified bool, expected int) {
		t.Helper()
		ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
		if err != nil {
			t.Fatal(err)
		}
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims(verified)).SignedString([]byte(accountsTestSecret))
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, routeAuthSession, strings.NewReader(`{"token":"`+token+`"}`))
		request.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		s.startConsoleSession(reply, request, ah)
		if reply.Code != expected || (len(reply.Result().Cookies()) != 0) != (expected == http.StatusOK) {
			t.Fatalf("console session status %d, want %d", reply.Code, expected)
		}
	}
	verified := login(true)
	p, _, err := s.workspacePrincipal(verified)
	if err != nil || p.key == "" {
		t.Fatalf("verified identity: %+v, %v", p, err)
	}
	if err := s.admitWorkspaceLogin(verified, p.key, email, true); !errors.Is(err, errInviteRequired) {
		t.Fatalf("uninvited sign-in: %v", err)
	}
	verifySession(true, http.StatusForbidden)
	if caller, _, err := s.workspaceMemberships(verified); err != nil || caller.id != 0 {
		t.Fatalf("unknown bearer was enrolled: %+v, %v", caller, err)
	}
	_, token, err := s.issueWorkspaceInvite(ctx, admin, workspaceInvite{Email: email, Role: "member"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.admitWorkspaceLogin(verified, p.key, email, true); err != nil {
		t.Fatal(err)
	}
	verifySession(false, http.StatusForbidden)
	verifySession(true, http.StatusOK)
	record, err := d.loadWorkspaceInvite(ctx, d.db, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.acceptWorkspaceInvite(login(false), token, record, p, nil); !errors.Is(err, errInviteSignIn) {
		t.Fatalf("unverified email could join: %v", err)
	}
	if _, err := d.user(ctx, p.key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("verifying the provider session registered the user: %v", err)
	}
	user, err := s.acceptWorkspaceInvite(verified, token, record, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, memberships, err := s.workspaceMemberships(verified)
	if err != nil || len(memberships) != 1 || memberships[0].ID != admin.account {
		t.Fatalf("accepted user: %+v, %v", memberships, err)
	}
	if _, err := d.setMember(ctx, admin.account, got.id, "", 0); err != nil {
		t.Fatal(err)
	}
	current, memberships, err := s.workspaceMemberships(verified)
	if err != nil || current.id != got.id || len(memberships) != 0 || user == "" {
		t.Fatalf("login after membership withdrawal: %+v, %+v, %v", current, memberships, err)
	}
	if err := s.admitWorkspaceLogin(verified, p.key, email, false); err != nil {
		t.Fatalf("known login must not require another invite: %v", err)
	}
	verifySession(true, http.StatusOK)
}

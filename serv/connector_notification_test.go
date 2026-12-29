package serv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestConnectorOwnerNotification(t *testing.T) {
	svc := newNotificationService(t)
	ctx := metricMember("owner", "account-a")
	db, kind, _, _ := svc.artifactDB()
	st := extensionStore{service: svc, owner: capabilityMemberKey(ctx), db: db, kind: kind, schema: svc.conf().Core.EffectiveArtifactsConfig().Schema}
	v := extensionView{ID: "c1", Scope: "account", instance: "secret-instance", extensionDefinition: extensionDefinition{Kind: "mcp", Name: "Docs", URL: "https://secret-host.example"}}
	for _, err := range []error{nil, errSkillChanged, context.Canceled, errSignInRequired, errSignInRequired} {
		if e := st.observe(ctx, v, "call", "secret-tool", time.Now(), err); e != nil {
			t.Fatal(e)
		}
	}
	rows, err := svc.listNotifications(ctx, false, 0, "")
	raw, _ := json.Marshal(rows)
	if err != nil || len(rows) != 1 || rows[0]["kind"] != "connector_issue" || !strings.Contains(string(raw), "Sign in again") || strings.Contains(string(raw), "secret-") {
		t.Fatalf("notifications %s %v", raw, err)
	}
	retired := v
	retired.Revision = "old-revision"
	if err := st.observe(ctx, retired, "check", "", time.Now(), errToolsChanged); err != nil {
		t.Fatal(err)
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if err := st.observe(expired, v, "call", "", time.Now(), errSkillChanged); err != nil {
		t.Fatal(err)
	}
	rows, err = svc.listNotifications(ctx, false, 0, "")
	raw, _ = json.Marshal(rows)
	if err != nil || len(rows) != 2 || !strings.Contains(string(raw), "timed out") {
		t.Fatalf("missing timeout alert %s %v", raw, err)
	}
	for _, other := range []context.Context{metricMember("other", "account-a"), metricMember("owner", "account-b")} {
		if rows, err := svc.listNotifications(other, false, 0, ""); err != nil || len(rows) != 0 {
			t.Fatalf("wrong Inbox %+v %v", rows, err)
		}
	}
	for _, scope := range []string{"account", "installation"} {
		v.CredentialScope = scope
		if owner, _ := st.connectionRecipient(ctx, v); owner != "" {
			t.Fatal("shared alert defaulted to caller")
		}
	}
}

func TestConnectorSharedOwnerStillAuthorized(t *testing.T) {
	directoryService, admin := workspaceInviteFixture(t)
	s := newNotificationService(t)
	s.accounts, s.workspaceDirectory = directoryService.accounts, directoryService.workspaceDirectory
	d := s.workspaceDirectory
	ctx := t.Context()
	create := func(email string) (workspacePrincipal, workspaceMembership) {
		t.Helper()
		a, err := s.accounts.create(ctx, email, inviteTestPassword, accountRoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		p, err := d.register(ctx, s.localPrincipal(a))
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := d.setMember(ctx, admin.account, p.id, "admin", 0); !ok || err != nil {
			t.Fatal(err)
		}
		m, err := d.memberships(ctx, p)
		if err != nil || len(m) != 1 {
			t.Fatal(err)
		}
		return p, m[0]
	}
	first, m := create("primary-setup@example.test")
	second, n := create("other-setup@example.test")
	scoped := s.workspaceContext(ctx, second, n)
	st := extensionStore{service: s, directory: d}
	v := extensionView{contact: first.key, extensionDefinition: extensionDefinition{CredentialScope: "installation"}}
	check := func(want string) {
		t.Helper()
		if owner, account := st.connectionRecipient(scoped, v); owner != want || account != m.account() {
			t.Fatalf("wrong %s recipient %s in %s, want %s", v.CredentialScope, owner, account, want)
		}
	}
	check(m.owner())
	v.ID, v.Name = "docs", "Docs"
	st.notifyConnectionOwner(scoped, v, capabilityEvent{Outcome: "sign_in", connection: "docs"})
	rows, err := s.listNotifications(s.workspaceContext(ctx, first, m), false, 0, "")
	if err != nil || len(rows) != 1 || rows[0]["link"] != "/admin/setup?extensions=1&connector=docs" {
		t.Fatalf("setup owner's Inbox %v %v", rows, err)
	}
	if rows, err := s.listNotifications(scoped, false, 0, ""); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected alert in caller's Inbox %v %v", rows, err)
	}
	v.CredentialScope, v.contact = "account", m.owner()
	check(m.owner())
	if ok, err := d.setMember(ctx, admin.account, first.id, "member", 0); !ok || err != nil {
		t.Fatal(err)
	}
	if owner, _ := st.connectionRecipient(scoped, v); owner == m.owner() || owner == "" {
		t.Fatal("failed to replace demoted owner")
	}
	v.CredentialScope, v.contact = "installation", first.key
	check(m.owner())
	if _, err := s.accounts.change(ctx, "primary-setup@example.test", func(a *localAccount) error { a.Role = accountRoleUser; return nil }); err != nil {
		t.Fatal(err)
	}
	check(n.owner())
}

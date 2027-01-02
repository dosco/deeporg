package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

func TestPermissionSelectiveAccountEdit(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	ctx := t.Context()
	member := permissionMember(f.ops)
	admin := permissionActor{workspaceAdministration: workspaceAdministration{account: f.ops.ID, installation: true}, manage: true}
	people, err := d.members(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range people {
		if p.Role == "admin" {
			admin.membership, _ = positiveWorkspaceID(p.ID)
			admin.user = p.UserID
		}
	}
	actor := accessAuditActor{userID: admin.user}
	scope := recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}
	delegate := func() permissionView {
		return applyPermission(t, s, f.scope(ctx, f.ops), member, permissionCommand{Action: "delegate", Scope: &scope, Name: "My ticket", Limit: 10, Expires: time.Now().Add(time.Hour).Unix()})
	}
	open := func(p permissionView, want bool) {
		t.Helper()
		out, err := s.usePermission(f.scope(ctx, f.ops), member, permissionUse{p.ID, p.Authority, taskRandomHex(), "open"})
		if want && (err != nil || out.Data["status"] != "open") || !want && !errors.Is(err, errPermissionEnded) {
			t.Fatalf("open %s wanted %t: %v", p.Kind, want, err)
		}
	}
	p := delegate()
	r := applyPermission(t, s, ctx, admin, permissionCommand{Action: "define", Name: "Fixed", Scope: &scope, Role: "user", MaxHours: 24})
	admin.installation = false
	temp := applyPermission(t, s, ctx, admin, permissionCommand{Action: "issue", Recipient: f.ops.owner(), Report: r.ID, Limit: 10, Expires: time.Now().Add(time.Hour).Unix()})
	current, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Changing a name, unrelated team rights and write access does not
	// withdraw either read. Both must keep their original authority.
	current.Teams[0].Members[f.ops.owner()] = workspaceTeamRights{Publish: true}
	current.Labels[0].Name = "Renamed"
	current.SourceCeiling["ops"] = false
	current, err = d.savePolicy(ctx, f.ops.ID, 0, current)
	if err != nil {
		t.Fatal(err)
	}
	open(p, true)
	open(temp, true)
	patch := workspaceAccessPatch{Version: current.Version, Assignments: map[string]*string{f.ops.owner(): nil}}
	preview, err := s.previewWorkspaceAccess(ctx, f.ops.ID, actor, patch)
	if err != nil || preview.Permissions.Tasks != 1 || preview.Permissions.Temporary != 0 || preview.Permissions.Reasons["data_role_changed"] != 1 {
		t.Fatal(preview, err)
	}
	raw, _ := json.Marshal(preview)
	if strings.Contains(string(raw), p.ID) || strings.Contains(string(raw), "My ticket") {
		t.Fatal("private task leaked")
	}
	patch.Review = preview.Review
	second := delegate()
	if _, err = s.applyAccessPatch(ctx, f.ops.ID, actor, patch); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatal("missed new grant", err)
	}
	preview, err = s.previewWorkspaceAccess(ctx, f.ops.ID, actor, patch)
	if err != nil || preview.Permissions.Tasks != 2 {
		t.Fatal(preview, err)
	}
	patch.Review = preview.Review
	open(p, true)
	saved, err := s.applyAccessPatch(ctx, f.ops.ID, actor, patch)
	if err != nil {
		t.Fatal(err)
	}
	open(temp, true)
	// Restore the previous policy before trying either task again.
	current.Version = saved.Version
	current, err = d.savePolicy(ctx, f.ops.ID, 0, current)
	if err != nil {
		t.Fatal(err)
	}
	open(p, false)
	open(second, false)
	open(temp, true)
	patch = workspaceAccessPatch{Version: current.Version, Ceiling: &workspaceAccessCeiling{SourceCeiling: map[string]bool{}, LabelRoles: []string{"user"}}}
	preview, err = s.previewWorkspaceAccess(ctx, f.ops.ID, actor, patch)
	if err != nil || preview.Permissions.Tasks != 0 || preview.Permissions.Temporary != 1 || preview.Permissions.Reports != 1 || preview.Permissions.Reasons["source_access_lost"] != 2 {
		t.Fatalf("%+v %v", preview, err)
	}
	patch.Review = preview.Review
	if _, err = s.applyAccessPatch(ctx, f.ops.ID, actor, patch); err != nil {
		t.Fatal(err)
	}
	open(temp, false)
}

func TestPermissionProfileEditStopsOnlyWrites(t *testing.T) {
	_, s, ctx, a := newPermissionOwner(t)
	d := s.workspaceDirectory
	current, err := d.currentPolicy(ctx, a.account)
	if err != nil {
		t.Fatal(err)
	}
	check := recordScope{Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}}
	draft := permissionCommand{Action: "delegate", Scope: &check, Name: "Order", Limit: 1, Expires: time.Now().Add(time.Hour).Unix()}
	read := applyPermission(t, s, ctx, a, draft)
	check.From, check.To = "open", "closed"
	write := applyPermission(t, s, ctx, a, draft)
	proposed, err := s.usePermission(ctx, a, permissionUse{write.ID, write.Authority, taskRandomHex(), "propose"})
	if err != nil || proposed.Grant.State != "exhausted" {
		t.Fatal(proposed, err)
	}
	label := current.Labels[0]
	label.Sources = map[string]bool{"app": false}
	if _, err := s.applyAccessPatch(ctx, a.account, accessAuditActor{}, workspaceAccessPatch{Version: current.Version, Labels: []workspaceAccessLabel{label}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []permissionView{write, read} {
		got, err := d.permission(ctx, d.db, a.account, p.ID)
		if err != nil || got.Invalidated != (p.ID == write.ID) || (got.Authority != p.Authority) != got.Invalidated {
			t.Fatal("unexpected grant change", got, err)
		}
	}
}

func TestPermissionUsageRoutes(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	conf := *s.conf()
	conf.AccessUsageDays = 90
	s.setConf(&conf)
	ctx := f.scope(t.Context(), f.ops)
	read := func(m workspaceMembership) workspaceStandingReview {
		policy, err := d.currentPolicy(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		active, err := d.members(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out workspaceStandingReview
		s.addStandingUsage(ctx, m.ID, policy, active, &out)
		return out
	}
	run := func(c context.Context) {
		t.Helper()
		if _, err := s.gj().GraphQL(c, `query { one: tickets(id:42) {id status} }`, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	run(context.WithValue(ctx, auditDryRunKey{}, true))
	if _, err := s.explainWorkspaceRow(ctx, rowAccessQuestion{"update", "ops", "tickets", "42"}); err != nil {
		t.Fatal(err)
	}
	p := applyPermission(t, s, ctx, permissionMember(f.ops), permissionCommand{Action: "delegate", Name: "Check", Limit: 1, Expires: time.Now().Add(time.Hour).Unix(), Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}})
	if r := read(f.ops); len(r.Usage) != 1 || r.Usage[0].Read != "" {
		t.Fatal("probe or preview counted", r)
	}
	if _, err := s.usePermission(ctx, permissionMember(f.ops), permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}); err != nil {
		t.Fatal(err)
	}
	var audits int
	bot := withRunThreadProfile(withAgentCaller(ctx), "private-bot")
	run(core.WithExecutionAudit(bot, func(context.Context, core.ExecutionAudit) { audits++ }))
	run(bot)
	run(withUsagePath(ctx, "saved"))
	run(s.runOwnerContext(t.Context(), f.ops.owner(), "user", f.ops.account(), "private-service"))
	run(withRunOrigin(withAgentCaller(ctx), runOrigin{Origin: approvalOriginRoutine, Profile: "private-bot"}))
	s.observeConnector(ctx, extensionView{ID: "private-connector"}, "private-bot", false)
	s.observeConnector(ctx, extensionView{ID: "private-connector"}, "private-bot", true)
	s.observeDocument(ctx, documentView{Snapshot: documentSnapshot{Results: map[string]documentResult{"private": {Source: "ops", Rows: []map[string]json.RawMessage{{"secret": json.RawMessage("1")}}}}, CachedAt: map[string]time.Time{"private": time.Now()}}}, false)
	out := read(f.ops)
	raw, _ := json.Marshal(out)
	if audits != 1 || len(out.Usage) != 2 || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret") {
		t.Fatal(audits, string(raw))
	}
	paths := map[string]int{}
	for _, r := range out.Usage {
		if r.Membership != f.ops.owner() {
			t.Fatal(r)
		}
		for _, a := range r.Activity {
			paths[a.Via]++
			if (a.Via == "agent" || a.Via == "schedule" || a.Via == "connector") && a.Actor != "Bot "+documentHash(f.ops.ID, "private-bot")[:12] || a.Via == "api" && !strings.HasPrefix(a.Actor, "Service ") || a.Via == "document" && !a.Cached || a.Via == "connector" && (a.Read == "" || a.Write == "") {
				t.Fatal(a)
			}
		}
	}
	for _, path := range []string{"agent", "api", "schedule", "saved", "document", "delegated", "connector"} {
		if paths[path] != 1 {
			t.Fatal(path, string(raw))
		}
	}
	if r := read(f.finance); len(r.Usage) != 1 || len(r.Usage[0].Activity) != 0 {
		t.Fatal("cross account", r)
	}
	for _, role := range []string{"", "member"} {
		if ok, err := d.setMember(ctx, f.ops.ID, f.principal.id, role, 0); !ok || err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range read(f.ops).Usage {
		if len(entry.Activity) != 0 || entry.Membership == f.ops.owner() {
			t.Fatal("new membership inherited past activity", entry)
		}
	}
}

func TestPermissionUsageHeldBotWrite(t *testing.T) {
	_, s, ctx, a := newPermissionOwner(t)
	conf := *s.conf()
	conf.AccessUsageDays = 90
	s.setConf(&conf)
	m := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	ctx = s.scopeWorkspacePolicy(ctx, m, false)
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	bot := withRunThreadProfile(withAgentCaller(ctx), "hidden-bot")
	_, p, err := rt.(*serviceAgentRuntime).ProposeWrite(bot, map[string]any{"query": approvalTestWrite})
	if err != nil || p == nil {
		t.Fatal("expected held write", err)
	}
	read := func() []usageActivity {
		t.Helper()
		d := s.workspaceDirectory
		policy, err := d.currentPolicy(ctx, a.account)
		if err != nil {
			t.Fatal(err)
		}
		people, err := d.members(ctx, a.account)
		if err != nil {
			t.Fatal(err)
		}
		var out workspaceStandingReview
		s.addStandingUsage(ctx, a.account, policy, people, &out)
		if len(out.Usage) != 1 {
			t.Fatal(out)
		}
		return out.Usage[0].Activity
	}
	if got := read(); len(got) != 0 {
		t.Fatal("proposal counted before execution", got)
	}
	row, err := s.decideApproval(ctx, p.ID, "approve", p.Hash)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(row)
	if strings.Contains(string(raw), "usage_actor") || strings.Contains(string(raw), "hidden-bot") {
		t.Fatal("private actor metadata escaped")
	}
	if got := read(); len(got) != 1 || got[0].Via != "approval" || got[0].Actor != usageActor(bot, m, "") || got[0].Write == "" {
		t.Fatal("expected original bot on approved write", got)
	}
}

func TestPermissionInstallationConfigHistory(t *testing.T) { exercisePermissionHistory(t) }

func exercisePermissionHistory(t *testing.T) {
	t.Helper()
	s := testWorkspaceDirectory(t)
	ctx := t.Context()
	conf := *s.conf()
	conf.SetStore("test", testSealKey)
	s.setConf(&conf)
	st := s.accounts.store
	if err := migrateStore(ctx, st.db, st.dbType, defaultStoreSchema, "config"); err != nil {
		t.Fatal(err)
	}
	write := func(doc string) string {
		t.Helper()
		if err := writeStoredConfig(ctx, st, testSealKey, doc); err != nil {
			t.Fatal(err)
		}
		v, err := storedConfigVersion(ctx, st)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	const base = `sources:
  - name: ops
    kind: database
    type: sqlite
    access:
      read: account
      grants:
        - role: user
          tables: [{name: tickets, columns: [status]}]
        - role: analyst
          tables: [{name: tickets, columns: [id]}]
  - name: other
    kind: database
    type: sqlite
    access: { read: public }
`
	p := permission{Kind: "report", Scope: recordScope{Source: "ops", Table: "tickets"}, Role: "user", Config: write(base)}
	enabled := base + "permission_workflows: {team_reports: true, bot_checks: true, report_sections: true}\n"
	team := p
	team.Kind, team.Config = teamReportGrant, write(enabled)
	check := team
	check.Kind = botCheckGrant
	single := team
	single.Kind = sectionPreviewGrant
	group := single
	group.Batch = "batch"
	// Removing an explicit true was a withdrawal under the old default.
	// Never reuse a new grant's cached proof to revive such a grant.
	write(base)
	repeated := write(enabled)
	for _, grant := range []permission{check, single, team, group} {
		current := grant
		current.WorkflowsDefaultOn = true
		if !s.permissionConfigCurrent(ctx, current, repeated) || s.permissionConfigCurrent(ctx, grant, repeated) {
			t.Fatalf("wrong default for %s (batch %q)", grant.Kind, grant.Batch)
		}
	}
	for _, grant := range []*permission{&check, &single, &team, &group} {
		grant.Config, grant.WorkflowsDefaultOn = repeated, true
	}
	write(strings.Replace(enabled, "team_reports: true", "team_reports: false", 1))
	restored := write(base)
	// Exercise both directions of the cache key with identical source facts.
	for _, grant := range []permission{p, check, single, team, group} {
		if got := s.permissionConfigCurrent(ctx, grant, restored); got != (grant.Kind != teamReportGrant && grant.Batch == "") {
			t.Fatalf("wrong workflow proof for %s (batch %q): %v", grant.Kind, grant.Batch, got)
		}
	}
	write(base)
	unrelated := strings.Replace(strings.Replace(base, "read: public", "read: account", 1), "columns: [id]", "columns: [status]", 1) + "access_usage_days: 30\n"
	current := write(unrelated)
	if !s.permissionConfigCurrent(ctx, p, current) {
		t.Fatal("other role, source or retention change stopped report")
	}
	teammate := p
	teammate.Kind, teammate.Issuer, teammate.Recipient = "record", 101, 102
	teammate.RecipientRole = "support"
	if !s.permissionConfigCurrent(ctx, teammate, current) {
		t.Fatal("a third role stopped a teammate task")
	}
	teammate.RecipientRole = "analyst"
	if s.permissionConfigCurrent(ctx, teammate, current) {
		t.Fatal("missed change to recipient's read rule")
	}
	other := p
	other.Role = "analyst"
	if s.permissionConfigCurrent(ctx, other, current) {
		t.Fatal("changed access reused another role's proof")
	}
	other = p
	other.Scope.Source = "other"
	if s.permissionConfigCurrent(ctx, other, current) {
		t.Fatal("changed source reused another source's proof")
	}
	write(strings.Replace(unrelated, "columns: [status]", "columns: [id]", 1))
	current = write(unrelated)
	if s.permissionConfigCurrent(ctx, p, current) {
		t.Fatal("restoring settings revived a withdrawn permission")
	}
	p.Config = current
	if !s.permissionConfigCurrent(ctx, p, current) {
		t.Fatal("fresh authorization rejected")
	}
	if s.permissionConfigCurrent(ctx, p, "999") {
		t.Fatal("accepted missing history")
	}
}

func TestPermissionCompiledRuleDependencies(t *testing.T) { exercisePermissionRules(t) }

func exercisePermissionRules(t *testing.T) {
	t.Helper()
	f := newWorkspaceAccessFixture(t)
	scope := permissionConfigScope{source: "ops", table: "tickets", role: "user", fields: "status"}
	const base = `sources:
  - name: ops
    kind: database
    type: sqlite
    access:
      read: account
      grants:
        - role: user
          tables:
            - {name: tickets, columns: [id, status]}
            - {name: customers, filter: '{region: {eq: "west"}}'}
            - {name: secrets, columns: [id]}
`
	key := func(doc string) string {
		t.Helper()
		value, ok := scope.policyKey(f.service.gj(), doc)
		if !ok {
			t.Fatal("could not compile staged rule")
		}
		return value
	}
	initial := key(base)
	if key(strings.Replace(base, "secrets, columns: [id]", "secrets, block: true", 1)) != initial {
		t.Fatal("disconnected table edit invalidated grant")
	}
	if key(strings.Replace(base, "[id, status]", "[status, private_note, id]", 1)) != initial {
		t.Fatal("unselected field or column order invalidated grant")
	}
	if key(strings.Replace(base, "read: account", "read: account\n      admin_tables: [secrets]", 1)) != initial {
		t.Fatal("unrelated table visibility invalidated grant")
	}
	if key(strings.Replace(base, "west", "east", 1)) == initial {
		t.Fatal("missed inherited filter")
	}
	if key(strings.Replace(base, "[id, status]", "[id]", 1)) == initial {
		t.Fatal("missed projected field withdrawal")
	}
	if key(base) != initial {
		t.Fatal("staged compiler mutated the active rule")
	}
	scope.write = true
	if key(base+"agent: {model: test}\n") != key(base) || key(base+"agent: {read_only: true}\n") == key(base) {
		t.Fatal("did not separate model settings from approval gates")
	}
}

// Exercise actual stored grants across a settings withdrawal and restore.
// The active compiler can still read status after restoration, so only the
// intervening history can prevent an old grant from coming back to life.
func exerciseRestoredField(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, ctx := f.service, t.Context()
	conf := *s.conf()
	conf.SetStore("test", testSealKey)
	s.setConf(&conf)
	st := s.accounts.store
	st.db.SetMaxOpenConns(6)
	if err := migrateStore(ctx, st.db, st.dbType, defaultStoreSchema, "config"); err != nil {
		t.Fatal(err)
	}
	store := func(columns string) {
		t.Helper()
		doc := `sources:
  - name: ops
    kind: database
    type: sqlite
    access:
      read: account
      namespace_column: account_id
      grants:
        - role: user
          tables:
            - {name: tickets, columns: [` + columns + `]}
            - {name: customers, filter: '{region: {eq: "west"}}'}
`
		if err := writeStoredConfig(ctx, st, testSealKey, doc); err != nil {
			t.Fatal(err)
		}
		version, err := storedConfigVersion(ctx, st)
		if err != nil {
			t.Fatal(err)
		}
		s.conf().SetStoreVersion(version)
	}
	store("id, status")
	a := permissionMember(f.ops)
	issue := func(field string) permissionView {
		return applyPermission(t, s, f.scope(ctx, f.ops), a, permissionCommand{Action: "delegate", Name: "Read " + field, Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{field}}, Limit: 3, Expires: time.Now().Add(time.Hour).Unix()})
	}
	old, unrelated := issue("status"), issue("id")
	use := func(grant permissionView, field string, allowed bool) {
		t.Helper()
		out, err := s.usePermission(f.scope(ctx, f.ops), a, permissionUse{grant.ID, grant.Authority, taskRandomHex(), "open"})
		if allowed {
			if err != nil || len(out.Data) != 1 || out.Data[field] == nil {
				t.Fatal("unrelated change interrupted access", field, err)
			}
		} else if !errors.Is(err, errPermissionEnded) || out.Data != nil {
			t.Fatal("restored access revived old authority", err)
		}
	}
	store("private_note, status, id")
	use(old, "status", true)
	store("id, private_note")
	store("id, status")
	use(old, "status", false)
	use(unrelated, "id", true)
	use(issue("status"), "status", true)
	saved, err := s.workspaceDirectory.permission(ctx, st.db, f.ops.ID, old.ID)
	if err != nil || saved.Used != 1 {
		t.Fatal("denied attempt spent a use", err)
	}
}

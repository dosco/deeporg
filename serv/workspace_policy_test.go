package serv

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func TestWorkspacePolicyDelegatesLabelsWithinCeiling(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://id.example", "sub": "operator"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := s.workspaceDirectory
	finance, err := dir.create(ctx, p, "Finance", true)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := dir.create(ctx, p, "Operations", false)
	if err != nil {
		t.Fatal(err)
	}
	_, grants, err := s.workspaceMemberships(ctx)
	if err != nil || len(grants) != 2 || finance == ops {
		t.Fatalf("account grants: %+v %v", grants, err)
	}
	managed := grants[0]
	unassigned := s.workspaceContext(ctx, p, managed)
	if !core.HasSourceAccessRestriction(unassigned) || core.SourceAccessAllowed(unassigned, "billing", false) {
		t.Fatal("a new restricted account opened a source before a label was assigned")
	}
	policy, err := dir.loadPolicy(ctx, dir.db, finance)
	if err != nil {
		t.Fatal(err)
	}
	policy.SourceCeiling = map[string]bool{"billing": false, "ops": true}
	policy.LabelRoles = []string{"user"}
	if _, err := dir.savePolicy(ctx, finance, managed.MembershipID, policy); !errors.Is(err, errWorkspacePolicyCeiling) {
		t.Fatalf("account admin expanded the installation's policy: %v", err)
	}
	policy, err = dir.savePolicy(ctx, finance, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels = []workspaceAccessLabel{{ID: "billing", Name: "Billing reader", Role: "user", Sources: map[string]bool{"billing": true}}}
	if _, err := dir.savePolicy(ctx, finance, managed.MembershipID, policy); !errors.Is(err, errWorkspaceLabelCeiling) {
		t.Fatalf("an account admin upgraded a read-only source: %v", err)
	}
	policy.Labels[0].Sources = map[string]bool{"billing": false, "sales": false}
	if _, err := dir.savePolicy(ctx, finance, managed.MembershipID, policy); !errors.Is(err, errWorkspaceLabelCeiling) {
		t.Fatalf("an account admin added an excluded source: %v", err)
	}
	policy.Labels[0].Sources = map[string]bool{"billing": false}
	policy.Assignments[managed.owner()] = "billing"
	policy.Teams = []workspaceTeam{{ID: "finance", Name: "Finance", Members: map[string]workspaceTeamRights{
		managed.owner(): {Review: true},
	}}}
	saved, err := dir.savePolicy(ctx, finance, managed.MembershipID, policy)
	if err != nil {
		t.Fatal(err)
	}
	scoped := s.workspaceContext(ctx, p, managed)
	if !core.SourceAccessAllowed(scoped, "billing", false) || core.SourceAccessAllowed(scoped, "billing", true) ||
		core.SourceAccessAllowed(scoped, "ops", false) {
		t.Fatal("the label did not enforce its source scope")
	}
	if !reviewGroup(scoped, "team:finance") {
		t.Fatal("the eligible reviewer cannot review in Finance")
	}
	if rights, _ := workspaceTeamMembership(scoped, "team:finance"); rights.Publish {
		t.Fatal("reviewing conferred publishing rights")
	}
	service := s.scopeWorkspacePolicy(context.WithValue(ctx, core.UserRoleKey, "automation_reader"), managed, true)
	if service.Value(core.UserRoleKey) != "automation_reader" || !core.SourceAccessAllowed(service, "billing", false) || core.SourceAccessAllowed(service, "ops", false) {
		t.Fatal("delegation must keep the service role and respect the owner's source scope")
	}
	other := s.workspaceContext(ctx, p, grants[1])
	if core.HasSourceAccessRestriction(other) || reviewGroup(other, "team:finance") {
		t.Fatal("the Finance label or team carried into Operations")
	}
	if _, err := dir.savePolicy(ctx, finance, managed.MembershipID, policy); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("stale editor rewrote the access policy: %v", err)
	}
	saved.SourceCeiling = map[string]bool{"ops": true}
	saved, err = dir.savePolicy(ctx, finance, 0, saved)
	if err != nil || len(saved.Labels) != 1 || len(saved.Labels[0].Sources) != 0 || core.SourceAccessStillCurrent(scoped) || !core.SourceAccessStillCurrent(other) {
		t.Fatalf("ceiling withdrawal did not retire billing only in Finance: %+v, %v", saved, err)
	}
	saved.SourceCeiling["billing"] = true
	saved, err = dir.savePolicy(ctx, finance, 0, saved)
	if err != nil || core.SourceAccessAllowed(s.workspaceContext(ctx, p, managed), "billing", false) {
		t.Fatalf("expanding the ceiling restored an old label grant: %+v, %v", saved, err)
	}
	saved.LabelRoles = nil
	saved, err = dir.savePolicy(ctx, finance, 0, saved)
	if err != nil || len(saved.Labels) != 0 || len(saved.Assignments) != 0 {
		t.Fatalf("removing a delegated role did not retire its labels and assignments: %+v, %v", saved, err)
	}
	saved.Restricted = false
	saved, err = dir.savePolicy(ctx, finance, 0, saved)
	ceilingOnly := s.workspaceContext(ctx, p, managed)
	if err != nil || !core.SourceAccessAllowed(ceilingOnly, "billing", true) || core.SourceAccessAllowed(ceilingOnly, "sales", false) {
		t.Fatalf("disabling labels did not preserve the source ceiling: %+v, %v", saved, err)
	}
	saved.Restricted = true
	saved, err = dir.savePolicy(ctx, finance, 0, saved)
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := dir.setMember(ctx, finance, p.id, "", 0); !allowed || err != nil {
		t.Fatalf("revoke membership: %v", err)
	}
	if _, err := dir.savePolicy(ctx, finance, managed.MembershipID, saved); !errors.Is(err, errWorkspaceAdmin) {
		t.Fatalf("a removed administrator could edit policy: %v", err)
	}
	if allowed, err := dir.setMember(ctx, finance, p.id, "member", 0); !allowed || err != nil {
		t.Fatalf("re-enroll: %v", err)
	}
	_, renewed, err := s.workspaceMemberships(ctx)
	if err != nil || len(renewed) != 2 {
		t.Fatalf("renewed membership: %+v %v", renewed, err)
	}
	current := s.workspaceContext(ctx, p, renewed[0])
	if core.SourceAccessAllowed(current, "billing", false) || reviewGroup(current, "team:finance") {
		t.Fatal("a replacement membership inherited retired assignments")
	}
}

func TestWorkspaceTeamClaimsCannotActAsFirstPartyReviewers(t *testing.T) {
	ctx := context.WithValue(t.Context(), core.IdentityVarsKey, map[string]any{core.UserGroupsVar: []string{"team:finance", "Finance"}})
	if reviewGroup(ctx, "team:finance") || !reviewGroup(ctx, "Finance") {
		t.Fatal("review routing did not distinguish account teams from verified provider groups")
	}
}

func TestWorkspaceRefusesLegacyPolicyDocument(t *testing.T) {
	s := testWorkspaceDirectory(t)
	dir := s.workspaceDirectory
	if _, err := dir.db.ExecContext(t.Context(), "CREATE TABLE "+dir.table("workspace_policy")+" (account_id BIGINT PRIMARY KEY, document TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := dir.init(t.Context()); !errors.Is(err, errWorkspaceFormat) {
		t.Fatalf("expected fresh store requirement: %v", err)
	}
}

func TestWorkspaceBatchMembershipLabelAndHistory(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"iss": "https://example.test", "sub": "admin"})
	admin, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	account, err := d.create(ctx, admin, "Finance", true)
	if err != nil {
		t.Fatal(err)
	}
	casey, err := d.register(ctx, workspacePrincipal{key: "casey"})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	label, desc := "reader", "Finance approvals"
	patch := workspaceAccessPatch{Description: &desc, Memberships: []workspaceMembershipEdit{{User: strconv.FormatInt(casey.id, 10), Role: "member", Label: &label}},
		Ceiling: &workspaceAccessCeiling{Restricted: true, SourceCeiling: map[string]bool{"billing": false}, LabelRoles: []string{"user"}},
		Labels:  []workspaceAccessLabel{{ID: label, Name: "Reader", Description: "Finance bills", Role: "user", Sources: map[string]bool{"billing": false}}}}
	apply := func(tx *sql.Tx, current workspacePolicy) (workspacePolicy, []accessChange, error) {
		next, err := patch.apply(current)
		if err != nil {
			return next, nil, err
		}
		changes, err := patch.applyMembers(ctx, d, tx, account, &next)
		return next, changes, err
	}
	actor := accessAuditActor{userID: admin.id, comment: "Approve Casey's Billing access"}
	patch.Memberships = append(patch.Memberships, workspaceMembershipEdit{User: "9223372036854775807", Role: "member"})
	if _, err := d.editAccess(ctx, account, actor, initial.Version, apply); err == nil {
		t.Fatal("invalid batch succeeded")
	}
	if got, err := d.memberships(ctx, casey); err != nil || len(got) != 0 {
		t.Fatalf("partial membership escaped: %+v %v", got, err)
	}
	history, err := d.accessHistory(ctx, account, 0, 10)
	if err != nil || len(history) != 1 {
		t.Fatalf("failed batch appended audit history: %+v %v", history, err)
	}
	patch.Memberships = patch.Memberships[:1]
	saved, err := d.editAccess(ctx, account, actor, initial.Version, apply)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := d.memberships(ctx, casey)
	if err != nil || len(grants) != 1 {
		t.Fatalf("membership was not committed: %+v %v", grants, err)
	}
	if !core.SourceAccessAllowed(s.workspaceContext(ctx, casey, grants[0]), "billing", false) {
		t.Fatal("new member did not receive the staged label")
	}
	history, err = d.accessHistory(ctx, account, 0, 10)
	if err != nil || len(history) != 2 || history[0].Version != saved.Version || history[0].Comment != actor.comment || history[0].UserID != strconv.FormatInt(admin.id, 10) {
		t.Fatalf("batch did not append one attributable audit row: %+v %v", history, err)
	}
}

func TestWorkspaceAccessAuditPagesAndAccountScope(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := t.Context()
	d := s.workspaceDirectory
	p, err := d.register(ctx, workspacePrincipal{key: "history-admin"})
	if err != nil {
		t.Fatal(err)
	}
	account, err := d.create(ctx, p, "Account", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.create(ctx, p, "Other", false)
	if err != nil {
		t.Fatal(err)
	}
	const count = 155
	changes := make([]accessChange, count)
	for i := range changes {
		changes[i] = accessChange{Resource: "label_assignment", Key: strconv.Itoa(i)}
	}
	if err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
		return d.appendAccessAudit(ctx, tx, account, "test-revision", "policy_changed", accessAuditActor{userID: p.id, comment: "Remove access"}, changes)
	}); err != nil {
		t.Fatal(err)
	}
	events, err := d.accessHistory(ctx, account, 0, 1)
	if err != nil || len(events) != 1 || events[0].ChangeCount != count {
		t.Fatalf("invalid audit event: %+v %v", events, err)
	}
	id := events[0].ID
	if _, err := d.accessChanges(ctx, other, id, 0, 25); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an audit event was readable in another account: %v", err)
	}
	for start := 0; start < count; start += 25 {
		got, err := d.accessChanges(ctx, account, id, int64(start), 25)
		if err != nil || len(got) != min(25, count-start) || got[0].Key != strconv.Itoa(start) {
			t.Fatalf("wrong history page at %d: %+v %v", start, got, err)
		}
	}
}

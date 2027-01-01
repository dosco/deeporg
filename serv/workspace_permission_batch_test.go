package serv

import (
	"errors"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

func TestPermissionBatch(t *testing.T) {
	f, admin, report := permissionReportFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	s.conf().PermissionWorkflows.TeamReports = true
	ctx := t.Context()
	compiler, err := s.gj().StoreCompilerForSource("ops", "", "tickets", "customers")
	if err != nil {
		t.Fatal(err)
	}
	customer := mustStoreDocument(gql.From("customers").Insert(gql.Values{
		"id": gql.Param("v1"), "account_id": gql.Param("v2"), "region": gql.Param("v3"),
	}).Returning("affected_rows"))
	if _, err := compiler.PrepareDocument(customer).Exec(ctx, d.db, 1, f.ops.ID, "west"); err != nil {
		t.Fatal(err)
	}
	seed := mustStoreDocument(gql.From("tickets").Insert(gql.Values{
		"id": gql.Param("v1"), "account_id": gql.Param("v2"), "status": gql.Param("v3"),
		"customer_id": gql.Param("v4"),
	}).Returning("affected_rows"))
	if _, err := compiler.PrepareDocument(seed).Exec(ctx, d.db, 42, f.ops.ID, "Pending", 1); err != nil {
		t.Fatal(err)
	}
	other := enrollReportContact(t, f, "rae@example.test")
	policy, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	const teamID = "shift"
	policy.Teams = append(policy.Teams, workspaceTeam{ID: teamID, Name: "Shift", Members: map[string]workspaceTeamRights{f.ops.owner(): {}, other.owner(): {}}})
	if _, err = d.savePolicy(ctx, f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	a := managedPermissionActor(admin)
	owner := s.ownerContext(ctx, admin.member.owner(), accountRoleUser, admin.member.account())
	now := time.Now()
	c := permissionBatchCommand{Request: taskRandomHex(), Team: teamID, Report: report.ID, Purpose: "Shift cover", Recipients: []permissionBatchRecipient{
		{f.ops.owner(), permissionWindow{now.Unix(), now.Add(time.Hour).Unix(), 1}},
		{other.owner(), permissionWindow{now.Add(20 * time.Minute).Unix(), now.Add(2 * time.Hour).Unix(), 2}},
	}}
	bad := c
	bad.Recipients = []permissionBatchRecipient{c.Recipients[0], c.Recipients[0]}
	if _, err = s.changePermissionBatch(owner, a, bad, true); !errors.Is(err, errPermissionInput) {
		t.Fatalf("G3 duplicate: %v", err)
	}
	plan, err := s.changePermissionBatch(owner, a, c, true)
	if err != nil || len(plan.Grants) != 2 {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	if _, err := d.permission(ctx, d.db, f.ops.ID, plan.Grants[0].ID); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("preview stored a grant: %v", err)
	}
	// Force a failure while writing the second child. The first child and
	// receipt must roll back with it, even though preview succeeded.
	interrupted := c
	interrupted.Request = taskRandomHex()
	atomic, err := s.changePermissionBatch(owner, a, interrupted, true)
	if err != nil {
		t.Fatal(err)
	}
	conflict := atomic.Grants[1].permission
	conflict.Invalidated = true
	if _, err := d.statement(permissionInsert).Exec(ctx, d.db, f.ops.ID, conflict.ID, conflict.Kind,
		conflict.Issuer, conflict.Recipient, conflict.Revision, mustMarshalString(conflict)); err != nil {
		t.Fatal(err)
	}
	interrupted.Review = atomic.Review
	if _, err := s.changePermissionBatch(owner, a, interrupted, false); err == nil {
		t.Fatal("G3 committed an incomplete batch")
	}
	if _, err := d.permission(ctx, d.db, f.ops.ID, atomic.Grants[0].ID); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("G3 leaked the first child: %v", err)
	}
	if id, err := d.permissionReplay(ctx, d.db, a, atomic.Batch, documentHash("team-report-batch/v1", interrupted)); err != nil || id != "" {
		t.Fatalf("G3 leaked a receipt: %s %v", id, err)
	}
	c.Review = plan.Review
	bad = c
	bad.Recipients = append([]permissionBatchRecipient(nil), c.Recipients...)
	bad.Recipients[1].Limit++
	if _, err = s.changePermissionBatch(owner, a, bad, false); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("changed review: %v", err)
	}
	saved, err := s.changePermissionBatch(owner, a, c, false)
	if err != nil || len(saved.Grants) != 2 {
		t.Fatalf("commit: %+v %v", saved, err)
	}
	if again, err := s.changePermissionBatch(owner, a, c, false); err != nil || !again.Duplicate {
		t.Fatalf("retry: %+v %v", again, err)
	}
	revoke := permissionBatchCommand{Batch: saved.Batch, Request: taskRandomHex()}
	rev, err := s.changePermissionBatch(owner, a, revoke, true)
	if err != nil || len(rev.Grants) != 2 {
		t.Fatalf("revocation preview: %+v %v", rev, err)
	}
	revoke.Review = rev.Review
	var ready, scheduled permissionView
	for _, p := range saved.Grants {
		if p.Recipient == f.ops.MembershipID {
			ready = p
		} else {
			scheduled = p
		}
	}
	if ready.State != "active" || scheduled.State != "scheduled" {
		t.Fatalf("G2 active and scheduled: %s %s", ready.State, scheduled.State)
	}
	receiver := s.ownerContext(ctx, other.owner(), accountRoleUser, other.account())
	u := permissionUse{scheduled.ID, scheduled.Authority, taskRandomHex(), "open"}
	if _, err = s.usePermission(receiver, permissionMember(other), u); !errors.Is(err, errPermissionEnded) {
		t.Fatalf("early use: %v", err)
	}
	late := enrollReportContact(t, f, "late@example.test")
	editRoster := func(set func(map[string]workspaceTeamRights)) {
		t.Helper()
		p, err := d.currentPolicy(ctx, f.ops.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range p.Teams {
			if p.Teams[i].ID == teamID {
				set(p.Teams[i].Members)
			}
		}
		if _, err = d.savePolicy(ctx, f.ops.ID, 0, p); err != nil {
			t.Fatal(err)
		}
	}
	editRoster(func(m map[string]workspaceTeamRights) {
		m[late.owner()] = workspaceTeamRights{}
		delete(m, other.owner())
	})
	editRoster(func(m map[string]workspaceTeamRights) { m[other.owner()] = workspaceTeamRights{} })
	stopped, err := d.permission(ctx, d.db, f.ops.ID, scheduled.ID)
	if err != nil || !stopped.Invalidated || stopped.Authority == scheduled.Authority {
		t.Fatalf("G1 departed grant revived: %+v %v", stopped, err)
	}
	if _, err = s.usePermission(s.ownerContext(ctx, late.owner(), accountRoleUser, late.account()), permissionMember(late), u); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("G4 late joiner: %v", err)
	}
	r, err := s.usePermission(f.scope(ctx, f.ops), permissionMember(f.ops), permissionUse{ready.ID, ready.Authority, taskRandomHex(), "open"})
	if err != nil || r.Grant.State != "exhausted" || len(r.Data) != 1 {
		t.Fatalf("unaffected grant: %+v %v", r, err)
	}
	owner = s.ownerContext(ctx, admin.member.owner(), accountRoleUser, admin.member.account())
	if _, err := s.changePermissionBatch(owner, a, revoke, false); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("stale batch revocation: %v", err)
	}
	revoke.Review = ""
	rev, err = s.changePermissionBatch(owner, a, revoke, true)
	if err != nil || len(rev.Grants) != 1 || rev.Grants[0].ID != ready.ID {
		t.Fatalf("revocation includes retired child: %+v %v", rev, err)
	}
	revoke.Review = rev.Review
	if got, err := s.changePermissionBatch(owner, a, revoke, false); err != nil || len(got.Grants) != 1 || got.Grants[0].State != "revoked" {
		t.Fatalf("batch revocation: %+v %v", got, err)
	}
}

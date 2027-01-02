package serv

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/gql"
)

func TestWorkspaceAccessPreviewMatchesCeilingChange(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	d := s.workspaceDirectory
	ctx := t.Context()
	account := f.ops.ID
	actor := accessAuditActor{userID: f.principal.id}
	current, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	// Enroll more members than the console roster or preview shows per page.
	batch := workspaceAccessPatch{Version: current.Version, DefaultLabel: &current.Labels[0].ID}
	for i := range 51 {
		person, err := d.register(ctx, workspacePrincipal{key: fmt.Sprintf("preview-member-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		batch.Memberships = append(batch.Memberships, workspaceMembershipEdit{User: strconv.FormatInt(person.id, 10), Role: "member"})
	}
	current, err = s.applyAccessPatch(ctx, account, actor, batch)
	if err != nil {
		t.Fatal(err)
	}
	patch := workspaceAccessPatch{
		Version: current.Version,
		Ceiling: &workspaceAccessCeiling{SourceCeiling: map[string]bool{"ops": false}, LabelRoles: []string{"user"}},
	}
	preview, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
	if err != nil || preview.Review == "" || preview.AffectedMembers != 52 || len(preview.Members) != 50 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	if row := preview.Members[0]; row.User != f.principal.id || len(row.SourcesLost) != 0 || len(row.WritesLost) != 1 || row.WritesLost[0] != "ops" || row.TeamChanged {
		t.Fatalf("Casey's changes: %+v", row)
	}
	afterPreview, err := d.currentPolicy(ctx, account)
	if err != nil || afterPreview.Version != patch.Version || !afterPreview.Labels[0].Sources["ops"] {
		t.Fatalf("preview changed the policy: %+v, %v", afterPreview, err)
	}
	patch.Review = preview.Review
	tampered := patch
	tampered.Comment = "different draft"
	if _, err := s.applyAccessPatch(ctx, account, actor, tampered); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("changed draft was accepted: %v", err)
	}
	saved, err := s.applyAccessPatch(ctx, account, actor, patch)
	if err != nil || saved.Labels[0].Sources["ops"] || len(saved.Assignments) != 52 {
		t.Fatalf("apply: %+v, %v", saved, err)
	}
	if _, err := s.applyAccessPatch(ctx, account, actor, patch); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("stale review accepted: %v", err)
	}
	history, err := d.accessHistory(ctx, account, 0, 2)
	if err != nil || len(history) != 2 || history[0].Version != saved.Version || history[1].Version != current.Version {
		t.Fatalf("expected only committed revisions in audit: %+v, %v", history, err)
	}
}

func TestWorkspaceAccessPreviewVerifiedRoleChanges(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	d := s.workspaceDirectory
	ctx, account := t.Context(), f.ops.ID
	policy, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	policy.LabelRoles = []string{workspaceIdentityRole, "user"}
	policy.Labels[0].Role = workspaceIdentityRole
	policy, err = d.savePolicy(ctx, account, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		caller := f.scope(ctx, f.ops)
		access, err := s.myWorkspaceAccess(caller, f.ops)
		if err != nil || (len(access.Sources) > 0) != want || access.RoleUnavailable == want {
			t.Fatalf("My access disagrees with expected role eligibility %t: %+v, %v", want, access, err)
		}
		result, err := gql.From("tickets").ByID(gql.Bind("42")).Select("id", "status").Run(caller, s.gj())
		if allowed := err == nil && strings.Contains(string(result.Data), "open"); allowed != want {
			t.Fatalf("ticket read wanted %t, got %+v, %v", want, result, err)
		}
	}
	check(true)
	actor := accessAuditActor{userID: f.principal.id}
	for _, roles := range [][]string{{workspaceIdentityRole}, {workspaceIdentityRole, "user"}} {
		patch := workspaceAccessPatch{
			Version: policy.Version,
			Ceiling: &workspaceAccessCeiling{SourceCeiling: policy.SourceCeiling, LabelRoles: roles},
		}
		preview, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
		if err != nil || preview.AffectedMembers != 1 || !preview.Members[0].IdentityChanged {
			t.Fatalf("identity role impact: %+v, %v", preview, err)
		}
		patch.Review = preview.Review
		policy, err = s.applyAccessPatch(ctx, account, actor, patch)
		if err != nil {
			t.Fatal(err)
		}
		check(len(roles) == 2)
	}
}

func TestWorkspaceAccessPreviewSurvivingTeamRights(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, ctx, account := f.service, t.Context(), f.ops.ID
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	finance := "finance"
	patch := workspaceAccessPatch{Version: policy.Version,
		Labels:      []workspaceAccessLabel{{ID: finance, Name: "Finance", Role: "user", Sources: map[string]bool{}}},
		Assignments: map[string]*string{f.ops.owner(): &finance},
	}
	actor := accessAuditActor{userID: f.principal.id}
	preview, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
	if err != nil || preview.AffectedMembers != 1 {
		t.Fatalf("profile change: %+v, %v", preview, err)
	}
	row := preview.Members[0]
	if row.ProfileBefore != "Support" || row.ProfileAfter != "Finance" || len(row.SourcesLost) != 1 ||
		len(row.RetainedTeams) != 1 || row.RetainedTeams[0].Name != "Support" || !row.RetainedTeams[0].Review {
		t.Fatalf("transfer preview: %+v", row)
	}
	patch.Review = preview.Review
	policy, err = s.applyAccessPatch(ctx, account, actor, patch)
	if err != nil {
		t.Fatal(err)
	}
	active, err := d.members(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	review := reviewWorkspaceStandingAccess(policy, active, true)
	if !reviewGroup(f.scope(ctx, f.ops), "team:support") || len(review.TeamRights) != 1 || review.TeamRights[0].Profile != "Finance" {
		t.Fatalf("standing review missed current team rights: %+v", review)
	}
	if err := d.standingReviewHistory(ctx, account, review.TeamRights); err != nil || review.TeamRights[0].ProfileChange == "" {
		t.Fatalf("standing review missed the recorded profile change: %+v, %v", review, err)
	}
}

func TestWorkspaceAccessPreviewLastAssignedReviewer(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s, d, ctx, account := f.service, f.service.workspaceDirectory, t.Context(), f.ops.ID
	policy, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	team := policy.Teams[0]
	actor := accessAuditActor{userID: f.principal.id}
	patch := workspaceAccessPatch{Version: policy.Version, TeamMembers: []workspaceTeamMemberEdit{
		{Team: team.ID, Membership: f.ops.owner(), Rights: &workspaceTeamRights{Publish: true}},
	}}
	preview, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
	if err != nil || len(preview.LostReviewTeams) != 1 || preview.LostReviewTeams[0] != team.Name {
		t.Fatalf("coverage preview: %+v, %v", preview, err)
	}
	fresh, err := d.currentPolicy(ctx, account)
	if err != nil || fresh.Version != policy.Version || !fresh.Teams[0].Members[f.ops.owner()].Review {
		t.Fatal("preview changed reviewer rights", err)
	}
	// A transfer in the same edit preserves roster coverage.
	active, err := d.members(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range active {
		if member.ID != f.ops.owner() {
			patch.TeamMembers = append(patch.TeamMembers, workspaceTeamMemberEdit{
				Team: team.ID, Membership: member.ID, Rights: &workspaceTeamRights{Review: true},
			})
			break
		}
	}
	preview, err = s.previewWorkspaceAccess(ctx, account, actor, patch)
	if err != nil || len(patch.TeamMembers) != 2 || len(preview.LostReviewTeams) != 0 {
		t.Fatalf("transfer preview: %+v, %v", preview, err)
	}
}

func TestWorkspaceAccessPreviewNewMembershipUsesStagedDefault(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	s := f.service
	d := s.workspaceDirectory
	ctx := t.Context()
	account := f.ops.ID
	current, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	person, err := d.register(ctx, workspacePrincipal{key: "new-preview-member"})
	if err != nil {
		t.Fatal(err)
	}
	actor := accessAuditActor{userID: f.principal.id}
	patch := workspaceAccessPatch{
		Version: current.Version, DefaultLabel: &current.Labels[0].ID,
		Memberships: []workspaceMembershipEdit{{User: strconv.FormatInt(person.id, 10), Role: "member"}},
	}
	preview, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
	if err != nil || len(preview.Members) != 1 || preview.Members[0].ProfileAfter != "Support" {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	before, err := d.memberships(ctx, person)
	if err != nil || len(before) != 0 {
		t.Fatalf("preview persisted a member: %+v, %v", before, err)
	}
	patch.Review = preview.Review
	saved, err := s.applyAccessPatch(ctx, account, actor, patch)
	if err != nil {
		t.Fatal(err)
	}
	after, err := d.memberships(ctx, person)
	if err != nil || len(after) != 1 || saved.Assignments[after[0].owner()] != "support" {
		t.Fatalf("applied membership or profile differs: %+v, %v", after, err)
	}
}

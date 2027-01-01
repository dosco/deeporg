package serv

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestOnboardingInviteReview(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Invite")
	ctx := a.f.scope(t.Context(), a.f.ops)
	s := a.f.service
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		t.Fatal(err)
	}
	admin := workspaceAdministration{account: a.f.ops.ID, user: caller.principal.id, membership: a.f.ops.MembershipID}
	policy, err := s.workspaceDirectory.currentPolicy(ctx, admin.account)
	if err != nil {
		t.Fatal(err)
	}
	email := "review-recipient@example.test"
	input := workspaceInvite{Email: email, Role: "member"}
	preview := func() workspaceInvitePreview {
		t.Helper()
		review, err := s.prepareWorkspaceInvite(ctx, admin, input, "Invite review", policy.Version)
		if err != nil || review.Review == "" || review.ID != "" {
			t.Fatalf("invalid preview: %v", err)
		}
		return review
	}
	first := preview()
	if first.Replaces != "" {
		t.Fatal("preview created an invitation")
	}
	old, oldToken, err := s.issueWorkspaceInvite(ctx, admin, input, "Legacy issue")
	if err != nil {
		t.Fatal(err)
	}
	second := preview()
	if second.Replaces != old.ID {
		t.Fatal("preview did not name replaced link")
	}
	if _, _, err = s.issueReviewedWorkspaceInvite(ctx, admin, input, "Invite review", policy.Version, first.Review); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatal("stale preview accepted", err)
	}
	if _, _, err = s.issueReviewedWorkspaceInvite(ctx, admin, input, "Changed comment", policy.Version, second.Review); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatal("changed preview accepted", err)
	}
	if _, err := s.workspaceDirectory.loadWorkspaceInvite(ctx, s.workspaceDirectory.db, oldToken); err != nil {
		t.Fatal("preview or stale confirmation retired the existing invite", err)
	}

	var attempts sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		attempts.Go(func() {
			_, _, err := s.issueReviewedWorkspaceInvite(ctx, admin, input, "Invite review", policy.Version, second.Review)
			results <- err
		})
	}
	attempts.Wait()
	close(results)
	var committed int
	for err := range results {
		if err == nil {
			committed++
		} else if !errors.Is(err, errWorkspacePolicyConflict) {
			t.Fatal(err)
		}
	}
	if committed != 1 {
		t.Fatalf("expected a single confirmation, got %d", committed)
	}
	if _, err := s.workspaceDirectory.loadWorkspaceInvite(ctx, s.workspaceDirectory.db, oldToken); !errors.Is(err, errWorkspaceInvite) {
		t.Fatal("replaced link survived", err)
	}
}

func TestOnboardingInvitationHistoryUsesLatestEvidence(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	ctx := t.Context()
	d := s.workspaceDirectory
	in := workspaceInvite{Email: "history@example.test", Role: "member"}
	first, _, err := s.issueWorkspaceInvite(ctx, admin, in, "First link")
	if err != nil {
		t.Fatal(err)
	}
	latest, _, err := s.issueWorkspaceInvite(ctx, admin, in, "Replacement")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, want string
		now      time.Time
	}{
		{first.ID, "Replaced", time.Now()},
		{latest.ID, "Pending", time.Unix(latest.ExpiresAt-1, 0)},
		{latest.ID, "Expired", time.Unix(latest.ExpiresAt, 0)},
	} {
		change := accessChange{Resource: "account_invite", Key: tc.id}
		if err := d.describeInviteAudit(ctx, admin.account, &change, tc.now); err != nil || change.InviteStatus != tc.want {
			t.Fatalf("wanted %s, got %+v, %v", tc.want, change, err)
		}
	}
	if err := d.revokeWorkspaceInvite(ctx, admin, latest.ID, "Revoked"); err != nil {
		t.Fatal(err)
	}
	change := accessChange{Resource: "account_invite", Key: latest.ID}
	if err := d.describeInviteAudit(ctx, admin.account, &change, time.Unix(latest.ExpiresAt+1, 0)); err != nil || change.InviteStatus != "Revoked" {
		t.Fatalf("revocation should remain visible after expiry: %+v %v", change, err)
	}
}

func TestOnboardingFindsMemberBeyondFirstTwoPages(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Invite")
	d, ctx := a.f.service.workspaceDirectory, t.Context()
	var last workspacePrincipal
	var err error
	for index := range 100 {
		last, err = d.register(ctx, workspacePrincipal{key: fmt.Sprintf("roster-person-%d", index)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.setMember(ctx, a.f.ops.ID, last.id, "member", 0); err != nil {
			t.Fatal(err)
		}
	}
	const wideID int64 = 1<<53 + 1
	insert := mustStoreRows(insertColumns(colWSUsers.Table, colWSUsers.ID, colWSUsers.CredentialKey, colWSUsers.LocalID))
	if _, err := d.statement(insert).Exec(ctx, d.db, wideID, "roster-wide-id", ""); err != nil {
		t.Fatal(err)
	}
	last = workspacePrincipal{id: wideID, key: "roster-wide-id"}
	if _, err := d.setMember(ctx, a.f.ops.ID, last.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	api := a.h.workspacePolicyHTTP(nil)
	read := func(path string) struct {
		Policy  workspacePolicy
		Members []workspaceMember
		Next    string `json:"next_after_user"`
	} {
		t.Helper()
		var data struct {
			Policy  workspacePolicy
			Members []workspaceMember
			Next    string `json:"next_after_user"`
		}
		rec := shareRequest(api, a.login, path, "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &data) != nil {
			t.Fatalf("member query: %d %s", rec.Code, rec.Body.String())
		}
		return data
	}
	page := read(routeWorkspacePolicy)
	if len(page.Members) != 50 || page.Next == "" {
		t.Fatalf("unexpected page size: %d", len(page.Members))
	}
	second := read(routeWorkspacePolicy + "?after_user=" + page.Next + "&version=" + page.Policy.Version)
	if len(second.Members) != 50 || second.Next == "" {
		t.Fatalf("unexpected second page size: %d", len(second.Members))
	}
	third := read(routeWorkspacePolicy + "?after_user=" + second.Next + "&version=" + page.Policy.Version)
	if len(third.Members) == 0 || third.Members[len(third.Members)-1].UserID != wideID || third.Next != "" {
		t.Fatal("last page omitted the wide ID")
	}
	found := read(fmt.Sprintf("%s?person=%d&version=%s", routeWorkspacePolicy, last.id, page.Policy.Version))
	if len(found.Members) != 1 || found.Members[0].UserID != last.id || found.Next != "" {
		t.Fatal("exact lookup did not return the off-page member")
	}
	if rec := shareRequest(api, a.login, fmt.Sprintf("%s?person=%d&version=%s", routeWorkspacePolicy, wideID, page.Policy.Version), ""); !strings.Contains(rec.Body.String(), fmt.Sprintf(`"user_id":"%d"`, wideID)) {
		t.Fatal("the HTTP roster must serialize wide IDs as decimal strings")
	}
	if _, err := d.setMember(ctx, a.f.ops.ID, last.id, "", 0); err != nil {
		t.Fatal(err)
	}
	next := shareRequest(api, a.login, routeWorkspacePolicy+"?after_user="+page.Next+"&version="+page.Policy.Version, "")
	if next.Code != http.StatusConflict {
		t.Fatalf("accepted a stale roster cursor: %d", next.Code)
	}
}

func TestOnboardingAgentInviteProfileChoices(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Invite")
	s := a.f.service
	ctx := a.f.scope(t.Context(), a.f.ops)
	policy, err := s.workspaceDirectory.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(policy.Labels) == 0 {
		t.Fatal("missing fixture profile")
	}
	policy.DefaultLabel = policy.Labels[0].ID
	if _, err := s.workspaceDirectory.savePolicy(ctx, a.f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	tools := permissionPanelTools{permissionsAgent: permissionsAgent{s: s}}
	for _, test := range []struct {
		fields  string
		label   string
		allowed bool
	}{
		{`"profile_mode":"none"`, "", true},
		{`"profile_mode":"default"`, policy.DefaultLabel, true},
		{`"profile":""`, "", false},
		{`"profile_mode":"none","team":"Missing"`, "", false},
	} {
		raw := json.RawMessage(`{"kind":"invite","person":"access-choice@example.test",` + test.fields + "}")
		_, card, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", raw)
		if !test.allowed {
			if err == nil || card != nil {
				t.Fatalf("ambiguous invite was prepared for %s", test.fields)
			}
			continue
		}
		if err != nil || card == nil {
			t.Fatal(test.fields, err)
		}
		var draft map[string]string
		if err := json.Unmarshal(card.Draft, &draft); err != nil {
			t.Fatal(err)
		}
		if draft["label_id"] != test.label || draft["review"] == "" {
			t.Fatalf("different grant reviewed for %s", test.fields)
		}
		rec := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInviteConfirm, string(card.Draft))
		if rec.Code != http.StatusCreated {
			t.Fatalf("could not confirm %s: %d", test.fields, rec.Code)
		}
	}
}

func TestOnboardingAgentAddsReviewerPreservingPublisher(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Move")
	ctx := a.f.scope(t.Context(), a.f.ops)
	s := a.f.service
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := a.person.owner()
	policy.Teams = append(policy.Teams, workspaceTeam{
		ID: "finance", Name: "Finance", Members: map[string]workspaceTeamRights{id: {Publish: true}},
	})
	policy, err = d.savePolicy(ctx, a.f.ops.ID, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	raw := json.RawMessage(`{"kind":"team_right","person":"Casey","team":"Finance","right":"review","action":"grant","purpose":"Review Finance reports"}`)
	tools := permissionsAgent{s: s}
	_, review, err := tools.PermissionTool(withAgentCaller(ctx), "simulate_permissions", raw)
	if err != nil || review == nil || review.Review == "" {
		t.Fatalf("no reviewed change: %+v %v", review, err)
	}
	before, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil || before.Version != policy.Version {
		t.Fatal("the proposal modified policy", err)
	}
	approval, err := s.requestPermissionApproval(ctx, review.Draft, review.Review)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.approvalRow(ctx, approval)
	if err != nil || row == nil {
		t.Fatal("could not load the review", err)
	}
	result, err := s.decideApproval(ctx, approval, "approve", stringMapValue(row, "hash"))
	if err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("could not confirm the reviewer change", err)
	}
	saved, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil || saved.Assignments[id] != before.Assignments[id] {
		t.Fatal("the review changed unrelated access", err)
	}

	index := slices.IndexFunc(saved.Teams, func(team workspaceTeam) bool { return strings.EqualFold(team.ID, "finance") })
	if index < 0 || !saved.Teams[index].Members[id].Review || !saved.Teams[index].Members[id].Publish {
		t.Fatal("approved team change did not match the reviewed effect")
	}
}

func TestOnboardingInviteFirstWithStaleTeamDecision(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Move")
	s := a.f.service
	d := s.workspaceDirectory
	ctx := a.f.scope(t.Context(), a.f.ops)
	policy, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = append(policy.Teams, workspaceTeam{ID: "finance", Name: "Finance",
		Members: map[string]workspaceTeamRights{a.person.owner(): {Publish: true}}})
	if _, err := d.savePolicy(ctx, a.f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	tools := permissionsAgent{s: s}
	prepareTeam := func(person string) (*gjagent.PermissionReview, error) {
		raw := json.RawMessage(jsonText(map[string]string{
			"kind": "team_right", "person": person, "team": "Finance", "right": "review",
			"action": "grant", "purpose": "Review Finance reports",
		}))
		_, card, err := tools.PermissionTool(withAgentCaller(ctx), "simulate_permissions", raw)
		return card, err
	}
	casey, err := prepareTeam("Casey")
	if err != nil || casey == nil || casey.Review == "" {
		t.Fatalf("missing Casey review: %v", err)
	}
	email := "sam@example.test"
	preview := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInvitePreview,
		jsonText(map[string]string{"email": email, "role": "member", "label_id": "", "team_id": "finance"}))
	if preview.Code != http.StatusOK {
		t.Fatalf("could not review an ordinary team invitation: %d", preview.Code)
	}
	issued := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInviteConfirm, preview.Body.String())
	var invitation struct {
		ID   string `json:"id"`
		Link string `json:"link"`
	}
	if issued.Code != http.StatusCreated || json.Unmarshal(issued.Body.Bytes(), &invitation) != nil || invitation.ID == "" {
		t.Fatalf("could not confirm the invitation first: %d", issued.Code)
	}
	if card, err := prepareTeam(email); err == nil || card != nil {
		t.Fatal("an unaccepted invitation authorized a team decision")
	}
	policy, err = d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Description = "Changed while both reviews were open"
	if _, err := d.savePolicy(ctx, a.f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	if _, err := s.requestPermissionApproval(ctx, casey.Draft, casey.Review); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("the stale team decision was not rejected: %v", err)
	}
	if replay := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInviteConfirm, preview.Body.String()); replay.Code != http.StatusConflict {
		t.Fatalf("replaying the first decision should not issue a second invitation: %d", replay.Code)
	}

	private, err := url.Parse(invitation.Link)
	if err != nil {
		t.Fatal("could not parse the invitation URL")
	}
	fragment, err := url.ParseQuery(private.Fragment)
	if err != nil || fragment.Get("token") == "" {
		t.Fatal("invitation did not carry an acceptance token")
	}
	accepted := shareRequest(a.h.workspaceInviteHTTP(nil), t.Context(), "/api/v1/account-invite",
		jsonText(map[string]string{"action": "accept", "token": fragment.Get("token"), "password": inviteTestPassword}))
	if accepted.Code != http.StatusOK {
		t.Fatalf("the original invitation was lost after the second decision failed: %d", accepted.Code)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	sam, err := prepareTeam(email)
	if err != nil || sam == nil || sam.Review == "" {
		t.Fatalf("the active teammate did not receive a new review: %v", err)
	}
	latest, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	finance := slices.IndexFunc(latest.Teams, func(team workspaceTeam) bool { return team.ID == "finance" })
	if finance < 0 || len(latest.Teams[finance].Members) != 2 ||
		latest.Teams[finance].Members[a.person.owner()] != (workspaceTeamRights{Publish: true}) {
		t.Fatal("the unapproved team decisions changed team rights")
	}
	for member, rights := range latest.Teams[finance].Members {
		if member != a.person.owner() && rights != (workspaceTeamRights{}) {
			t.Fatal("the invitation granted more than ordinary team membership")
		}
	}
}

func TestOnboardingMixedRequest(t *testing.T) {
	checkOnboardingMixedRequest(t, gjagent.Config{}, true)
}

func TestLiveOnboardingMixedRequest(t *testing.T) {
	if os.Getenv("GJ_ONBOARDING_LIVE") != "1" {
		t.Skip("set GJ_ONBOARDING_LIVE=1 for the synthetic mixed invitation and team review")
	}
	cfg := livePermissionConfig(t)
	t.Logf("provider=%s model=%s", cfg.Provider, cfg.Model)
	checkOnboardingMixedRequest(t, cfg, false)
}

func checkOnboardingMixedRequest(t *testing.T, cfg gjagent.Config, scripted bool) {
	t.Helper()
	a := newTrialAccount(t, cfg, "Move")
	s := a.f.service
	if scripted {
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`console.log(await prepare_access({input:'{"kind":"invite","person":"sam@example.test","profile_mode":"none"}'}))`),
			leadCode(`console.log(await simulate_permissions({input:'{"kind":"team_right","person":"Casey","team":"Finance","right":"review","action":"grant","purpose":"Review Finance reports"}'}))`),
			leadCode(`final("Review the invitation and the reviewer change separately.")`),
			leadAnswers("Review the invitation and the reviewer change separately."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	}
	d := s.workspaceDirectory
	ctx := a.f.scope(t.Context(), a.f.ops)
	policy, err := d.currentPolicy(ctx, a.f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = append(policy.Teams, workspaceTeam{ID: "finance", Name: "Finance",
		Members: map[string]workspaceTeamRights{a.person.owner(): {Publish: true}}})
	policy, err = d.savePolicy(ctx, a.f.ops.ID, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	ctx = a.f.scope(t.Context(), a.f.ops)
	response := shareRequest(a.h.Agent(nil), a.login, routeAgent, jsonText(map[string]any{
		"permissions_only": true,
		"instruction":      "Invite sam@example.test as a regular member with no data access and no team. Also make Casey a reviewer on Finance and keep Casey's publishing rights.",
	}))
	var out struct {
		Status  string                     `json:"status"`
		Reviews []gjagent.PermissionReview `json:"permission_reviews"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &out) != nil || out.Status != "answered" || len(out.Reviews) != 2 {
		t.Fatalf("expected two separate reviews: status=%d response=%s", response.Code, response.Body.String())
	}
	var invite, team gjagent.PermissionReview
	for _, review := range out.Reviews {
		if review.PanelAction == "invite" {
			invite = review
		} else {
			team = review
		}
	}
	var intent permissionIntent
	if err := json.Unmarshal(team.Draft, &intent); err != nil || intent.Kind != "team_right" || intent.Right != "review" {
		t.Fatal("the team proposal does not match the request", err)
	}
	approval, err := s.requestPermissionApproval(ctx, team.Draft, team.Review)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.approvalRow(ctx, approval)
	if err != nil || row == nil {
		t.Fatal("missing approval", err)
	}
	result, err := s.decideApproval(ctx, approval, "approve", stringMapValue(row, "hash"))
	if err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("failed to apply reviewer change", err)
	}
	rec := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInviteConfirm, string(invite.Draft))
	if rec.Code != http.StatusConflict {
		t.Fatal("the team edit should invalidate the unconfirmed invitation review", rec.Code)
	}
	refresh := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInvitePreview,
		jsonText(map[string]string{"email": "sam@example.test", "role": "member", "label_id": "", "team_id": ""}))
	if refresh.Code != http.StatusOK {
		t.Fatal("could not refresh the invitation preview", refresh.Code)
	}
	rec = shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInviteConfirm, refresh.Body.String())
	if rec.Code != http.StatusCreated {
		t.Fatal("could not confirm the separately reviewed invitation", rec.Code)
	}
	latest, err := d.currentPolicy(t.Context(), a.f.ops.ID)
	index := slices.IndexFunc(latest.Teams, func(team workspaceTeam) bool { return team.ID == "finance" })
	if err != nil || index < 0 || latest.Teams[index].Members[a.person.owner()] != (workspaceTeamRights{Review: true, Publish: true}) {
		t.Fatal("the applied change did not preserve publishing", err)
	}
}

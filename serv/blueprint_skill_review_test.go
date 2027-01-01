package serv

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/dosco/graphjin/core/v4"
)

type sharedSkillFixture struct {
	*protocolFixture
	cmd              blueprintCommand
	draft            blueprintAgentProposal
	model            *leadModelClient
	owner, publisher context.Context
}

func newSharedSkillFixture(t *testing.T) *sharedSkillFixture {
	t.Helper()
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	f.finance = s.ownerContext(f.ship, workspaceScope(f.finance).membership, accountRoleUser, workAccountID(f.ship))
	owner := context.WithValue(f.finance, installationAuthorityKey{}, "admin")
	m := owner.Value(workspaceContextKey{}).(workspaceMembership)
	for _, item := range []struct{ kind, id string }{{artifactKindSkill, f.response.Skill}, {artifactKindAgentProfile, f.response.Profile}} {
		change := skillPublicationChange{ID: item.id, Action: "publish", Revision: 1, Audiences: []skillAudience{{AccountID: m.ID, LabelID: workspaceScope(owner).label, Revision: workspaceScope(owner).version}}}
		if err := s.changeArtifactPublication(owner, m, true, item.kind, change); err != nil {
			t.Fatal(item.kind, err)
		}
	}
	cmd.DraftSkill = true
	cmd.Mapping = blueprintMapping{Profile: f.response.Profile}
	model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	draft, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || draft.Skill == nil || !draft.Skill.Passed || draft.Skill.Shared == nil || draft.Policy == nil || draft.Recurring == nil || draft.Match.Profile != cmd.Mapping.Profile || draft.Recurring.SaveReview != "" || draft.Example.Review != "" || draft.Review == "" {
		t.Fatal("shared draft", jsonText(draft), err, len(model.requests))
	}
	if strings.Contains(strings.Join(model.requests, " "), cmd.Mapping.Profile) {
		t.Fatal("shared bot ID leaked")
	}
	return &sharedSkillFixture{f, cmd, draft, model, owner, context.WithValue(f.ship, installationAuthorityKey{}, "admin")}
}

func (f *sharedSkillFixture) send(t *testing.T) humanReview {
	t.Helper()
	h := &HttpService{}
	h.Store(f.s)
	cmd := blueprintCommand{Action: "request_skill", Review: f.draft.Review, ApprovedSkill: f.draft.Skill}
	post := func() string {
		res := shareRequest(h.apiV1AgentProfiles(""), f.ship, routeAgentProfiles+"/blueprints", jsonText(cmd))
		var out struct {
			ID string `json:"id"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.ID == "" {
			t.Fatal("send", res.Code, res.Body.String())
		}
		return out.ID
	}
	id := post()
	if post() != id {
		t.Fatal("duplicate review")
	}
	q, err := f.s.loadReview(f.ship, id)
	if err != nil || q == nil || q.Status != reviewWaiting || q.BotSkill.Owner != workspaceScope(f.finance).membership {
		t.Fatal(q, err)
	}
	return *q
}

func (f *sharedSkillFixture) unchanged(t *testing.T) {
	t.Helper()
	row, err := f.s.rawArtifactRow(f.ship, f.draft.Skill.ID)
	if err != nil || row != nil {
		t.Fatal("unexpected skill", row, err)
	}
	bot, err := f.s.visibleProfileRow(f.ship, f.response.Profile)
	if err != nil || int64MapValue(bot, "revision") != 2 || !slices.Equal(readProfileMetadata(bot).SkillIDs, []string{f.response.Skill}) {
		t.Fatal(bot, err)
	}
}

func (f *sharedSkillFixture) ownerAlert(t *testing.T, q humanReview, seen bool) {
	t.Helper()
	owner := q.BotSkill.Owner
	id := notificationID(owner, q.Account, "review:"+q.ID)
	n, err := f.s.notificationForOwner(f.owner, id, owner, q.Account)
	if err != nil || stringMapValue(n, "ref_id") != q.ID || stringMapValue(n, "link") != "/user/inbox" || boolMapValue(n, "seen") != seen || strings.Contains(jsonText(n), f.draft.Skill.Name) {
		t.Fatal("owner alert", n, err)
	}
}

func TestBlueprintSharedSkill(t *testing.T) {
	f := newSharedSkillFixture(t)
	s := f.s
	f.unchanged(t)
	q := f.send(t)
	f.ownerAlert(t, q, false)
	f.unchanged(t)
	cards, err := s.questionRows(f.owner, "", "", "")
	if err != nil || len(cards) != 1 || cards[0]["kind"] != "blueprint_skill" {
		_, e := s.sharedSkillCurrent(f.owner, q)
		t.Fatal(cards, err, e)
	}
	raw := jsonText(cards[0])
	for _, hidden := range []string{f.cmd.Source, f.cmd.Zone, f.cmd.Instruction, "save_review", "shared\":", "dispatches", f.draft.Policy.Request} {
		if strings.Contains(raw, hidden) {
			t.Fatal("requester details in owner review", hidden)
		}
	}
	if !strings.Contains(raw, f.draft.Skill.Content) {
		t.Fatal("missing skill")
	}
	approve := reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}
	if _, err = s.reviewDecision(f.publisher, "", approve); err == nil {
		t.Fatal("publisher replaced owner")
	}
	if _, err = s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "answer", Value: "yes"}); err == nil {
		t.Fatal("generic answer approved")
	}
	if got := reviewGraph(t, s, f.owner, reviewListQuery, nil); !strings.Contains(got, q.ID) || !strings.Contains(got, approve.Action) || !strings.Contains(got, f.draft.Skill.Name) {
		t.Fatal("Inbox", got)
	}
	if got := reviewGraph(t, s, f.owner, reviewChangeQuery, map[string]any{"id": q.ID, "input": map[string]any{"expected_version": q.Version, "action": approve.Action}}); !strings.Contains(got, reviewReady) {
		t.Fatal("approval", got)
	}
	if _, err = s.reviewDecision(f.owner, "", approve); err != nil {
		t.Fatal("retry", err)
	}
	f.ownerAlert(t, q, true)
	f.assertPublished(t, q.ID)
}

func (f *sharedSkillFixture) assertPublished(t *testing.T, id string) {
	t.Helper()
	s := f.s
	row, err := s.rawArtifactRow(f.ship, f.draft.Skill.ID)
	if err != nil || stringMapValue(row, "owner_id") != workspaceScope(f.owner).membership || int64MapValue(row, "revision") != 2 || stringMapValue(row, "content") != f.draft.Skill.Content {
		t.Fatal(row, err)
	}
	bot, rev, skillRev := s.blueprintActor(f.ship, f.response.Profile, f.draft.Skill.ID)
	if bot == nil || rev != 3 || skillRev != 2 || len(bot.Skills) != 2 || bot.Skills[0].ID != f.response.Skill {
		t.Fatal(bot, rev, skillRev)
	}
	for _, v := range []struct {
		id  string
		rev int64
	}{{f.response.Profile, 3}, {f.draft.Skill.ID, 2}} {
		a, err := s.workspaceDirectory.skillAudiences(f.ship, s.workspaceDirectory.db, v.id, v.rev)
		if err != nil || len(a) != 1 || a[0].LabelID != workspaceScope(f.ship).label || a[0].LabelID == "" {
			t.Fatal(a, err)
		}
	}
	resume := blueprintCommand{Action: "draft_blueprint", DraftKind: "recurring", SkillRequest: id}
	if _, err := s.draftBlueprintPolicy(f.owner, "", resume); err == nil {
		t.Fatal("owner read requester setup")
	}
	d, err := s.draftBlueprintPolicy(f.ship, "", resume)
	if err != nil || d.Recurring == nil || d.Match.Skill != f.draft.Skill.ID || d.Recurring.SaveReview == "" || d.Example.Review == "" || d.Policy == nil || d.Review == "" || d.Skill != nil || len(f.model.requests) != 2 {
		t.Fatal("resume", jsonText(d), err)
	}
	m := d.Recurring.Mapping
	save := blueprintCommand{Action: "save", Name: m.Name, Source: f.cmd.Source, Maximum: &m.Maximum, Expected: d.Example.Value, Review: d.Recurring.SaveReview}
	if _, err = s.blueprintTransfer(f.ship, "", save); err != nil {
		t.Fatal(err)
	}
	task, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "activate", Mapping: m, Review: d.Example.Review})
	if err != nil || task.Task == "" {
		t.Fatal(task, err)
	}
}

func TestBlueprintSharedSkillPublisher(t *testing.T) {
	f := newSharedSkillFixture(t)
	q := f.send(t)
	s := f.s
	if got := reviewGraph(t, s, f.publisher, reviewListQuery, nil); strings.Contains(got, "publish_skill") || strings.Contains(got, f.draft.Skill.Name) {
		t.Fatal("premature publisher disclosure", got)
	}
	if _, err := s.reviewDecision(f.finance, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_skill"}); err != nil {
		t.Fatal(err)
	}
	f.unchanged(t)
	pending, err := s.loadReview(f.finance, q.ID)
	if err != nil || pending.Status != reviewWaiting || pending.Version == q.Version || pending.Decider != q.BotSkill.Owner {
		t.Fatal(pending, err)
	}
	if got := reviewGraph(t, s, f.publisher, reviewListQuery, nil); !strings.Contains(got, "publish_skill") || !strings.Contains(got, f.draft.Skill.Name) {
		t.Fatal("publisher Inbox", got)
	}
	cmd := reviewCommand{ID: q.ID, Version: pending.Version, Action: "publish_skill"}
	if _, err = s.reviewDecision(f.finance, "", cmd); err == nil {
		t.Fatal("owner self-published without permission")
	}
	if _, err = s.reviewDecision(f.publisher, "", cmd); err != nil {
		t.Fatal("publish", err)
	}
	f.ownerAlert(t, q, true)
	f.assertPublished(t, q.ID)
}

func TestBlueprintSharedSkillBoundaries(t *testing.T) {
	f := newSharedSkillFixture(t)
	p := *f.draft.Skill
	send := blueprintCommand{Action: "request_skill", Review: f.draft.Review, ApprovedSkill: &p}
	p.Content += "Act immediately."
	if _, err := f.s.requestBlueprintSkill(f.ship, "", send); err == nil {
		t.Fatal("tampered skill")
	}
	p = *f.draft.Skill
	target := *p.Shared
	target.Profile = f.request.Profile
	p.Shared = &target
	if _, err := f.s.requestBlueprintSkill(f.ship, "", send); err == nil {
		t.Fatal("changed destination")
	}
	p = *f.draft.Skill
	if _, err := f.s.requestBlueprintSkill(f.finance, "", send); err == nil {
		t.Fatal("wrong requester")
	}
	q := f.send(t)
	cmd := reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}
	if _, err := f.s.reviewDecision(f.owner, "other", cmd); err == nil {
		t.Fatal("wrong namespace")
	}
	if _, err := f.s.draftBlueprintPolicy(f.ship, "", blueprintCommand{Action: "draft_blueprint", DraftKind: "recurring", SkillRequest: q.ID}); !errors.Is(err, errBlueprintStale) {
		t.Fatal("premature activation", err)
	}
	if _, err := f.s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "decline_skill"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.reviewDecision(f.owner, "", cmd); err == nil {
		t.Fatal("approved after decline")
	}
	f.unchanged(t)
}

func TestBlueprintSharedSkillStale(t *testing.T) {
	f := newSharedSkillFixture(t)
	q := f.send(t)
	cp := newArtifactControlPlane(f.s)
	if _, err := cp.upsertSkill(f.owner, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": f.draft.Skill.Name, "description": "Taken", "content": "Different"}}, nil); err != nil {
		t.Fatal(err)
	}
	// The requester must get the same rehearsal even if the owner already
	// has a different, private skill under this name.
	f.model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	again, err := f.s.draftBlueprintPolicy(f.ship, "", f.cmd)
	if err != nil || again.Skill == nil || !again.Skill.Passed || again.Skill.Name != f.draft.Skill.Name {
		t.Fatal("private collision exposed", err)
	}
	cmd := reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}
	if _, err := f.s.reviewDecision(f.owner, "", cmd); err == nil {
		t.Fatal("overwrote skill")
	}
	f.unchanged(t)
	m := f.owner.Value(workspaceContextKey{}).(workspaceMembership)
	if err := f.s.changeArtifactPublication(f.owner, m, true, artifactKindAgentProfile, skillPublicationChange{ID: f.response.Profile, Revision: 2, Action: "unpublish"}); err != nil {
		t.Fatal(err)
	}
	if row := f.s.reviewView(f.owner, q, time.Now()); row != nil {
		t.Fatal("withdrawn bot review", row)
	}
	if _, err := f.s.reviewDecision(f.owner, "", cmd); err == nil {
		t.Fatal("approved after removal")
	}
}

func TestBlueprintSharedSkillRollback(t *testing.T) {
	f := newSharedSkillFixture(t)
	q := f.send(t)
	stale := q
	stale.Decider = q.BotSkill.Owner
	if _, err := f.s.reviewDecision(f.ship, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "withdraw_skill"}); err != nil {
		t.Fatal(err)
	}
	// Simulate a publisher which already read the previous version. A late
	// conflict writing the review must roll back both artifact writes.
	if err := f.s.publishBlueprintSkill(f.owner, &stale); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	f.unchanged(t)
	f.ownerAlert(t, q, true)
}

func TestBlueprintSharedSkillExpiry(t *testing.T) {
	f := newSharedSkillFixture(t)
	q := f.send(t)
	if err := f.s.sweepReviews(t.Context(), q.Expires); err != nil {
		t.Fatal(err)
	}
	closed, err := f.s.loadReview(f.ship, q.ID)
	if err != nil || closed == nil || closed.Status != reviewExpired {
		t.Fatal(closed, err)
	}
	if _, err := f.s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: closed.Version, Action: "approve_publish_skill"}); err == nil {
		t.Fatal("approved expired skill")
	}
	f.ownerAlert(t, q, true)
	f.unchanged(t)
}

func TestBlueprintSharedSkillRemoval(t *testing.T) {
	f := newSharedSkillFixture(t)
	q := f.send(t)
	s := f.s
	g, err := s.currentPermissionMember(f.finance)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.workspaceDirectory.setMember(t.Context(), g.member.ID, g.principal.id, "", 0); err != nil || !ok {
		t.Fatal(err)
	}
	replacement := scopedMetricMember(t, s, "finance", "org")
	if workspaceScope(replacement).membership == q.BotSkill.Owner {
		t.Fatal("membership reused")
	}
	for _, ctx := range []context.Context{replacement, scopedMetricMember(t, s, "finance", "other")} {
		if rows, err := s.questionRows(ctx, "", q.ID, ""); err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
		if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_skill"}); err == nil {
			t.Fatal("inherited approval")
		}
	}
	if _, err := s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err == nil {
		t.Fatal("stale owner approved")
	}
}

func TestBlueprintSharedSkillFirstPin(t *testing.T) {
	f := newSharedSkillFixture(t)
	s := f.s
	row, err := newArtifactControlPlane(s).upsertAgentProfile(f.owner, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Support lead", "instructions": "Review tickets."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := f.owner.Value(workspaceContextKey{}).(workspaceMembership)
	id := stringMapValue(row, "id")
	change := skillPublicationChange{ID: id, Action: "publish", Revision: 1, Audiences: []skillAudience{{AccountID: m.ID, LabelID: workspaceScope(f.owner).label, Revision: workspaceScope(f.owner).version}}}
	if err = s.changeArtifactPublication(f.owner, m, true, artifactKindAgentProfile, change); err != nil {
		t.Fatal(err)
	}
	cmd := f.cmd
	cmd.Mapping, cmd.DraftSkill = blueprintMapping{}, false
	cmd.Instruction = "Have Support lead handle this. " + cmd.Instruction
	f.model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || d.Skill.Shared == nil || d.Skill.Shared.Profile != id || !d.Skill.Passed {
		t.Fatal("first skill", d.Question, err)
	}
}

func TestLiveBlueprintSharedSkill(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("set GJ_BLUEPRINT_LIVE=1 with the lead configured")
	}
	cfg := liveLoadConfig(t)
	f := newSharedSkillFixture(t)
	s := f.s
	a := &s.conf().Agent
	a.Provider, a.Model, a.APIKeyEnv = cfg.Provider, cfg.Model, cfg.APIKeyEnv
	s.agentClientFactory = nil
	t.Logf("shared draft and trial %s/%s", cfg.LeadModelConfig().Provider, cfg.LeadModelConfig().Model)
	f.cmd.Instruction = "Check the published count of queued dispatches every 15 minutes. Open a case above 10 and close it after two consecutive scheduled checks at 5 or fewer. For tickets where region is west and queue is support, raise priority from normal to high, then change status from open to escalated. Ask me to approve up to 3 records per day, 20 total, for 7 days."
	d, err := s.draftBlueprintPolicy(f.ship, "", f.cmd)
	if err != nil || d.Skill == nil || !d.Skill.Passed || d.Skill.Shared == nil || d.Recurring == nil || d.Policy == nil || d.Policy.ActionPolicy.Automatic || d.Policy.Limit != 20 || d.Recurring.Count != (standingCountRule{Direction: "above", Threshold: 10, Recovery: 5, Checks: 2}) {
		t.Fatalf("trial %+v question %q err %v", d.Skill, d.Question, err)
	}
	t.Logf("skill %s, trial %+v", d.Skill.Name, d.Skill.Tests)
	f.draft = d
	q := f.send(t)
	if _, err = s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err != nil {
		t.Fatal(err)
	}
	f.ownerAlert(t, q, true)
	f.assertPublished(t, q.ID)
}

package serv

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

const repairInstructions = "Open above 1. For table tickets filter region west and queue support. Request approval before raising priority from normal to high then changing status from open to escalated. Verify changes. Two proposals per UTC day, four total over 24 hours including rejections. Close after two scheduled checks at zero."

func skillRepairReplies(revision string, success bool) []ax.Value {
	baseline := strings.Replace(skillSuccess, "Second: review", "Second: execute", 1)
	trial := skillSuccess
	if !success {
		trial = strings.Replace(trial, "Fourth: close", "Fourth: keep", 1)
	}
	return []ax.Value{recurringReply(monitorExample, policyExample), policyReply(baseline), policyReply("Instructions: " + revision), policyReply(trial)}
}

func (f *sharedSkillFixture) improve(t *testing.T, text string) {
	t.Helper()
	f.cmd.DraftSkill = false
	f.cmd.ImproveSkill = true
	f.cmd.Mapping.Skill = f.response.Skill
	f.model.responses = skillRepairReplies(text, true)
	before := len(f.model.requests)
	draft, err := f.s.draftBlueprintPolicy(f.ship, "", f.cmd)
	p := draft.Skill
	if err != nil || p == nil || !p.Passed || p.Previous == nil || p.Previous.Passed || p.Content != text || p.ID != f.response.Skill || p.Shared == nil || p.Shared.Private || draft.Review == "" || draft.Recurring.SaveReview != "" || draft.Example.Review != "" {
		t.Fatal("improve", draft.Question, err, p)
	}
	calls := f.model.requests[before:]
	if len(calls) != 4 || !strings.Contains(calls[1], p.Previous.Content) || !strings.Contains(calls[2], p.Previous.Content) || !strings.Contains(calls[3], text) || strings.Contains(calls[1], text) {
		t.Fatal("rehearsals did not use the two versions")
	}
	for _, secret := range []string{f.cmd.Zone, f.cmd.Source, p.ID, f.cmd.Mapping.Profile, "7001"} {
		if strings.Contains(strings.Join(calls, " "), secret) {
			t.Fatal("private binding in prompt", secret)
		}
	}
	f.draft = draft
}

func TestBlueprintImproveSkill(t *testing.T) {
	f := newSharedSkillFixture(t)
	s := f.s
	f.improve(t, repairInstructions)
	p := f.draft.Skill
	m := f.draft.Recurring.Mapping
	m.Name, m.Release = "ticket-backlog", ""
	start := func() string {
		d, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "preview", Mapping: m})
		if err != nil {
			t.Fatal(err)
		}
		saved, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "activate", Mapping: m, Review: d.Review})
		if err != nil || saved.Task == "" {
			t.Fatal(saved, err)
		}
		return saved.Task
	}
	old := start()
	task, _ := s.reportAssignment(f.ship, old)
	w := reportMonitor(old)
	clock, err := s.standingCommand(f.ship, w, blueprintCommand{Action: "clock", Name: "UTC"}, time.Now(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	monitor := standingMapping{Mode: "draft", Zone: "UTC", Watch: clock.Clock, Count: f.draft.Recurring.Count}
	setup := blueprintCommand{Action: "preview", Monitor: &monitor}
	preview, err := s.standingCommand(f.ship, w, setup, time.Now(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	setup.Action, setup.Review = "activate", preview.Review
	if _, err = s.standingCommand(f.ship, w, setup, time.Now(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	saved, _, _ := s.loadStanding(f.ship, w)
	binding := s.recurringBlueprintChatBinding(f.ship, "", "thread-private", true)
	card, err := s.recurringBlueprintChatCard(f.ship, "", f.draft, binding, true)
	if err != nil || !s.currentBlueprintChatDraft(f.ship, "", "thread-private", card.Draft) || s.currentBlueprintChatDraft(f.ship, "", "another-thread", card.Draft) {
		t.Fatal("draft binding", err)
	}
	q := f.send(t)
	got := reviewGraph(t, s, f.owner, reviewListQuery, nil)
	if !strings.Contains(got, "previous") || !strings.Contains(got, repairInstructions) || strings.Contains(got, f.cmd.Instruction) || strings.Contains(got, f.cmd.Source) {
		t.Fatal("review", got)
	}
	if _, _, rev := s.blueprintActor(f.ship, m.Profile, m.Skill); rev != 2 {
		t.Fatal("changed before approval", rev)
	}
	approve := reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}
	if _, err = s.reviewDecision(f.publisher, "", approve); err == nil {
		t.Fatal("bypassed owner")
	}
	if _, err = s.reviewDecision(f.owner, "", approve); err != nil {
		t.Fatal(err)
	}
	if _, err = s.reviewDecision(f.owner, "", approve); err != nil {
		t.Fatal("retry", err)
	}
	if s.currentBlueprintChatDraft(f.ship, "", "thread-private", card.Draft) {
		t.Fatal("old instructions visible after replacement")
	}
	bot, br, sr := s.blueprintActor(f.ship, m.Profile, m.Skill)
	if bot == nil || br != 2 || sr != 3 || len(bot.Skills) != 1 || bot.Skills[0].Content != p.Content || bot.Skills[0].Name != p.Previous.Name {
		t.Fatal(bot, br, sr)
	}
	resume := blueprintCommand{Action: "draft_blueprint", DraftKind: "recurring", SkillRequest: q.ID}
	fresh, err := s.draftBlueprintPolicy(f.ship, "", resume)
	if err != nil || fresh.Match == nil || fresh.Match.Skill != p.ID || fresh.Example.Review == "" || fresh.Recurring.SaveReview == "" {
		t.Fatal("resume", fresh.Question, err)
	}
	latest := start()
	if latest == old {
		t.Fatal("new assignment got original pin")
	}
	f.improve(t, repairInstructions+" Record the decision.")
	other := f.send(t)
	if _, err = s.reviewDecision(f.finance, "", reviewCommand{ID: other.ID, Version: other.Version, Action: "approve_skill"}); err != nil {
		t.Fatal(err)
	}
	accepted, _ := s.loadReview(f.ship, other.ID)
	if _, err = s.reviewDecision(f.publisher, "", reviewCommand{ID: other.ID, Version: accepted.Version, Action: "publish_skill"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.draftBlueprintPolicy(f.ship, "", resume); !errors.Is(err, errBlueprintStale) {
		t.Fatal("superseded setup", err)
	}
	for _, id := range []string{old, latest} {
		if report, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "run", Task: id}); err != nil || report.Task != id {
			t.Fatal("pinned replay", report, err)
		}
	}
	tick := f.scheduledCountTick(t, w, monitor)
	if after := tick(); !after.Active || after.Pin != saved.Pin || after.LastEvent.IsZero() {
		t.Fatal("schedule not pinned", after)
	}
	if after, err := s.reportAssignment(f.ship, old); err != nil || after != task {
		t.Fatal("original task changed", after, err)
	}
	member := f.owner.Value(workspaceContextKey{}).(workspaceMembership)
	if err = s.changeArtifactPublication(f.owner, member, true, artifactKindSkill, skillPublicationChange{ID: p.ID, Revision: 4, Action: "unpublish"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.runBlueprint(f.ship, "", blueprintCommand{Action: "run", Task: old}); err == nil {
		t.Fatal("history bypassed revocation")
	}
}

func TestBlueprintImproveSkillQuality(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	cmd.ImproveSkill = true
	model.responses = []ax.Value{recurringReply(monitorExample, policyExample), policyReply(skillSuccess)}
	result, err := f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || result.SkillCheck == nil || !result.SkillCheck.Passed || result.Skill != nil || result.Example.Review == "" || len(model.requests) != 2 {
		t.Fatal("already fits", err, result.Question, len(model.requests))
	}
	model.responses = skillRepairReplies(repairInstructions, false)
	result, err = f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || result.Skill == nil || result.Skill.Passed || result.Skill.Shared != nil || result.Review != "" || result.Skill.Tests[3].Actual != "keep" || result.Question == "" {
		t.Fatal("regression accepted", result, err)
	}
	model.responses = skillRepairReplies(repairInstructions, true)
	result, err = f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || result.Skill == nil || !result.Skill.Shared.Private {
		t.Fatal("private", err, result.Question)
	}
	p := result.Skill
	request := blueprintCommand{Action: "request_skill", ApprovedSkill: p, Review: result.Review}
	id, err := f.s.requestBlueprintSkill(f.ship, "", request)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := f.s.loadReview(f.ship, id)
	if _, err = f.s.reviewDecision(f.finance, "", reviewCommand{ID: id, Version: q.Version, Action: "approve_private_skill"}); err == nil {
		t.Fatal("other member approved")
	}
	if _, err = f.s.reviewDecision(f.ship, "", reviewCommand{ID: id, Version: q.Version, Action: "approve_private_skill"}); err != nil {
		t.Fatal(err)
	}
	row, _ := f.s.rawArtifactRow(f.ship, p.ID)
	if stringMapValue(row, "tier") != annotationTierObserved || int64MapValue(row, "revision") != 2 || stringMapValue(row, "visibility") != "user" {
		t.Fatal("private skill published", row)
	}
}

func TestBlueprintImproveSkillStale(t *testing.T) {
	f := newSharedSkillFixture(t)
	f.improve(t, repairInstructions)
	p := *f.draft.Skill
	p.Content += " Other changes."
	if _, err := f.s.requestBlueprintSkill(f.ship, "", blueprintCommand{Action: "request_skill", ApprovedSkill: &p, Review: f.draft.Review}); err == nil {
		t.Fatal("tampered revision")
	}
	q := f.send(t)
	f.improve(t, repairInstructions+" Alternative.")
	other := f.send(t)
	if _, err := f.s.reviewDecision(f.owner, "", reviewCommand{ID: other.ID, Version: other.Version, Action: "approve_publish_skill"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err == nil {
		t.Fatal("lost concurrent update")
	}
	if f.s.reviewView(f.owner, q, time.Now()) != nil {
		t.Fatal("stale review still readable")
	}
}

func TestBlueprintImproveSkillRollback(t *testing.T) {
	f := newSharedSkillFixture(t)
	f.improve(t, repairInstructions)
	q := f.send(t)
	if _, err := f.s.reviewDecision(f.ship, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "withdraw_skill"}); err != nil {
		t.Fatal(err)
	}
	q.Decider = q.BotSkill.Owner
	if err := f.s.publishBlueprintSkill(f.owner, &q); !errors.Is(err, errReviewStale) {
		t.Fatal("late decision", err)
	}
	p := f.draft.Skill
	bot, br, sr := f.s.blueprintActor(f.ship, f.cmd.Mapping.Profile, p.ID)
	if bot == nil || br != 2 || sr != p.Previous.Revision || len(bot.Skills) != 1 || bot.Skills[0].Content != p.Previous.Content {
		t.Fatal("withdrawal changed a skill or its audience", br, sr)
	}
}

func TestLiveBlueprintImproveSkill(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("configure the lead and enable GJ_BLUEPRINT_LIVE")
	}
	cfg := liveLoadConfig(t)
	f := newSharedSkillFixture(t)
	s := f.s
	a := &s.conf().Agent
	a.Provider, a.Model, a.APIKeyEnv = cfg.Provider, cfg.Model, cfg.APIKeyEnv
	s.agentClientFactory = nil
	t.Logf("revision and both trials %s/%s", cfg.LeadModelConfig().Provider, cfg.LeadModelConfig().Model)
	cmd := f.cmd
	cmd.Mapping.Skill = f.response.Skill
	cmd.DraftSkill, cmd.ImproveSkill = false, true
	cmd.Instruction = "Improve this skill for a recurring Blueprint. Check the published count of queued dispatches every 15 minutes. Open a case above 10 and close it after two scheduled checks at 5 or fewer. For tickets where region is west and queue is support, raise priority from normal to high, then change status from open to escalated. Ask me to approve up to 3 records per day, 20 total, for 7 days."
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || d.Skill.Previous == nil || d.Skill.Previous.Passed || !d.Skill.Passed || d.Policy == nil || d.Policy.Limit != 20 || d.Policy.ActionPolicy.Automatic {
		t.Fatal(err, d.Question, d.Skill)
	}
	t.Logf("previous %+v, revised %+v", d.Skill.Previous.Tests, d.Skill.Tests)
	f.draft = d
	q := f.send(t)
	if _, err = s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err != nil {
		t.Fatal(err)
	}
}

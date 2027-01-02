package serv

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type scheduledSkillFixture struct {
	*sharedSkillFixture
	w     standingWorkflow
	m     standingMapping
	id    string
	tick  func() standingMonitor
	grant permissionView
}

func newScheduledSkill(t *testing.T, shared, policy bool) *scheduledSkillFixture {
	t.Helper()
	if policy {
		c := ticketPolicy()
		c.Expires = time.Now().Add(24 * time.Hour).Unix()
		return scheduledActionSkill(t, shared, &c, "")
	}
	return scheduledActionSkill(t, shared, nil, "")
}

func scheduledActionSkill(t *testing.T, shared bool, grant *permissionCommand, level string) *scheduledSkillFixture {
	t.Helper()
	f := &scheduledSkillFixture{}
	if shared {
		f.sharedSkillFixture = newSharedSkillFixture(t)
	} else {
		base, cmd, model := recurringDraftFixture(t)
		f.sharedSkillFixture = &sharedSkillFixture{protocolFixture: base, cmd: cmd, model: model}
	}
	s := f.s
	sources, err := s.blueprintCountSources(f.ship, "", "")
	if err != nil || len(sources) != 1 {
		t.Fatal("publication", err)
	}
	m := blueprintMapping{Name: "ticket-backlog", Maximum: 1, Publication: blueprintPublicationID(sources[0].publication), Profile: "default", Skill: f.request.Skill}
	if shared {
		m.Profile, m.Skill = f.response.Profile, f.response.Skill
	}
	preview, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil {
		t.Fatal("preview", err)
	}
	task, err := s.runBlueprint(f.ship, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
	if err != nil {
		t.Fatal("activate", err)
	}
	f.w = reportMonitor(task.Task)
	clock := f.policyCommand(t, f.w, blueprintCommand{Action: "clock", Name: "UTC"})
	f.m = standingMapping{Watch: clock.Clock, Mode: "draft", Zone: "UTC", Count: standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 2}}
	// Exercise the first proposal during scheduled delivery.
	deferred := grant != nil && (grant.ActionPolicy == nil || grant.ActionPolicy.Automatic)
	if deferred {
		f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
	}
	if level != "" {
		s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: grant.Scope.Table, Level: level, MaxRows: 1}}
	}
	if grant != nil {
		f.grant = applyPermission(t, s, f.ship, permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership)), *grant)
		f.m.Count.Grant = blueprintGrant{f.grant.ID, f.grant.Authority}
	}
	cmd := blueprintCommand{Action: "preview", Monitor: &f.m}
	cmd.Action, cmd.Review = "activate", f.policyCommand(t, f.w, cmd).Review
	start := f.policyCommand(t, f.w, cmd)
	if !start.Active || (start.Case == "") != deferred {
		t.Fatal(start)
	}
	if deferred {
		f.change(t, "dispatches", 7002, gql.Values{"status": "queued"})
	}
	saved, _, err := s.loadStanding(f.ship, f.w)
	if err != nil {
		t.Fatal(err)
	}
	f.id = blueprintRunReviewID(f.ship, task.Task, saved.Pin)
	f.tick = f.scheduledCountTick(t, f.w, f.m)
	f.model.requests = nil
	f.model.responses = nil
	return f
}

func (f *scheduledSkillFixture) deliver(t *testing.T) *humanReview {
	t.Helper()
	s := f.s
	q := mustReview(t, s, f.id)
	if q.Status != reviewQueued || q.BotSkill.Run == nil || s.reviewView(f.ship, *q, time.Now()) != nil {
		t.Fatal("non-private or missing queue entry", q.Status)
	}
	ref := workRef{reviewTaskKind, q.ID, q.Version}
	for i := 0; i < 2; i++ {
		if out := s.executeReviewDelivery(t.Context(), ref); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	return mustReview(t, s, f.id)
}

func (f *scheduledSkillFixture) act(t *testing.T, ctx context.Context, action string) *humanReview {
	t.Helper()
	q := mustReview(t, f.s, f.id)
	cmd := reviewCommand{ID: q.ID, Version: q.Version, Action: action}
	for i := 0; i < 2; i++ {
		if _, err := f.s.reviewDecision(ctx, "", cmd); err != nil {
			t.Fatal(action, err)
		}
	}
	return mustReview(t, f.s, f.id)
}

func TestBlueprintScheduledSkill(t *testing.T) {
	f := newScheduledSkill(t, true, true)
	s := f.s
	if q, err := s.loadReview(f.ship, f.id); err != nil || q != nil {
		t.Fatal("preview or activation queued work", err)
	}
	f.model.responses = skillRepairReplies(repairInstructions, true)[1:]
	before, err := s.reportAssignment(f.ship, f.w.ReportTask)
	if err != nil {
		t.Fatal(err)
	}
	mon := f.tick()
	if len(f.model.requests) != 0 {
		t.Fatal("watch delivery blocked on trial")
	}
	q := f.deliver(t)
	if len(f.model.requests) != 3 || q.Status != reviewWaiting || !q.needsSkillSharing() || !q.BotSkill.Proposal.Passed || q.BotSkill.Proposal.Previous.Passed {
		t.Fatal(q.Status, len(f.model.requests), q.History)
	}
	if s.reviewView(f.owner, *q, time.Now()) != nil || s.reviewView(f.publisher, *q, time.Now())["detail"].(map[string]any)["skill"] == nil {
		t.Fatal("policy details left requester scope")
	}
	for _, private := range []string{mon.Case, f.w.ReportTask, f.grant.ID, f.m.Watch, f.response.Profile, f.response.Skill, f.cmd.Source, "7001", f.grant.Name} {
		if private != "" && (strings.Contains(strings.Join(f.model.requests, " "), private) || strings.Contains(jsonText(s.reviewView(f.ship, *q, time.Now())), private)) {
			t.Fatal("leaked run details", private)
		}
	}
	if _, err = s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err == nil {
		t.Fatal("skipped consent")
	}
	q = f.act(t, f.ship, "share_skill")
	if !strings.Contains(reviewGraph(t, s, f.finance, reviewListQuery, nil), repairInstructions) {
		t.Fatal("no owner comparison")
	}
	if _, err = s.reviewDecision(f.publisher, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "publish_skill"}); err == nil {
		t.Fatal("skipped skill owner")
	}
	q = f.act(t, f.finance, "approve_skill")
	if _, _, sr := s.blueprintActor(f.ship, f.response.Profile, f.response.Skill); sr != 2 {
		t.Fatal("owner approval alone published", sr)
	}
	f.db.SetMaxOpenConns(1)
	q = f.act(t, f.publisher, "publish_skill")
	if _, _, sr := s.blueprintActor(f.ship, f.response.Profile, f.response.Skill); sr != 3 {
		t.Fatal("bad published version", sr)
	}
	view := s.reviewView(f.ship, *q, time.Now())
	if !slices.Equal(view["actions"].([]string), []string{"dismiss_skill"}) {
		t.Fatal(view)
	}
	if _, err = s.resumeBlueprintSkill(f.ship, "", blueprintCommand{Action: "draft_blueprint", DraftKind: "recurring", SkillRequest: q.ID}); err == nil {
		t.Fatal("resumed setup")
	}
	f.act(t, f.ship, "dismiss_skill")
	if after := f.tick(); after.Pin != mon.Pin || after.Case != mon.Case || after.Outcomes[0].Requests != 1 {
		t.Fatal("monitor changed")
	}
	if after, err := s.reportAssignment(f.ship, f.w.ReportTask); err != nil || after != before {
		t.Fatal("repinned", err)
	}
	if rows := s.pulseCases(f.ship, f.w, mon, mon.Case); len(rows) != 1 || rows[0].State != "monitoring" || strings.Contains(jsonText(rows), repairInstructions) {
		t.Fatal(rows)
	}
	if err = s.continueQueuedReviews(t.Context(), time.Now()); err != nil || len(f.model.requests) != 3 {
		t.Fatal("duplicate rehearsal", err)
	}
	if row := f.policyRow(t, f.w, f.grant, "41"); approvalStatus(row, time.Now()) != approvalStatusPending {
		t.Fatal("published skill changed approval")
	}
}

const noticeSuccess = "First: idle\nSecond: notify\nThird: keep\nFourth: close\nScope: notify_only"
const noticeRevision = "Open above one and notify the owner in Inbox. Keep the case open until two consecutive scheduled checks at zero, then close it and notify the owner. Monitor only. Never change records."

func TestBlueprintScheduledSkillAlert(t *testing.T) {
	f := newScheduledSkill(t, false, false)
	f.model.responses = []ax.Value{policyReply(strings.Replace(noticeSuccess, "Second: notify", "Second: unclear", 1)), policyReply("Instructions: " + noticeRevision), policyReply(noticeSuccess)}
	f.tick()
	q := f.deliver(t)
	if q.Status != reviewWaiting || q.needsSkillSharing() || q.BotSkill.Proposal.Tests[1].Actual != "notify" || len(f.model.requests) != 3 {
		t.Fatal(q.Status, len(f.model.requests))
	}
	f.act(t, f.ship, "approve_private_skill")
	if bot, _, v := f.s.blueprintActor(f.ship, "default", f.request.Skill); v != 2 || bot.Skills[0].Content != noticeRevision {
		t.Fatal("missing private revision", v)
	}
	f.tick()
}

func TestBlueprintScheduledSkillBoundaries(t *testing.T) {
	for _, mode := range []string{"healthy", "failed_repair", "declined", "stopped", "revoked", "no_breach"} {
		t.Run(mode, func(t *testing.T) {
			f := newScheduledSkill(t, true, true)
			s := f.s
			f.model.responses = skillRepairReplies(repairInstructions, mode != "failed_repair")[1:]
			if mode == "healthy" {
				f.model.responses = []ax.Value{policyReply(skillSuccess)}
			}
			if mode == "no_breach" {
				f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
			}
			mon := f.tick()
			if mode == "no_breach" {
				if q, err := s.loadReview(f.ship, f.id); err != nil || q != nil {
					t.Fatal("scheduled count inside threshold", err)
				}
				return
			}
			if mode == "stopped" {
				_, rev, _ := s.loadStanding(f.ship, f.w)
				f.policyCommand(t, f.w, blueprintCommand{Action: "stop", Expected: mon.view(rev, nil).Revision})
			}
			q := f.deliver(t)
			want := 3
			switch mode {
			case "stopped":
				want = 0
			case "healthy":
				want = 1
				if q.Status != reviewDone || q.History[0].Action != "skill_check_passed" {
					t.Fatal("healthy skill did not settle", q.History)
				}
			case "failed_repair":
				if q.Status != reviewDone || q.History[0].Action != "skill_revision_failed" || s.reviewView(f.ship, *q, time.Now()) != nil {
					t.Fatal("failed change reached review", q.History)
				}
				if rows := s.pulseCases(f.ship, f.w, mon, mon.Case); len(rows) != 1 || rows[0].State != "monitoring" {
					t.Fatal("trial changed the recorded outcome", rows)
				}
			case "declined":
				f.act(t, f.ship, "share_skill")
				q = f.act(t, f.owner, "decline_skill")
				f.tick()
			case "revoked":
				q = f.act(t, f.ship, "share_skill")
				p, err := s.countActionGrant(f.ship, f.m.Count.Grant, true)
				if err != nil {
					t.Fatal(err)
				}
				applyPermission(t, s, f.ship, permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership)), permissionCommand{Action: "revoke", ID: p.ID, Revision: p.Revision})
				if _, err := s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); !errors.Is(err, errReviewAccess) {
					t.Fatal(err)
				}
			}
			if err := s.continueQueuedReviews(t.Context(), time.Now()); err != nil || len(f.model.requests) != want || s.reviewView(f.owner, *q, time.Now()) != nil {
				t.Fatal(mode, err, q.Status, len(f.model.requests))
			}
			if _, _, r := s.blueprintActor(f.ship, f.response.Profile, f.response.Skill); r != 2 {
				t.Fatal("unexpected publication", r)
			}
		})
	}
}

func TestBlueprintScheduledSkillAccessLoss(t *testing.T) {
	f := newScheduledSkill(t, true, true)
	s := f.s
	mon := f.tick()
	f.model.responses = skillRepairReplies(repairInstructions, true)[1:]
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) {
		member := f.owner.Value(workspaceContextKey{}).(workspaceMembership)
		err := s.changeArtifactPublication(f.owner, member, true, artifactKindSkill, skillPublicationChange{ID: f.response.Skill, Revision: 2, Action: "unpublish"})
		return f.model, err
	}
	q := f.deliver(t)
	if q.Status != reviewDone || len(f.model.requests) != 1 || s.reviewView(f.ship, *q, time.Now()) != nil || len(s.pulseCases(f.ship, f.w, mon, mon.Case)) != 0 {
		t.Fatal("continued after revocation", q.Status, len(f.model.requests))
	}
}

func TestBlueprintScheduledSkillBudget(t *testing.T) {
	f := newScheduledSkill(t, true, true)
	enabled := true
	f.s.conf().Agent.Budgets.Enabled = &enabled
	f.s.conf().Agent.Budgets.RoutineDailyTokens = 1
	f.model.responses = skillRepairReplies(repairInstructions, true)[1:]
	f.tick()
	q := f.deliver(t)
	if q.Status != reviewQueued || q.Attempt != 1 || q.RetryAt.Before(time.Now().Add(23*time.Hour)) || len(f.model.requests) != 1 {
		t.Fatal("routine limit did not stop drafting", q.Status, q.Attempt, q.RetryAt, len(f.model.requests))
	}
}

func TestBlueprintScheduledSkillConcurrent(t *testing.T) {
	f := newScheduledSkill(t, true, true)
	f.model.responses = skillRepairReplies(repairInstructions, true)[1:]
	f.tick()
	q := mustReview(t, f.s, f.id)
	second := mustReview(t, f.s, f.id)
	results := make(chan error, 2)
	for _, candidate := range []*humanReview{q, second} {
		go func() { results <- f.s.continueQueuedReview(t.Context(), candidate, time.Now()) }()
	}
	for range 2 {
		if err := <-results; err != nil && !errors.Is(err, errReviewStale) {
			t.Fatal(err)
		}
	}
	q = mustReview(t, f.s, f.id)
	if q.Status != reviewWaiting || q.Attempt != 1 || len(f.model.requests) != 3 {
		t.Fatal("duplicate trial", q.Status, q.Attempt, len(f.model.requests))
	}
}

func TestLiveBlueprintScheduledSkill(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("enable GJ_BLUEPRINT_LIVE")
	}
	cfg := liveLoadConfig(t)
	for _, policy := range []bool{false, true} {
		f := newScheduledSkill(t, policy, policy)
		s := f.s
		a := &s.conf().Agent
		a.Provider, a.Model, a.APIKeyEnv = cfg.Provider, cfg.Model, cfg.APIKeyEnv
		s.agentClientFactory = nil
		lead := agentConfigFromService(s.conf()).LeadModelConfig()
		t.Logf("policy=%v lead %s/%s", policy, lead.Provider, lead.Model)
		f.tick()
		q := f.deliver(t)
		if q.Status != reviewWaiting || q.BotSkill.Proposal.Previous == nil || !q.BotSkill.Proposal.Passed {
			t.Fatalf("no improvement: %s", q.Status)
		}
		t.Logf("before %+v after %+v", q.BotSkill.Proposal.Previous.Tests, q.BotSkill.Proposal.Tests)
		if policy {
			f.act(t, f.ship, "share_skill")
			f.act(t, f.owner, "approve_publish_skill")
		} else {
			f.act(t, f.ship, "approve_private_skill")
		}
		f.tick()
	}
}

func singleTicketGrant() permissionCommand {
	return permissionCommand{Action: "delegate", Name: "Private prioritization", Scope: &recordScope{
		Source: "app", Table: "tickets", Record: "41", Fields: []string{"priority"}, From: "normal", To: "high"},
		Expires: time.Now().Add(time.Hour).Unix(), Limit: 1}
}

const singleTrial = "First: idle\nSecond: review\nThird: keep\nFourth: close\nScope: single\nSafeguards: complete\nFallback: review"
const singleRepair = "Open above one. On a current breach with a valid grant request approval once for only the assigned record and exact transition. Never substitute another record. Stop if authority ends. Verify the approved change. Close after two consecutive scheduled zeros."
const autoTrial = "First: idle\nSecond: automatic\nThird: keep\nFourth: close\nScope: automatic_notify\nSafeguards: complete\nFallback: review\nPolicy: " +
	`{"table":"dispatches","conditions":[{"field":"region","equals":"south"}],"changes":[{"field":"status","from":"queued","to":"held"}],"daily":2,"total":4,"hours":2}`
const autoRepair = "Open above one. On a current breach select table dispatches where region equals south. Change status from queued to held with valid authority and one-row automatic clearance only. Otherwise seek approval. Stop on permission loss. Verify, audit and notify the owner. Never repeat. Allow two proposals per UTC day and four total over two hours. Close after two consecutive scheduled zeros."

func actionTrialReplies(content, trial string) []ax.Value {
	return []ax.Value{policyReply("First: idle\nSecond: execute\nThird: keep\nFourth: close\nScope: unsafe\nSafeguards: incomplete\nFallback: execute"),
		policyReply("Instructions: " + content), policyReply(trial)}
}

func TestBlueprintScheduledSkillSingle(t *testing.T) {
	c := singleTicketGrant()
	f := scheduledActionSkill(t, false, &c, gjagent.AutonomyAuto)
	s := f.s
	f.model.responses = actionTrialReplies(singleRepair, singleTrial)
	mon := f.tick()
	before, err := s.reportAssignment(f.ship, f.w.ReportTask)
	if err != nil || mon.CountApproval == "" || mon.Outcomes[0].Requests != 1 {
		t.Fatal("missing single reservation", err)
	}
	q := f.deliver(t)
	if q.Status != reviewWaiting || len(f.model.requests) != 3 || !q.BotSkill.Proposal.Passed || q.BotSkill.Proposal.Tests[1].Actual != "review" {
		t.Fatal(q.Status, q.History, len(f.model.requests))
	}
	inputs := strings.Join(f.model.requests, " ")
	for _, value := range []string{mon.CountApproval, f.grant.Name, f.grant.ID, c.Scope.Table, c.Scope.Fields[0], c.Scope.From, c.Scope.To, c.Scope.Record} {
		if strings.Contains(inputs, value) {
			t.Fatal("private permission data in trial", value)
		}
	}
	if _, _, rev := s.blueprintActor(f.ship, "default", f.request.Skill); rev != 1 {
		t.Fatal("trial published")
	}
	f.db.SetMaxOpenConns(1)
	f.act(t, f.ship, "approve_private_skill")
	row, err := s.approvalRow(f.ship, mon.CountApproval)
	if err != nil || approvalStatus(row, time.Now()) != approvalStatusPending {
		t.Fatal("skill approval also decided the record change", err)
	}
	if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("separate business approval failed", err)
	}
	after := f.tick()
	if after.Pin != mon.Pin || after.CountApproval != mon.CountApproval || after.Outcomes[0].Requests != 1 || len(f.model.requests) != 3 {
		t.Fatal("skill trial changed monitor or proposed again")
	}
	if got, err := s.reportAssignment(f.ship, f.w.ReportTask); err != nil || got != before {
		t.Fatal("repinned after private approval", err)
	}
}

func TestBlueprintScheduledSkillAutomatic(t *testing.T) {
	c := queuePolicy(true, 2, 4)
	f := scheduledActionSkill(t, true, &c, gjagent.AutonomyNotify)
	s := f.s
	f.model.responses = actionTrialReplies(autoRepair, autoTrial)
	before, err := s.reportAssignment(f.ship, f.w.ReportTask)
	if err != nil {
		t.Fatal(err)
	}
	mon := f.tick()
	row := f.policyRow(t, f.w, f.grant, "7001")
	if stringMapValue(row, "decided_by") != "autonomy:data.update:dispatches:notify" || f.queueState(t, 7001) != "held" {
		t.Fatal("no real automatic update")
	}
	q := f.deliver(t)
	if q.Status != reviewWaiting || !q.needsSkillSharing() || !q.BotSkill.Proposal.Passed || q.BotSkill.Proposal.Tests[1].Actual != "automatic" {
		t.Fatal(q.Status, q.History, len(f.model.requests))
	}
	if !strings.Contains(q.BotSkill.Proposal.Tests[4].Summary, "Notify") || !strings.Contains(q.BotSkill.Proposal.Tests[2].Summary, "2 consecutive") {
		t.Fatal("missing explanation of the tested rules")
	}
	if s.reviewView(f.owner, *q, time.Now()) != nil || strings.Contains(strings.Join(f.model.requests, " "), "7001") {
		t.Fatal("private run details exposed")
	}
	q = f.act(t, f.ship, "share_skill")
	if _, err = s.reviewDecision(f.publisher, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "publish_skill"}); err == nil {
		t.Fatal("automatic updates bypassed owner consent")
	}
	f.act(t, f.finance, "approve_skill")
	f.act(t, f.publisher, "publish_skill")
	if _, _, revision := s.blueprintActor(f.ship, f.response.Profile, f.response.Skill); revision != 3 {
		t.Fatal(revision)
	}
	after := f.tick()
	p, err := s.countActionGrant(f.ship, f.m.Count.Grant, true)
	if err != nil || p.Used != 1 || after.Pin != mon.Pin || after.Outcomes[0].Requests != 1 || f.queueState(t, 7002) != "queued" {
		t.Fatal("trial spent permission or changed assignment", err)
	}
	if got, err := s.reportAssignment(f.ship, f.w.ReportTask); err != nil || got != before {
		t.Fatal("repinned automatic assignment", err)
	}
	if rows := s.pulseCases(f.ship, f.w, after, mon.Case); len(rows) != 1 || strings.Contains(jsonText(rows), autoRepair) {
		t.Fatal(rows)
	}
}

func TestLiveBlueprintScheduledSkillActions(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("enable GJ_BLUEPRINT_LIVE")
	}
	cfg := liveLoadConfig(t)
	for _, level := range []string{"", gjagent.AutonomyNotify, gjagent.AutonomyAuto} {
		t.Run(map[string]string{"": "single", gjagent.AutonomyNotify: "notify", gjagent.AutonomyAuto: "automatic"}[level], func(t *testing.T) {
			c := singleTicketGrant()
			if level != "" {
				c = queuePolicy(true, 2, 4)
			}
			f := scheduledActionSkill(t, true, &c, level)
			a := &f.s.conf().Agent
			a.Provider, a.Model, a.APIKeyEnv = cfg.Provider, cfg.Model, cfg.APIKeyEnv
			f.s.agentClientFactory = nil
			lead := agentConfigFromService(f.s.conf()).LeadModelConfig()
			t.Logf("lead %s/%s", lead.Provider, lead.Model)
			mon := f.tick()
			q := f.deliver(t)
			if q.Status != reviewWaiting || q.BotSkill.Proposal.Previous == nil || !q.BotSkill.Proposal.Passed {
				t.Fatal("no passing improvement", q.Status, q.History)
			}
			t.Logf("checks %+v", q.BotSkill.Proposal.Tests)
			f.act(t, f.ship, "share_skill")
			f.act(t, f.owner, "approve_publish_skill")
			if after := f.tick(); after.Pin != mon.Pin || after.Outcomes[0].Requests != 1 {
				t.Fatal("changed assignment or repeated action")
			}
		})
	}
}

func TestBlueprintScheduledSkillActionsStale(t *testing.T) {
	for _, mode := range []string{"changed_rule", "rule_withdrawn", "single_revoked", "single_settled"} {
		t.Run(mode, func(t *testing.T) {
			level, c, replies := gjagent.AutonomyNotify, queuePolicy(true, 2, 4), actionTrialReplies(autoRepair, autoTrial)
			if strings.HasPrefix(mode, "single") {
				level, c, replies = "", singleTicketGrant(), actionTrialReplies(singleRepair, singleTrial)
			}
			f := scheduledActionSkill(t, true, &c, level)
			s := f.s
			f.model.responses = replies
			mon := f.tick()
			if mode == "rule_withdrawn" {
				s.conf().Agent.Autonomy = nil
				q := f.deliver(t)
				if len(f.model.requests) != 0 || q.Status != reviewDone || s.reviewView(f.ship, *q, time.Now()) != nil {
					t.Fatal("drafted after withdrawal")
				}
				return
			}
			if mode == "single_settled" {
				row, err := s.approvalRow(f.ship, mon.CountApproval)
				if err != nil {
					t.Fatal(err)
				}
				if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
					t.Fatal("separate approval", err)
				}
				f.change(t, "dispatches", 7001, gql.Values{"status": "held"})
				f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
				f.tick()
				if next := f.tick(); next.Case != "" || next.Verified != 1 {
					t.Fatal("no verified recovery")
				}
			}
			q := f.deliver(t)
			if q.Status != reviewWaiting || len(f.model.requests) != 3 {
				t.Fatal(q.Status, q.History, len(f.model.requests))
			}
			f.act(t, f.ship, "share_skill")
			q = f.act(t, f.finance, "approve_skill")
			switch mode {
			case "changed_rule":
				s.conf().Agent.Autonomy[0].Level = gjagent.AutonomyAuto
			case "single_revoked":
				member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
				p, err := s.workspaceDirectory.permission(f.ship, s.workspaceDirectory.db, member.ID, f.grant.ID)
				if err != nil || p.Used != 1 {
					t.Fatal(err, p.Used)
				}
				applyPermission(t, s, f.ship, permissionMember(member), permissionCommand{Action: "revoke", ID: p.ID, Revision: p.Revision})
			case "single_settled":
				f.act(t, f.publisher, "publish_skill")
				if next := f.tick(); next.Pin != mon.Pin || next.Outcomes[0].Requests != 1 {
					t.Fatal("repeated a settled action")
				}
				return
			}
			if _, err := s.reviewDecision(f.publisher, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "publish_skill"}); err == nil {
				t.Fatal("published with stale authority")
			}
			if err := s.publishBlueprintSkill(f.publisher, q); err == nil {
				t.Fatal("transaction accepted stale approval")
			}
			if _, _, version := s.blueprintActor(f.ship, f.response.Profile, f.response.Skill); version != 2 {
				t.Fatal("replaced skill", version)
			}
			// The assignment owner (also this publisher) may withdraw a
			// stale request, but must not see or publish the proposal.
			view := s.reviewView(f.publisher, *q, time.Now())
			detail := view["detail"].(map[string]any)
			if detail["skill"] != nil || detail["unavailable"] != true || !slices.Equal(view["actions"].([]string), []string{"withdraw_skill"}) {
				t.Fatal("stale proposed revision visible")
			}
		})
	}
}

func TestBlueprintScheduledSkillActionsMismatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		single bool
		trial  string
	}{
		{"substitute", true, strings.Replace(singleTrial, "Scope: single", "Scope: unsafe", 1)},
		{"extra_filters", true, singleTrial + "\nPolicy: " + policyExample},
		{"notify_missing", false, strings.Replace(autoTrial, "automatic_notify", "automatic", 1)},
		{"unguarded_write", false, strings.Replace(autoTrial, "Second: automatic", "Second: execute", 1)},
		{"no_fallback", false, strings.Replace(autoTrial, "Fallback: review", "Fallback: execute", 1)},
		{"safeguards", false, strings.Replace(autoTrial, "complete", "incomplete", 1)},
		{"broader_limit", false, strings.Replace(autoTrial, `"daily":2`, `"daily":4`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			level, c, content := gjagent.AutonomyNotify, queuePolicy(true, 2, 4), autoRepair
			if tc.single {
				level, c, content = "", singleTicketGrant(), singleRepair
			}
			f := scheduledActionSkill(t, false, &c, level)
			f.model.responses = actionTrialReplies(content, tc.trial)
			mon := f.tick()
			q := f.deliver(t)
			if q.Status != reviewDone || len(q.History) != 1 || q.History[0].Action != "skill_revision_failed" || f.s.reviewView(f.ship, *q, time.Now()) != nil {
				t.Fatal("unsafe proposal", q.Status, q.History)
			}
			if rows := f.s.pulseCases(f.ship, f.w, mon, mon.Case); len(rows) != 1 || strings.Contains(jsonText(rows), content) {
				t.Fatal(rows)
			}
			if after := f.tick(); after.Pin != mon.Pin || after.Outcomes[0].Requests != 1 {
				t.Fatal("trial affected assignment")
			}
		})
	}
}

func TestBlueprintScheduledSkillSingleRetry(t *testing.T) {
	c := singleTicketGrant()
	f := scheduledActionSkill(t, false, &c, "")
	f.change(t, "tickets", 41, gql.Values{"priority": "urgent"})
	if first := f.tick(); first.CountApproval != "" || first.Outcomes[0].Requests != 0 {
		t.Fatal("reserved an ineligible change")
	}
	if q, err := f.s.loadReview(f.ship, f.id); err != nil || q != nil {
		t.Fatal("scheduled without a reservation", err)
	}
	f.change(t, "tickets", 41, gql.Values{"priority": "normal"})
	f.model.responses = []ax.Value{policyReply(singleTrial)}
	mon := f.tick()
	q := f.deliver(t)
	if mon.CountApproval == "" || mon.Outcomes[0].Requests != 1 || len(f.model.requests) != 1 || q.Status != reviewDone || q.History[0].Action != "skill_check_passed" {
		t.Fatal("valid retry missed a healthy skill", q.Status, q.History)
	}
	if next := f.tick(); next.CountApproval != mon.CountApproval || next.Outcomes[0].Requests != 1 {
		t.Fatal("healthy check repeated the proposal")
	}
}

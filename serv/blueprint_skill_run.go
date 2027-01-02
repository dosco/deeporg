package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Private provenance, written only by scheduled delivery. Keep readings,
// record keys, approval decisions and permission proofs out of the review.
type blueprintSkillRun struct {
	Task, Pin, CaseKey, Role string
	ActionPin                string `json:",omitempty"`
	Started, Event           time.Time
	ShareApproved            bool
}

func blueprintRunReviewID(ctx context.Context, task, pin string) string {
	return reviewID(ctx, "", "scheduled-skill", documentHash(task, pin))
}

// A breach is a reason to check the instructions, never evidence that they
// caused the breach. At most one review per assignment and monitor binding,
// including after a decline. A concurrent insert loses to the same review ID.
func (s *graphjinService) queueBlueprintSkillCheck(ctx context.Context, w standingWorkflow, m standingMonitor) {
	if !m.Active || m.Unknown || !m.CountBreach || m.Case == "" || m.Report == nil || m.Report.ID != w.ReportTask ||
		!m.LastEvent.After(m.Started) || !s.canAskReview(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return
	}
	id := blueprintRunReviewID(ctx, w.ReportTask, m.Pin)
	if old, err := s.loadReview(ctx, id); err != nil || old != nil {
		return
	}
	if s.agentClientFactory == nil && !agentConfigFromService(s.conf()).LeadModelConfig().APIKeyConfigured() {
		return
	}
	owner, _ := artifactUserID(ctx)
	now := time.Now().UTC()
	role, _ := ctx.Value(core.UserRoleKey).(string)
	run := &blueprintSkillRun{Role: role, Task: w.ReportTask, Pin: m.Pin, Started: m.Started, Event: m.LastEvent, CaseKey: reviewKey(m.Case)}
	q := humanReview{ID: id, Owner: owner, Account: workAccountID(ctx), ManualOnly: true, Created: now, Expires: now.Add(reviewExpiry),
		Status: reviewQueued, BotSkill: &blueprintSkillReview{Run: run}}
	if err := s.saveReview(ctx, &q); err != nil && !errors.Is(err, errReviewStale) && s.log != nil {
		s.log.Warnf("Could not queue a Blueprint skill check")
	}
}

// Rebuild the watch owner's login instance, as scheduled report delivery
// does. Neither the publisher's identity nor a previous login can qualify.
func (s *graphjinService) blueprintRunOwner(ctx context.Context, q humanReview) (context.Context, error) {
	owner := s.ownerContext(ctx, q.Owner, q.BotSkill.Run.Role, q.Account)
	if owner.Err() != nil || q.Namespace != "" || !q.owned(owner) || !core.SourceAccessStillCurrent(owner) {
		return nil, errReviewStale
	}
	person, _, err := s.localWorkLogin(owner, q.Owner, q.Account)
	if err != nil {
		return nil, errReviewStale
	}
	if person != nil {
		owner = context.WithValue(owner, localAccountInstanceKey{}, person.InstanceID)
	}
	return owner, nil
}

type blueprintRunCheck struct {
	bot            sharedSkillBot
	profile, watch string
	rule           standingCountRule
	policy         blueprintSkillContract
	actionPin      string
}

// Resolve the original case and the currently authorized definition. An
// already published change may still run on its old pin but must never be
// used to propose changes to a later revision. Closed cases remain valid while retained.
func (s *graphjinService) blueprintRunCheck(ctx context.Context, q humanReview) (blueprintRunCheck, error) {
	var zero blueprintRunCheck
	r := q.BotSkill.Run
	if ctx.Err() != nil || !q.owned(ctx) || !q.ManualOnly || !time.Now().Before(q.Expires) ||
		q.ID != blueprintRunReviewID(ctx, r.Task, r.Pin) || !s.canAskReview(ctx) || !s.canScheduleBlueprintReport(ctx) {
		return zero, errReviewStale
	}
	w := reportMonitor(r.Task)
	m, _, err := s.loadStanding(ctx, w)
	if err != nil || !m.Active || m.Unknown || m.Pin != r.Pin || !m.Started.Equal(r.Started) ||
		!r.Event.After(m.Started) || m.LastEvent.Before(r.Event) || r.CaseKey == "" ||
		(m.Case == "" || reviewKey(m.Case) != r.CaseKey) && !slices.ContainsFunc(m.Outcomes, func(o standingOutcome) bool {
			return o.Closed != nil && o.CaseKey == r.CaseKey
		}) {
		return zero, errReviewStale
	}
	in, err := s.resolveStandingInput(ctx, w, m, true, "")
	if err != nil || in.pin != m.Pin {
		return zero, errReviewStale
	}
	c := blueprintRunCheck{profile: in.mapping.Profile, watch: m.Mapping.Watch, rule: m.Mapping.Count}
	if c.rule.Grant.ID != "" {
		c.policy, c.actionPin, err = s.blueprintRunContract(ctx, m, in, r.CaseKey)
		if err != nil {
			return zero, err
		}
		c.rule.Grant = blueprintGrant{}
	}
	// Recheck the exact authority used in the trial at every later
	// decision, including inside the skill publication transaction.
	if (r.ActionPin != "" || q.Status != reviewQueued) && r.ActionPin != c.actionPin {
		return zero, errReviewStale
	}
	c.bot, err = s.blueprintRevisionTarget(ctx, in.mapping.Profile, in.mapping.Skill)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return zero, errReviewStale
	}
	return c, nil
}

func (s *graphjinService) blueprintRunContract(ctx context.Context, m standingMonitor, in standingInput, caseKey string) (blueprintSkillContract, string, error) {
	var zero blueprintSkillContract
	if !s.canDraftBlueprintPolicy(ctx, "") {
		return zero, "", errReviewStale
	}
	key := m.Mapping.Count.Grant
	if !m.PolicyAction {
		if !s.blueprintSingleSkillCurrent(ctx, m, in, caseKey) {
			return zero, "", errReviewStale
		}
		c := blueprintSkillContract{Scope: skillSingle}
		return c, documentHash(key, c, m.CountApproval), nil
	}
	p, err := s.countActionGrant(ctx, key, true)
	if err != nil || p.Kind != recordPolicyGrant || p.ActionPolicy == nil || p.Scope.Source != in.publication.Rule.Database {
		return zero, "", errReviewStale
	}
	// Blueprint trials express durations in whole hours. Saving a
	// preview may consume part of the first minute of its lifetime.
	seconds := p.Expires - p.Starts
	hours := (seconds + 3599) / 3600
	if hours < 1 || hours > 90*24 || hours*3600-seconds >= 60 {
		return zero, "", errReviewStale
	}
	c := blueprintTrialPolicy(p, int(hours))
	if !p.ActionPolicy.Automatic {
		return c, "", nil
	}
	decision := s.policyAutonomy(p)
	if decision.Rule == "" || len(p.ActionPolicy.Then) != 0 {
		return zero, "", errReviewStale
	}
	switch decision.Level {
	case gjagent.AutonomyNotify:
		c.Scope = skillAutomaticNotify
	case gjagent.AutonomyAuto:
		c.Scope = skillAutomatic
	default:
		return zero, "", errReviewStale
	}
	return c, documentHash(key, c, decision.Rule), nil
}

// The count has already spent its single proposal. Check its own reservation
// rather than asking for a fresh grant, looking up the record or replaying
// the change. Approval and recovery may have occurred since the breach.
func (s *graphjinService) blueprintSingleSkillCurrent(ctx context.Context, m standingMonitor, in standingInput, caseKey string) bool {
	member, ok := s.countActionMember(ctx)
	if !ok || m.CountApproval == "" {
		return false
	}
	row, err := s.approvalRow(ctx, m.CountApproval)
	l := storedApprovalWatchLease(row)
	key := m.Mapping.Count.Grant
	if err != nil || l == nil || l.Blueprint != nil || l.Count == nil || l.Permission != key.ID ||
		l.Count.Goal != nil || l.Count.Record != "" || l.Count.AutoRule != "" || reviewKey(l.Count.Case) != caseKey {
		return false
	}
	// The caller already proved this exact case is open or retained.
	m.Case = l.Count.Case
	if !l.Count.matches(m) {
		return false
	}
	p, err := s.approvalGrant(ctx, row, l)
	return err == nil && p.Authority == key.Authority && p.Kind == "record" && p.Scope.Record != "" &&
		p.Scope.Source == in.publication.Rule.Database && s.countGrantEligible(ctx, member, p)
}

// The trial sees synthetic readings only. The repair sees just the
// validated rules, never a serialized grant, schedule or business record.
func (c blueprintRunCheck) requirements() ([]byte, []byte) {
	monitor, _ := json.Marshal(c.rule)
	var plan []byte
	if c.policy.blueprintPolicySuggestion != nil {
		plan, _ = json.Marshal(c.policy.blueprintPolicySuggestion)
	}
	return monitor, plan
}

// Use the existing durable review queue and version guard. A worker lost
// between calls can be reclaimed after the lease. A failed rehearsal, a
// healthy original or lost authority never produces an actionable review.
func (s *graphjinService) checkRunningBlueprintSkill(ctx context.Context, q *humanReview, now time.Time) error {
	if q.Status != reviewQueued || now.Before(q.RetryAt) {
		return nil
	}
	finish := func(result string) error {
		q.addEvent(result, "", "", time.Now().UTC())
		q.Status, q.RetryAt = reviewDone, time.Time{}
		return s.persistReview(ctx, q)
	}
	if q.Attempt >= 2 || !now.Before(q.Expires) {
		return finish("skill_check_unavailable")
	}
	q.Attempt++
	q.RetryAt = now.Add(2 * time.Minute)
	if err := s.persistReview(ctx, q); err != nil {
		return err
	}
	owner, err := s.blueprintRunOwner(ctx, *q)
	if err != nil {
		return finish("skill_check_unavailable")
	}
	c, err := s.blueprintRunCheck(owner, *q)
	if err != nil {
		return finish("skill_check_unavailable")
	}
	q.BotSkill.Run.ActionPin = c.actionPin
	monitor, plan := c.requirements()
	secrets := blueprintModelSecrets(agentConfigFromService(s.conf()))
	if gjagent.SanitizeText(string(plan), secrets...) != string(plan) {
		return finish("skill_check_unavailable")
	}
	current := func() bool {
		next, err := s.blueprintRunCheck(owner, *q)
		return err == nil && next.bot.pin == c.bot.pin && documentHash(next.rule, next.policy) == documentHash(c.rule, c.policy)
	}
	trial := withRunOrigin(withUsagePath(owner, "schedule"), runOrigin{Origin: approvalOriginRoutine, WatchID: c.watch})
	out, err := s.testBlueprintRevision(trial, c.bot, c.rule, c.policy, monitor, plan, current)
	if err != nil && q.Attempt < 2 && !errors.Is(err, errBlueprintStale) && !errors.Is(err, errBlueprintSkill) {
		if errors.Is(err, errBlueprintAgentBudget) {
			q.RetryAt = now.Add(budgetWindow)
		}
		return s.saveReview(ctx, q)
	}
	if err != nil {
		return finish("skill_check_unavailable")
	}
	if out.SkillCheck != nil && out.SkillCheck.Passed {
		return finish("skill_check_passed")
	}
	p := out.Skill
	if p == nil || !p.Passed || p.Previous == nil || p.Previous.Passed {
		return finish("skill_revision_failed")
	}
	if !current() {
		return finish("skill_check_unavailable")
	}
	p.Shared = &blueprintSkillTarget{Private: c.bot.private, Profile: c.profile, Pin: c.bot.pin, Audience: c.bot.audience}
	q.BotSkill.Owner, q.BotSkill.Proposal = c.bot.owner, *p
	q.Question, q.Status, q.RetryAt = "Review a suggested skill revision", reviewWaiting, time.Time{}
	q.addEvent("test_skill", "", "", time.Now().UTC())
	if err := s.saveReview(ctx, q); err != nil {
		return err
	}
	if q.needsSkillSharing() {
		s.notifyReviewMember(ctx, *q, q.Owner, "Review a skill suggestion before sharing it")
	} else {
		s.notifyReviewMember(ctx, *q, c.bot.owner, "A scheduled Blueprint found a skill improvement")
	}
	return nil
}

// A repair can include the assignment owner's thresholds and policy
// literals. They must see and release that text before another person can.
func (q humanReview) needsSkillSharing() bool {
	return q.BotSkill != nil && q.BotSkill.Run != nil && q.Owner != q.BotSkill.Owner && !q.BotSkill.Run.ShareApproved
}

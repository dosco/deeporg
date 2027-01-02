package serv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// The owner sees only the tested skill, the bot and the publication scope.
// The requester alone can reconstruct their monitor and policy. No count,
// credentials, model prompt, task, grant or executable proof is stored here.
type blueprintSkillTarget struct {
	Private     bool                       `json:"private,omitempty"`
	Profile     string                     `json:"profile"`
	Bot         string                     `json:"bot"`
	Pin         string                     `json:"pin"`
	Audience    string                     `json:"audience"`
	Source      string                     `json:"source"`
	Publication string                     `json:"publication"`
	Zone        string                     `json:"zone"`
	Monitor     blueprintMonitorSuggestion `json:"monitor"`
	Policy      blueprintPolicySuggestion  `json:"policy"`
}

type blueprintSkillReview struct {
	Run               *blueprintSkillRun `json:"run,omitempty"`
	Owner             string
	Proposal          blueprintSkillProposal
	PublishedRevision int64
	ChatSeq           int64     `json:"chat_seq,omitempty"`
	ChangedAt         time.Time `json:"changed_at,omitzero"`
}

type sharedSkillBot struct {
	skillRevision        int64
	private              bool
	row                  map[string]any
	instructions         *gjagent.ProfileInstructions
	owner, pin, audience string
	revision             int64
	targets              []skillAudience
}

// Resolve through the same capability policy as the bot picker. A definition
// managed by an extension or another account has no local owner to approve it.
func (s *graphjinService) blueprintSkillBot(ctx context.Context, profile string) (sharedSkillBot, error) {
	var b sharedSkillBot
	d := s.workspaceDirectory
	member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || d == nil || !s.skillsEnabled() || !s.notificationsEnabled() || !s.canAskReview(ctx) || !strings.HasPrefix(profile, artifactKindAgentProfile+":") {
		return b, errBlueprintStale
	}
	row, err := s.visibleProfileRow(ctx, profile)
	if err != nil || row == nil || stringMapValue(row, "id") != profile || boolMapValue(row, "read_only") || !s.workspaceRowAllowed(ctx, row) || stringMapValue(row, "tier") != annotationTierApproved || stringMapValue(row, "target_ref") != "" || profileRunsAs(row) != "" || len(readProfileMetadata(row).SkillIDs) >= maxProfileSkills {
		return b, errBlueprintStale
	}
	b.row, b.owner, b.revision = row, stringMapValue(row, "owner_id"), int64MapValue(row, "revision")
	if _, err = s.blueprintSkillOwner(ctx, b); err != nil {
		return b, errBlueprintStale
	}
	b.instructions = s.botInstructions(ctx, row)
	if b.instructions == nil {
		return b, errBlueprintStale
	}
	if err = s.blueprintSkillAudience(ctx, &b, member, profile, b.revision); err != nil {
		return b, err
	}
	b.pin = documentHash("shared-bot-skill", profile, b.owner, b.revision, b.instructions, b.targets, workspaceScope(ctx).version, s.conf().storeVersion)
	return b, nil
}

const botLabelAudience = "People with the same access labels as the shared bot"

func (s *graphjinService) blueprintSkillAudience(ctx context.Context, b *sharedSkillBot, member workspaceMembership, id string, revision int64) error {
	var err error
	d := s.workspaceDirectory
	b.targets, err = d.skillAudiences(ctx, accessConnection(ctx, d.db), id, revision)
	if stringMapValue(b.row, "visibility") == "account" {
		b.targets = []skillAudience{{AccountID: member.ID}}
	}
	if err != nil || len(b.targets) == 0 || len(b.targets) > maxSkillAudiences {
		return errBlueprintStale
	}
	b.audience = botLabelAudience
	for i, target := range b.targets {
		if target.AccountID != member.ID {
			return errBlueprintStale
		}
		if target.LabelID == "" {
			b.audience = "Everyone in this account"
		}
		b.targets[i].Revision = workspaceScope(ctx).version
	}
	return nil
}

func (s *graphjinService) blueprintSkillOwner(ctx context.Context, b sharedSkillBot) (context.Context, error) {
	owner := s.ownerContext(ctx, b.owner, accountRoleUser, workAccountID(ctx))
	if owner.Err() != nil || !core.SourceAccessStillCurrent(owner) || (b.skillRevision == 0 && !s.nativeSystemRootAccess(owner, artifactsRootTable, systemActionInsert)) ||
		!s.nativeSystemRootAccess(owner, artifactsRootTable, systemActionUpdate) || !s.reviewAllowed(owner, systemActionRead) || !s.reviewAllowed(owner, systemActionUpdate) ||
		!artifactLabelMatches(owner, stringMapValue(b.row, "label_scope")) {
		return nil, errReviewAccess
	}
	return owner, nil
}

func (s *graphjinService) reviewSharedBlueprintSkill(ctx context.Context, cmd blueprintCommand, selected blueprintBinding, binding string, out, policy blueprintAgentProposal, monitor, plan []byte) (blueprintAgentProposal, error) {
	b, err := s.blueprintSkillBot(ctx, cmd.Mapping.Profile)
	if err != nil || selected.Pin != b.pin {
		return blueprintAgentProposal{}, errBlueprintStale
	}
	return s.reviewBlueprintSkill(ctx, cmd, selected, binding, out, policy, monitor, plan, b)
}

func (s *graphjinService) reviewBlueprintSkill(ctx context.Context, cmd blueprintCommand, selected blueprintBinding, binding string, out, policy blueprintAgentProposal, monitor, plan []byte, b sharedSkillBot) (blueprintAgentProposal, error) {
	target := &blueprintSkillTarget{Private: b.private, Profile: cmd.Mapping.Profile, Bot: b.instructions.Name, Pin: b.pin, Audience: b.audience, Source: cmd.Source, Publication: selected.Mapping.Publication, Zone: cmd.Zone}
	if json.Unmarshal(monitor, &target.Monitor) != nil || json.Unmarshal(plan, &target.Policy) != nil {
		return blueprintAgentProposal{}, errBlueprintSkill
	}
	out.Skill.Shared = target
	// Nothing in a shared rehearsal can authorize activation or delegation.
	out.Recurring.SaveReview, out.Example.Review = "", ""
	out.Policy, out.Hours = policy.Policy, policy.Hours
	out.Review = s.blueprintSkillProof(ctx, binding, "request", out.Skill)
	return out, nil
}

func (s *graphjinService) requestBlueprintSkill(ctx context.Context, ns string, cmd blueprintCommand) (string, error) {
	return s.requestBlueprintSkillAt(ctx, ns, cmd, "", 0)
}

func blueprintSkillRequestID(ctx context.Context, ns string, p *blueprintSkillProposal, review string) string {
	if p.Previous != nil {
		return reviewID(ctx, ns, "improve_skill", review)
	}
	return reviewID(ctx, ns, "shared_bot_skill", p.ID)
}

func (s *graphjinService) requestBlueprintSkillAt(ctx context.Context, ns string, cmd blueprintCommand, thread string, seq int64) (string, error) {
	p := cmd.ApprovedSkill
	expected := blueprintCommand{Action: "request_skill", ApprovedSkill: p, Review: cmd.Review}
	if cmd != expected || p == nil || p.Shared == nil || !p.Passed || !s.canDraftBlueprintPolicy(ctx, ns) || !s.canCreateBlueprintMonitor(ctx) {
		return "", errBlueprintStale
	}
	binding := s.permissionChatBinding(ctx)
	if binding == "" || cmd.Review != s.blueprintSkillProof(ctx, binding, "request", p) {
		return "", errBlueprintStale
	}
	t := p.Shared
	b, err := s.blueprintSkillSubject(ctx, p)
	if err != nil || b.pin != t.Pin {
		return "", errBlueprintStale
	}
	owner, _ := artifactUserID(ctx)
	id := blueprintSkillRequestID(ctx, ns, p, cmd.Review)
	title := "A shared bot skill needs your approval"
	if p.Previous != nil {
		title = "A skill revision needs your approval"
	}
	if old, e := s.loadReview(ctx, id); e != nil {
		return "", e
	} else if old != nil {
		if old.BotSkill != nil && old.owned(ctx) && documentHash(old.BotSkill.Proposal) == documentHash(*p) && old.Status == reviewWaiting && !old.expired(time.Now()) {
			return id, nil
		}
		return "", errBlueprintStale
	}
	now := time.Now().UTC()
	if p.Expires <= now.Unix() || !core.SourceAccessStillCurrent(ctx) {
		return "", errBlueprintStale
	}
	q := humanReview{ID: id, Account: workAccountID(ctx), Owner: owner, Thread: thread, Namespace: ns, ManualOnly: true, Question: "Review a skill for a shared bot", Status: reviewWaiting, Created: now, Expires: now.Add(reviewExpiry),
		BotSkill: &blueprintSkillReview{Owner: b.owner, Proposal: *p, ChatSeq: seq}}
	if p.Previous != nil {
		q.Question = "Review a skill revision"
	}
	q.addEvent("request_skill", owner, "", now)
	if err = s.saveReview(ctx, &q); err != nil {
		return "", err
	}
	s.notifyReviewMember(ctx, q, b.owner, title)
	return id, nil
}

func (s *graphjinService) blueprintSkillPublisher(ctx context.Context) bool {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	return ok && m.MembershipID > 0 && (m.Role == "admin" || s.installationAdmin(ctx))
}

// Never derive a recipient from a browser-supplied owner or an email.
func (s *graphjinService) sharedSkillCurrent(ctx context.Context, q humanReview) (sharedSkillBot, error) {
	t := q.BotSkill.Proposal.Shared
	if t == nil || q.Account != workAccountID(ctx) || q.Namespace != "" {
		return sharedSkillBot{}, errReviewAccess
	}
	if q.BotSkill.Run != nil {
		owner, err := s.blueprintRunOwner(ctx, q)
		if err != nil {
			return sharedSkillBot{}, err
		}
		check, err := s.blueprintRunCheck(owner, q)
		if err != nil || check.bot.pin != t.Pin || check.bot.owner != q.BotSkill.Owner {
			return sharedSkillBot{}, errReviewStale
		}
		return check.bot, nil
	}
	requester := s.ownerContext(ctx, q.Owner, accountRoleUser, q.Account)
	if requester.Err() != nil || !q.owned(requester) || !core.SourceAccessStillCurrent(requester) {
		return sharedSkillBot{}, errReviewStale
	}
	b, err := s.blueprintSkillSubject(requester, &q.BotSkill.Proposal)
	if err != nil || b.pin != t.Pin || b.owner != q.BotSkill.Owner {
		return sharedSkillBot{}, errReviewStale
	}
	return b, nil
}

func (s *graphjinService) blueprintSkillReviewView(ctx context.Context, q humanReview, now time.Time) map[string]any {
	r := q.BotSkill
	user, ok := artifactUserID(ctx)
	if !ok || q.Account != workAccountID(ctx) || q.Namespace != "" || r.Proposal.Shared == nil || !s.reviewAllowed(ctx, systemActionRead) || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	t := r.Proposal.Shared
	mine := q.owned(ctx)
	publisher := s.blueprintSkillPublisher(ctx)
	owner := user == r.Owner
	sharing := q.needsSkillSharing()
	deciding := q.Status == reviewWaiting && ((q.Decider == "" && owner) || (q.Decider == r.Owner && publisher))
	if sharing {
		deciding = mine && q.Status == reviewWaiting
	}
	if !mine && !deciding {
		return nil
	}
	detail := map[string]any{"bot": t.Bot, "audience": t.Audience, "requester_ref": safeArtifactIdentity(q.Owner, false), "owner_approved": q.Decider != ""}
	if r.Run != nil && mine {
		detail["scheduled"] = true
	}
	if r.Proposal.Previous != nil {
		// An existing skill can be used on several bots. A publisher only
		// needs to see the skill, never the requester's private bot.
		detail["bot"] = r.Proposal.Name
		detail["revision"] = r.Proposal.Previous.Revision
		detail["private"] = t.Private
	}
	direction := "outgoing"
	state := q.Status
	var actions []string
	if !now.Before(q.Expires) && (state == reviewReady || state == reviewWaiting) {
		state = reviewExpired
	}
	if state == reviewWaiting {
		if mine {
			actions = append(actions, "withdraw_skill")
		}
		if current, err := s.sharedSkillCurrent(ctx, q); err != nil {
			if !mine {
				return nil
			}
			detail["unavailable"] = true
		} else if deciding && s.reviewAllowed(ctx, systemActionUpdate) && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
			direction = "incoming"
			// When the requester is also the approver, declining already
			// cancels the request. Do not show a second cancellation button.
			if mine {
				actions = nil
			}
			// An admin may publish a recommendation only after owner consent.
			action := "approve_skill"
			if sharing {
				action = "share_skill"
			} else if current.private {
				if !owner {
					return nil
				}
				action = "approve_private_skill"
			} else if q.Decider != "" {
				if r.Proposal.Previous != nil && !owner {
					if visible, e := s.canReadPublishedArtifact(ctx, current.row); e != nil || !visible {
						return nil
					}
				}
				action = "publish_skill"
			} else if publisher {
				action = "approve_publish_skill"
			}
			actions = append(actions, action, "decline_skill")
			p := r.Proposal
			skill := map[string]any{"name": p.Name, "description": p.Description, "content": p.Content, "tests": p.Tests, "passed": p.Passed}
			if p.Previous != nil {
				skill["previous"] = p.Previous
			}
			detail["skill"] = skill
		}
	} else if !mine {
		return nil
	} else if state == reviewReady {
		actions = append(actions, "dismiss_skill")
		if s.approvedBlueprintSkill(ctx, q) {
			actions = append(actions, "resume_skill")
			if r.ChatSeq > 0 && q.Thread != "" && s.canReadChatArtifactThread(ctx, q.Thread) {
				detail["chat_thread"], detail["chat_seq"] = q.Thread, r.ChatSeq
			}
		} else if r.Run == nil {
			detail["unavailable"] = true
		}
	}
	return map[string]any{"id": q.ID, "kind": "blueprint_skill", "title": q.Question, "version": q.Version, "status": state, "direction": direction, "actions": actions, "detail": detail, "created_at": notificationTime(q.Created), "expires_at": notificationTime(q.Expires)}
}

func (s *graphjinService) decideBlueprintSkill(ctx context.Context, ns string, q humanReview, cmd reviewCommand) (map[string]any, error) {
	if q.Namespace != ns || ns != "" || q.Account != workAccountID(ctx) || cmd.Value != "" || cmd.Route != "" || cmd.Target != "" || cmd.Reviewer != "" || cmd.Question != "" || cmd.MessageID != "" || len(cmd.Options) > 0 {
		return nil, errReviewAccess
	}
	who, _ := artifactUserID(ctx)
	key := reviewKey(who, cmd.Version, cmd.Action)
	for _, ev := range q.History {
		if ev.Key == key {
			return map[string]any{"id": q.ID, "status": "recorded"}, nil
		}
	}
	if q.Version != cmd.Version {
		return nil, errReviewStale
	}
	now := time.Now().UTC()
	view := s.blueprintSkillReviewView(ctx, q, now)
	actions, _ := view["actions"].([]string)
	if !slices.Contains(actions, cmd.Action) {
		return nil, errReviewAccess
	}
	q.addEvent(cmd.Action, who, key, now)
	switch cmd.Action {
	case "share_skill":
		if !q.needsSkillSharing() || !q.owned(ctx) || q.Decider != "" {
			return nil, errReviewAccess
		}
		q.BotSkill.Run.ShareApproved = true
		if err := s.saveReview(ctx, &q); err != nil {
			return nil, err
		}
		s.markNotificationSeenByKey(ctx, q.Owner, q.Account, "review:"+q.ID)
		s.notifyReviewMember(ctx, q, q.BotSkill.Owner, "A skill revision needs your approval")
		return map[string]any{"id": q.ID, "status": q.Status}, nil
	case "withdraw_skill", "decline_skill":
		q.Status = reviewCancelled
	case "dismiss_skill":
		q.Status = reviewDone
	case "approve_skill", "approve_publish_skill", "publish_skill", "approve_private_skill":
		if cmd.Action != "publish_skill" {
			q.Decider = who
		}
		if q.Decider != q.BotSkill.Owner {
			return nil, errReviewAccess
		}
		if cmd.Action != "approve_skill" {
			if err := s.publishBlueprintSkill(ctx, &q); err != nil {
				return nil, err
			}
			s.reviewNotice(ctx, q)
			return map[string]any{"id": q.ID, "status": q.Status}, nil
		}
	default:
		return nil, errReviewInput
	}
	if err := s.saveReview(ctx, &q); err != nil {
		return nil, err
	}
	if q.Status == reviewDone {
		s.markNotificationSeenByKey(ctx, q.Owner, q.Account, "review:"+q.ID+":"+cmd.Version)
	} else {
		s.reviewNotice(ctx, q)
	}
	return map[string]any{"id": q.ID, "status": q.Status}, nil
}

func (s *graphjinService) approvedBlueprintSkill(ctx context.Context, q humanReview) bool {
	return q.Status == reviewReady && time.Now().Before(q.Expires) && s.currentApprovedBlueprintSkill(ctx, q)
}

func (s *graphjinService) currentApprovedBlueprintSkill(ctx context.Context, q humanReview) bool {
	r := q.BotSkill
	if r == nil || r.Run != nil || r.Proposal.Shared == nil || q.Decider != r.Owner || !q.owned(ctx) {
		return false
	}
	if q.Status != reviewReady && q.Status != reviewDone && (q.Status != reviewExpired || r.ChangedAt.IsZero()) {
		return false
	}
	p := r.Proposal
	bot, revision, skillRevision := s.blueprintActor(ctx, p.Shared.Profile, p.ID)
	want := int64(2)
	if p.Previous != nil {
		want = p.Previous.Revision + 1
	}
	if bot == nil || revision != r.PublishedRevision || skillRevision != want {
		return false
	}
	return slices.ContainsFunc(bot.Skills, func(doc gjagent.SkillDoc) bool {
		return doc.ID == p.ID && doc.Name == p.Name && doc.Description == p.Description && doc.Content == p.Content
	})
}

func (s *graphjinService) resumeBlueprintSkill(ctx context.Context, ns string, cmd blueprintCommand) (blueprintAgentProposal, error) {
	var empty blueprintAgentProposal
	if cmd != (blueprintCommand{Action: "draft_blueprint", DraftKind: "recurring", SkillRequest: cmd.SkillRequest}) || !s.canDraftBlueprintPolicy(ctx, ns) || !s.reviewAllowed(ctx, systemActionRead) {
		return empty, errBlueprintStale
	}
	q, err := s.loadReview(ctx, cmd.SkillRequest)
	if err != nil || q == nil || q.Namespace != ns || !s.approvedBlueprintSkill(ctx, *q) {
		return empty, errBlueprintStale
	}
	p := q.BotSkill.Proposal
	t := p.Shared
	cmd.Source, cmd.Zone, cmd.Mapping = t.Source, t.Zone, blueprintMapping{Profile: t.Profile, Skill: p.ID}
	selected, err := s.blueprintMonitorSelection(ctx, cmd)
	if err != nil || selected.Mapping.Publication != t.Publication {
		return empty, errBlueprintStale
	}
	binding := s.permissionChatBinding(ctx)
	if binding == "" {
		return empty, errBlueprintStale
	}
	monitor, _ := json.Marshal(t.Monitor)
	plan, _ := json.Marshal(t.Policy)
	out, err := s.previewRecurringBlueprint(ctx, cmd, selected, monitor, nil)
	if err != nil || out.Question != "" {
		return out, err
	}
	policy, err := s.previewBlueprintPolicy(ctx, binding, plan)
	if err != nil || policy.Policy == nil {
		return policy, err
	}
	out.Match = &blueprintMatch{Source: t.Source, Profile: t.Profile, Skill: p.ID}
	out.Policy, out.Review, out.Hours = policy.Policy, policy.Review, policy.Hours
	return out, nil
}

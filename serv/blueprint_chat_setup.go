package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type blueprintChatSetupView struct {
	Draft     *gjagent.BlueprintRecurringCard `json:"draft,omitempty"`
	Blueprint bool                            `json:"blueprint_saved"`
	Task      string                          `json:"task,omitempty"`
	Policy    bool                            `json:"policy_saved"`
	Schedule  bool                            `json:"schedule_saved"`
	NextCheck string                          `json:"next_check,omitempty"`
	ClockEnds string                          `json:"schedule_expires_at,omitempty"`
	Skill     string                          `json:"skill_status,omitempty"`
	Blocked   string                          `json:"blocked,omitempty"`
	Notice    string                          `json:"notice,omitempty"`
	Running   bool                            `json:"running"`
	Preview   *standingView                   `json:"preview,omitempty"`
}

type blueprintChatSetup struct {
	view     blueprintChatSetupView
	proposal blueprintAgentProposal
	card     *gjagent.BlueprintDraftCard
	file     blueprintFile
	epoch    int64
	actor    permissionActor
	grant    blueprintGrant
	clock    string
	clockKey string
}

type blueprintChatSetupCommand struct {
	Action   string `json:"action"`
	Expected string `json:"expected,omitempty"`
	Review   string `json:"review,omitempty"`
}

func (s *graphjinService) chatBlueprintSetup(ctx context.Context, ns, thread, message string) (blueprintChatSetup, int64, error) {
	var setup blueprintChatSetup
	if ns != "" {
		return setup, 0, errThreadNotFound
	}
	origin, response, err := s.readChatArtifactMessage(ctx, thread, message)
	if err != nil {
		return setup, 0, err
	}
	card := response.BlueprintDraft
	if card == nil || card.Recurring == nil || card.Binding == "" ||
		card.Binding != s.recurringBlueprintChatBinding(ctx, ns, thread, card.Recurring.ActionPolicy) {
		return setup, 0, errThreadNotFound
	}
	owner, _ := artifactUserID(ctx)
	setup, err = s.recurringBlueprintSetup(ctx, thread, card, owner, time.Now())
	return setup, origin.Seq, err
}

func (s *graphjinService) recurringBlueprintSetup(ctx context.Context, thread string, card *gjagent.BlueprintDraftCard, owner string, now time.Time) (blueprintChatSetup, error) {
	setup := blueprintChatSetup{card: card}
	p, v := &setup.proposal, &setup.view
	if json.Unmarshal(card.Recurring.Proposal, p) != nil || p.Recurring == nil || p.Match == nil || p.Example == nil {
		return setup, errBlueprintStale
	}
	plan := p.Recurring
	setup.clockKey = plan.SaveReview + ":" + plan.Next.Format(time.RFC3339Nano)
	current := s.currentBlueprintChatDraft(ctx, "", thread, card)
	var approvalExpired bool
	if p.Skill != nil && p.Skill.Shared != nil {
		q, err := s.loadReview(ctx, blueprintSkillRequestID(ctx, "", p.Skill, p.Review))
		if err != nil {
			return setup, err
		}
		if q != nil {
			if q.BotSkill == nil || !q.owned(ctx) || documentHash(q.BotSkill.Proposal) != documentHash(*p.Skill) {
				return setup, errBlueprintStale
			}
			switch {
			case q.Status == reviewWaiting && now.Before(q.Expires):
				v.Skill = "pending"
			case s.currentApprovedBlueprintSkill(ctx, *q):
				v.Skill = "approved"
				approvalExpired = !now.Before(q.Expires)
				p.Skill, p.SkillCheck = nil, nil
				current = true
				// Bind the permission window to the recorded approval. Reloads
				// and retries see the same request and expiry.
				if p.Policy != nil && !q.BotSkill.ChangedAt.IsZero() {
					p.Policy.Expires = q.BotSkill.ChangedAt.Unix() + int64(p.Hours)*3600
				}
			default:
				v.Skill = "closed"
				v.Blocked = "This skill approval is no longer available. Ask for a new draft in this chat."
			}
		} else if current {
			v.Skill = "review"
		}
	}
	if !current {
		if v.Blocked == "" {
			v.Blocked = "The skill or your access changed. Ask for a new draft in this chat."
		}
		return setup, nil
	}
	sources, err := s.blueprintSources(ctx, "", p.Match.Source, false)
	if err != nil || len(sources) != 1 || !sources[0].DefaultDatabase || blueprintPublicationID(sources[0].publication) != plan.Mapping.Publication {
		v.Blocked = "The published count is no longer available. Ask for a new draft in this chat."
		return setup, nil
	}
	if err := setup.showDraft(); err != nil || v.Skill == "pending" || v.Skill == "review" || v.Blocked != "" {
		return setup, err
	}
	setup.file, err = makeBlueprintFile(publishedCountTemplate.Name, plan.Mapping.Name, plan.Mapping.Maximum)
	if err != nil || setup.file.Digest != plan.Mapping.Release {
		return setup, errBlueprintStale
	}
	lib, err := s.blueprintLibrary(ctx, "")
	if err != nil {
		return setup, err
	}
	if saved, ok := lib.find(plan.Mapping.Name); ok {
		if !saved.sameImport(blueprintDraft{File: setup.file}) || (p.Skill != nil && saved.PrivateSkill != p.Skill.ID) {
			v.Blocked = "The saved Blueprint changed. Review it in Blueprints or ask for a new draft."
			return setup, nil
		}
		v.Blueprint, setup.epoch = true, saved.Epoch
		binding, _, e := s.resolveBlueprint(ctx, "", plan.Mapping, setup.file.Blueprint)
		if e != nil {
			v.Blocked = "The published count, bot, or skill is unavailable."
			return setup, nil
		}
		task := binding.id(ctx, "")
		if v.Skill != "approved" && p.Example.Task != "" && p.Example.Task != task {
			v.Blocked = "The bot or skill changed since you reviewed this draft. Ask for a new draft in this chat."
			return setup, nil
		}
		if row, e := s.internalTaskStoreRow(ctx, task); e != nil {
			return setup, e
		} else if row != nil {
			if savedBinding, ok := blueprintAssignment(ctx, "", row); !ok || savedBinding != binding {
				v.Blocked = "The saved count task changed. Review it in Blueprints."
				return setup, nil
			}
			v.Task = task
		}
	}
	if p.Policy != nil {
		member, ok := s.countActionMember(ctx)
		if !ok {
			v.Blocked = "You no longer have access to this action policy."
			return setup, nil
		}
		setup.actor = permissionMemberActor(member)
		d := s.workspaceDirectory
		grant, err := d.permission(ctx, d.db, member.ID, setup.actor.operation(p.Policy.Request))
		if err != nil && !errors.Is(err, errAccessResourceUnavailable) {
			return setup, err
		}
		if err == nil {
			v.Policy = setup.matchesPolicy(grant)
			if !v.Policy {
				v.Blocked = "The saved action policy changed. Review it in My access."
			} else {
				// This card reviewed the original delegation. An edit must
				// never silently substitute a new authority on the grant.
				setup.grant = blueprintGrant{ID: grant.ID, Authority: 1}
				if _, e := s.countActionGrant(ctx, setup.grant, false); e != nil {
					v.Blocked = "The saved action policy is no longer available. Review it in My access."
				}
			}
		} else if p.Policy.Expires <= now.Unix() {
			v.Blocked = "The proposed action policy expired. Ask for a new draft in this chat."
		}
	}
	if v.Task == "" {
		if approvalExpired {
			v.Blocked = "The skill approval window ended. Ask for a new draft in this chat."
		}
		return setup, nil
	}
	w := reportMonitor(v.Task)
	clock := watchID(owner, standingSetupClockName(ctx, w, plan.Cron, plan.Zone, setup.clockKey))
	row, err := s.internalWatchStoreRow(ctx, clock)
	if err != nil {
		return setup, err
	}
	if row != nil {
		if matchesThreadOwner(row, owner, workAccountID(ctx)) {
			v.Schedule, setup.clock = true, clock
			v.NextCheck, v.ClockEnds = stringMapValue(row, "next_fire_at"), stringMapValue(row, "lease_expires_at")
		}
		if !v.Schedule || !matchesStandingSetupClock(row, plan.Cron, plan.Zone) {
			v.Blocked = "The saved schedule is no longer available. Review it in Running."
		}
	}
	monitor, _, err := s.loadStanding(ctx, w)
	if err == nil && monitor.Active {
		if v.Schedule && monitor.Mapping == setup.monitor() {
			v.Running = true
		} else if v.Blocked == "" {
			v.Blocked = "This count task already has a monitor with different settings. Review it in Running."
		}
	}
	if approvalExpired && !v.Running && !setup.ready() && v.Blocked == "" {
		v.Blocked = "The skill approval window ended. Ask for a new draft in this chat."
	}
	return setup, err
}

func (setup *blueprintChatSetup) matchesPolicy(p permission) bool {
	c := setup.proposal.Policy
	return p.Kind == recordPolicyGrant && p.Issuer == setup.actor.membership && p.Recipient == setup.actor.membership &&
		p.Name == c.Name && p.Expires == c.Expires && p.Limit == c.Limit &&
		documentHash(p.Scope, p.ActionPolicy) == documentHash(c.Scope, c.ActionPolicy)
}

func (setup *blueprintChatSetup) showDraft() error {
	draft := *setup.card.Recurring
	raw, err := json.Marshal(setup.proposal)
	if err != nil {
		return err
	}
	draft.Proposal = raw
	setup.view.Draft = &draft
	return nil
}

func (setup *blueprintChatSetup) monitor() standingMapping {
	plan := setup.proposal.Recurring
	count := plan.Count
	count.Grant = setup.grant
	return standingMapping{Mode: "draft", Watch: setup.clock, Zone: plan.Zone, Count: count}
}

func (setup *blueprintChatSetup) ready() bool {
	v := setup.view
	return v.Blocked == "" && v.Blueprint && v.Task != "" && v.Schedule && (setup.proposal.Policy == nil || v.Policy)
}

func (s *graphjinService) saveChatBlueprintSetup(ctx context.Context, setup *blueprintChatSetup, expected string, now time.Time) error {
	p, v := &setup.proposal, &setup.view
	plan := p.Recurring
	var report blueprintReport
	var err error
	if v.Task == "" {
		var binding blueprintBinding
		if p.Skill != nil && !v.Blueprint {
			binding, report, err = s.previewSkillAssignment(ctx, p.Match.Source, plan.Mapping, setup.file.Blueprint, p.Skill)
		} else {
			binding, report, err = s.previewBlueprint(ctx, "", plan.Mapping, "", setup.file.Blueprint, setup.epoch, blueprintTeamOrigin{})
		}
		if err != nil || (v.Skill != "approved" && p.Example.Task != "" && binding.id(ctx, "") != p.Example.Task) {
			return errBlueprintStale
		}
		p.Example = &report
		if err := setup.showDraft(); err != nil {
			return err
		}
		if report.Value != expected {
			v.Notice = "The count changed. Review the latest count before saving."
			return nil
		}
	}
	var policy permissionCommand
	if p.Policy != nil && !v.Policy {
		policy = *p.Policy
		result, e := s.changePermission(ctx, setup.actor, policy, true)
		if e != nil || result.Review == "" {
			return errBlueprintStale
		}
		policy.Review = result.Review
	}
	if !v.Blueprint {
		cmd := blueprintCommand{Action: "teach", Source: p.Match.Source, Name: plan.Mapping.Name, Maximum: &plan.Mapping.Maximum, Expected: report.Value}
		lesson, e := s.blueprintTransfer(ctx, "", cmd)
		if e != nil {
			return e
		}
		cmd.Action, cmd.Review, cmd.ApprovedSkill = "save", lesson.Review, p.Skill
		if p.Skill != nil {
			cmd.Review = s.blueprintSkillProof(ctx, s.permissionChatBinding(ctx), lesson.Review, p.Skill)
		}
		if _, err := s.blueprintTransfer(ctx, "", cmd); err != nil {
			return err
		}
		v.Blueprint = true
	}
	if v.Task == "" {
		report, err = s.runBlueprint(ctx, "", blueprintCommand{Action: "activate", Mapping: plan.Mapping, Review: report.Review})
		if err != nil {
			return err
		}
		v.Task = report.Task
	}
	if policy.Review != "" {
		result, err := s.changePermission(ctx, setup.actor, policy, false)
		if err != nil || !setup.matchesPolicy(result.Grant.permission) {
			return errBlueprintStale
		}
		v.Policy = true
		setup.grant = blueprintGrant{ID: result.Grant.ID, Authority: result.Grant.Authority}
	}
	if !v.Schedule {
		clock, err := s.standingCommand(ctx, reportMonitor(v.Task), blueprintCommand{Action: "clock", Cron: plan.Cron, Name: plan.Zone, Review: setup.clockKey}, now, time.Time{})
		if err != nil || clock.Clock == "" {
			return errBlueprintStale
		}
		v.Schedule, setup.clock = true, clock.Clock
		row, err := s.internalWatchStoreRow(ctx, clock.Clock)
		if err != nil {
			return err
		}
		v.NextCheck, v.ClockEnds = stringMapValue(row, "next_fire_at"), stringMapValue(row, "lease_expires_at")
	}
	return nil
}

func (s *graphjinService) serveBlueprintChatSetup(ctx context.Context, ns string, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	q := r.URL.Query()
	thread, message := q.Get("thread"), q.Get("message")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	setup, seq, err := s.chatBlueprintSetup(ctx, ns, thread, message)
	if errors.Is(err, errThreadNotFound) {
		workspaceError(w, 404, errBlueprintStale.Error())
		return
	}
	if err == nil && r.Method == http.MethodPost {
		var cmd blueprintChatSetupCommand
		if !decodePermissionBody(r.Body, &cmd) {
			workspaceError(w, 400, errBlueprintStale.Error())
			return
		}
		err = s.advanceBlueprintChatSetup(ctx, thread, seq, &setup, cmd, time.Now().UTC())
	}
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		workspaceError(w, 409, "The count, schedule, or permissions could not be verified. Check the saved setup and review again.")
		return
	}
	writeJSONStatus(w, 200, setup.view)
}

func (s *graphjinService) advanceBlueprintChatSetup(ctx context.Context, thread string, seq int64, setup *blueprintChatSetup, cmd blueprintChatSetupCommand, now time.Time) error {
	v, p := &setup.view, &setup.proposal
	if v.Blocked != "" || v.Running || v.Draft == nil {
		return errBlueprintStale
	}
	switch cmd.Action {
	case "request_skill":
		if v.Skill != "review" || cmd != (blueprintChatSetupCommand{Action: cmd.Action}) || seq <= 0 {
			return errBlueprintStale
		}
		_, err := s.requestBlueprintSkillAt(ctx, "", blueprintCommand{Action: "request_skill", ApprovedSkill: p.Skill, Review: p.Review}, thread, seq)
		if err == nil {
			v.Skill = "pending"
		}
		return err
	case "save":
		if v.Skill == "review" || v.Skill == "pending" || cmd.Expected == "" || cmd.Review != "" {
			return errBlueprintStale
		}
		if err := s.saveChatBlueprintSetup(ctx, setup, cmd.Expected, now); err != nil || v.Notice != "" {
			return err
		}
	case "preview":
		if cmd != (blueprintChatSetupCommand{Action: cmd.Action}) {
			return errBlueprintStale
		}
	case "start":
		if cmd.Expected != "" || cmd.Review == "" || !setup.ready() {
			return errBlueprintStale
		}
		monitor := setup.monitor()
		result, err := s.standingCommand(ctx, reportMonitor(v.Task), blueprintCommand{Action: "activate", Monitor: &monitor, Review: cmd.Review}, now, time.Time{})
		if err == nil {
			v.Running = result.Active
		}
		return err
	default:
		return errBlueprintStale
	}
	if !setup.ready() {
		return errBlueprintStale
	}
	monitor := setup.monitor()
	preview, err := s.standingCommand(ctx, reportMonitor(v.Task), blueprintCommand{Action: "preview", Monitor: &monitor}, now, time.Time{})
	if err != nil || preview.Reading == nil || preview.Reading.Count == "" || (p.Policy != nil && preview.Policy == nil) {
		return errBlueprintStale
	}
	v.Preview = &preview
	return nil
}

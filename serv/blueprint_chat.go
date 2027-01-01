package serv

import (
	"context"
	"encoding/json"
	"errors"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only the browser thread runner supplies this context. Keep the human
// context inside the Blueprint review callback. The Lead and its other tools
// still run with the ordinary agent restrictions.
func (r leadRunner) blueprintChatDrafter(browser context.Context, req gjagent.Request) gjagent.BlueprintDrafter {
	s := r.service
	ref, origin := runThreadFrom(browser), runOriginFrom(browser)
	if s == nil || ref.threadID == "" || ref.runID == "" || browser.Value(connectorAccessKey{}) != connectorWebChat ||
		origin.Origin != approvalOriginChat || origin.RunAsID != "" || origin.DelegatedBy != "" ||
		req.TaskID != "" || req.DocumentSelection != nil || req.PermissionHistory || len(req.Context) != 0 ||
		r.conf.ReadOnly || r.conf.HeldWritesOnly || !s.blueprintsAllowed(browser) || !s.canSaveBlueprint(browser) {
		return nil
	}
	return func(ctx context.Context, input gjagent.BlueprintDraftInput) (gjagent.BlueprintDraftReply, error) {
		work, cancel := context.WithCancel(browser)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()

		thread, err := s.ownedThreadStoreRow(work, ref.threadID)
		if err != nil || threadHasSource(thread) || stringMapValue(thread, "channel") != "web" {
			return gjagent.BlueprintDraftReply{}, errBlueprintStale
		}
		if input.Recurring {
			return s.draftRecurringBlueprintInChat(work, req, ref.threadID, input)
		}
		task, err := s.latestBlueprintCheck(work, ref.threadID)
		if err != nil {
			return gjagent.BlueprintDraftReply{}, errors.New("Could not read the verified checks in this chat.")
		}
		if task == "" {
			return gjagent.BlueprintDraftReply{Question: "Save or run a Blueprint count check in this chat, then ask me to draft from it."}, nil
		}
		return s.draftBlueprintInChat(work, req.Namespace, ref.threadID, task, input.Instruction)
	}
}

func (s *graphjinService) latestBlueprintCheck(ctx context.Context, threadID string) (string, error) {
	owner, _ := artifactUserID(ctx)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", "response_json").
		Where(workOwnerScope(ctx, owner), visibleLabelRows(ctx), gql.Eq("thread_id", threadID),
			gql.Eq("role", "assistant"), gql.Eq("status", gjagent.StatusAnswered), gql.Like("response_json", `%"blueprint_check":"task:bp_%`)).
		OrderBy(gql.Desc("seq")).Limit(1))
	if err != nil || len(rows) == 0 {
		return "", err
	}
	response := mapFromAny(parseJSONValue(jsonMapString(rows[0], "response_json")))
	return stringMapValue(response, "blueprint_check"), nil
}

func (s *graphjinService) draftBlueprintInChat(ctx context.Context, ns, threadID, task, instruction string) (gjagent.BlueprintDraftReply, error) {
	var reply gjagent.BlueprintDraftReply
	binding := s.blueprintChatBinding(ctx, ns, threadID, task)
	cmd := blueprintCommand{Action: "draft_blueprint", Task: task, Instruction: instruction}
	proposal, err := gjagent.Checkpoint(ctx, "blueprint.count.draft", cmd, false, func() (blueprintAgentProposal, error) {
		return s.draftBlueprint(ctx, ns, cmd)
	})
	if !s.blueprintsAllowed(ctx) || !s.canSaveBlueprint(ctx) || s.blueprintChatBinding(ctx, ns, threadID, task) != binding {
		return reply, errBlueprintStale
	}
	if err != nil {
		switch {
		case errors.Is(err, errBlueprintStale), errors.Is(err, errBlueprintAgentBudget), errors.Is(err, errBlueprintLesson), errors.Is(err, errBlueprintName):
			return reply, err
		default:
			return reply, errors.New("The Blueprint Agent could not prepare a draft. Try again from the verified check.")
		}
	}
	if proposal.Question != "" {
		reply.Question = proposal.Question
		return reply, nil
	}
	if proposal.Example == nil || proposal.Maximum == nil || proposal.Review == "" {
		return reply, errBlueprintLesson
	}
	reply.Draft = &gjagent.BlueprintDraftCard{
		Task: task, Name: proposal.Name, Maximum: *proposal.Maximum, Passed: proposal.Passed, Review: proposal.Review, Binding: binding,
		Example: gjagent.BlueprintDraftExample{Value: proposal.Example.Value, Summary: proposal.Example.Summary, Review: proposal.Example.Review},
	}
	return reply, nil
}

func (s *graphjinService) blueprintChatBinding(ctx context.Context, ns, threadID, task string) string {
	return s.blueprintProof(ctx, ns, "chat-count-draft", threadID, task, chatScope(ctx))
}

func recurringBlueprintKind(actionPolicy bool) string {
	if actionPolicy {
		return "recurring"
	}
	return blueprintDraftMonitor
}

func (s *graphjinService) recurringBlueprintChatBinding(ctx context.Context, ns, threadID string, actionPolicy bool) string {
	kind := recurringBlueprintKind(actionPolicy)
	binding := s.blueprintDraftBinding(ctx, ns, kind)
	if binding == "" || !s.canCreateBlueprintMonitor(ctx) {
		return ""
	}
	return s.blueprintProof(ctx, ns, "chat-recurring-draft", threadID, kind, binding)
}

func (s *graphjinService) recurringChatSource(ctx context.Context, ns, threadID string) (blueprintMatch, error) {
	var match blueprintMatch
	task, err := s.latestBlueprintCheck(ctx, threadID)
	if err != nil || task == "" {
		return match, err
	}
	row, err := s.internalTaskStoreRow(ctx, task)
	a, ok := blueprintAssignment(ctx, ns, row)
	if err != nil || !ok || a.Mapping.Before != "" || a.Mapping.Release != "" {
		return match, errBlueprintStale
	}
	sources, err := s.blueprintSources(ctx, ns, "", false)
	if err != nil {
		return match, err
	}
	for _, source := range sources {
		if source.DefaultDatabase && blueprintPublicationID(source.publication) == a.Mapping.Publication {
			return blueprintMatch{Source: source.ID, Profile: a.Mapping.Profile, Skill: a.Mapping.Skill}, nil
		}
	}
	return match, errBlueprintStale
}

func (s *graphjinService) draftRecurringBlueprintInChat(ctx context.Context, req gjagent.Request, threadID string, input gjagent.BlueprintDraftInput) (gjagent.BlueprintDraftReply, error) {
	var reply gjagent.BlueprintDraftReply
	if (input.DraftSkill || input.ImproveSkill) && !input.ActionPolicy {
		return gjagent.BlueprintDraftReply{Question: "For a count monitor that sends Inbox alerts, which existing bot and skill should I use?"}, nil
	}
	zone := input.Zone
	if zone == "" {
		zone = "UTC"
		if req.Operating != nil {
			if personal := req.Operating.Personal["zone"]; validZone(personal) {
				zone = personal
			} else if validZone(req.Operating.Reporting.Zone) {
				zone = req.Operating.Reporting.Zone
			}
		}
	}
	if !validZone(zone) {
		return gjagent.BlueprintDraftReply{Question: "Which IANA time zone should I use, for example America/Toronto or UTC?"}, nil
	}
	ns := req.Namespace
	binding := s.recurringBlueprintChatBinding(ctx, ns, threadID, input.ActionPolicy)
	if binding == "" {
		return reply, errBlueprintStale
	}
	cmd := blueprintCommand{
		Action: "draft_blueprint", DraftKind: recurringBlueprintKind(input.ActionPolicy),
		Instruction: input.Instruction, Zone: zone, DraftSkill: input.DraftSkill, ImproveSkill: input.ImproveSkill,
	}
	if input.LatestCheck {
		match, err := s.recurringChatSource(ctx, ns, threadID)
		if err != nil || match.Source == "" {
			return gjagent.BlueprintDraftReply{Question: "Which published count in your default database should I monitor? This draft needs a published count without a private date cutoff."}, nil
		}
		cmd.Source = match.Source
		if !input.SelectActor && !input.DraftSkill {
			cmd.Mapping.Profile, cmd.Mapping.Skill = match.Profile, match.Skill
		}
	}
	proposal, err := gjagent.Checkpoint(ctx, "blueprint.recurring.draft", cmd, false, func() (blueprintAgentProposal, error) {
		return s.draftBlueprintPolicy(ctx, ns, cmd)
	})
	if s.recurringBlueprintChatBinding(ctx, ns, threadID, input.ActionPolicy) != binding {
		return reply, errBlueprintStale
	}
	if err != nil {
		switch {
		case errors.Is(err, errBlueprintStale), errors.Is(err, errBlueprintAgentBudget), errors.Is(err, errBlueprintRecurringDraft),
			errors.Is(err, errBlueprintPolicyDraft), errors.Is(err, errPolicyFields), errors.Is(err, errPolicyPlan),
			errors.Is(err, errBlueprintSkill), errors.Is(err, errBlueprintName), errors.Is(err, errBlueprintLesson):
			return reply, err
		default:
			return reply, errors.New("The Blueprint Agent could not prepare a recurring draft. Try again with the count, schedule and case rules.")
		}
	}
	if proposal.Question != "" {
		reply.Question = proposal.Question
		return reply, nil
	}
	return s.recurringBlueprintChatCard(ctx, ns, proposal, binding, input.ActionPolicy)
}

func (s *graphjinService) recurringBlueprintChatCard(ctx context.Context, ns string, proposal blueprintAgentProposal, binding string, actionPolicy bool) (gjagent.BlueprintDraftReply, error) {
	var reply gjagent.BlueprintDraftReply
	plan, match, example := proposal.Recurring, proposal.Match, proposal.Example
	if plan == nil || match == nil || example == nil || (proposal.Policy != nil) != actionPolicy {
		return reply, errBlueprintStale
	}
	sources, err := s.blueprintSources(ctx, ns, match.Source, false)
	if err != nil || len(sources) != 1 || blueprintPublicationID(sources[0].publication) != plan.Mapping.Publication {
		return reply, errBlueprintStale
	}
	botName, skillName := "Primary bot", ""
	if proposal.Skill != nil {
		skillName = proposal.Skill.Name
		if proposal.Skill.Shared != nil {
			botName = proposal.Skill.Shared.Bot
		}
	} else {
		bot, _, _ := s.blueprintActor(ctx, plan.Mapping.Profile, plan.Mapping.Skill)
		if bot == nil {
			return reply, errBlueprintStale
		}
		botName = bot.Name
		for _, skill := range bot.Skills {
			if skill.ID == plan.Mapping.Skill {
				skillName = skill.Name
				break
			}
		}
	}
	raw, err := json.Marshal(proposal)
	if err != nil {
		return reply, err
	}
	review := plan.SaveReview
	if proposal.Review != "" {
		review = proposal.Review
	}
	reply.Draft = &gjagent.BlueprintDraftCard{
		Binding: binding, Review: review, Name: plan.Mapping.Name, Maximum: plan.Mapping.Maximum, Passed: proposal.Passed,
		Example:   gjagent.BlueprintDraftExample{Value: example.Value, Summary: example.Summary, Review: example.Review},
		Recurring: &gjagent.BlueprintRecurringCard{CountName: sources[0].publication.Rule.Name, BotName: botName, SkillName: skillName, ActionPolicy: actionPolicy, Proposal: raw},
	}
	return reply, nil
}

func (s *graphjinService) currentBlueprintChatDraft(ctx context.Context, ns, threadID string, draft *gjagent.BlueprintDraftCard) bool {
	if draft == nil || draft.Binding == "" {
		return false
	}
	if draft.Recurring != nil {
		if draft.Binding != s.recurringBlueprintChatBinding(ctx, ns, threadID, draft.Recurring.ActionPolicy) {
			return false
		}
		// A historical card with source instructions must still have access
		// to that exact skill revision. A thread is not a permanent grant.
		var proposal blueprintAgentProposal
		if len(draft.Recurring.Proposal) == 0 {
			return true
		}
		if json.Unmarshal(draft.Recurring.Proposal, &proposal) != nil {
			return false
		}
		baseline := proposal.SkillCheck
		if proposal.Skill != nil && proposal.Skill.Previous != nil {
			baseline = proposal.Skill.Previous
		}
		if baseline == nil {
			return true
		}
		match := proposal.Match
		if match == nil {
			return false
		}
		bot, _, revision := s.blueprintActor(ctx, match.Profile, match.Skill)
		if bot == nil || revision != baseline.Revision {
			return false
		}
		for _, doc := range bot.Skills {
			if doc.ID == match.Skill {
				return doc.Name == baseline.Name && doc.Description == baseline.Description && doc.Content == baseline.Content
			}
		}
		return false
	}
	return s.blueprintsAllowed(ctx) && s.canSaveBlueprint(ctx) && draft.Binding == s.blueprintChatBinding(ctx, ns, threadID, draft.Task)
}

func publicBlueprintChatResponse(resp gjagent.Response) gjagent.Response {
	if resp.BlueprintDraft != nil {
		card := *resp.BlueprintDraft
		card.Binding = ""
		resp.BlueprintDraft = &card
	}
	return resp
}

func (s *graphjinService) projectBlueprintChatDraft(ctx context.Context, row, view map[string]any) {
	response := mapFromAny(view["response"])
	if response["blueprint_draft"] == nil {
		return
	}
	draft := mapFromAny(response["blueprint_draft"])
	owner, _ := artifactUserID(ctx)
	card := gjagent.BlueprintDraftCard{Task: stringMapValue(draft, "task"), Binding: stringMapValue(draft, "binding")}
	if plan := mapFromAny(draft["recurring"]); plan != nil {
		card.Recurring = &gjagent.BlueprintRecurringCard{ActionPolicy: boolMapValue(plan, "action_policy")}
		if proposal := plan["proposal"]; proposal != nil {
			card.Recurring.Proposal, _ = json.Marshal(proposal)
		}
	}
	if !matchesThreadOwner(row, owner, workAccountID(ctx)) {
		delete(response, "blueprint_draft")
		return
	}
	ns, thread := s.reviewNamespace(ctx), stringMapValue(row, "thread_id")
	if !s.currentBlueprintChatDraft(ctx, ns, thread, &card) {
		delete(response, "blueprint_draft")
		if card.Recurring != nil && card.Binding != "" && card.Binding == s.recurringBlueprintChatBinding(ctx, ns, thread, card.Recurring.ActionPolicy) {
			// An Inbox decision can supersede instructions embedded in the
			// original card. Restore the card through the owner-only setup API.
			response["blueprint_draft"] = map[string]any{"recurring": map[string]any{"action_policy": card.Recurring.ActionPolicy}}
		}
		return
	}
	delete(draft, "binding")
}

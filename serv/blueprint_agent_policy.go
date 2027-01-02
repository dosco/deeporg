package serv

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

var errBlueprintPolicyDraft = errors.New("Describe one table, exact conditions, ordered changes with old and new values, daily and total limits, and how long the policy should last.")

const blueprintDraftMonitor = "recurring_monitor"

// Never decode a model response into a permission command. In particular, the
// model cannot choose an identity, source, record, trigger or automatic access.
type blueprintPolicySuggestion struct {
	Name       string            `json:"name"`
	Table      string            `json:"table"`
	Conditions []policyCondition `json:"conditions"`
	Changes    []policyChange    `json:"changes"`
	Daily      int               `json:"daily"`
	Total      int               `json:"total"`
	Hours      int               `json:"hours"`
}

func (s *graphjinService) canDraftBlueprintPolicy(ctx context.Context, ns string) bool {
	scope := workspaceScope(ctx)
	if ns != "" || scope.serviceIdentity || scope.role == "" || scope.role == workspaceIdentityRole ||
		!s.canScheduleBlueprintReport(ctx) {
		return false
	}
	_, ok := s.countActionMember(ctx)
	return ok && s.approvalStillPermitted(ctx, map[string]any{"actions": `["data.update"]`}) == nil
}

func (s *graphjinService) blueprintDraftBinding(ctx context.Context, ns, kind string) string {
	if kind == blueprintDraftMonitor {
		if ns == "" && s.canScheduleBlueprintReport(ctx) && s.canCreateBlueprintMonitor(ctx) {
			return s.blueprintProof(ctx, ns, "draft-recurring-monitor", chatScope(ctx))
		}
	} else if s.canDraftBlueprintPolicy(ctx, ns) {
		return s.permissionChatBinding(ctx)
	}
	return ""
}

func (s *graphjinService) draftBlueprintPolicy(ctx context.Context, ns string, cmd blueprintCommand) (blueprintAgentProposal, error) {
	var out blueprintAgentProposal
	request := strings.TrimSpace(cmd.Instruction)
	monitorOnly := cmd.DraftKind == blueprintDraftMonitor
	recurring := cmd.DraftKind == "recurring" || monitorOnly
	allowed := blueprintCommand{Action: "draft_blueprint", DraftKind: "action_policy", Instruction: cmd.Instruction}
	if recurring {
		if !monitorOnly && cmd.SkillRequest != "" {
			return s.resumeBlueprintSkill(ctx, ns, cmd)
		}
		if cmd.DraftSkill && (monitorOnly || cmd.Mapping.Skill != "") || cmd.ImproveSkill && (monitorOnly || cmd.DraftSkill) {
			return out, errBlueprintStale
		}
		allowed.DraftSkill, allowed.ImproveSkill = cmd.DraftSkill, cmd.ImproveSkill
		allowed.DraftKind, allowed.Source, allowed.Zone = cmd.DraftKind, cmd.Source, cmd.Zone
		allowed.Mapping = blueprintMapping{Profile: cmd.Mapping.Profile, Skill: cmd.Mapping.Skill}
	}
	if request == "" || len(request) > 2000 || cmd != allowed {
		return out, errBlueprintPolicyDraft
	}
	binding := s.blueprintDraftBinding(ctx, ns, cmd.DraftKind)
	if binding == "" {
		return out, errBlueprintStale
	}
	var selected blueprintBinding
	var err error
	if recurring {
		if cmd.Source == "" || cmd.Mapping.Profile == "" || cmd.Mapping.Skill == "" {
			out, err = s.matchBlueprintInputs(ctx, cmd, binding)
			if err != nil || out.Question != "" {
				return out, err
			}
			cmd.Source, cmd.Mapping.Profile, cmd.Mapping.Skill = out.Match.Source, out.Match.Profile, out.Match.Skill
			if (monitorOnly || cmd.ImproveSkill) && cmd.Mapping.Skill == "" {
				out.Question = "Which existing bot and skill should monitor this count? Include their names when you ask again."
				return out, nil
			}
			cmd.DraftSkill = cmd.Mapping.Skill == ""
		}
		selected, err = s.blueprintMonitorSelection(ctx, cmd)
		if err != nil {
			return out, err
		}
	}
	draft, err := s.blueprintAgentModel(ctx, request, cmd.DraftKind, nil, recurring, cmd.DraftSkill)
	if err != nil {
		return out, err
	}
	if s.blueprintDraftBinding(ctx, ns, cmd.DraftKind) != binding {
		return out, errBlueprintStale
	}
	if recurring {
		if current, e := s.blueprintMonitorSelection(ctx, cmd); e != nil || current != selected {
			return out, errBlueprintStale
		}
	}
	if draft.Question != "" {
		return blueprintAgentProposal{Question: truncateUTF8(draft.Question, 300)}, nil
	}
	if recurring {
		var skill *blueprintSkillProposal
		if cmd.DraftSkill {
			skill, err = s.prepareBlueprintSkill(ctx, draft.Skill, cmd.Mapping.Profile != "default")
			if err != nil {
				return blueprintAgentProposal{}, err
			}
			out.Match.Skill = skill.ID
		}
		preview, err := s.previewRecurringBlueprint(ctx, cmd, selected, draft.Monitor, skill)
		if err != nil || preview.Question != "" {
			return preview, err
		}
		preview.Match = &blueprintMatch{Source: cmd.Source, Profile: preview.Recurring.Mapping.Profile, Skill: preview.Recurring.Mapping.Skill}
		preview.Skill = skill
		out = preview
	}
	if monitorOnly {
		return out, nil
	}
	// Never return half a proposal if the other part fails validation.
	policy, err := s.previewBlueprintPolicy(ctx, binding, draft.Policy)
	if err != nil || policy.Policy == nil {
		return policy, err
	}
	if cmd.ImproveSkill {
		return s.improveBlueprintSkill(ctx, cmd, selected, binding, out, policy, draft.Monitor, draft.Policy)
	}
	if out.Skill != nil {
		if err = s.tryBlueprintSkill(ctx, out.Skill, out.Recurring.Count, policy.skillContract()); err != nil {
			return blueprintAgentProposal{}, err
		}
		if current, e := s.blueprintMonitorSelection(ctx, cmd); e != nil || current != selected || !s.canDraftBlueprintPolicy(ctx, ns) || s.permissionChatBinding(ctx) != binding {
			return blueprintAgentProposal{}, errBlueprintStale
		}
		if !out.Skill.Passed {
			return blueprintAgentProposal{Match: out.Match, Skill: out.Skill, Question: "This skill failed a test. Revise the instructions in your request and test again."}, nil
		}
		if cmd.Mapping.Profile != "default" {
			return s.reviewSharedBlueprintSkill(ctx, cmd, selected, binding, out, policy, draft.Monitor, draft.Policy)
		}
		out.Recurring.SaveReview = s.blueprintSkillProof(ctx, binding, out.Recurring.SaveReview, out.Skill)
	}
	out.Policy, out.Review, out.Hours = policy.Policy, policy.Review, policy.Hours
	return out, nil
}

func (s *graphjinService) previewBlueprintPolicy(ctx context.Context, binding string, raw []byte) (blueprintAgentProposal, error) {
	var out blueprintAgentProposal
	var plan blueprintPolicySuggestion
	if len(raw) > 16384 || !decodePermissionBody(bytes.NewReader(raw), &plan) ||
		len(plan.Conditions) == 0 || len(plan.Changes) == 0 || plan.Hours < 1 || plan.Hours > 90*24 {
		return out, errBlueprintPolicyDraft
	}

	first, change := plan.Conditions[0], plan.Changes[0]
	c := permissionCommand{
		Action: "delegate", Request: taskRandomHex(), Name: strings.TrimSpace(plan.Name),
		Expires: time.Now().Unix() + int64(plan.Hours)*3600, Limit: plan.Total,
		Scope:        &recordScope{Source: s.gj().DefaultDatabase(), Table: plan.Table, Fields: []string{change.Field}, From: change.From, To: change.To},
		ActionPolicy: &recordActionPolicy{Field: first.Field, Equals: first.Equals, And: plan.Conditions[1:], Then: plan.Changes[1:], Daily: plan.Daily},
	}
	member, ok := s.countActionMember(ctx)
	if !ok {
		return out, errBlueprintStale
	}
	// Return exactly the input reviewed by My access. Saving still goes
	// through its owner-only endpoint and rechecks the proof and authority.
	preview, err := s.changePermission(ctx, permissionMemberActor(member), c, true)
	switch {
	case !core.SourceAccessStillCurrent(ctx), s.permissionChatBinding(ctx) != binding, errors.Is(err, errWorkspacePolicyConflict), errors.Is(err, errPermissionEnded):
		return out, errBlueprintStale
	case errors.Is(err, errPolicyFields), errors.Is(err, errPolicyPlan):
		return out, err
	case errors.Is(err, errAccessResourceUnavailable):
		return blueprintAgentProposal{Question: "I couldn’t verify that selection. Can you check the table and field names in your default database and narrow the conditions?"}, nil
	case errors.Is(err, errPermissionInput):
		return out, errBlueprintPolicyDraft
	case err != nil:
		return out, err
	case preview.Review == "":
		return out, errBlueprintStale
	}
	return blueprintAgentProposal{Policy: &c, Hours: plan.Hours, Review: preview.Review}, nil
}

package serv

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var errBlueprintAgentBudget = errors.New("The daily model budget has been reached.")

type blueprintAgentProposal struct {
	SkillCheck *blueprintSkillBaseline     `json:"skill_check,omitempty"`
	Skill      *blueprintSkillProposal     `json:"skill,omitempty"`
	Match      *blueprintMatch             `json:"match,omitempty"`
	Recurring  *blueprintRecurringProposal `json:"recurring,omitempty"`
	Policy     *permissionCommand          `json:"policy,omitempty"`
	Hours      int                         `json:"hours,omitempty"`
	Name       string                      `json:"name,omitempty"`
	Maximum    *int                        `json:"maximum,omitempty"`
	Question   string                      `json:"question,omitempty"`
	Example    *blueprintReport            `json:"example,omitempty"`
	Review     string                      `json:"review,omitempty"`
	Passed     bool                        `json:"passed"`
}

func (s *graphjinService) blueprintAgentChecks(ctx context.Context, ns string) ([]blueprintChoice, error) {
	if !s.blueprintsAllowed(ctx) || s.blueprintStore() == nil || !s.canSaveBlueprint(ctx) {
		return nil, errBlueprintStale
	}
	owner, ok := artifactUserID(ctx)
	if !ok {
		return nil, errBlueprintStale
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("tasks", taskStoreFields).Where(workOwnerScope(ctx, owner), gql.Eq("status", "open")))
	if err != nil {
		return nil, err
	}
	checks := []blueprintChoice{}
	for _, row := range rows {
		if assignment, ok := blueprintAssignment(ctx, ns, row); ok && assignment.Mapping.Release == "" {
			if _, builtIn := blueprintByName(assignment.Mapping.Name); builtIn {
				checks = append(checks, blueprintChoice{ID: stringMapValue(row, "id"), Name: assignment.Mapping.goal()})
			}
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errBlueprintStale
	}
	return checks, nil
}

// The Blueprint Agent receives the report kind and current target. The
// selected task, bot, query, count and history stay in the service.
func (s *graphjinService) draftBlueprint(ctx context.Context, ns string, cmd blueprintCommand) (blueprintAgentProposal, error) {
	var out blueprintAgentProposal
	request := strings.TrimSpace(cmd.Instruction)
	if request == "" || len(request) > 2000 || s.blueprintStore() == nil || !s.blueprintsAllowed(ctx) || !s.canSaveBlueprint(ctx) {
		return out, errBlueprintLesson
	}
	lesson, err := s.blueprintLessonExample(ctx, ns, cmd.Task, cmd.Source)
	if err != nil {
		return out, err
	}
	example := lesson.example
	ref := cmd.Task
	if cmd.Source != "" {
		ref = cmd.Source
	}
	draft, err := s.blueprintAgentModel(ctx, request, ref, &lesson, false, false)
	if err != nil {
		return out, err
	}
	if draft.Question != "" {
		current, err := s.blueprintLessonExample(ctx, ns, cmd.Task, cmd.Source)
		if err != nil || current.example.Review != example.Review {
			return out, errBlueprintStale
		}
		return blueprintAgentProposal{Question: truncateUTF8(draft.Question, 300)}, nil
	}
	trial, err := s.blueprintTransfer(ctx, ns, blueprintCommand{
		Action: "teach", Task: cmd.Task, Source: cmd.Source, Name: draft.Name, Maximum: &draft.Maximum, Expected: example.Value, Review: example.Review,
	})
	if err != nil {
		return out, err
	}
	return blueprintAgentProposal{Name: trial.Name, Maximum: &draft.Maximum, Example: &example, Review: trial.Review, Passed: trial.Passed}, nil
}

func blueprintModelSecrets(cfg gjagent.Config) []string {
	return []string{configuredAgentSecret(cfg), os.Getenv(cfg.Selection.APIKeyEnv)}
}

// All drafting modes use the lead model, the same user budget and private
// usage accounting. No model call can save a Blueprint or a permission.
func (s *graphjinService) blueprintAgentModel(ctx context.Context, request, ref string, lesson *blueprintLesson, recurring, newSkill bool) (gjagent.BlueprintDraft, error) {
	var draft gjagent.BlueprintDraft
	cfg := agentConfigFromService(s.conf())
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		return draft, err
	}
	scope := s.usageScope(ctx)
	scope.kind, scope.ref = "blueprint_draft", ref
	if s.budgetsEnabled() {
		if _, blocked := s.checkBudget(ctx, scope); blocked {
			return draft, errBlueprintAgentBudget
		}
	}
	secrets := blueprintModelSecrets(cfg)
	clean := gjagent.SanitizeText(request, secrets...)
	var usage any
	if lesson == nil {
		// A redaction must never become a literal match or replacement.
		if clean != request {
			return gjagent.BlueprintDraft{Question: "Remove credentials from the request before drafting a policy."}, nil
		}
		generate := gjagent.DraftBlueprintPolicy
		if ref == blueprintDraftMonitor {
			generate = gjagent.DraftRecurringMonitor
		} else if newSkill {
			generate = gjagent.DraftRecurringBlueprintSkill
		} else if recurring {
			generate = gjagent.DraftRecurringBlueprint
		}
		draft, usage, err = generate(ctx, cfg, clean, opts...)
	} else {
		draft, usage, err = gjagent.DraftBlueprint(ctx, cfg, clean, lesson.template, lesson.maximum, opts...)
	}
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	draft.Question = gjagent.SanitizeText(draft.Question, secrets...)
	for _, raw := range [][]byte{draft.Policy, draft.Monitor, draft.Skill} {
		if len(raw) > 0 && gjagent.SanitizeText(string(raw), secrets...) != string(raw) {
			return gjagent.BlueprintDraft{}, errBlueprintPolicyDraft
		}
	}
	return draft, err
}

func (s *graphjinService) replyBlueprintDraft(ctx context.Context, ns string, w http.ResponseWriter, cmd blueprintCommand) {
	w.Header().Set("Cache-Control", "private, no-store")
	if cmd.DraftKind == "" && cmd.Task == "" && cmd.Source == "" {
		writeJSONStatus(w, 200, blueprintAgentProposal{Question: "Choose a verified report or published count to use for the draft."})
		return
	}
	var reply blueprintAgentProposal
	var err error
	switch cmd.DraftKind {
	case "":
		reply, err = s.draftBlueprint(ctx, ns, cmd)
	case "action_policy", "recurring":
		reply, err = s.draftBlueprintPolicy(ctx, ns, cmd)
	default:
		workspaceError(w, 400, "Unknown Blueprint draft type.")
		return
	}
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		switch {
		case errors.Is(err, errBlueprintAgentBudget):
			workspaceError(w, 429, errBlueprintAgentBudget.Error())
		case errors.Is(err, errBlueprintSkill), errors.Is(err, errBlueprintRecurringDraft), errors.Is(err, errBlueprintPolicyDraft), errors.Is(err, errPolicyFields), errors.Is(err, errPolicyPlan),
			errors.Is(err, errBlueprintName), errors.Is(err, errBlueprintLesson):
			workspaceError(w, 422, err.Error())
		case errors.Is(err, errBlueprintStale), !core.SourceAccessStillCurrent(ctx):
			workspaceError(w, 409, errBlueprintStale.Error())
		case cmd.DraftKind == "recurring":
			workspaceError(w, 502, "The Blueprint Agent could not prepare both parts. Try again with the count rules and the policy limits.")
		case cmd.DraftKind == "action_policy":
			workspaceError(w, 502, "The Blueprint Agent could not prepare a policy. Try again or create one in My access.")
		default:
			workspaceError(w, 502, "The Blueprint Agent could not prepare a draft. Try again or teach from the check.")
		}
		return
	}
	writeJSONStatus(w, 200, reply)
}

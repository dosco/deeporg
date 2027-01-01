package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

const toolDraftBlueprint = "draft_blueprint_from_check"
const toolDraftRecurringBlueprint = "draft_recurring_blueprint"

const blueprintLeadInstructions = `When the user asks to turn the latest verified count check posted in this chat into a reusable Blueprint without a schedule, call draft_blueprint_from_check. For an older check direct them to Draft with Blueprint Agent on that check. When the user asks for a recurring Blueprint or to monitor a published Blueprint count on a schedule, call draft_recurring_blueprint before other tools. Pass action_policy=true only if the user requests a record change on a breach or a permission for that change. An Inbox alert about the count uses action_policy=false. When the user asks to monitor this verified count or the latest check in this chat, call draft_recurring_blueprint with latest_check=true. The service resolves the verified check from the thread. The user does not need to name that count again. Leave latest_check unset when the user names a different published count. Reuse the check's bot and skill unless the user requests a different assignment, which sets select_actor=true. Pass a named IANA time zone only when explicitly supplied. Use draft_skill=true only when the user asks to draft a new skill for a recurring Blueprint with an action policy. Use improve_skill=true when asked to test and improve an existing skill against a recurring action policy. Never combine improve_skill and draft_skill. Both tools pass the user's original words. They prepare a private review card. The recurring card shows the schedule, case thresholds and any proposed permissions. The owner must review and start the monitor through the card. Do not schedule a follow-up, make a business change, grant access, or claim the Blueprint was saved or started as part of drafting it.`

// BlueprintDrafter prepares a private review for the caller. The service
// resolves and validates all local bindings.
type BlueprintDrafter func(context.Context, BlueprintDraftInput) (BlueprintDraftReply, error)

type BlueprintDraftInput struct {
	Instruction  string
	Zone         string
	Recurring    bool
	ActionPolicy bool
	LatestCheck  bool
	SelectActor  bool
	DraftSkill   bool
	ImproveSkill bool
}

type BlueprintDraftReply struct {
	Draft    *BlueprintDraftCard
	Question string
}

type BlueprintDraftCard struct {
	Task      string                  `json:"task"`
	Name      string                  `json:"name"`
	Maximum   int                     `json:"maximum"`
	Example   BlueprintDraftExample   `json:"example"`
	Review    string                  `json:"review"`
	Passed    bool                    `json:"passed"`
	Recurring *BlueprintRecurringCard `json:"recurring,omitempty"`
	// Binding is persisted with the private message and stripped on delivery.
	Binding string `json:"binding,omitempty"`
}

// BlueprintRecurringCard carries a service-reviewed proposal. The Lead uses
// only the draft outcome to answer and never reads the proposal itself.
type BlueprintRecurringCard struct {
	CountName    string          `json:"count_name"`
	BotName      string          `json:"bot_name"`
	SkillName    string          `json:"skill_name"`
	ActionPolicy bool            `json:"action_policy,omitempty"`
	Proposal     json.RawMessage `json:"proposal"`
}

type BlueprintDraftExample struct {
	Value   string `json:"value"`
	Summary string `json:"summary"`
	Review  string `json:"review"`
}

func (r *leadRun) blueprintTool(ctx context.Context, instruction string, recurring bool) ax.Tool {
	name := toolDraftBlueprint
	if recurring {
		name = toolDraftRecurringBlueprint
	}
	tool := ax.Fn(name).WithHandler(func(args map[string]ax.Value) (ax.Value, error) {
		r.mu.Lock()
		if r.blueprintRequested {
			r.mu.Unlock()
			return map[string]any{"message": "The Blueprint Agent has already been asked in this turn."}, nil
		}
		r.blueprintRequested = true
		r.mu.Unlock()

		input := BlueprintDraftInput{Instruction: instruction, Recurring: recurring}
		if recurring {
			input.Zone = strings.TrimSpace(stringValue(normalizeValue(args["timezone"])))
			input.ActionPolicy, _ = normalizeValue(args["action_policy"]).(bool)
			input.LatestCheck, _ = normalizeValue(args["latest_check"]).(bool)
			input.SelectActor, _ = normalizeValue(args["select_actor"]).(bool)
			input.ImproveSkill, _ = normalizeValue(args["improve_skill"]).(bool)
			input.DraftSkill, _ = normalizeValue(args["draft_skill"]).(bool)
		}
		start := r.emit(ActionEvent{Source: "lead", Tool: name, Status: "running"})
		reply, err := r.lead.DraftBlueprint(ctx, input)
		event := ActionEvent{Source: "lead", Tool: name, Status: StatusAnswered, ElapsedMS: time.Since(start).Milliseconds()}
		if err != nil {
			event.Status = StatusError
			event.Error = err.Error()
		}
		r.emit(event)
		if err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		r.mu.Lock()
		r.blueprintReply = reply
		r.mu.Unlock()
		// The card's count, source description and review tokens stay out of
		// the Lead's model context. The console renders the service result.
		if reply.Question != "" {
			return map[string]any{"question": reply.Question}, nil
		}
		return map[string]any{"ready_for_review": reply.Draft != nil}, nil
	})
	tool.Description = "Replay the latest verified count check posted in this private chat and prepare a Blueprint draft for review using the user's request."
	if recurring {
		tool.Description = "Prepare a recurring Blueprint, schedule, and any explicitly requested record-change policy for private review."
		tool.Args = map[string]ax.Field{
			"timezone":      {Name: "timezone", Type: ax.FieldType{Name: "string"}, IsOptional: true, Description: "Explicit IANA time zone or UTC. Omit to use the user's configured time zone."},
			"action_policy": {Name: "action_policy", Type: ax.FieldType{Name: "boolean"}, IsOptional: true, Description: "True only for an explicitly requested record change or permission. Count alerts need no action policy."},
			"latest_check":  {Name: "latest_check", Type: ax.FieldType{Name: "boolean"}, IsOptional: true, Description: "True if the user refers to the latest verified count posted in this chat."},
			"select_actor":  {Name: "select_actor", Type: ax.FieldType{Name: "boolean"}, IsOptional: true, Description: "With latest_check, set true only when the user requests a different bot or skill from the verified check."},
			"improve_skill": {Name: "improve_skill", Type: ax.FieldType{Name: "boolean"}, IsOptional: true, Description: "Test an existing skill and propose a revision only if it falls short of the requested action policy."},
			"draft_skill":   {Name: "draft_skill", Type: ax.FieldType{Name: "boolean"}, IsOptional: true, Description: "True if the user requests a new skill for the recurring action policy."},
		}
	}
	return tool
}

func (r *leadRun) applyBlueprintReply(resp *Response) {
	if r.privatePermissions() || resp.Approval != nil {
		return
	}
	reply := r.blueprintReply
	switch {
	case reply.Draft != nil:
		resp.BlueprintDraft = reply.Draft
		resp.Status, resp.Answer = StatusAnswered, "I prepared a Blueprint draft for your review."
	case reply.Question != "":
		resp.Status, resp.Answer = StatusNeedsClarification, reply.Question
	default:
		return
	}
	resp.Errors, resp.Refusal = nil, nil
}

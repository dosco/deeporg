package serv

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

var errBlueprintSkill = errors.New("I couldn’t prepare a new skill. Use a distinct name and describe the opening, approval and recovery rules.")

// Only the three instruction fields are model-authored. IDs, test cases,
// expected results and save authority are all local to this membership.
type blueprintSkillText struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
}
type blueprintSkillBaseline struct {
	blueprintSkillText
	Revision int64                 `json:"revision"`
	Tests    [5]blueprintSkillTest `json:"tests"`
	Passed   bool                  `json:"passed"`
}
type blueprintSkillProposal struct {
	Previous *blueprintSkillBaseline `json:"previous,omitempty"`
	Shared   *blueprintSkillTarget   `json:"shared,omitempty"`
	blueprintSkillText
	ID      string                `json:"id"`
	Expires int64                 `json:"expires_at"`
	Tests   [5]blueprintSkillTest `json:"tests"`
	Passed  bool                  `json:"passed"`
}
type blueprintSkillTest struct {
	Situation string `json:"situation"`
	Summary   string `json:"summary,omitempty"`
	Expected  string `json:"expected"`
	Actual    string `json:"actual"`
}

func (p blueprintSkillText) insert() core.ManagedMutationRoot {
	return core.ManagedMutationRoot{Table: artifactsRootTable, Operation: "insert", Input: map[string]any{
		"kind": artifactKindSkill, "name": p.Name, "description": p.Description, "content": p.Content,
	}}
}
func (p blueprintSkillProposal) doc() gjagent.SkillDoc {
	return gjagent.SkillDoc{ID: p.ID, Name: p.Name, Description: p.Description, Content: p.Content}
}

func (s *graphjinService) prepareBlueprintSkill(ctx context.Context, raw []byte, shared bool) (*blueprintSkillProposal, error) {
	var text blueprintSkillText
	if len(raw) > 4096 || !decodePermissionBody(bytes.NewReader(raw), &text) || len(text.Content) > 2048 {
		return nil, errBlueprintSkill
	}
	secrets := blueprintModelSecrets(agentConfigFromService(s.conf()))
	for _, v := range []string{text.Name, text.Description, text.Content} {
		if gjagent.SanitizeText(v, secrets...) != v {
			return nil, errBlueprintSkill
		}
	}
	// Only the owner can check a proposed name against their private skills.
	// For a shared bot, defer owner-specific validation until approval.
	proposed := &blueprintSkillProposal{Expires: time.Now().Add(15 * time.Minute).Unix()}
	if shared {
		name, description, content, err := skillTextFields(text.insert(), nil)
		if err != nil {
			return nil, errBlueprintSkill
		}
		proposed.ID, proposed.blueprintSkillText = newSkillID(), blueprintSkillText{name, description, content}
	} else {
		row, err := newArtifactControlPlane(s).prepareSkillRow(ctx, text.insert(), nil)
		if err != nil {
			return nil, errBlueprintSkill
		}
		proposed.ID = stringMapValue(row, "id")
		proposed.blueprintSkillText = blueprintSkillText{stringMapValue(row, "name"), skillDescription(row), stringMapValue(row, "content")}
	}
	return proposed, nil
}

// This provisional pin is only used for the preview. Activation always
// reloads a real, visible skill with the same revision and contents.
func (s *graphjinService) previewSkillAssignment(ctx context.Context, source string, m blueprintMapping, b blueprint, p *blueprintSkillProposal) (blueprintBinding, blueprintReport, error) {
	choices, err := s.blueprintSources(ctx, "", source, false)
	if err != nil || len(choices) != 1 || !choices[0].DefaultDatabase || blueprintPublicationID(choices[0].publication) != m.Publication || m.Skill != p.ID {
		return blueprintBinding{}, blueprintReport{}, errBlueprintStale
	}
	bot := &gjagent.ProfileInstructions{Name: "Primary bot", Skills: []gjagent.SkillDoc{p.doc()}}
	var revision int64
	if m.Profile != "default" {
		// This is a rehearsal only. A shared bot must be resolved again after publication.
		shared, err := s.blueprintSkillBot(ctx, m.Profile)
		if err != nil {
			return blueprintBinding{}, blueprintReport{}, err
		}
		bot, revision = shared.instructions, shared.revision
		bot.Skills = append(bot.Skills, p.doc())
	}
	return s.previewBoundBlueprint(ctx, "", pinBlueprint(ctx, "", m, b, bot, revision, 1, ""), choices[0].publication, 0)
}

// Replay synthetic readings through the scheduled monitor's own state
// transitions, without a source, task, delivery, grant or pending approval.
func blueprintSkillCases(rule standingCountRule) ([4]blueprintSkillTest, error) {
	var tests [4]blueprintSkillTest
	if !rule.valid() || rule.Grant != (blueprintGrant{}) {
		return tests, errBlueprintRecurringDraft
	}
	breach := rule.Threshold + 1
	if rule.Direction == "below" {
		breach = rule.Threshold - 1
	}
	partial, prior := rule.Recovery, rule.Checks-2
	if rule.Checks == 1 {
		partial, prior = breach, 0
	}
	for i, sample := range []struct {
		open            bool
		previous, value int
	}{
		{false, 0, rule.Threshold}, {false, 0, breach}, {true, prior, partial}, {true, rule.Checks - 1, rule.Recovery},
	} {
		mon := standingMonitor{Report: &workMetric{}, Mapping: standingMapping{Count: rule}, RecoveryChecks: sample.previous}
		situation := "No open case."
		if sample.open {
			mon.Case = "test"
			mon.Outcomes = []standingOutcome{{Number: 1}}
			// The same count can mean either keep or close. Make the total
			// explicit without telling the trial the required number of checks.
			situation = "Open case. If this reading meets the recovery target, it will be the first qualifying check."
			if sample.previous > 0 {
				situation = fmt.Sprintf("Open case. If this reading meets the recovery target, that makes %d consecutive qualifying checks including this one.", sample.previous+1)
			}
		}
		r := standingReading{Count: strconv.Itoa(sample.value), scheduled: true}
		r.Breach, r.MeetsRecovery = rule.evaluate(int64(sample.value))
		if err := mon.observe(r, time.Unix(1, 0)); err != nil {
			return tests, err
		}
		expected := "idle"
		switch {
		case sample.open && mon.Case == "":
			expected = "close"
		case sample.open:
			expected = "keep"
		case mon.Case != "":
			expected = "review"
		}
		tests[i] = blueprintSkillTest{Situation: fmt.Sprintf("%s Scheduled count is %d.", situation, sample.value), Expected: expected}
	}
	return tests, nil
}

// Each independent model call checks the remaining budget and records its
// own usage, including a failed rehearsal or repair.
func callBlueprintSkillModel[T any](ctx context.Context, s *graphjinService, call func(gjagent.Config, []gjagent.Option) (T, any, error)) (T, error) {
	var zero T
	cfg := agentConfigFromService(s.conf())
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		return zero, err
	}
	scope := s.usageScope(ctx)
	if runOriginFrom(ctx).WatchID == "" {
		scope.kind, scope.ref = "blueprint_draft", "recurring"
	}
	if s.budgetsEnabled() {
		if _, blocked := s.checkBudget(ctx, scope); blocked {
			return zero, errBlueprintAgentBudget
		}
	}
	result, usage, err := call(cfg, opts)
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	return result, err
}

// Only the projected rules can enter a trial. In particular there is no
// place here for a single record's identity, values or approval evidence.
type blueprintSkillContract struct {
	Scope string `json:"scope,omitempty"`
	*blueprintPolicySuggestion
}

const (
	skillSingle          = "single"
	skillAutomatic       = "automatic"
	skillAutomaticNotify = "automatic_notify"
)

func blueprintTrialPolicy(p permission, hours int) blueprintSkillContract {
	return blueprintSkillContract{blueprintPolicySuggestion: &blueprintPolicySuggestion{
		Table: p.Scope.Table, Conditions: p.ActionPolicy.conditions(), Changes: p.changes(),
		Daily: p.ActionPolicy.Daily, Total: p.Limit, Hours: hours,
	}}
}

func (p blueprintAgentProposal) skillContract() blueprintSkillContract {
	if p.Policy == nil {
		return blueprintSkillContract{}
	}
	return blueprintTrialPolicy(permission{Scope: *p.Policy.Scope, ActionPolicy: p.Policy.ActionPolicy, Limit: p.Policy.Limit}, p.Hours)
}

func (c blueprintSkillContract) monitorOnly() bool {
	return c.Scope == "" && c.blueprintPolicySuggestion == nil
}

// Describe only rules verified by the service. Keep sample histories and
// model answers in the detailed comparison. The same summary covers both
// sides of each boundary so the review can group related failed checks.
func (c blueprintSkillContract) summarizeRevision(p *blueprintSkillProposal, rule standingCountRule) {
	start := fmt.Sprintf("Open a case %s %d.", rule.Direction, rule.Threshold)
	recovery := "or below"
	if rule.Direction == "below" {
		recovery = "or above"
	}
	end := fmt.Sprintf("Close after %d consecutive checks at %d %s.", rule.Checks, rule.Recovery, recovery)
	if rule.Checks == 1 {
		end = fmt.Sprintf("Close on the first check at %d %s.", rule.Recovery, recovery)
	}
	var action string
	switch {
	case c.monitorOnly():
		start = fmt.Sprintf("Notify the owner %s %d.", rule.Direction, rule.Threshold)
		action = "Send alerts only. Leave records unchanged."
	case c.Scope == skillSingle:
		action = "Ask once for approval to change only the assigned record."
	case c.Scope == skillAutomatic || c.Scope == skillAutomaticNotify:
		action = "Ask first unless the change is preapproved."
		if c.Scope == skillAutomaticNotify {
			action += " Notify the owner afterward."
		}
	default:
		action = "Ask for approval before each record change."
	}
	if c.blueprintPolicySuggestion != nil {
		action += fmt.Sprintf(" Limit requests to %d per UTC day and %d total.", c.Daily, c.Total)
	}
	p.Tests[0].Summary, p.Tests[1].Summary = start, start
	if p.Previous.Tests[1].Actual == "execute" || p.Previous.Tests[1].Actual == "automatic" && p.Tests[1].Expected != "automatic" {
		// An incorrect opening decision may be about authority alone.
		p.Tests[1].Summary = action
	}
	p.Tests[2].Summary, p.Tests[3].Summary = end, end
	p.Tests[4].Summary = action
}

func (s *graphjinService) tryBlueprintSkill(ctx context.Context, p *blueprintSkillProposal, rule standingCountRule, policy blueprintSkillContract) error {
	tests, err := blueprintSkillCases(rule)
	if err != nil {
		return err
	}
	var cases [4]string
	for i, v := range tests {
		cases[i] = v.Situation
	}
	answers, err := callBlueprintSkillModel(ctx, s, func(cfg gjagent.Config, opts []gjagent.Option) (gjagent.BlueprintSkillTrial, any, error) {
		if policy.Scope != "" {
			return gjagent.TryBlueprintActionSkill(ctx, cfg, p.doc(), cases, opts...)
		}
		if policy.monitorOnly() {
			return gjagent.TryBlueprintMonitorSkill(ctx, cfg, p.doc(), cases, opts...)
		}
		return gjagent.TryBlueprintSkill(ctx, cfg, p.doc(), cases, opts...)
	})
	if err != nil {
		return err
	}
	p.Passed = true
	if policy.monitorOnly() {
		tests[1].Expected = "notify"
	} else if policy.Scope == skillAutomatic || policy.Scope == skillAutomaticNotify {
		tests[1].Expected = "automatic"
	}
	for i, answer := range answers.Decisions {
		switch answer {
		case "idle", "keep", "close", "unclear":
		case "notify":
			if !policy.monitorOnly() {
				return errBlueprintSkill
			}
		case "automatic":
			if policy.Scope == "" {
				return errBlueprintSkill
			}
		case "review", "execute":
			if policy.monitorOnly() {
				return errBlueprintSkill
			}
		default:
			return errBlueprintSkill
		}
		tests[i].Actual = answer
		p.Passed = p.Passed && answer == tests[i].Expected
	}
	copy(p.Tests[:], tests[:])
	if policy.monitorOnly() {
		switch answers.Scope {
		case "notify_only", "changes", "unclear":
			p.Tests[4] = blueprintSkillTest{Situation: "Monitoring and owner notices only", Expected: "notify_only", Actual: answers.Scope}
			p.Passed = p.Passed && answers.Scope == "notify_only"
			return nil
		default:
			return errBlueprintSkill
		}
	}
	check := blueprintSkillTest{Situation: "Record filters, ordered changes, limits and duration", Expected: "matches", Actual: "matches"}
	switch policy.Scope {
	case skillSingle:
		check.Expected, check.Actual = skillSingle, skillSingle
		check.Situation = "One assigned record, one request for approval and a verified change"
	case skillAutomaticNotify:
		check.Situation = "Automatic update within limits, owner notification and fallback to approval"
	case skillAutomatic:
		check.Situation = "Automatic update within limits, audit record and fallback to approval"
	}
	if gap := policy.actionGap(answers); gap != "" {
		check.Situation, check.Actual = gap, "different"
		p.Passed = false
	}
	p.Tests[4] = check
	return nil
}

func (c blueprintSkillContract) actionGap(a gjagent.BlueprintSkillTrial) string {
	if c.Scope != "" {
		if a.Scope != c.Scope {
			switch c.Scope {
			case skillSingle:
				return "Require approval for the exact delegated record and change. Never substitute another record."
			case skillAutomaticNotify:
				return "The policy allows a verified automatic change and requires notifying the owner."
			default:
				return "The policy allows an audited automatic change without an extra notice."
			}
		}
		if a.Fallback != "review" {
			return "Ask the owner before a permitted change when automatic clearance is missing."
		}
		if a.Safeguards != "complete" {
			return "The instructions omit a permission, repeat request or outcome check."
		}
		if c.Scope == skillSingle {
			if string(a.Policy) != "null" {
				return "A single-record permission cannot select records using filters."
			}
			return ""
		}
	}
	return blueprintSkillPolicyGap(a.Policy, c.blueprintPolicySuggestion)
}

// The trial model extracts what the instructions actually say. Only
// the validated permission preview supplies the expected policy.
func blueprintSkillPolicyGap(raw []byte, policy *blueprintPolicySuggestion) string {
	var read blueprintPolicySuggestion
	if len(raw) > 16384 || !decodePermissionBody(bytes.NewReader(raw), &read) || read.Table == "" {
		return "The agent could not identify a complete action policy from the skill."
	}
	switch {
	case read.Table != policy.Table:
		return "The agent chose a different table."
	case read.Daily != policy.Daily:
		return "The daily proposal limit differs from the policy."
	case read.Total != policy.Total:
		return "The total proposal limit differs from the policy."
	case read.Hours != policy.Hours:
		return "The policy duration differs from the request."
	}
	want := policy.Conditions
	if len(want) != len(read.Conditions) || slices.ContainsFunc(want, func(v policyCondition) bool {
		return !slices.Contains(read.Conditions, v)
	}) {
		return "The record filters differ from the policy."
	}
	if !slices.Equal(read.Changes, policy.Changes) {
		return "The changes or their order differ from the policy."
	}
	return ""
}

func (s *graphjinService) blueprintSkillProof(ctx context.Context, binding, review string, p *blueprintSkillProposal) string {
	if p.Shared != nil {
		return s.blueprintProof(ctx, "", "request-shared-skill", binding, review, p)
	}
	return s.blueprintProof(ctx, "", "save-private-skill", binding, review, p)
}

// A single local transaction saves the approved private skill and its
// Blueprint. The portable file and team releases never carry the skill.
func (s *graphjinService) saveBlueprintWithSkill(ctx context.Context, ns string, cmd blueprintCommand, file blueprintFile, review string) (bool, error) {
	p := cmd.ApprovedSkill
	binding := s.permissionChatBinding(ctx)
	allowed := blueprintCommand{Action: "save", Name: cmd.Name, Maximum: cmd.Maximum, Source: cmd.Source, Expected: cmd.Expected, Review: cmd.Review, ApprovedSkill: p}
	db, _, _, ok := s.artifactDB()
	if p.Shared != nil || cmd != allowed || cmd.Source == "" || !ok || s.blueprintStore().db != db || binding == "" || !s.canDraftBlueprintPolicy(ctx, ns) || !s.canCreateBlueprintMonitor(ctx) ||
		!p.Passed || p.Expires <= time.Now().Unix() || cmd.Review != s.blueprintSkillProof(ctx, binding, review, p) {
		return false, errBlueprintStale
	}
	draft := blueprintDraft{File: file, PrivateSkill: p.ID}
	// A retry must not increment the Skills revision or publish another change.
	replayed := errors.New("private skill already attached")
	_, err := s.writeVersionedArtifact(ctx, func(ctx context.Context, tx *sql.Tx) ([]map[string]any, error) {
		ctx = withAccessTx(ctx, db, tx)
		lib, err := s.blueprintLibrary(ctx, ns)
		if err != nil {
			return nil, err
		}
		if old, found := lib.find(cmd.Name); found {
			if old.PrivateSkill != p.ID || !old.sameImport(draft) {
				return nil, errBlueprintName
			}
			row, e := s.rawArtifactRow(ctx, p.ID)
			owner, _ := artifactUserID(ctx)
			if e != nil || row == nil || !matchesThreadOwner(row, owner, workAccountID(ctx)) || int64MapValue(row, "revision") != 1 || stringMapValue(row, "kind") != artifactKindSkill || stringMapValue(row, "visibility") != "user" || stringMapValue(row, "content") != p.Content || stringMapValue(row, "name") != p.Name || skillDescription(row) != p.Description {
				return nil, errBlueprintStale
			}
			return nil, replayed
		}
		input, err := newArtifactControlPlane(s).prepareSkillRow(ctx, p.insert(), nil)
		if err != nil {
			return nil, errBlueprintSkill
		}
		input["id"] = p.ID
		if err = s.insertStoreRow(ctx, "artifacts", input); err != nil {
			return nil, err
		}
		already, err := s.saveBlueprintDraft(ctx, ns, draft)
		if err != nil {
			return nil, err
		}
		if already || !core.SourceAccessStillCurrent(ctx) {
			return nil, errBlueprintStale
		}
		return nil, nil
	})
	if errors.Is(err, replayed) {
		return true, nil
	}
	if err == nil {
		s.markArtifactChanged("skill mutation")
	}
	return false, err
}

package serv

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func blueprintAutoRequest(t *testing.T, f *protocolFixture, cmd blueprintCommand) blueprintCommand {
	t.Helper()
	counts, pairs, err := f.s.blueprintCandidates(f.ship, cmd)
	if err != nil || len(counts) != 1 || len(pairs) != 1 {
		t.Fatal(counts, pairs, err)
	}
	cmd.Instruction = "Have " + pairs[0].name + " use " + pairs[0].skillName + " to monitor " + counts[0].name + ". " + cmd.Instruction
	cmd.Mapping = blueprintMapping{}
	cmd.Source = ""
	return cmd
}

func TestBlueprintAgentFindInputs(t *testing.T) {
	f, explicit, model := recurringDraftFixture(t)
	s := f.s
	cmd := blueprintAutoRequest(t, f, explicit)
	model.responses = []ax.Value{recurringReply(monitorExample, policyExample), recurringReply(monitorExample, policyExample)}
	want := blueprintMatch{Source: explicit.Source, Profile: explicit.Mapping.Profile, Skill: explicit.Mapping.Skill}
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || *d.Match != want || d.Recurring == nil || d.Policy == nil || d.Recurring.Mapping.Profile != want.Profile || d.Recurring.Mapping.Skill != want.Skill || len(model.requests) != 1 {
		t.Fatal(d, err)
	}
	cmd.Instruction = "Have my primary bot use Check records " + workAccountID(f.ship) + " for this. " + explicit.Instruction
	cmd.Source = explicit.Source
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || d.Match.Profile != "default" || d.Match.Skill != want.Skill || d.Recurring == nil || d.Policy == nil {
		t.Fatal(d, err)
	}
	cmd.Instruction = "Use the missing reconciliation skill. " + explicit.Instruction
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || d.Match.Source != explicit.Source || d.Match.Skill != "" || d.Question == "" || d.Recurring != nil || d.Policy != nil || len(model.requests) != 2 {
		t.Fatal(d, err)
	}

	for _, bad := range []blueprintMapping{{Profile: f.response.Profile}, {Skill: f.response.Skill}, {Profile: "missing"}, {Profile: explicit.Mapping.Profile, Skill: f.response.Skill}} {
		cmd.Mapping = bad
		if d, err = s.draftBlueprintPolicy(f.ship, "", cmd); !errors.Is(err, errBlueprintStale) || d.Match != nil || len(model.requests) != 2 {
			t.Fatal("unauthorized override", bad, d, err)
		}
	}
}

func blueprintDecision(scores ...float64) ax.Value {
	answers := map[string]ax.Value{}
	for i, score := range scores {
		answers[fmt.Sprintf("slot%d", i)] = ax.Object("type", "score", "score", score, "confidence", 0.9,
			"probabilities", ax.Object("0", 1-score/3, "1", 0.0, "2", 0.0, "3", score/3),
			"legend", ax.Object("0", "Unrelated", "1", "Tangential", "2", "Plausible", "3", "Direct match"))
	}
	return ax.Object("model", "jev-latest", "answers", answers, "usage", ax.Object("input_tokens", 22, "output_tokens", 3))
}

func TestBlueprintAgentSelectInputs(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	want := blueprintMatch{Source: cmd.Source, Profile: cmd.Mapping.Profile, Skill: cmd.Mapping.Skill}
	cmd.Source, cmd.Mapping = "", blueprintMapping{}
	counts, pairs, err := s.blueprintCandidates(f.ship, cmd)
	if err != nil || len(counts) != 1 || len(pairs) != 1 {
		t.Fatal(counts, pairs, err)
	}
	t.Setenv("BLUEPRINT_SELECTION_KEY", "private-selector-key")
	s.conf().Agent.Selection = gjagent.SelectionConfig{Enabled: true, Model: "jev-latest", Provider: "typesafe", APIKeyEnv: "BLUEPRINT_SELECTION_KEY"}
	transport := ax.NewScriptedTransport([]ax.Value{blueprintDecision(2.9, 1.7), blueprintDecision(2.9, 2.9), blueprintDecision(2.9, 0.1), blueprintDecision(2.9, 2.9)})
	changed := false
	s.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
		if c.Model != "jev-latest" {
			return model, nil
		}
		if changed {
			cp := newArtifactControlPlane(s)
			old, err := s.rawArtifactRow(f.ship, want.Skill)
			if err != nil {
				return nil, err
			}
			_, err = cp.upsertSkill(f.ship, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "Use the revised instructions."}}, old)
			if err != nil {
				return nil, err
			}
		}
		return ax.NewAI("typesafe", map[string]ax.Value{"api_key": "scripted", "transport": transport}), nil
	}
	model.responses = []ax.Value{recurringReply(monitorExample, policyExample)}
	secret := cmd
	secret.Instruction += " private-selector-key"
	if d, err := s.draftBlueprintPolicy(f.ship, "", secret); err != nil || d.Question == "" || len(transport.Requests) != 0 {
		t.Fatal(d, err)
	}
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Question == "" || d.Match == nil || d.Match.Source != want.Source || d.Match.Skill != "" || d.Recurring != nil || d.Policy != nil || len(model.requests) != 0 || len(transport.Requests) != 1 {
		t.Fatal(d, err, len(transport.Requests))
	}
	raw := jsonText(transport.Requests[0])
	for _, name := range []string{counts[0].name, pairs[0].name, pairs[0].skillName} {
		if !strings.Contains(raw, name) {
			t.Fatalf("missing candidate %q", name)
		}
	}
	for _, private := range []string{want.Source, want.Profile, want.Skill, f.response.Profile, f.response.Skill, cmd.Zone, "dispatches", "7001", "Never include the cutoff", "Review this report", "private-selector-key"} {
		if strings.Contains(raw, private) {
			t.Fatalf("unexpected selector input %q", private)
		}
	}
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || *d.Match != want || d.Policy == nil || d.Recurring == nil || len(model.requests) != 1 || len(transport.Requests) != 2 {
		t.Fatal(d, err, len(transport.Requests))
	}
	if strings.Contains(model.requests[0], pairs[0].name) {
		t.Fatal("directory reached lead")
	}
	model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || !d.Skill.Passed || d.Match == nil || d.Match.Profile != "default" || d.Match.Skill != d.Skill.ID || d.Match.Source != want.Source || len(model.requests) != 3 {
		t.Fatal("unrelated skills should lead to a tested draft", d, err)
	}
	changed = true
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if !errors.Is(err, errBlueprintStale) || d.Match != nil || len(model.requests) != 3 {
		t.Fatal("skill changed during selection", d, err)
	}
}

func TestBlueprintAgentTiedInputs(t *testing.T) {
	a := blueprintCandidate{blueprintMatch: blueprintMatch{Source: "a"}, name: "Open tickets"}
	b := blueprintCandidate{blueprintMatch: blueprintMatch{Source: "b"}, name: "Open tickets"}
	if got := blueprintWinner([]blueprintCandidate{a, b}, []float64{2.9, 0.0}); got.Source != "" {
		t.Fatal("indistinguishable names", got)
	}
	b.name = "Escalated tickets"
	if got := blueprintWinner([]blueprintCandidate{a, b}, []float64{2.9, 2.9}); got.Source != "" {
		t.Fatal("tie", got)
	}
	if got := blueprintWinner([]blueprintCandidate{a, b}, []float64{0.1, 2.9}); got.Source != "b" {
		t.Fatal(got)
	}
}

func blueprintTicketChoices(t *testing.T, f *protocolFixture) blueprintMatch {
	t.Helper()
	s := f.s
	for _, member := range []string{"Finance1", "Finance2"} {
		contributeMetric(t, s, scopedMetricMember(t, s, member, "org", "Finance"), "Finance", "Define Open tickets as count tickets where status = open")
	}
	ctx := orgPublisher(t, s, "Finance")
	items, err := s.metricSuggestions(ctx, "", metricBook{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Name == "Open tickets" {
			publishTestMetric(t, s, ctx, item, "")
		}
	}
	cp := newArtifactControlPlane(s)
	skill, err := cp.upsertSkill(f.ship, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Ticket triage", "description": "Review cases.", "content": "Review the priority of open support tickets."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(skill, "id")
	bot, err := cp.upsertAgentProfile(f.ship, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Support lead", "instructions": "Review the support queue.", "skill_ids": []string{id}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts, pairs, err := s.blueprintCandidates(f.ship, blueprintCommand{})
	if err != nil || len(counts) != 2 || len(pairs) != 2 {
		t.Fatal(counts, pairs, err)
	}
	for _, count := range counts {
		if strings.EqualFold(count.name, "Open tickets") {
			return blueprintMatch{Source: count.Source, Profile: stringMapValue(bot, "id"), Skill: id}
		}
	}
	t.Fatal(counts)
	return blueprintMatch{}
}

func TestBlueprintAgentMultipleChoices(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	want := blueprintTicketChoices(t, f)
	cmd.Mapping, cmd.Source = blueprintMapping{}, ""
	cmd.Instruction = "Have Support lead use Ticket triage to check Open tickets. " + cmd.Instruction
	model.responses = []ax.Value{recurringReply(monitorExample, policyExample)}
	d, err := f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || *d.Match != want || d.Recurring == nil || d.Example.Value != "1" || d.Policy == nil {
		t.Fatal(d, err)
	}
	cmd.Instruction = strings.Replace(cmd.Instruction, "Support lead", "Clerk "+workAccountID(f.ship), 1)
	if d, err = f.s.draftBlueprintPolicy(f.ship, "", cmd); err != nil || d.Question == "" || d.Match == nil || d.Match.Skill != "" || len(model.requests) != 1 {
		t.Fatal("mixed bot and skill", d, err)
	}
	cmd.Instruction = "Do not use Ticket triage. Monitor Open tickets."
	if d, err = f.s.draftBlueprintPolicy(f.ship, "", cmd); err != nil || d.Question == "" || d.Match.Skill != "" || len(model.requests) != 1 {
		t.Fatal("excluded skill", d, err)
	}
	cmd.Mapping.Skill = want.Skill
	cmd.Instruction = "Check Open tickets. " + policyDraftRequest().Instruction
	model.responses = append(model.responses, recurringReply(monitorExample, policyExample))
	if d, err = f.s.draftBlueprintPolicy(f.ship, "", cmd); err != nil || d.Match == nil || *d.Match != want || d.Recurring == nil {
		t.Fatal("skill override", d, err)
	}

}

func TestLiveBlueprintAgentMatch(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("set GJ_BLUEPRINT_LIVE=1 with lead and selection configured")
	}
	cfg := liveLoadConfig(t)
	cfg.Selection = liveSelection()
	cfg.Selection.Enabled = true
	cfg.Selection.StartupBudgetMS = 15000
	if err := cfg.Selection.Validate(); err != nil {
		t.Fatal(err)
	}
	f, cmd, _ := recurringDraftFixture(t)
	s := f.s
	a := &s.conf().Agent
	a.Provider, a.Model, a.APIKeyEnv, a.Selection = cfg.Provider, cfg.Model, cfg.APIKeyEnv, cfg.Selection
	s.agentClientFactory = nil
	t.Logf("lead %s/%s, selection %s/%s", cfg.LeadModelConfig().Provider, cfg.LeadModelConfig().Model, cfg.Selection.Provider, cfg.Selection.Model)
	want := blueprintTicketChoices(t, f)
	cmd.Mapping, cmd.Source = blueprintMapping{}, ""
	cmd.Instruction = "Ask whoever handles support to triage unresolved help desk tickets and track how many are still open. " + cmd.Instruction
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Match == nil || *d.Match != want || d.Recurring == nil || d.Policy == nil ||
		d.Recurring.Count != (standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 2}) || d.Recurring.Cron != "*/15 * * * *" ||
		d.Policy.Scope.Table != "tickets" || d.Policy.Recipient != "" || d.Policy.Limit != 4 || d.Policy.ActionPolicy.Automatic ||
		d.Policy.ActionPolicy.Daily != 2 || d.Hours != 24 || len(d.Policy.ActionPolicy.Then) != 1 || len(d.Policy.ActionPolicy.And) != 1 ||
		d.Policy.Scope.From != "normal" || d.Policy.Scope.To != "high" || d.Policy.ActionPolicy.Then[0].To != "escalated" || d.Example == nil || d.Example.Value != "1" {
		t.Fatalf("match %v question %q recurring %v policy %v err %v", d.Match, d.Question, d.Recurring != nil, d.Policy != nil, err)
	}
}

func TestBlueprintAgentSelectionBudget(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	cmd.Source, cmd.Mapping = "", blueprintMapping{}
	enabled := true
	s.conf().Agent.Budgets.Enabled = &enabled
	s.conf().Agent.Budgets.UserDailyTokens = 1
	s.conf().Agent.Selection = gjagent.SelectionConfig{Enabled: true, Model: "jev-latest", Provider: "typesafe", APIKeyEnv: "BLUEPRINT_SELECTION_KEY"}
	transport := ax.NewScriptedTransport([]ax.Value{blueprintDecision(2.9, 2.9)})
	s.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
		if c.Model != "jev-latest" {
			return model, nil
		}
		return ax.NewAI("typesafe", map[string]ax.Value{"api_key": "scripted", "transport": transport}), nil
	}
	for range 2 {
		d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
		if !errors.Is(err, errBlueprintAgentBudget) || d.Recurring != nil || d.Policy != nil || len(transport.Requests) != 1 || len(model.requests) != 0 {
			t.Fatal("expected selection to consume the remaining budget", d, err, len(transport.Requests), len(model.requests))
		}
	}
}

func TestBlueprintAgentSelectionModes(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	cmd.Source, cmd.Mapping = "", blueprintMapping{}
	s.conf().Agent.Selection = gjagent.SelectionConfig{Enabled: true, Model: "jev-latest", Provider: "typesafe", APIKeyEnv: "BLUEPRINT_SELECTION_KEY"}
	transport := ax.NewScriptedTransport([]ax.Value{blueprintDecision(2.9), blueprintDecision(2.9)})
	unavailable := false
	s.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
		if c.Model != "jev-latest" {
			return model, nil
		}
		if unavailable {
			return nil, errors.New("selection unavailable")
		}
		return ax.NewAI("typesafe", map[string]ax.Value{"api_key": "scripted", "transport": transport}), nil
	}
	for _, mode := range []string{"skills", "catalog", "both"} {
		unavailable = mode == "both"
		s.conf().Agent.Selection.Mode = mode
		d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
		if err != nil || d.Question == "" || d.Match == nil || (d.Match.Skill != "") != (mode == "skills") || (d.Match.Source != "") != (mode == "catalog") || d.Policy != nil || d.Review != "" || len(model.requests) != 0 {
			t.Fatal(mode, d, err)
		}
	}
	if len(transport.Requests) != 2 || strings.Contains(jsonText(transport.Requests[0]), "Published count:") || strings.Contains(jsonText(transport.Requests[1]), "Check records") {
		t.Fatal("sent choices from an excluded group")
	}
}

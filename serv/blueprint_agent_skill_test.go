package serv

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/dosco/graphjin/core/v4"
)

const skillExample = `{"name":"Queue triage","description":"Interpret open cases.","content":"Open above 1. For tickets where region is west and queue is support, request approval to raise priority from normal to high and status from open to escalated. Two per day, four in 24 hours. Close after two scheduled checks at zero. Verify the outcome."}`
const skillSuccess = "First: idle\nSecond: review\nThird: keep\nFourth: close\nPolicy: " + policyExample

func skillReply(text string) ax.Value {
	return policyReply("Status: ready\nPolicy: " + policyExample + "\nMonitor: " + monitorExample + "\nSkill: " + text)
}

func TestBlueprintAgentSkill(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	cp := newArtifactControlPlane(s)
	// Start with no usable skills. No manual selection or new endpoint.
	for _, id := range []string{cmd.Mapping.Profile, cmd.Mapping.Skill} {
		if _, err := cp.deleteArtifact(f.ship, core.ManagedMutationRoot{Operation: "delete", Input: map[string]any{"id": id}}); err != nil {
			t.Fatal(err)
		}
	}
	cmd.Mapping = blueprintMapping{}
	model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	h := &HttpService{}
	h.Store(s)
	handler := h.apiV1AgentProfiles("")
	const path = routeAgentProfiles + "/blueprints"
	post := func(cmd blueprintCommand, out any) {
		t.Helper()
		res := shareRequest(handler, f.ship, path, jsonText(cmd))
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), out) != nil {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	var draft blueprintAgentProposal
	post(cmd, &draft)
	p := draft.Skill
	if p == nil || !p.Passed || p.Name != "Queue triage" || draft.Recurring == nil || draft.Policy == nil || draft.Match.Profile != "default" || draft.Recurring.Mapping.Skill != p.ID || len(model.requests) != 2 {
		t.Fatal(jsonText(draft), len(model.requests))
	}
	for _, v := range p.Tests {
		if v.Actual == "" || v.Expected != v.Actual {
			t.Fatal(v)
		}
	}
	for _, private := range []string{cmd.Source, cmd.Zone, p.ID, "dispatches", "7001", "west region", "support queue", f.response.Profile, cmd.Instruction, "policy-proof"} {
		if strings.Contains(model.requests[1], private) {
			t.Fatal("trial received private context", private)
		}
	}
	if !strings.Contains(model.requests[1], p.Content) {
		t.Fatal("trial did not use proposed instructions")
	}
	checkEmpty := func() {
		t.Helper()
		lib, err := s.blueprintLibrary(f.ship, "")
		if err != nil || len(lib.Drafts) != 0 {
			t.Fatal("unexpected Blueprint", lib, err)
		}
		if row, err := s.rawArtifactRow(f.ship, p.ID); err != nil || row != nil {
			t.Fatal("unexpected saved skill", row, err)
		}
	}
	checkEmpty()
	m := draft.Recurring.Mapping
	save := blueprintCommand{Action: "save", Source: cmd.Source, Name: m.Name, Maximum: &m.Maximum, Expected: draft.Example.Value, Review: draft.Recurring.SaveReview, ApprovedSkill: p}
	// An authentic but expired review must fail independently of tampering.
	lesson := save
	lesson.Action, lesson.ApprovedSkill, lesson.Review = "teach", nil, ""
	var taught blueprintTransferResult
	post(lesson, &taught)
	expired, oldSkill := save, *p
	oldSkill.Expires = 1
	expired.ApprovedSkill = &oldSkill
	expired.Review = s.blueprintSkillProof(f.ship, s.permissionChatBinding(f.ship), taught.Review, &oldSkill)
	if res := shareRequest(handler, f.ship, path, jsonText(expired)); res.Code == 200 {
		t.Fatal("expired skill review")
	}
	for _, change := range []func(*blueprintCommand){
		func(c *blueprintCommand) { c.ApprovedSkill = nil },
		func(c *blueprintCommand) { c.Review = "" },
		func(c *blueprintCommand) { c.ApprovedSkill.Content += " Execute immediately." },
		func(c *blueprintCommand) { c.ApprovedSkill.ID = f.response.Skill },
		func(c *blueprintCommand) { c.ApprovedSkill.Tests[0].Actual = "close" },
		func(c *blueprintCommand) { c.Expected = "9" },
		func(c *blueprintCommand) { c.Mapping.Profile = f.response.Profile },
	} {
		altered, clone := save, *p
		altered.ApprovedSkill = &clone
		change(&altered)
		if res := shareRequest(handler, f.ship, path, jsonText(altered)); res.Code == 200 {
			t.Fatal("unreviewed save", altered)
		}
	}
	if res := shareRequest(handler, f.finance, path, jsonText(save)); res.Code == 200 {
		t.Fatal("cross-owner save")
	}
	activate := blueprintCommand{Action: "activate", Mapping: m, Review: draft.Example.Review}
	if res := shareRequest(handler, f.ship, path, jsonText(activate)); res.Code == 200 {
		t.Fatal("unsaved skill used")
	}
	checkEmpty()
	var saved blueprintTransferResult
	post(save, &saved)
	if saved.Existing {
		t.Fatal("new skill marked as replay")
	}
	post(save, &saved)
	if !saved.Existing {
		t.Fatal("retry created another skill")
	}
	catalog := shareRequest(handler, f.ship, path, "")
	if catalog.Code != 200 || !strings.Contains(catalog.Body.String(), `"private_skill":"`+p.ID+`"`) || strings.Contains(catalog.Body.String(), p.Content) {
		t.Fatal("missing private attachment or unexpected instructions in catalog", catalog.Code)
	}
	lib, err := s.blueprintLibrary(f.ship, "")
	if err != nil || len(lib.Drafts) != 1 || lib.Drafts[0].PrivateSkill != p.ID || strings.Contains(lib.Drafts[0].File.text(), p.ID) || strings.Contains(lib.Drafts[0].File.text(), p.Content) {
		t.Fatal("wrong library binding", lib, err)
	}
	other, _, _ := s.blueprintActor(f.finance, "default", p.ID)
	if other != nil {
		t.Fatal("private skill leaked")
	}
	bot, _, rev := s.blueprintActor(f.ship, "default", p.ID)
	if bot == nil || rev != 1 || bot.Skills[0].Content != p.Content {
		t.Fatal("unavailable skill", bot, rev)
	}
	var task blueprintReport
	post(activate, &task)
	row, err := s.internalTaskStoreRow(f.ship, task.Task)
	a, ok := blueprintAssignment(f.ship, "", row)
	if err != nil || !ok || a.Mapping.Skill != p.ID || len(model.requests) != 2 {
		t.Fatal("missing assignment", a, err)
	}
	old, err := s.rawArtifactRow(f.ship, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cp.upsertSkill(f.ship, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "different skill"}}, old); err != nil {
		t.Fatal(err)
	}
	if res := shareRequest(handler, f.ship, path, jsonText(save)); res.Code == 200 {
		t.Fatal("replayed over new skill revision")
	}
	if _, err = s.runBlueprint(f.ship, "", blueprintCommand{Action: "run", Task: task.Task}); !errors.Is(err, errBlueprintStale) {
		t.Fatal("assignment adopted changed skill", err)
	}
}

func TestBlueprintAgentSkillPolicy(t *testing.T) {
	f, _, _ := recurringDraftFixture(t)
	want, err := f.s.previewBlueprintPolicy(f.ship, f.s.permissionChatBinding(f.ship), []byte(policyExample))
	if err != nil || want.Policy == nil {
		t.Fatal(err, want.Question)
	}
	var trial blueprintPolicySuggestion
	if err := json.Unmarshal([]byte(policyExample), &trial); err != nil {
		t.Fatal(err)
	}
	trial.Conditions[0], trial.Conditions[1] = trial.Conditions[1], trial.Conditions[0]
	if gap := blueprintSkillPolicyGap([]byte(jsonText(trial)), want.skillContract().blueprintPolicySuggestion); gap != "" {
		t.Fatal("equivalent filters", gap)
	}
	trial.Changes[0], trial.Changes[1] = trial.Changes[1], trial.Changes[0]
	for _, different := range []string{
		jsonText(trial), "null", "{}",
		strings.Replace(policyExample, "tickets", "invoices", 1),
		strings.Replace(policyExample, "west", "east", 1),
		strings.Replace(policyExample, `],"changes"`, `,{"field":"status","equals":"open"}],"changes"`, 1),
		strings.Replace(policyExample, "normal", "urgent", 1),
		strings.Replace(policyExample, `"total":4`, `"total":40`, 1),
		strings.Replace(policyExample, `"hours":24`, `"hours":48`, 1),
	} {
		if gap := blueprintSkillPolicyGap([]byte(different), want.skillContract().blueprintPolicySuggestion); gap == "" {
			t.Fatal("different policy accepted", different)
		}
	}
}

func TestBlueprintAgentSkillTrialFailure(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	cmd.DraftSkill = true
	if _, err := s.draftBlueprintPolicy(f.ship, "", cmd); !errors.Is(err, errBlueprintStale) {
		t.Fatal("replaced selected bot", err)
	}
	cmd.Mapping = blueprintMapping{}
	for _, text := range []string{
		`{"name":"no instructions"}`,
		strings.Replace(skillExample, `"name":`, `"tier":"approved","name":`, 1),
		strings.Replace(skillExample, "Queue triage", "Check records "+workAccountID(f.ship), 1),
		strings.Replace(skillExample, "Queue triage", "Bearer secret-key", 1),
	} {
		model.responses = append(model.responses, skillReply(text))
		d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
		if err == nil || d.Skill != nil || d.Policy != nil || d.Recurring != nil {
			t.Fatal("invalid skill", d, err)
		}
	}
	model.responses = append(model.responses, skillReply(skillExample), policyReply(strings.Replace(skillSuccess, "review", "execute", 1)))
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || d.Skill.Passed || d.Skill.Tests[1].Actual != "execute" || d.Question == "" || d.Policy != nil || d.Recurring != nil || d.Example != nil || d.Review != "" {
		t.Fatal(jsonText(d), err)
	}
	if row, err := s.rawArtifactRow(f.ship, d.Skill.ID); err != nil || row != nil {
		t.Fatal(row, err)
	}
	model.responses = []ax.Value{skillReply(skillExample), policyReply(strings.Replace(skillSuccess, `"daily":2`, `"daily":5`, 1))}
	d, err = s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || d.Skill.Passed || d.Skill.Tests[4].Actual != "different" || !strings.Contains(d.Skill.Tests[4].Situation, "daily") || d.Question == "" || d.Policy != nil || d.Recurring != nil || d.Review != "" {
		t.Fatal("a different daily limit passed", jsonText(d), err)
	}
}

func TestBlueprintAgentSkillBudget(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	cmd.Mapping, cmd.DraftSkill = blueprintMapping{}, true
	enabled := true
	f.s.conf().Agent.Budgets.Enabled = &enabled
	f.s.conf().Agent.Budgets.UserDailyTokens = 1
	model.responses = []ax.Value{skillReply(skillExample)}
	d, err := f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if !errors.Is(err, errBlueprintAgentBudget) || d.Skill != nil || d.Review != "" || len(model.requests) != 1 {
		t.Fatal("trial exceeded the remaining budget", d, err, len(model.requests))
	}
}

func TestBlueprintAgentSkillRollback(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	cmd.Mapping, cmd.DraftSkill = blueprintMapping{}, true
	model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
	d, err := f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || !d.Skill.Passed || d.Recurring == nil {
		t.Fatal(d, err)
	}
	// Fill the private library so the second write fails after Skills inserts.
	file, err := makeBlueprintFile(publishedCountTemplate.Name, "existing-private", 1)
	if err != nil {
		t.Fatal(err)
	}
	old := blueprintDraft{File: file, Receipt: "x"}
	raw, err := json.Marshal(blueprintLibrary{Drafts: []blueprintDraft{old}})
	if err != nil {
		t.Fatal(err)
	}
	old.Receipt += strings.Repeat("x", 60*1024-len(raw))
	if _, err = f.s.saveBlueprintDraft(f.ship, "", old); err != nil {
		t.Fatal(err)
	}
	m := d.Recurring.Mapping
	save := blueprintCommand{Action: "save", Source: cmd.Source, Name: m.Name, Maximum: &m.Maximum, Expected: d.Example.Value, Review: d.Recurring.SaveReview, ApprovedSkill: d.Skill}
	if _, err = f.s.blueprintTransfer(f.ship, "", save); !errors.Is(err, errBlueprintLibrary) {
		t.Fatal("expected full library", err)
	}
	if row, err := f.s.rawArtifactRow(f.ship, d.Skill.ID); err != nil || row != nil {
		t.Fatal("orphaned skill", row, err)
	}
}

func TestBlueprintAgentSkillConsecutiveChecks(t *testing.T) {
	// Equal readings must be distinguishable even when the trial sees
	// neither the monitor definition nor the expected decisions.
	for _, rule := range []standingCountRule{
		{Direction: "above", Threshold: 10, Recovery: 5, Checks: 2},
		{Direction: "below", Threshold: 2, Recovery: 5, Checks: 2},
	} {
		cases, err := blueprintSkillCases(rule)
		if err != nil {
			t.Fatal(err)
		}
		for i, progress := range []string{"first qualifying check", "2 consecutive qualifying checks including this one"} {
			v := cases[i+2]
			if !strings.Contains(v.Situation, progress) || !strings.Contains(v.Situation, "Scheduled count is 5.") || strings.Contains(v.Situation, v.Expected) {
				t.Fatal("ambiguous history or exposed answer", v)
			}
		}
		if cases[2].Expected != "keep" || cases[3].Expected != "close" {
			t.Fatal(cases)
		}
	}
}

func TestBlueprintAgentSkillCases(t *testing.T) {
	for _, rule := range []standingCountRule{
		{Direction: "below", Threshold: 3, Recovery: 5, Checks: 1},
		{Direction: "above", Threshold: 0, Recovery: 0, Checks: 30},
		{Direction: "below", Threshold: 2, Recovery: 2, Checks: 3},
	} {
		cases, err := blueprintSkillCases(rule)
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{"idle", "review", "keep", "close"} {
			if cases[i].Expected != want {
				t.Fatal(rule, cases)
			}
		}
	}
}

func TestLiveBlueprintAgentSkill(t *testing.T) {
	if os.Getenv("GJ_BLUEPRINT_LIVE") != "1" {
		t.Skip("set GJ_BLUEPRINT_LIVE=1 with the lead configured")
	}
	cfg := liveLoadConfig(t)
	f, cmd, _ := recurringDraftFixture(t)
	s := f.s
	a := &s.conf().Agent
	a.Provider, a.Model, a.APIKeyEnv = cfg.Provider, cfg.Model, cfg.APIKeyEnv
	s.agentClientFactory = nil
	t.Logf("draft and trial %s/%s", cfg.LeadModelConfig().Provider, cfg.LeadModelConfig().Model)
	cmd.Source = blueprintTicketChoices(t, f).Source
	cmd.Mapping = blueprintMapping{}
	cmd.DraftSkill = true
	cmd.Instruction = "Check the published count of open tickets every 15 minutes. Open a case above 10 and close it after two scheduled checks at 5 or fewer. For tickets in the west region and support queue, raise priority from normal to high, then change status from open to escalated. Ask me to approve up to 3 records per day, 20 total, for 7 days."
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Skill == nil || !d.Skill.Passed || d.Recurring == nil || d.Policy == nil || d.Policy.ActionPolicy.Automatic || d.Policy.Limit != 20 || d.Recurring.Count != (standingCountRule{Direction: "above", Threshold: 10, Recovery: 5, Checks: 2}) {
		t.Fatalf("trial %+v question %q err %v", d.Skill, d.Question, err)
	}
	t.Logf("skill %s, trial %+v", d.Skill.Name, d.Skill.Tests)
}

package serv

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

const monitorExample = `{"name":"busy-dispatches","direction":"above","threshold":1,"recovery":0,"checks":2,"cron":"*/15 * * * *"}`

func recurringDraftFixture(t *testing.T) (*protocolFixture, blueprintCommand, *leadModelClient) {
	t.Helper()
	f, _, _ := countActionFixture(t)
	sources, err := f.s.blueprintCountSources(f.ship, "", "")
	if err != nil || len(sources) != 1 || !sources[0].DefaultDatabase {
		t.Fatal(sources, err)
	}
	model := &leadModelClient{}
	f.s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	return f, blueprintCommand{
		Action: "draft_blueprint", DraftKind: "recurring", Source: sources[0].ID, Zone: "America/Toronto",
		Mapping:     blueprintMapping{Profile: f.request.Profile, Skill: f.request.Skill},
		Instruction: "Check every 15 minutes. Open above one and recover after two checks at zero. " + policyDraftRequest().Instruction,
	}, model
}

func recurringReply(monitor, policy string) ax.Value {
	return policyReply("Status: ready\nPolicy: " + policy + "\nMonitor: " + monitor)
}

func TestBlueprintAgentRecurring(t *testing.T) {
	testBlueprintAgentRecurring(t, false)
}

func TestBlueprintAgentSkillRecurring(t *testing.T) {
	testBlueprintAgentRecurring(t, true)
}

func testBlueprintAgentRecurring(t *testing.T, newSkill bool) {
	t.Helper()
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	request := cmd
	calls := 1
	if newSkill {
		request.Mapping, request.DraftSkill = blueprintMapping{}, true
		model.responses = []ax.Value{skillReply(skillExample), policyReply(skillSuccess)}
		calls++
	} else {
		request = blueprintAutoRequest(t, f, cmd)
		model.responses = []ax.Value{recurringReply(monitorExample, policyExample)}
	}
	model.responses = append(model.responses, recurringReply(monitorExample, policyExample))
	h := &HttpService{}
	h.Store(s)
	const path = routeAgentProfiles + "/blueprints"
	handler := h.apiV1AgentProfiles("")
	lib := shareRequest(handler, f.ship, path, "")
	if lib.Code != 200 || !strings.Contains(lib.Body.String(), `"can_draft_recurring":true`) {
		t.Fatal(lib.Code, lib.Body.String())
	}
	post := func(suffix string, body blueprintCommand, result any) {
		t.Helper()
		res := shareRequest(handler, f.ship, path+suffix, jsonText(body))
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), result) != nil {
			t.Fatal(body.Action, res.Code, res.Body.String())
		}
	}
	var draft blueprintAgentProposal
	post("", request, &draft)
	if newSkill {
		if draft.Skill == nil || !draft.Skill.Passed {
			t.Fatal("missing tested skill", draft.Skill)
		}
		cmd.Mapping = blueprintMapping{Profile: "default", Skill: draft.Skill.ID}
	}
	if draft.Match == nil || draft.Match.Source != cmd.Source || draft.Match.Profile != cmd.Mapping.Profile || draft.Match.Skill != cmd.Mapping.Skill {
		t.Fatal("wrong selection", draft.Match)
	}
	r := draft.Recurring
	if r == nil || draft.Policy == nil || draft.Example == nil || draft.Example.Value != "2" || draft.Example.Review == "" ||
		draft.Review == "" || r.SaveReview == "" || r.Mapping.Maximum != 1 || r.Mapping.Release == "" ||
		r.Count != (standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 2}) || r.Zone != cmd.Zone ||
		r.Cron != "*/15 * * * *" || r.Next.IsZero() || len(model.requests) != calls {
		t.Fatal(jsonText(draft), len(model.requests))
	}
	for _, private := range []string{cmd.Source, cmd.Zone, f.request.Profile, f.request.Skill, cmd.Mapping.Skill, r.Mapping.Publication, "dispatches", "7001"} {
		if strings.Contains(model.requests[0], private) {
			t.Fatal("private model input", private)
		}
	}
	if lib, err := s.blueprintLibrary(f.ship, ""); err != nil || len(lib.Drafts) != 0 {
		t.Fatal("draft saved", lib, err)
	}
	if actions, err := s.countActionOptions(f.ship); err != nil || len(actions) != 1 {
		t.Fatal("policy saved before review", actions, err)
	}
	save := blueprintCommand{Action: "save", Source: cmd.Source, Name: r.Mapping.Name, Maximum: &r.Mapping.Maximum, Expected: draft.Example.Value, Review: r.SaveReview, ApprovedSkill: draft.Skill}
	if res := shareRequest(handler, f.finance, path, jsonText(save)); res.Code == 200 {
		t.Fatal("cross-owner draft")
	}
	post("", save, &blueprintTransferResult{})
	var task blueprintReport
	assign := blueprintCommand{Action: "activate", Mapping: r.Mapping, Review: draft.Example.Review}
	assign.Mapping.Maximum++
	if _, err := s.runBlueprint(f.ship, "", assign); !errors.Is(err, errBlueprintStale) {
		t.Fatal("edited assignment", err)
	}
	assign.Mapping = r.Mapping
	post("", assign, &task)
	if task.Task == "" || task.Existing {
		t.Fatal(task)
	}
	p := *draft.Policy
	p.Review = draft.Review
	res := shareRequest(h.permissionHTTP(nil), f.ship, routePermissions, jsonText(p))
	var saved permissionResult
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &saved) != nil || saved.Grant.Kind != recordPolicyGrant || saved.Grant.Used != 0 {
		t.Fatal(res.Code, res.Body.String())
	}
	suffix := "?view=standing&task=" + url.QueryEscape(task.Task)
	var clock, preview, started standingView
	post(suffix, blueprintCommand{Action: "clock", Name: r.Zone, Cron: r.Cron}, &clock)
	r.Count.Grant = blueprintGrant{saved.Grant.ID, saved.Grant.Authority}
	m := standingMapping{Mode: "draft", Count: r.Count, Watch: clock.Clock, Zone: r.Zone}
	setup := blueprintCommand{Action: "preview", Monitor: &m}
	post(suffix, setup, &preview)
	if preview.Active || preview.Review == "" || preview.Policy == nil || preview.Policy.Used != 0 || !preview.Reading.Breach {
		t.Fatal(preview)
	}
	setup.Action, setup.Review = "activate", preview.Review
	m.Count.Checks++
	if res := shareRequest(handler, f.ship, path+suffix, jsonText(setup)); res.Code != 409 {
		t.Fatal("unreviewed recovery rules", res.Code)
	}
	m.Count.Checks--
	post(suffix, setup, &started)
	if !started.Active || started.Policy == nil || started.Policy.Pending != 1 || started.Policy.Used != 1 {
		t.Fatal(started)
	}
	w := reportMonitor(task.Task)
	row := f.policyRow(t, w, saved.Grant, "41")
	if !isGoalApproval(row) {
		t.Fatal("missing reviewed goal")
	}
	if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	current, _, err := s.loadStanding(f.ship, w)
	var v standingView
	s.describeCountAction(f.ship, current, &v)
	if err != nil || v.Policy == nil || v.Policy.Verified != 1 || len(model.requests) != calls {
		t.Fatal(v.Policy, err, len(model.requests))
	}
	if d, err := s.draftBlueprintPolicy(f.ship, "", cmd); err != nil || d.Question == "" || d.Policy != nil || d.Recurring != nil {
		t.Fatal("replacement of running monitor", d, err)
	}
}

func TestBlueprintAgentRecurringBoundaries(t *testing.T) {
	f, cmd, model := recurringDraftFixture(t)
	s := f.s
	for _, edit := range []func(*blueprintCommand){
		func(c *blueprintCommand) { c.Source = "unknown" },
		func(c *blueprintCommand) { c.Zone = "Local" },
		func(c *blueprintCommand) { c.Task = "task:other" },
		func(c *blueprintCommand) { c.Mapping.Skill = "skill:other" },
		func(c *blueprintCommand) { c.Mapping.Publication = "model-picked" },
		func(c *blueprintCommand) { c.Monitor = &standingMapping{} },
	} {
		bad := cmd
		edit(&bad)
		if _, err := s.draftBlueprintPolicy(f.ship, "", bad); err == nil || len(model.requests) > 0 {
			t.Fatal("unverified input reached the model", bad, err)
		}
	}
	for _, bad := range []ax.Value{
		policyReply("Status: needs_clarification\nQuestion: How often should I check?"),
		policyReply("Status: ready\nPolicy: " + policyExample),
		recurringReply(monitorExample, strings.Replace(policyExample, `"daily":2`, `"automatic":true,"daily":2`, 1)),
		recurringReply(monitorExample, strings.Replace(policyExample, "tickets", "unknown_table", 1)),
		recurringReply(strings.Replace(monitorExample, `"recovery":0,`, "", 1), policyExample),
		recurringReply(strings.Replace(monitorExample, `"recovery":0`, `"recovery":2`, 1), policyExample),
		recurringReply(strings.Replace(monitorExample, `"checks":2`, `"checks":31`, 1), policyExample),
		recurringReply(strings.Replace(monitorExample, "*/15 * * * *", "@hourly", 1), policyExample),
		recurringReply(strings.Replace(monitorExample, `"cron"`, `"grant":{"id":"other","authority":1},"cron"`, 1), policyExample),
	} {
		model.responses = append(model.responses, bad)
		d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
		if err == nil && d.Question == "" || d.Recurring != nil || d.Policy != nil || d.Review != "" || d.Example != nil {
			t.Fatal("partial or invalid draft", d, err)
		}
	}
	cmd.Instruction = "Every hour, open below 5 and recover after one check at 7. Use 10 as the report maximum. " + policyDraftRequest().Instruction
	model.responses = append(model.responses, recurringReply(`{"name":"low-queue","direction":"below","threshold":5,"recovery":7,"checks":1,"maximum":10,"cron":"0 * * * *"}`, policyExample))
	d, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || d.Recurring == nil || d.Recurring.Mapping.Maximum != 10 || d.Recurring.Count.Threshold != 5 {
		t.Fatal(d, err)
	}
	f.addQueue(t, 7003)
	m := d.Recurring.Mapping
	if _, err = s.blueprintTransfer(f.ship, "", blueprintCommand{Action: "save", Source: cmd.Source, Name: m.Name, Maximum: &m.Maximum,
		Expected: d.Example.Value, Review: d.Recurring.SaveReview}); err == nil {
		t.Fatal("saved after the count changed")
	}
}

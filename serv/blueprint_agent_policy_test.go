package serv

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

const policyExample = `{"name":"West support escalation","table":"tickets","conditions":[{"field":"region","equals":"west"},{"field":"queue","equals":"support"}],"changes":[{"field":"priority","from":"normal","to":"high"},{"field":"status","from":"open","to":"escalated"}],"daily":2,"total":4,"hours":24}`

func policyDraftRequest() blueprintCommand {
	return blueprintCommand{Action: "draft_blueprint", DraftKind: "action_policy",
		Instruction: "For west region tickets in the support queue, raise priority from normal to high, then change status from open to escalated. Two per day, four total, for 24 hours."}
}

func policyReply(content string) ax.Value {
	return ax.Object("results", ax.Array(ax.Object("content", content)),
		"model_usage", ax.Object("tokens", ax.Object("promptTokens", 5, "completionTokens", 3)))
}

func TestBlueprintAgentPolicy(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	enable := true
	s.conf().Agent.Budgets.Enabled = &enable
	model := &leadModelClient{responses: []ax.Value{policyReply("Status: ready\nPolicy: " + policyExample)}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	h := &HttpService{}
	h.Store(s)
	const path = routeAgentProfiles + "/blueprints"
	handler := h.apiV1AgentProfiles("")
	lib := shareRequest(handler, f.ship, path, "")
	if lib.Code != 200 || !strings.Contains(lib.Body.String(), `"can_draft_policy":true`) {
		t.Fatal("policy drafting unavailable", lib.Code, lib.Body.String())
	}
	cmd := policyDraftRequest()
	res := shareRequest(handler, f.ship, path, jsonText(cmd))
	var draft blueprintAgentProposal
	if res.Code != 200 || res.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(res.Body.Bytes(), &draft) != nil ||
		draft.Policy == nil || draft.Review == "" || draft.Hours != 24 {
		t.Fatal(res.Code, res.Body.String())
	}
	if len(model.requests) != 1 {
		t.Fatal("model calls", len(model.requests))
	}
	for _, private := range []string{"dispatches", "7001", "task:bp_", m.Watch, f.request.Profile, f.request.Skill} {
		if private != "" && strings.Contains(model.requests[0], private) {
			t.Fatal("private data in model request", private)
		}
	}
	c := *draft.Policy
	if c.Action != "delegate" || c.Recipient != "" || c.Scope.Record != "" || c.Scope.Source != "app" ||
		c.ActionPolicy.Automatic || c.Limit != 4 || c.ActionPolicy.Daily != 2 || c.Expires <= time.Now().Add(23*time.Hour).Unix() ||
		len(c.ActionPolicy.And) != 1 || len(c.ActionPolicy.Then) != 1 || c.ActionPolicy.Then[0].Field != "status" {
		t.Fatal("unexpected permission draft", c)
	}
	if options, err := s.countActionOptions(f.ship); err != nil || len(options) != 1 || options[0].ID != m.Count.Grant.ID {
		t.Fatal("draft already granted access", options, err)
	}
	c.Review = draft.Review
	edited := c
	edited.Limit++
	if result := shareRequest(h.permissionHTTP(nil), f.ship, routePermissions, jsonText(edited)); result.Code != 409 {
		t.Fatal("edited without review", result.Code, result.Body.String())
	}
	if result := shareRequest(h.permissionHTTP(nil), f.finance, routePermissions, jsonText(c)); result.Code == 200 {
		t.Fatal("another member saved the draft")
	}
	var saved permissionResult
	save := shareRequest(h.permissionHTTP(nil), f.ship, routePermissions, jsonText(c))
	if save.Code != 200 || json.Unmarshal(save.Body.Bytes(), &saved) != nil || saved.Grant.Kind != recordPolicyGrant || saved.Grant.Used != 0 {
		t.Fatal(save.Code, save.Body.String())
	}
	if v := f.startPolicy(t, w, m, saved.Grant); v.Policy.Pending != 1 || v.Policy.Used != 1 {
		t.Fatal("expected one held plan", v)
	}
	row := f.policyRow(t, w, saved.Grant, "41")
	if !isGoalApproval(row) {
		t.Fatal("missing goal")
	}
	if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(err, result)
	}
	current, _, err := s.loadStanding(f.ship, w)
	var view standingView
	s.describeCountAction(f.ship, current, &view)
	if err != nil || view.Policy == nil || view.Policy.Verified != 1 || view.Policy.Used != 1 || len(model.requests) != 1 {
		t.Fatal("execution did not reuse the verified result", view.Policy, err, len(model.requests))
	}
	s.conf().Agent.Budgets.UserDailyTokens = 1
	if blocked := shareRequest(handler, f.ship, path, jsonText(cmd)); blocked.Code != 429 || len(model.requests) != 1 {
		t.Fatal("draft did not respect usage", blocked.Code, blocked.Body.String())
	}
}

func TestBlueprintAgentPolicyBoundaries(t *testing.T) {
	f, _, _ := countActionFixture(t)
	s := f.s
	model := &leadModelClient{responses: []ax.Value{policyReply("Status: needs_clarification\nQuestion: How many changes should I allow each day?")}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	cmd := policyDraftRequest()
	mixed := cmd
	mixed.Task = "task:other"
	if _, err := s.draftBlueprintPolicy(f.ship, "", mixed); !errors.Is(err, errBlueprintPolicyDraft) {
		t.Fatal("mixed inputs", err)
	}
	if _, err := s.draftBlueprintPolicy(withAgentCaller(f.ship), "", cmd); !errors.Is(err, errBlueprintStale) {
		t.Fatal("agent used private policy editor", err)
	}
	if _, err := s.draftBlueprintPolicy(f.ship, "other", cmd); !errors.Is(err, errBlueprintStale) || len(model.requests) != 0 {
		t.Fatal("unexpected model call", err, len(model.requests))
	}
	question, err := s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || question.Question == "" || question.Policy != nil || question.Review != "" {
		t.Fatal(question, err)
	}
	for _, bad := range []string{
		strings.Replace(policyExample, `"daily":2`, `"automatic":true,"daily":2`, 1),
		strings.Replace(policyExample, `"table":`, `"recipient_id":"1","table":`, 1),
		strings.Replace(policyExample, `"table":`, `"source":"other","table":`, 1),
		strings.Replace(policyExample, `"hours":24`, `"hours":2161`, 1),
		strings.Replace(policyExample, `"daily":2`, `"daily":5`, 1),
		strings.Replace(policyExample, `"queue"`, `"priority"`, 1),
		strings.Replace(policyExample, `"tickets"`, `"unavailable"`, 1),
		strings.Replace(policyExample, `"queue"`, `"hidden_field"`, 1),
		`{"table":"tickets","conditions":[],"changes":[]}`,
	} {
		model.responses = append(model.responses, policyReply("Status: ready\nPolicy: "+bad))
		proposal, err := s.draftBlueprintPolicy(f.ship, "", cmd)
		if proposal.Policy != nil || proposal.Review != "" || err == nil && proposal.Question == "" {
			t.Fatal("unsafe draft", bad, proposal, err)
		}
	}
}

func TestBlueprintAgentPolicyRechecksAccess(t *testing.T) {
	f, _, _ := countActionFixture(t)
	s := f.s
	cmd := policyDraftRequest()
	model := &leadModelClient{responses: []ax.Value{policyReply("Status: ready\nPolicy: " + policyExample)}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) {
		// Change the account between the initial authorization and model result.
		member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
		d := s.workspaceDirectory
		p, err := d.currentPolicy(f.ship, member.ID)
		if err != nil {
			return nil, err
		}
		p.Description = "Updated during a draft"
		_, err = d.savePolicy(f.ship, member.ID, 0, p)
		return model, err
	}
	secret := cmd
	secret.Instruction += " Bearer fake-credential"
	if d, err := s.draftBlueprintPolicy(f.ship, "", secret); err != nil || d.Question == "" || d.Policy != nil || len(model.requests) != 0 {
		t.Fatal("sensitive request reached model or preview", d, err)
	}
	if d, err := s.draftBlueprintPolicy(f.ship, "", cmd); !errors.Is(err, errBlueprintStale) || d.Review != "" || d.Policy != nil || len(model.requests) != 1 {
		t.Fatal("draft crossed account access revision", d, err, len(model.requests))
	}
}

func TestBlueprintAgentPolicySingleChange(t *testing.T) {
	f, w, m := countActionFixture(t)
	const answer = `{"name":"South dispatches","table":"dispatches","conditions":[{"field":"region","equals":"south"}],"changes":[{"field":"status","from":"queued","to":"held"}],"daily":1,"total":5,"hours":168}`
	model := &leadModelClient{responses: []ax.Value{policyReply("Status: ready\nPolicy: " + answer)}}
	f.s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	cmd := policyDraftRequest()
	cmd.Instruction = "On dispatches in the south region change status from queued to held. One per day, five in total, for one week."
	draft, err := f.s.draftBlueprintPolicy(f.ship, "", cmd)
	if err != nil || draft.Policy == nil || draft.Policy.ActionPolicy.Automatic || draft.Hours != 168 {
		t.Fatal(draft, err)
	}
	// Exercise the JSON round trip when no additional filters or steps exist.
	var c permissionCommand
	if !decodePermissionBody(strings.NewReader(jsonText(draft.Policy)), &c) {
		t.Fatal("invalid permission suggestion")
	}
	c.Review = draft.Review
	member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
	saved, err := f.s.changePermission(f.ship, permissionMemberActor(member), c, false)
	if err != nil {
		t.Fatal(err)
	}
	if v := f.startPolicy(t, w, m, saved.Grant); v.Policy.Pending != 1 || f.queueState(t, 7001) != "queued" {
		t.Fatal("expected one reviewed change", v)
	}
	row := f.policyRow(t, w, saved.Grant, "7001")
	if isGoalApproval(row) {
		t.Fatal("single change routed through a plan")
	}
	if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted || f.queueState(t, 7001) != "held" {
		t.Fatal(err, result)
	}
}

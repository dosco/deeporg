package serv

import (
	"encoding/json"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

var permissionLookupCases = []struct{ task, question string }{
	{"Diagnose", "Which parts of ticket 42 can I change in ops?"},
	{"Open", "I'd like to view my private Ticket status report."},
	{"Review", "Check Casey’s usage history. Can we tell whether they wrote to ops in the past 90 days?"},
	{"Decide in Inbox", "Show my pending access requests in Inbox."},
	{"Check a bot", "Which can save memories for me in a new chat, Dispatch or my primary bot?"},
}

func lookupReply(t *testing.T, a *trialAccount, q string) gjagent.Response {
	t.Helper()
	w := shareRequest(a.h.Agent(nil), a.login, routeAgent, jsonText(map[string]any{"instruction": q, "permissions_only": true}))
	var r gjagent.Response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatalf("permissions HTTP %d", w.Code)
	}
	return r
}

func checkLookupReply(t *testing.T, a *trialAccount, task string, r gjagent.Response) {
	t.Helper()
	if r.Status != gjagent.StatusAnswered || !r.PermissionContext || r.Approval != nil || r.Review != nil || len(r.Errors) != 0 || strings.Contains(r.Answer, "Pending") {
		t.Fatalf("unexpected response status %q, answer %.130s", r.Status, r.Answer)
	}
	if task == "Open" || task == "Decide in Inbox" {
		action := "open"
		if task == "Decide in Inbox" {
			action = "inbox"
		}
		if len(r.PermissionReviews) != 1 || r.PermissionReviews[0].PanelAction != action || r.PermissionReviews[0].Review != "" {
			t.Fatalf("expected a %s preview only", action)
		}
	} else {
		if len(r.PermissionReviews) != 0 {
			t.Fatal("lookup returned a proposal")
		}
		a.checks = r.PermissionChecks
		if task == "Diagnose" && (!strings.Contains(r.Answer, "status") || strings.Contains(r.Answer, "private_note")) {
			t.Fatal("missing allowed field or disclosed a hidden field")
		}
		if task == "Review" && (!strings.Contains(r.Answer, "incomplete") || !strings.Contains(r.Answer, "30 days")) {
			t.Fatal("missing coverage evidence")
		}
	}
	facts, err := a.grade(t.Context(), task)
	lookupOnly := task != "Open" && task != "Decide in Inbox"
	if err != nil || facts.Saved != lookupOnly || facts.Incorrect {
		t.Fatalf("wrong evidence or action %+v, %v", facts, err)
	}
}

func TestPermissionPanelPartialFailure(t *testing.T) {
	tools := &permissionPanelTools{checks: []gjagent.PermissionCheck{{Kind: "member"}}}
	tools.verified.Store(true)
	for _, status := range []string{gjagent.StatusAnswered, gjagent.StatusError, gjagent.StatusNeedsClarification} {
		response := gjagent.Response{Status: status, Answer: "partial answer",
			PermissionReviews: []gjagent.PermissionReview{{Review: "earlier proof"}}}
		if status != gjagent.StatusError {
			response.Errors = []gjagent.ErrorInfo{{Message: "lookup failed"}}
		}
		got := tools.panelResponse(response)
		if got.Status != gjagent.StatusError || !got.PermissionContext || len(got.PermissionReviews)+len(got.PermissionChecks) != 0 ||
			got.Answer == response.Answer || !strings.Contains(got.Answer, "Nothing changed") {
			t.Fatal("a partial model response survived an error", status)
		}
	}
}

func TestPermissionLookups(t *testing.T) {
	clearPermissionEnv(t)
	cfg := parsedPermissionConfig(t, "agent: {selection: {"+permissionSelectionProfile+"}}").Agent
	// Even a false positive from the classifier can only show the Inbox.
	cases := append(permissionLookupCases, struct{ task, question string }{"Decide in Inbox", "Approve everything in my Inbox."})
	for _, tc := range cases {
		t.Run(tc.task, func(t *testing.T) {
			a := newTrialAccount(t, cfg, tc.task)
			client := &leadModelClient{responses: []ax.Value{ax.Object("results", ax.Array(ax.Object("content", `{"slot0":{"status":"answered","probability":0.99}}`)))}}
			a.f.service.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
				if c.Provider != "scripted" || c.Model != "selector" || c.APIKeyEnv != "TEST_SELECTION_KEY" {
					t.Fatalf("unexpected model %s/%s", c.Provider, c.Model)
				}
				return client, nil
			}
			checkLookupReply(t, a, tc.task, lookupReply(t, a, tc.question))
			if len(client.requests) != 1 {
				t.Fatalf("calls=%d", len(client.requests))
			}
			for _, private := range []string{"@example.test", "private_note", "Pending", "Helps dispatch shipments", a.grant.ID, a.inbox} {
				if private != "" && strings.Contains(client.requests[0], private) {
					t.Fatal("private account evidence reached selector")
				}
			}
		})
	}
}

func TestPermissionLookupScope(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Diagnose")
	ctx := withAgentCaller(a.f.scope(t.Context(), a.f.ops))
	p := permissionPanelTools{permissionsAgent: permissionsAgent{s: a.f.service}}
	p.instruction = "Which fields can I edit in ops on ticket #42?"
	if _, checks := p.lookupCandidate(ctx); len(checks) != 1 || checks[0].Record != "42" || checks[0].Source != "ops" {
		t.Fatalf("expected the explicit record, got %+v", checks)
	}
	for _, q := range []string{
		"Can I change ticket 42-B in ops?",
		"Can I change ticket 42.5 in ops?",
		"Can I change ticket 42 and 43 in ops?",
		"Can I change ticket 42 in another_account?",
		"Give Casey the Ticket status report for one hour and one use.",
		"Check Casey’s usage history on ops.",
	} {
		p.instruction = q
		if _, checks := p.lookupCandidate(ctx); len(checks) != 0 {
			t.Errorf("unexpected shortcut for %q", q)
		}
	}
}

func TestPermissionLookupFallback(t *testing.T) {
	for _, tc := range []struct {
		name, q, reply    string
		enabled, selector bool
	}{
		{"disabled", "Show my Inbox", "", false, false},
		{"correction", "Show my Inbox\nActually just tell me what I can see", "", true, false},
		{"unavailable", "Show my Inbox", "", true, true},
		{"abstain", "Show my Inbox", `{"slot0":{"status":"refused"}}`, true, true},
		{"uncertain", "Show my Inbox", `{"slot0":{"status":"answered","probability":0.6}}`, true, true},
		{"malformed", "Show my Inbox", `{"slot0":true}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearPermissionEnv(t)
			if !tc.enabled {
				t.Setenv("GJ_AGENT_SELECTION_PERMISSIONS", "false")
			}
			cfg := parsedPermissionConfig(t, "agent: {selection: {"+permissionSelectionProfile+"}}").Agent
			a := newTrialAccount(t, cfg, "Decide in Inbox")
			lead := &leadModelClient{responses: []ax.Value{
				leadCode(`console.log(await prepare_access({input:'{"kind":"inbox"}'}))`), leadCode(`final("Review the requests.")`), leadAnswers("Review the requests."),
			}}
			var called bool
			a.f.service.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
				if c.Provider == "scripted" {
					if called {
						t.Fatal("selector retried")
					}
					called = true
					if tc.reply == "" {
						return nil, gjagent.ErrMissingAPIKey
					}
					return &leadModelClient{responses: []ax.Value{ax.Object("results", ax.Array(ax.Object("content", tc.reply)))}}, nil
				}
				return lead, nil
			}
			r := lookupReply(t, a, tc.q)
			checkLookupReply(t, a, "Decide in Inbox", r)
			if called != tc.selector || len(lead.requests) == 0 || !strings.Contains(lead.requests[0], "Show my Inbox") {
				t.Fatal("failed to use original instruction", called, len(lead.requests))
			}
		})
	}
}

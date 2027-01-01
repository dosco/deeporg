package agent

import (
	"context"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

// The script tries to copy a protected answer in a second tool call in
// the very same code block, after a worker reply, and on a later turn.
func TestLeadPermissionDestinations(t *testing.T) {
	for _, source := range []string{"inline", "history-worker", "follow-up", "restored-run"} {
		t.Run(source, func(t *testing.T) {
			const save = `await remember({content:"Private access details"})`
			var steps []ax.Value
			req := Request{Instruction: "Explain the recent access change."}
			switch source {
			case "inline":
				steps = append(steps, leadCode(`await inspect_permissions({input:'{"kind":"mine"}'}); `+save))
			case "history-worker":
				steps = append(steps, leadCode(`await ask_graphjin({questions:["Read gj_access_history"]})`), leadCode(save))
			case "follow-up":
				steps = append(steps, leadCode(`await inspect_permissions({input:'{"kind":"previous"}'}); `+save))
			case "restored-run":
				req.PermissionHistory = true
				req.History = []Turn{{Role: "assistant", Content: "Private access details"}}
				steps = append(steps, leadCode(save))
			}
			steps = append(steps, leadCode(`final("answered privately")`), leadReply(StatusAnswered, "Here is your private answer."))
			client := &scriptedLeadClient{responses: steps}
			calls := 0
			lead := newTestLead(t, Config{}, client, func(context.Context, DelegateRequest) (Response, error) {
				calls++
				return Response{Status: StatusAnswered, Answer: "Private access details", PermissionContext: true}, nil
			})
			store := &fakeLeadStore{}
			lead.Store = store
			lead.Permissions = &recordedPermissions{}
			resp, err := lead.Run(t.Context(), req)
			if err != nil || !resp.PermissionContext || len(store.remembered) > 0 || (source == "history-worker") != (calls == 1) {
				t.Fatalf("err=%v private=%t saved=%v workers=%d", err, resp.PermissionContext, store.remembered, calls)
			}
			if !strings.Contains(strings.Join(client.requests, " "), errPrivatePermissions.Error()) {
				t.Fatal("expected the model to receive the destination refusal")
			}
		})
	}
}

func TestLeadPermissionDestinationPolicy(t *testing.T) {
	r := leadRun{permissionsUsed: true}
	store := &fakeLeadStore{}
	memories := leadMemorySource{run: &r, store: store, ctx: t.Context()}
	memories.search([]ax.Value{"private answer"}, nil)
	if len(store.queries) != 0 {
		t.Fatal("private answer reached memory search")
	}
	for _, tool := range []string{toolRemember, toolFollowUp, "create_document", "edit_document", "mcp_export", "unknown"} {
		if r.checkPermissionDestination(tool, nil) == nil {
			t.Errorf("allowed %s", tool)
		}
	}
	for _, test := range []struct {
		mode      string
		questions []string
		allowed   bool
	}{
		{"investigate", []string{"check gj_access_history"}, true},
		{"", nil, false},
		{"propose", []string{"check gj_access_history"}, false},
		{"", []string{"check gj_access_history", "share my history"}, false},
		{"", []string{"update a record"}, false},
	} {
		if ok := r.checkPermissionDestination(toolAskGraphJin, map[string]ax.Value{"questions": test.questions, "mode": test.mode}) == nil; ok != test.allowed {
			t.Errorf("unexpected result for %+v", test)
		}
	}
}

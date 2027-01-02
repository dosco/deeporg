package serv

import (
	"context"
	"strings"
	"sync"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestLeadRetainsOnlyAddressedReader(t *testing.T) {
	s := newSQLiteThreadService(t)
	cfg := agentConfigFromService(s.conf())
	cfg.ReadOnly = false
	model := &leadModelClient{responses: []ax.Value{
		leadCode(`const results = await ask_graphjin({questions:["Which roast batch?","Which ledger entry?"],keep_open:true});console.log(JSON.stringify(results))`),
		leadCode(`const follow = await ask_graphjin({questions:["What does that weigh?"], reply_to:results[0].reply_to}); console.log(JSON.stringify(follow))`),
		leadCode(`final("report the verified weight")`), leadAnswers("7,000 grams"),
	}}
	var readers []*statelessWorker
	// Allocate a different reader per initial question. Verify by its
	// observed calls, independently of goroutine start order.
	var mu sync.Mutex
	r := leadRunner{service: s, conf: cfg, worker: new(statelessWorker),
		opts: []gjagent.Option{gjagent.WithClientFactory(func(gjagent.Config) (ax.AIClient, error) { return model, nil })},
		readOnlyWorker: func() (graphjinAgentRunner, error) {
			w := &statelessWorker{answers: map[string]string{"Which roast batch?": "Batch 1", "Which ledger entry?": "Entry 2"}}
			mu.Lock()
			readers = append(readers, w)
			mu.Unlock()
			return w, nil
		}}
	out, err := r.Run(threadUserCtx("user_1"), gjagent.Request{Instruction: "Check the current batch and ledger entry. How much does the batch weigh?"})
	if err != nil || out.Status != gjagent.StatusAnswered || len(readers) != 2 {
		t.Fatalf("readers %d reply %s %v %v", len(readers), out.Status, out.Errors, err)
	}
	var found bool
	for _, w := range readers {
		if len(w.requests) == 1 && w.requests[0].Instruction == "Which ledger entry?" {
			continue
		}
		if len(w.requests) != 2 || w.requests[0].Instruction != "Which roast batch?" {
			t.Fatalf("wrong reader %+v", w.requests)
		}
		next := w.requests[1]
		prior := mapFromAny(next.Context["prior_exchange"])
		if prior["question"] != w.requests[0].Instruction || prior["answer"] != "Batch 1" || len(next.History) != 0 || strings.Contains(mustMarshalString(next), "Entry 2") {
			t.Fatalf("wrong context %+v", next)
		}
		found = true
	}
	if !found || !strings.Contains(mustMarshalString(out.Data), `"in_reply_to":1`) {
		t.Fatal(out.Data)
	}
}

func TestTurnWorkersCloseAndReauthorize(t *testing.T) {
	ctx := approvalUserCtx("alice")
	d := gjagent.DelegateRequest{Index: 1, ReadOnly: true, KeepOpen: true}
	next := gjagent.DelegateRequest{Index: 2, ReadOnly: true, ReplyTo: &gjagent.DelegateReply{Index: 1}}
	worker := new(statelessWorker)
	for _, test := range []string{"answer", "clarification", "oneoff", "write", "history", "approval", "blocked", "failure", "account", "namespace", "revoked", "proposal", "wrong_index", "new_turn"} {
		t.Run(test, func(t *testing.T) {
			var workers turnWorkers
			original, follow, caller, ns := d, next, ctx, "org"
			resp := gjagent.Response{Status: gjagent.StatusAnswered}
			switch test {
			case "oneoff":
				original.KeepOpen = false
			case "write":
				original.ReadOnly = false
			case "clarification":
				resp.Status = gjagent.StatusNeedsClarification
			case "history":
				resp.PermissionContext = true
			case "approval":
				resp.Approval = &gjagent.Approval{}
			case "blocked":
				resp.Status = gjagent.StatusBlocked
			case "failure":
				resp.Errors = []gjagent.ErrorInfo{{Message: "failed"}}
			case "account":
				caller = metricMember("alice", "another")
			case "namespace":
				ns = "other"
			case "revoked":
				caller = core.WithRequestAccess(ctx, core.RequestAccess{Version: "initial", Current: func(context.Context, string) bool { return false }})
			case "proposal":
				follow.Proposal = true
			case "wrong_index":
				follow.ReplyTo = &gjagent.DelegateReply{Index: 2}
			}
			workers.retain(ctx, "org", original, worker, resp)
			registry := &workers
			if test == "new_turn" {
				registry = new(turnWorkers)
			}
			got, err := registry.resume(caller, ns, follow)
			if test == "answer" || test == "clarification" {
				if err != nil || got != worker {
					t.Fatal(err)
				}
				if _, err = registry.resume(caller, ns, follow); err == nil {
					t.Fatal("reopened a consumed reader")
				}
			} else if err == nil || got != nil {
				t.Fatal("resumed ineligible worker")
			}
		})
	}
}

func TestSpecialistPermissionPanelFollowUp(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	panel := &permissionPanelTools{permissionsAgent: permissionsAgent{s: f.service}}
	model := &leadModelClient{responses: []ax.Value{
		leadCode(`const initial = await inspect_permissions({input:'{"kind":"row","source":"ops","table":"ticket","record":"42","action":"update"}', keep_open:true}); console.log(initial.result)`),
		leadCode(`console.log(await inspect_permissions({input:'{"action":"delete"}', reply_to:initial.reply_to}))`),
		leadCode(`final("Summarize the two checks")`), leadAnswers("Checked editing and deleting ticket 42."),
	}}
	cfg := agentConfigFromService(f.service.conf())
	cfg.ReadOnly = false
	lead, err := gjagent.NewPermissionsLead(cfg, panel, gjagent.WithClientFactory(func(gjagent.Config) (ax.AIClient, error) { return model, nil }))
	if err != nil {
		t.Fatal(err)
	}
	result, err := lead.Run(withAgentCaller(f.scope(t.Context(), f.ops)), gjagent.Request{Instruction: "Can I edit ticket 42 in ops? Can I delete it too?"})
	if err != nil || result.Status != gjagent.StatusAnswered || !result.PermissionContext || result.Approval != nil || len(panel.checks) != 2 {
		t.Fatalf("result %s errors %v checks %+v err %v", result.Status, result.Errors, panel.checks, err)
	}
	for i, action := range []string{"update", "delete"} {
		c := panel.checks[i]
		if c.Kind != "row" || c.Source != "ops" || c.Table != "tickets" || c.Record != "42" || c.Action != action {
			t.Fatal(panel.checks)
		}
	}
}

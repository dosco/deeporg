package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

// leadModelClient replays the lead model's responses and records each request.
type leadModelClient struct {
	mu        sync.Mutex
	responses []ax.Value
	requests  []string
}

func (c *leadModelClient) Chat(_ context.Context, req map[string]ax.Value, _ map[string]ax.Value) (ax.Value, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, _ := json.Marshal(req)
	c.requests = append(c.requests, string(raw))
	for len(c.responses) != 0 {
		steps, ok := c.responses[0].(leadSteps)
		if !ok {
			break
		}
		c.responses = append(append([]ax.Value(nil), steps...), c.responses[1:]...)
	}
	if len(c.responses) == 0 {
		return nil, errors.New("lead model script exhausted")
	}
	out := c.responses[0]
	c.responses = c.responses[1:]
	return out, nil
}

// leadSteps is several scripted lead-model responses written as one entry.
type leadSteps []ax.Value

func leadCode(code string) ax.Value {
	content, _ := json.Marshal(map[string]string{"javascriptCode": code})
	return ax.Object("results", ax.Array(ax.Object("content", string(content), "function_calls", ax.Array())),
		"model_usage", ax.Object("tokens", ax.Object("promptTokens", 100, "completionTokens", 10)))
}

func (c *leadModelClient) Embed(context.Context, map[string]ax.Value, map[string]ax.Value) (ax.Value, error) {
	return nil, nil
}

func (c *leadModelClient) Stream(context.Context, map[string]ax.Value, map[string]ax.Value) ([]ax.Value, error) {
	return nil, nil
}

// leadAsks scripts a conversation turn that asks the data agent questions: the
// lead asks and logs, then finishes. A turn with nothing attached has no first
// stage of its own, so no step is scripted for one.
func leadAsks(questions ...string) ax.Value {
	raw, _ := json.Marshal(questions)
	return leadSteps{
		leadCode(`const results = await ask_graphjin({ questions: ` + string(raw) + ` }); console.log(JSON.stringify(results))`),
		leadCode(`final("delegated")`),
	}
}

func leadAnswers(answer string) ax.Value {
	content, _ := json.Marshal(map[string]string{"status": "answered", "answer": answer})
	return ax.Object("results", ax.Array(ax.Object("content", string(content), "function_calls", ax.Array())),
		"model_usage", ax.Object("tokens", ax.Object("promptTokens", 100, "completionTokens", 10)))
}

// statelessWorker answers each question and records the requests it saw.
type statelessWorker struct {
	mu       sync.Mutex
	requests []gjagent.Request
	answers  map[string]string
}

func (w *statelessWorker) Run(_ context.Context, req gjagent.Request) (gjagent.Response, error) {
	w.mu.Lock()
	w.requests = append(w.requests, req)
	w.mu.Unlock()
	if req.Observer != nil {
		req.Observer(gjagent.ActionEvent{Index: 1, Source: "model", Tool: "execute_graphql", Status: "ok"})
	}
	time.Sleep(20 * time.Millisecond)
	return gjagent.Response{Status: "answered", Answer: w.answers[req.Instruction]}, nil
}

// A thread turn runs the lead: the conversation reaches the lead's model,
// each worker gets only its own question, and every delegated step lands in
// the run's event log in order.
func TestThreadTurnRunsTheLeadOverStatelessWorkers(t *testing.T) {
	svc := newSQLiteThreadService(t)
	hs := &HttpService{}
	hs.Store(svc)
	worker := &statelessWorker{answers: map[string]string{
		"How many open tickets are there?":         "2 open tickets",
		"How many roast batches ran this week?":    "5 batches",
		"Which of Harbor Cafe's tickets are open?": "Ticket 7 is open",
	}}
	prev := newGraphJinAgentRunner
	newGraphJinAgentRunner = func(*graphjinService, gjagent.Config, ...gjagent.Option) (graphjinAgentRunner, error) {
		return worker, nil
	}
	t.Cleanup(func() { newGraphJinAgentRunner = prev })
	model := &leadModelClient{responses: []ax.Value{
		leadAsks("How many open tickets are there?", "How many roast batches ran this week?"),
		leadAnswers("There are 2 open tickets and 5 roast batches this week."),
		leadAsks("Which of Harbor Cafe's tickets are open?"),
		leadAnswers("Ticket 7 is open, worth $1,250."),
	}}
	svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }

	ctx := threadUserCtx("user_1")
	thread, err := svc.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	threadID := thread["id"].(string)

	rec := postThreadTurn(t, hs, ctx, `{"instruction":"Tickets and batches?","thread_id":"`+threadID+`"}`, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("first turn = %d: %s", rec.Code, rec.Body.String())
	}
	var first threadAgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Answer != "There are 2 open tickets and 5 roast batches this week." {
		t.Fatalf("first answer = %+v", first.Response)
	}

	rec = postThreadTurn(t, hs, ctx, `{"instruction":"Which of Harbor Cafe's are open?","thread_id":"`+threadID+`"}`, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("second turn = %d: %s", rec.Code, rec.Body.String())
	}
	var second threadAgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	// The follow-up's lead call saw the first turn; no worker ever did.
	// Each lead turn is four model calls; the follow-up starts at the fifth.
	if !strings.Contains(model.requests[4], "2 open tickets and 5 roast batches") {
		t.Fatal("the lead's follow-up call is missing the thread history")
	}
	if len(worker.requests) != 3 {
		t.Fatalf("worker ran %d questions, want 3", len(worker.requests))
	}
	for _, req := range worker.requests {
		if len(req.History) != 0 || len(req.Memories) != 0 || req.Profile != nil {
			t.Fatalf("worker request carries conversation state: %+v", req)
		}
		if req.Capabilities == nil {
			t.Fatal("worker request lost the caller's capabilities")
		}
	}

	// The run row counts every model call the turn made. This worker reports
	// none, so the count is the lead's three: ask, finish, reply.
	runs, err := newThreadControlPlane(svc).queryRows(ctx, core.ManagedQueryRoot{
		Table: threadRunsRootTable, Where: map[string]any{"id": map[string]any{"eq": first.RunID}},
	}, svc.threadSourceCheck(ctx))
	if err != nil || len(runs) != 1 || runs[0]["llm_calls"].(int64) != 3 {
		t.Fatalf("gj_thread_run for the first turn = %+v err=%v, want the lead's 3 llm_calls", runs, err)
	}
	if runs[0]["unverified_figures"] != nil {
		t.Fatalf("first turn's figures all came from the worker, got unverified %v", runs[0]["unverified_figures"])
	}
	// A figure no worker returned is recorded on the run; the answer is kept.
	if second.Answer != "Ticket 7 is open, worth $1,250." {
		t.Fatalf("second answer = %q, the figure check must not change it", second.Answer)
	}
	runs, err = newThreadControlPlane(svc).queryRows(ctx, core.ManagedQueryRoot{
		Table: threadRunsRootTable, Where: map[string]any{"id": map[string]any{"eq": second.RunID}},
	}, svc.threadSourceCheck(ctx))
	if err != nil || len(runs) != 1 || fmt.Sprint(runs[0]["unverified_figures"]) != "[$1,250]" {
		t.Fatalf("gj_thread_run for the second turn = %+v err=%v, want unverified_figures [$1,250]", runs, err)
	}

	// Both questions' steps are in the run log, tagged, with unique ordered seq.
	events, err := svc.runEventsAfter(ctx, first.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var lastSeq int64
	delegates := map[float64]int{}
	for _, e := range events {
		if e.Seq <= lastSeq {
			t.Fatalf("run event seq %d after %d", e.Seq, lastSeq)
		}
		lastSeq = e.Seq
		if e.Kind != "action" {
			continue
		}
		var payload map[string]any
		_ = json.Unmarshal(e.Payload, &payload)
		d, _ := payload["delegate"].(float64)
		if d == 0 {
			t.Fatalf("action event without a delegate: %s", e.Payload)
		}
		delegates[d]++
	}
	// Each question: lead start, worker step, lead finish.
	if len(delegates) != 2 || delegates[1] != 3 || delegates[2] != 3 {
		t.Fatalf("action events per question = %v", delegates)
	}
}

// REST and MCP use the lead when enabled. Its workers never see the
// conversation.
func TestAgentRequestsRunTheLead(t *testing.T) {
	worker := &statelessWorker{answers: map[string]string{
		"How many orders does Harbor Cafe have?": "Harbor Cafe has 3 orders",
		"How many customers are there?":          "There are 4 customers",
		"how many customers?":                    "There are 4 customers",
	}}
	prev := newGraphJinAgentRunner
	newGraphJinAgentRunner = func(*graphjinService, gjagent.Config, ...gjagent.Option) (graphjinAgentRunner, error) {
		return worker, nil
	}
	t.Cleanup(func() { newGraphJinAgentRunner = prev })
	post := func(hs *HttpService, body string, want int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		hs.Agent(nil).ServeHTTP(rec, signedInAgentRequest(httptest.NewRequest(http.MethodPost, routeAgent, strings.NewReader(body))))
		if rec.Code != want {
			t.Fatalf("status = %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	model := &leadModelClient{responses: []ax.Value{
		leadAsks("How many customers are there?"),
		leadAnswers("There are 4 customers."),
		leadAsks("How many orders does Harbor Cafe have?"),
		leadAnswers("Harbor Cafe has 3 orders."),
		leadAsks("How many customers are there?"),
		leadAnswers("There are 4 customers."),
	}}
	on := newAgentHTTPTestService(&Config{Serv: Serv{Agent: AgentConfig{}}})
	on.Load().(*graphjinService).agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }

	plain := post(on, `{"instruction":"how many customers?"}`, http.StatusOK)
	if plain["answer"] != "There are 4 customers." || len(model.requests) == 0 {
		t.Fatalf("plain question = %v, want the lead's answer", plain)
	}
	if worker.requests[0].Instruction != "How many customers are there?" {
		t.Fatalf("worker got %q, want the lead's question", worker.requests[0].Instruction)
	}

	followUp := post(on, `{"instruction":"how many orders do they have?","history":[{"role":"user","content":"Tell me about Harbor Cafe"},{"role":"assistant","content":"Harbor Cafe is a customer since 2024."}]}`, http.StatusOK)
	if followUp["answer"] != "Harbor Cafe has 3 orders." {
		t.Fatalf("follow-up = %v, want the lead's answer", followUp)
	}
	if !strings.Contains(strings.Join(model.requests, "\n"), "Harbor Cafe is a customer since 2024") {
		t.Fatal("the caller's history never reached the lead")
	}
	last := worker.requests[len(worker.requests)-1]
	if last.Instruction != "How many orders does Harbor Cafe have?" || len(last.History) != 0 {
		t.Fatalf("worker request = %+v, want the lead's self-contained question and no history", last)
	}

	ms := &mcpServer{service: on.Load().(*graphjinService)}
	res, err := ms.handleAskGraphJinAgent(signedInAgentContext(), newToolRequest(map[string]any{
		"instruction": "how many customers?",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var mcpResp gjagent.Response
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &mcpResp); err != nil || mcpResp.Answer != "There are 4 customers." {
		t.Fatalf("MCP lead response = %+v, %v", mcpResp, err)
	}
	if last := worker.requests[len(worker.requests)-1]; last.Instruction != "How many customers are there?" {
		t.Fatalf("MCP worker request = %+v, want the lead's question", last)
	}

}

// A routine's lead sends its data agents questions with nothing from the
// conversation, but what the server itself handed the turn goes with them: the
// catalog detail of the tables the watch reads and the rows it fired on.
func TestLeadWorkersStartWithWhatTheServerHandedTheTurn(t *testing.T) {
	svc := newSQLiteThreadService(t)
	worker := &statelessWorker{answers: map[string]string{"Is support ticket 1 open?": "Ticket 1 is open"}}
	model := &leadModelClient{responses: []ax.Value{
		leadAsks("Is support ticket 1 open?"),
		leadAnswers("Ticket 1 is open."),
	}}
	svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	conf := agentConfigFromService(svc.conf())

	lead, err := newGraphJinLeadRunner(svc, conf, worker)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]any{"support_tickets": []any{map[string]any{"id": 1, "subject": "DUPLICATE: x"}}}
	op := gjagent.DefaultOperatingContext(time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC))
	op.Reporting.Zone = "Asia/Tokyo"
	op.Personal = map[string]string{"zone": "America/Los_Angeles"}
	op.Revisions = map[string]int64{"installation": 7, "personal": 2, "organization": 4}
	op.Organization = &gjagent.OrganizationProfile{Summary: map[string]string{"name": "Hilltop"}, Sections: map[string][]gjagent.OrganizationEntry{"teams": {{Name: "Studio", Description: "Design"}}}}
	resp, err := lead.Run(threadUserCtx("user_1"), gjagent.Request{
		Operating:          op,
		Instruction:        "A support ticket this watch follows just changed.",
		History:            []gjagent.Turn{{Role: "user", Content: "Watch \"tickets\" fired."}},
		PrefetchCatalogIDs: []string{"table:app:main.support_tickets"},
		ObservedRows:       rows,
	})
	if err != nil || resp.Status != gjagent.StatusAnswered {
		t.Fatalf("lead turn = %+v, %v", resp, err)
	}
	if len(worker.requests) != 1 {
		t.Fatalf("worker requests = %d", len(worker.requests))
	}
	got := worker.requests[0]
	if got.Operating == nil || !got.Operating.AsOf.Equal(op.AsOf) || got.Operating.Reporting.Zone != "Asia/Tokyo" ||
		got.Operating.Personal != nil || got.Operating.Revisions["personal"] != 0 || got.Operating.Revisions["installation"] != 7 ||
		got.Operating.Revisions["organization"] != 4 || got.Operating.Organization == nil || got.Operating.Organization.Summary["name"] != "Hilltop" || len(got.Operating.Organization.Sections["teams"]) != 1 {
		t.Fatalf("worker snapshot: %+v", got.Operating)
	}
	if len(got.PrefetchCatalogIDs) != 1 || got.PrefetchCatalogIDs[0] != "table:app:main.support_tickets" || got.ObservedRows == nil {
		t.Fatalf("worker evidence: prefetch %v rows %v", got.PrefetchCatalogIDs, got.ObservedRows)
	}
	if got.Instruction != "Is support ticket 1 open?" || len(got.History) != 0 || got.Profile != nil {
		t.Fatalf("worker request = %+v, want only the lead's question", got)
	}
}

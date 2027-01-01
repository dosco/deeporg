package serv

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func selectionDoc(t *testing.T, f *shareFixture) gjagent.DocumentRef {
	t.Helper()
	p := gjagent.DocumentPatch{Title: "Staffing", Put: []gjagent.DocumentBlock{
		{ID: "brief", Kind: "markdown", Title: "Packing", Text: "📦 Verify seals. Check labels. Verify seals."},
		{ID: "plan", Kind: "spreadsheet", Title: "Morning", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"A1": 8.0, "A2": 6.0, "A3": "=A1*A2", "Z99": "unrelated-input"}}},
		{ID: "other", Kind: "markdown", Title: "Other", Text: "Do not attach this unrelated block."},
	}}
	v, err := f.svc.documentCommand(f.scoped(t, f.manager), "", documentCommand{Action: "create", Patch: &p})
	if err != nil {
		t.Fatal(err)
	}
	return v.(documentView).Document.DocumentRef
}

func TestDocumentChatSelection(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	ref := selectionDoc(t, f)
	a := docShare(t, f, ref, docViewer, "")
	grant := a.Recipients[0].Grant
	thread, err := s.createThread(reader, threadSpec{Title: "My questions"})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Block: "plan", Cell: "A3"}, Grant: grant}
	for _, bad := range []gjagent.DocumentSelection{
		{DocumentRef: ref, Block: "brief", Start: 4, End: 55},
		{DocumentRef: ref, Block: "brief", Cell: "A1"},
		{DocumentRef: ref, Block: "plan", Cell: "A101"},
		{DocumentRef: ref, Block: "plan", Start: 0, End: 1},
		{DocumentRef: ref, Block: "plan", Cell: "A2", Edit: true},
		{DocumentRef: ref, Block: "other", Start: 3},
		{DocumentRef: ref, Block: "missing"},
	} {
		_, err := s.prepareThreadRunWith(reader, id, &gjagent.Request{Instruction: "What?"}, threadRunOptions{Interactive: true, Document: &documentChatRequest{DocumentSelection: bad, Grant: grant}})
		if err == nil {
			t.Fatal("accepted", bad)
		}
	}
	req := gjagent.Request{Instruction: "How is this computed?"}
	run, err := s.prepareThreadRunWith(reader, id, &req, threadRunOptions{Interactive: true, Document: &p})
	if err != nil {
		t.Fatal(err)
	}
	const answer = "48 from 8 times 6"
	mock := runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
		if req.OnAnswer != nil || req.DocumentSelection == nil || req.DocumentSelection.Binding == "" {
			t.Fatal("streamed or unbound selection")
		}
		data := jsonText(req.Context)
		if !strings.Contains(data, `"value":48`) || !strings.Contains(data, `"A2":6`) || !strings.Contains(data, "=A1*A2") || strings.Contains(data, "unrelated") || strings.Contains(data, grant) {
			t.Fatal(data)
		}
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer}, nil
	})
	resp, err := run.execute(reader, mock, req, func(_ context.Context, r gjagent.Response, e error) (gjagent.Response, error) { return r, e }, func(_ int64, k string, _ any) {
		if k != "result" && k != "complete" {
			t.Fatal(k)
		}
	})
	if err != nil || resp.DocumentSelection == nil || resp.Answer != answer {
		t.Fatal(resp, err)
	}
	rows, err := s.internalStoreRows(reader, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("run_id", run.runID), gql.Eq("role", "assistant")))
	if err != nil || len(rows) != 1 || rows[0]["content"] != documentChatPlaceholder {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if s.documentMessageRow(reader, row)["content"] != answer || s.documentMessageRow(owner, row)["content"] == answer {
		t.Fatal("wrong audience")
	}
	events, err := s.runEventsAfter(reader, run.runID, 0)
	if err != nil || strings.Contains(jsonText(events), answer) {
		t.Fatal("unguarded replay")
	}
	bound := run.inputs
	history, _ := s.threadHistoryBefore(reader, &bound, id, 8, threadHistoryOptions{document: &p})
	if len(history) != 2 || history[1].Content != answer {
		t.Fatal("missing follow-up", history)
	}
	plain, _ := s.threadHistoryBefore(reader, &bound, id, 8, threadHistoryOptions{})
	if strings.Contains(jsonText(plain), answer) {
		t.Fatal("ordinary history carried document answer")
	}
	text := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Block: "brief", Start: 2, End: 15}, Grant: grant}
	if err := s.bindDocumentChat(reader, run.thread, &gjagent.Request{}, &text); err != nil {
		t.Fatal(err)
	}
	var selected gjagent.Request
	if err := s.attachDocumentChat(reader, &selected, &text); err != nil || !strings.Contains(jsonText(selected.Context), "Verify seals.") || strings.Contains(jsonText(selected.Context), "Check labels") {
		t.Fatal(selected.Context, err)
	}
	if _, err = s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: grant}}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if i > 0 {
			docShare(t, f, ref, docEditor, "")
		}
		if _, err := s.chatDocument(reader, "", &p); err == nil || strings.Contains(jsonText(s.documentMessageRow(reader, row)), answer) {
			t.Fatal("retired grant")
		}
	}
}

// Ask the identical question in two private chats about the same revision.
// The owner is a positive control for the restricted value. Check the actual
// model context as well as the answer, since a model can omit supplied data.
func TestLiveDocumentMixedPermissions(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	f := mixedAccessFixture(t)
	s := f.svc
	s.setMetadataDB("")
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	v, err := s.documentCommand(owner, "", documentCommand{Action: "create",
		Patch: &gjagent.DocumentPatch{Title: "Shipping", Put: []gjagent.DocumentBlock{
			{ID: "total", Kind: "metric", Title: "Order count", Source: "all", Field: "count_id"},
			{ID: "detail", Kind: "table", Title: "Order status", Source: "states", Fields: []string{"status"}},
		}}, Definitions: []gjagent.DocumentDefinition{
			{ID: "all", Query: "query { orders { count_id } }"},
			{ID: "states", Query: "query { orders(order_by:{id:asc},limit:10) { status } }"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	ref := v.(documentView).Document.DocumentRef
	docShare(t, f, ref, docViewer, "")
	cfg := readOnlyAgentConfig(gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120})
	t.Log("provider", cfg.Provider, "model", cfg.Model)
	for _, person := range []struct {
		ctx          context.Context
		maySeeStatus bool
	}{{owner, true}, {reader, false}} {
		ctx := person.ctx
		thread, err := s.createThread(ctx, threadSpec{Title: "Shipping check"})
		if err != nil {
			t.Fatal(err)
		}
		opened, err := s.loadDocument(ctx, "", ref)
		if err != nil {
			t.Fatal(err)
		}
		sel := &documentChatRequest{Grant: opened.Access.Grant, DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Whole: true}}
		req := gjagent.Request{Instruction: "Using just this document, give the order count as a number and the exact status of the order. Say unavailable for a missing value.", Capabilities: s.agentCapabilityProfile(ctx)}
		run, err := s.prepareThreadRunWith(ctx, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true, Document: sel})
		if err != nil {
			t.Fatal(err)
		}
		lead, err := s.agentRunnerBeforeBudget(cfg)
		if err != nil {
			t.Fatal(err)
		}
		checked := false
		runner := runnerFunc(func(ctx context.Context, in gjagent.Request) (gjagent.Response, error) {
			checked = true
			payload := jsonText(in.Context)
			if !strings.Contains(payload, `"count_id":1`) || strings.Contains(payload, "confidential-discount") != person.maySeeStatus {
				return gjagent.Response{}, errDocumentAccess
			}
			return lead.Run(ctx, in)
		})
		resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
		answer := strings.ToLower(resp.Answer)
		t.Log(opened.Access.Role, answer)
		if err != nil || !checked || resp.Status != gjagent.StatusAnswered || resp.DocumentSelection == nil ||
			!regexp.MustCompile(`\b1\b`).MatchString(answer) || strings.Contains(answer, "confidential-discount") != person.maySeeStatus ||
			!person.maySeeStatus && !strings.Contains(answer, "unavailable") {
			t.Fatal("unexpected document answer", resp.Status, err)
		}
	}
}

func TestLiveDocumentConversation(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		t.Run(author, func(t *testing.T) {
			f := newShareFixture(t)
			s := f.svc
			s.setMetadataDB("")
			ctx := f.scoped(t, f.manager)
			ref := selectionDoc(t, f)
			cfg := gjagent.Config{DocumentAuthor: author, Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, Selection: liveDocumentSelection(os.Getenv("GJ_AGENT_SELECTION_DOCUMENTS") == "true")}
			turn := func(p gjagent.DocumentSelection, question string) gjagent.Response {
				t.Helper()
				req := gjagent.Request{Instruction: question, Capabilities: s.agentCapabilityProfile(ctx)}
				run, err := s.prepareThreadRunWith(ctx, f.tid, &req, threadRunOptions{Interactive: true, Document: &documentChatRequest{DocumentSelection: p}})
				if err != nil {
					t.Fatal(err)
				}
				conf := cfg
				if !p.Edit {
					conf = readOnlyAgentConfig(conf)
				}
				runner, err := s.agentRunnerBeforeBudget(conf)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
				t.Log(question, resp.Answer, err)
				if err != nil || resp.DocumentSelection == nil || resp.Approval != nil || resp.Status != gjagent.StatusAnswered || p.Edit != (resp.Document != nil) {
					t.Fatal(resp.Status, err)
				}
				return resp
			}
			p := gjagent.DocumentSelection{DocumentRef: ref, Block: "plan", Cell: "A3"}
			if r := turn(p, "What is the value here? Explain the formula and give both inputs."); !regexp.MustCompile(`\b48\b`).MatchString(r.Answer) || !strings.Contains(r.Answer, "8") || !strings.Contains(r.Answer, "6") {
				t.Fatal(r.Answer)
			}
			if r := turn(p, "What would that become if we doubled the second input? Keep this hypothetical."); !regexp.MustCompile(`\b96\b`).MatchString(r.Answer) {
				t.Fatal(r.Answer)
			}
			p = gjagent.DocumentSelection{DocumentRef: ref, Block: "brief"}
			if r := turn(p, "Which two things should we verify or check here?"); !strings.Contains(strings.ToLower(r.Answer), "seals") || !strings.Contains(strings.ToLower(r.Answer), "labels") {
				t.Fatal(r.Answer)
			}
			p.Start, p.End, p.Edit = 30, 43, true
			saved := turn(p, `Replace just this occurrence with "Notify dispatch."`)
			if saved.Document.Revision != 2 {
				t.Fatal("unexpected save")
			}
			p = gjagent.DocumentSelection{DocumentRef: *saved.Document, Block: "plan", Cell: "A3", Edit: true}
			changed := turn(p, "Change this formula to =(A1-1)*A2 and format it as an integer.")
			v, err := s.loadDocument(ctx, "", *changed.Document)
			if err != nil || v.Head != 3 || v.Document.Blocks[0].Text != "📦 Verify seals. Check labels. Notify dispatch." || v.Document.Blocks[1].Sheet.Formats["A3"] != "integer" || v.Document.Blocks[1].Sheet.Cells["A3"] != "=(A1-1)*A2" {
				t.Fatal(v.Document, err)
			}
		})
	}
}

func TestDocumentConversationHTTP(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	if _, err := s.dbs()["app"].ExecContext(ctx, "INSERT INTO orders(id,status,updated_at) VALUES(1,'open','2026-05-01'),(2,'closed','2026-05-03'),(3,'open','2026-05-03')"); err != nil {
		t.Fatal(err)
	}
	v, err := s.documentCommand(ctx, "", filteredOrders())
	if err != nil {
		t.Fatal(err)
	}
	ref := v.(documentView).Document.DocumentRef
	hs := &HttpService{}
	hs.Store(s)
	h := hs.Agent(nil)
	withScriptedAgentRunner(t, &scriptedAgentRunner{})
	n := 0
	newGraphJinLeadRunner = func(_ *graphjinService, conf gjagent.Config, _ graphjinAgentRunner) (graphjinAgentRunner, error) {
		return runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
			n++
			payload := jsonText(req.Context)
			if !conf.ReadOnly || req.DocumentSelection == nil || req.OnAnswer != nil || !strings.Contains(payload, `"count_id":1`) || !strings.Contains(payload, `"filter_status":"closed"`) || strings.Contains(payload, "query Count") || strings.Contains(payload, "forged") {
				t.Error(conf.ReadOnly, payload)
			}
			if n >= 2 && !strings.Contains(jsonText(req.History), "One closed order") {
				t.Error("missing prior answer")
			}
			if req.Observer != nil {
				req.Observer(gjagent.ActionEvent{Tool: "query_catalog", Question: "protected intermediate result"})
			}
			return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "One closed order"}, nil
		}), nil
	}
	ask := func(selection any) threadAgentResponse {
		t.Helper()
		w := shareRequest(h, f.manager, routeAgent, jsonText(map[string]any{"thread_id": f.tid, "instruction": "What is the count?", "document_selection": selection}))
		var answer threadAgentResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.DocumentSelection == nil || answer.Answer != "One closed order" {
			t.Fatalf("status %d %.400s", w.Code, w.Body.String())
		}
		return answer
	}
	first := ask(map[string]any{"id": ref.ID, "revision": ref.Revision, "block": "matching", "inputs": map[string]any{"filter_status": "closed"}, "rows": "forged"})
	// Use the durable chat path for the follow-up. The requester receives
	// the answer, while replay must never contain the protected result.
	s.dispatch = &taskDispatch{}
	second := ask(first.DocumentSelection)
	if !strings.HasPrefix(second.RunID, chatRunPrefix) {
		t.Fatal("follow-up did not use the journal")
	}
	events, err := s.runEventsAfter(ctx, second.RunID, 0)
	if err != nil || len(events) != 2 || !strings.Contains(jsonText(events), documentChatPlaceholder) || strings.Contains(jsonText(events), second.Answer) {
		t.Fatal("unsafe journal replay", events, err)
	}
	changed := *first.DocumentSelection
	changed.Inputs = map[string]any{"filter_status": "open"}
	if _, err := s.chatDocument(ctx, "", &documentChatRequest{DocumentSelection: changed}); err == nil {
		t.Fatal("binding reused with different inputs")
	}
	// The console requests SSE even though protected turns only deliver
	// the final answer. Tool progress and answer deltas must stay private.
	stream := postThreadTurn(t, hs, f.manager, jsonText(map[string]any{
		"thread_id": f.tid, "instruction": "And now?", "document_selection": second.DocumentSelection,
	}), true)
	body := stream.Body.String()
	if n != 3 || stream.Code != 200 || !strings.Contains(stream.Header().Get("Cache-Control"), "no-store") ||
		strings.Count(body, "event: result") != 1 || !strings.Contains(body, "event: complete") ||
		!strings.Contains(body, "document_selection") || !strings.Contains(body, second.Answer) ||
		strings.Contains(body, "event: action") || strings.Contains(body, "event: delta") || strings.Contains(body, "protected intermediate result") {
		t.Fatalf("unexpected selected turn (%d): %.600s", stream.Code, body)
	}
	w := shareRequest(f.private, f.manager, routeGraphQL, jsonText(map[string]any{"query": `query ($id: String!) { gj_thread_message(where:{thread_id:{eq:$id}},order_by:{seq:desc},limit:10) { content response } }`, "variables": map[string]any{"id": f.tid}}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "One closed order") || !strings.Contains(w.Body.String(), "document_selection") {
		t.Fatalf("messages: %.400s", w.Body.String())
	}
	for _, input := range []map[string]any{
		{"instruction": "Why?"},
		{"thread_id": f.tid, "context": map[string]any{"other": "test"}, "instruction": "Why?"},
		{"thread_id": f.tid, "bot_id": "b", "instruction": "Why?"},
	} {
		input["document_selection"] = first.DocumentSelection
		if bad := shareRequest(h, f.manager, routeAgent, jsonText(input)); bad.Code != 400 {
			t.Fatal("unscoped attachment", bad.Code)
		}
	}
}

func TestDocumentChatRevocationDuringAnswer(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	ref := selectionDoc(t, f)
	a := docShare(t, f, ref, docViewer, "")
	thread, err := s.createThread(reader, threadSpec{Title: "Discussion"})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Explain this."}
	p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Block: "brief"}, Grant: a.Recipients[0].Grant}
	r, err := s.prepareThreadRunWith(reader, stringMapValue(thread, "id"), &req, threadRunOptions{Document: &p, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	runner := runnerFunc(func(_ context.Context, req gjagent.Request) (gjagent.Response, error) {
		called = true
		if _, err := s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: p.Grant}}); err != nil {
			t.Fatal(err)
		}
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "forbidden reply"}, nil
	})
	resp, err := r.execute(reader, runner, req, func(_ context.Context, r gjagent.Response, e error) (gjagent.Response, error) { return r, e }, func(_ int64, _ string, body any) {
		if strings.Contains(jsonText(body), "forbidden") {
			t.Fatal(body)
		}
	})
	if !called || err == nil || strings.Contains(jsonText(resp), "forbidden") {
		t.Fatal(resp, err)
	}
}

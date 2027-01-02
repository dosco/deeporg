package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func askSpecialist(t *testing.T, r *leadRun, mode, question, handle string, keep bool) map[string]any {
	t.Helper()
	args := map[string]ax.Value{"questions": ax.Array(question), "mode": mode, "keep_open": keep}
	if handle != "" {
		args["reply_to"] = handle
	}
	out, err := r.ask(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	return out.([]any)[0].(map[string]any)
}

func TestSpecialistReplyScopedAndOptional(t *testing.T) {
	var calls []DelegateRequest
	r := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		calls = append(calls, d)
		if d.Index == 2 {
			return Response{Status: StatusNeedsClarification, Answer: "Which shift?", Data: map[string]any{"private": "row"}}, nil
		}
		return Response{Status: StatusAnswered, Answer: "Morning"}, nil
	}}}
	if v := askSpecialist(t, r, "", "Which shift?", "", false); v["reply_to"] != nil || calls[0].ReadOnly {
		t.Fatal(v)
	}
	first := askSpecialist(t, r, "", "Which shift?", "", true)
	h := first["reply_to"].(string)
	second := askSpecialist(t, r, "", "Use the first one", h, true)
	next := second["reply_to"].(string)
	if calls[2].ComparisonData != nil || next == h || next == "" || !calls[1].ReadOnly || !calls[2].ReadOnly || *calls[2].ReplyTo != (DelegateReply{Index: 2, Question: "Which shift?", Answer: "Which shift?"}) {
		t.Fatalf("%+v %+v", first, calls)
	}
	if v := askSpecialist(t, r, "", "Which shift?", next, false); v["reply_to"] != nil || calls[3].ReplyTo.Index != 3 || !calls[3].ReadOnly {
		t.Fatalf("stale cache or reply: %+v", calls)
	}
	for _, id := range []string{h, next, "forged"} {
		if _, err := r.ask(t.Context(), map[string]ax.Value{"questions": ax.Array("Again"), "reply_to": id}); !errors.Is(err, errSpecialistReply) {
			t.Fatalf("reused %s: %v", id, err)
		}
	}
	resp := r.finish(Response{Status: StatusAnswered}, nil)
	b, _ := json.Marshal(resp)
	if strings.Contains(string(b), h) || strings.Contains(string(b), next) || !strings.Contains(string(b), `"in_reply_to":2`) {
		t.Fatalf("leaked token or missing provenance: %s", b)
	}
}

func TestSpecialistReplyRoutesParallelResults(t *testing.T) {
	r := &leadRun{lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		if d.ReplyTo != nil {
			return Response{Status: StatusAnswered, Answer: d.ReplyTo.Answer}, nil
		}
		return Response{Status: StatusAnswered, Answer: d.Question}, nil
	}}}
	v, err := r.ask(t.Context(), map[string]ax.Value{"questions": ax.Array("Batches", "Invoices"), "keep_open": true})
	if err != nil {
		t.Fatal(err)
	}
	results := v.([]any)
	for _, i := range []int{1, 0} {
		item := results[i].(map[string]any)
		handle := item["reply_to"].(string)
		if _, err := new(specialistReplies).take(toolAskGraphJin, handle); err == nil {
			t.Fatal("crossed turns")
		}
		if _, err := r.replies.take("inspect_permissions", handle); err == nil {
			t.Fatal("crossed specialists")
		}
		got := askSpecialist(t, r, "", "What was the total?", handle, false)
		if got["answer"] != item["question"] {
			t.Fatal(got)
		}
	}
}

func TestSpecialistReplyConsumptionAndRecovery(t *testing.T) {
	var saved json.RawMessage
	ctx := WithStepJournal(t.Context(), func(ctx context.Context, name string, input any, effect bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
		if name != "specialist_reply" || effect {
			t.Fatal(name)
		}
		if saved == nil {
			var err error
			saved, err = call(ctx)
			if err != nil {
				return nil, err
			}
		}
		return saved, nil
	})
	e := specialistExchange{tool: "inspect_permissions", inspection: `{"kind":"member","person":"private"}`}
	first, err := new(specialistReplies).keep(ctx, e)
	if err != nil || strings.Contains(string(saved), "private") {
		t.Fatal(err)
	}
	var s specialistReplies
	h, err := s.keep(ctx, e)
	if err != nil || h == "" || h != first {
		t.Fatal(h, err)
	}
	var wg sync.WaitGroup
	won := make(chan bool, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := s.take(e.tool, h); err == nil && v == e {
				won <- true
			}
		}()
	}
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("resumed %d times", len(won))
	}
	for i := 1; i < leadMaxQuestions; i++ {
		if _, err := s.keep(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.keep(t.Context(), e); err == nil {
		t.Fatal("exceeded budget")
	}
}

func TestSpecialistReplyCannotWriteOrCrossPrivateScope(t *testing.T) {
	r := &leadRun{lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		return Response{Status: StatusAnswered, Answer: "done"}, nil
	}}}
	h := askSpecialist(t, r, "investigate", "Find rows", "", true)["reply_to"]
	for _, args := range []map[string]ax.Value{
		{"mode": "propose"}, {"mode": "propose_goal"}, {"mode": "plan_goal"}, {"mode": "compare"},
		{"questions": ax.Array("First", "Second")}, {"questions": ax.Array(systemRootAccessHistory)},
		{"keep_open": "yes"}, {"reply_to": 42},
	} {
		if args["questions"] == nil {
			args["questions"] = ax.Array("Follow up")
		}
		if args["reply_to"] == nil {
			args["reply_to"] = h
		}
		if _, err := r.ask(t.Context(), args); err == nil {
			t.Fatal(args)
		}
	}
	r.permissionsUsed = true
	if _, err := r.ask(t.Context(), map[string]ax.Value{"questions": ax.Array("Continue"), "reply_to": h}); err == nil || r.asked != 1 {
		t.Fatal("forwarded private context")
	}
}

type inspectionRecorder struct {
	calls   []string
	revoked bool
}

func (p *inspectionRecorder) PermissionTool(_ context.Context, name string, b json.RawMessage) (any, *PermissionReview, error) {
	p.calls = append(p.calls, name+":"+string(b))
	if p.revoked {
		return nil, nil, errors.New("access removed")
	}
	return map[string]any{"verified": true}, nil, nil
}
func TestSpecialistPermissionInspection(t *testing.T) {
	p := new(inspectionRecorder)
	r := &leadRun{lead: &Lead{Permissions: p}}
	tools := r.permissionTools(t.Context())
	inspect := tools[0]
	v, err := inspect.Handler(map[string]ax.Value{"input": `{"kind":"row","source":"app","table":"batches","record":"8","action":"delete"}`, "keep_open": true})
	if err != nil {
		t.Fatal(err)
	}
	h := v.(map[string]any)["reply_to"]
	for _, tool := range tools[1:] {
		if _, err := tool.Handler(map[string]ax.Value{"reply_to": h, "input": "{}"}); err == nil {
			t.Fatal("forwarded to " + tool.Name)
		}
	}
	v, err = inspect.Handler(map[string]ax.Value{"input": `{"action":"update"}`, "reply_to": h, "keep_open": true})
	if err != nil || len(p.calls) != 2 || !strings.Contains(p.calls[1], `"record":"8"`) || !strings.Contains(p.calls[1], `"action":"update"`) || !r.privatePermissions() {
		t.Fatalf("%v %v", p.calls, err)
	}
	p.revoked = true
	v, err = inspect.Handler(map[string]ax.Value{"input": "{}", "reply_to": v.(map[string]any)["reply_to"], "keep_open": true})
	if err != nil || len(p.calls) != 3 || v.(map[string]any)["error"] != "access removed" || v.(map[string]any)["reply_to"] != nil {
		t.Fatal(v, err)
	}
	if _, err := inspectionReply(`{"kind":"member","person":"A"}`, `{"person":"B"}`); err == nil {
		t.Fatal("swapped person")
	}
	if _, err := inspectionReply(`{"kind":"review"}`, `{"person":"A"}`); err == nil {
		t.Fatal("redirected an account review to an individual")
	}
	if next, err := inspectionReply(`{"kind":"review"}`, `{"after":"page2"}`); err != nil || !strings.Contains(next, `"after":"page2"`) || !strings.Contains(next, `"kind":"review"`) {
		t.Fatal(next, err)
	}
	if r.checkPermissionDestination(toolAskGraphJin, map[string]ax.Value{"questions": ax.Array("Relay that")}) == nil {
		t.Fatal("private inspection escaped")
	}
}

func TestLeadCompareUsesTargetedInvestigation(t *testing.T) {
	r := &leadRun{lead: &Lead{Comparisons: true, delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		if !d.ReadOnly {
			t.Error("writable comparison")
		}
		if !d.Compare {
			return Response{Status: StatusAnswered, Answer: "Preliminary guess", Data: map[string]any{"records": "observed"}}, nil
		}
		if d.ReplyTo == nil || d.ReplyTo.Index != 1 || mapValue(d.ComparisonData)["records"] != "observed" {
			t.Error("wrong investigation")
		}
		return Response{Status: StatusAnswered, Answer: "Verified winner", Data: map[string]any{"scenarios": true}}, nil
	}}}
	h := askSpecialist(t, r, "investigate", "Find cases", "", true)["reply_to"].(string)
	askSpecialist(t, r, "compare", "Pick one", h, false)
	rec, _ := json.Marshal(r.proposalRecord())
	if !strings.Contains(string(rec), "Verified winner") || strings.Contains(string(rec), "Preliminary guess") {
		t.Fatal(string(rec))
	}
	if _, err := r.ask(t.Context(), map[string]ax.Value{"mode": "propose", "questions": ax.Array("Apply")}); err == nil {
		t.Fatal("accepted submission")
	}
	if _, err := r.followUpTool(t.Context()).Handler(map[string]ax.Value{"note": "Check", "in_hours": 2}); err == nil {
		t.Fatal("scheduled a follow up")
	}
}

func TestLeadComparisonFailureSuppressesPreliminaryAnswer(t *testing.T) {
	r := &leadRun{comparing: true, delegations: []leadDelegation{
		{index: 1, resp: Response{Status: StatusAnswered, Answer: "Lot 1"}},
		{index: 2, comparison: true, err: errors.New("no eligible saved measures")},
	}}
	out := Response{Status: StatusAnswered, Answer: "Lot 1"}
	r.checkComparison(&out)
	if out.Status != StatusNeedsClarification || strings.Contains(out.Answer, "Lot 1") || strings.Contains(r.evidenceText(), "Lot 1") {
		t.Fatal(out)
	}
}

func TestLeadComparisonStartsInvestigation(t *testing.T) {
	for _, ok := range []bool{true, false} {
		var requests []DelegateRequest
		r := &leadRun{lead: &Lead{Comparisons: true, delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
			requests = append(requests, d)
			if !ok {
				return Response{Status: StatusBlocked}, nil
			}
			return Response{Status: StatusAnswered, Answer: "Records"}, nil
		}}}
		_, err := r.ask(t.Context(), map[string]ax.Value{"mode": "compare", "questions": ax.Array("Which batch fits?")})
		if (err == nil) != ok || len(requests) == 0 || !requests[0].KeepOpen || !requests[0].ReadOnly {
			t.Fatal(err, requests)
		}
		for _, rule := range []string{"every candidate row in data", "including candidates that might violate a limit", "Do not filter, rank or drop rows"} {
			if !strings.Contains(requests[0].Question, rule) {
				t.Error(requests[0].Question)
			}
		}
		if ok {
			if len(requests) != 2 || requests[1].ReplyTo.Index != 1 || !requests[1].Compare || requests[1].KeepOpen || !requests[1].ReadOnly || requests[1].Question != "Which batch fits?" {
				t.Fatal(requests)
			}
		} else if len(requests) != 1 {
			t.Fatal("compared without records")
		}
	}
}

func TestLeadComparisonCanFinishAfterAnExtraRead(t *testing.T) {
	base := new(fakeRuntime)
	r := newProtocolRuntime(base, "Which study report fits?", "", 40, nil, nil, CatalogSearchFeatures{})
	r.comparisonOnly = true
	args := map[string]any{"search": "study reports", "limit": 10}
	if _, err := r.QueryCatalog(t.Context(), cloneMap(args)); err != nil {
		t.Fatal(err)
	}
	r.state.recordExecution(toolExecuteGraphQL, map[string]any{"query": "query { review_tasks { id pages } }"}, map[string]any{"data": map[string]any{"review_tasks": []any{map[string]any{"id": 2, "pages": 25}}}})
	if _, err := r.QueryCatalog(t.Context(), cloneMap(args)); err != nil || len(base.calls) != 1 {
		t.Fatalf("lookup stopped the comparison: %v", err)
	}
	step := r.state.recordExecution(toolExecuteGraphQL, map[string]any{"query": "mutation { review_tasks(where:{id:{eq:$id}},update:{reviewer:team}){id} }"}, map[string]any{"data": map[string]any{"scenarios": map[string]any{"best": "second"}}})
	step["scenario_comparison"] = true
	if _, err := r.QueryCatalog(t.Context(), cloneMap(args)); err == nil || len(base.calls) != 1 {
		t.Fatal("reopened a completed comparison")
	}
}

func TestLeadComparisonPreviewBoundToAddressedRead(t *testing.T) {
	var received any
	r := &leadRun{lead: &Lead{Comparisons: true, delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		switch {
		case d.Compare:
			received = d.ComparisonData
			return Response{Status: StatusAnswered}, nil
		case d.Index == 2:
			return Response{Status: StatusAnswered, Answer: "Reviewed records", Data: map[string]any{"rows": "selected" + strings.Repeat("x", leadResultDataBytes) + "tail"}}, nil
		default:
			return Response{Status: StatusAnswered, Answer: "Other records", Data: map[string]any{"rows": "other"}}, nil
		}
	}}}
	out, err := r.ask(t.Context(), map[string]ax.Value{"questions": ax.Array("List entries", "List batches"), "keep_open": true})
	if err != nil {
		t.Fatal(err)
	}
	h := out.([]any)[1].(map[string]any)["reply_to"].(string)
	askSpecialist(t, r, "compare", "Which one fits?", h, false)
	data := mapValue(received)
	preview, _ := data["preview"].(string)
	if data["truncated"] != true || len(preview) > leadResultDataBytes || !strings.Contains(preview, "selected") || strings.Contains(preview, "other") || strings.Contains(preview, "tail") {
		t.Fatal("wrong or unbounded preview")
	}
}

func TestLeadComparisonSeparatesLookupFromDecision(t *testing.T) {
	const question = "Which batch fits? Return only the winner."
	program := &fakeProgram{output: map[string]ax.Value{"status": StatusAnswered, "answer": "Records"}}
	worker := newAgent(Config{ReadOnly: true}, &fakeRuntime{},
		WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }),
		WithProgramFactory(func(_ string, opts map[string]ax.Value) Program {
			program.options = opts
			program.onForward = func(p *fakeProgram) {
				callProgramTool(t, p, "query_catalog", map[string]ax.Value{"id": "help:discovery"})
			}
			return program
		}))
	compared := false
	r := &leadRun{lead: &Lead{Comparisons: true, delegate: func(ctx context.Context, d DelegateRequest) (Response, error) {
		if d.Compare {
			compared = true
			if d.Question != question || ctx.Value(comparisonLookupKey{}) != nil {
				t.Fatal("comparison lost the original request")
			}
			return Response{Status: StatusAnswered}, nil
		}
		resp, err := worker.Run(ctx, Request{Instruction: d.Question})
		if program.forwardValues["instruction"] != comparisonLookupInstruction || mapValue(program.forwardValues["context"])["comparison_subject"] != question {
			t.Fatal("lookup followed the user's final answer format")
		}
		return resp, err
	}}}
	if _, e := r.ask(t.Context(), map[string]ax.Value{"mode": "compare", "questions": ax.Array(question)}); e != nil || !compared {
		t.Fatal(e)
	}
}

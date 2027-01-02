package serv

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func TestObjectiveWorkerBoundaries(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	cfg := agentConfigFromService(f.s.conf())
	base, err := newServiceAgentRuntime(f.s, cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &objectiveRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), allowed: map[string]bool{}}
	ctx := context.WithValue(withAgentCaller(f.ctx), comparisonChatKey{}, true)
	if _, _, err = f.s.watchMetricInput(ctx, f.m); err == nil {
		t.Fatal("ordinary worker bypassed the objective setup")
	}
	ctx = context.WithValue(ctx, objectiveSetupKey{}, r)
	for _, q := range []string{
		`mutation { pcb_lots(id:1,update:{station:"inspect"}){id} }`,
		`mutation { gj_watch(insert:{name:"x"}){id} pcb_lots(id:1,update:{station:"inspect"}){id} }`,
		`mutation { gj_watch:pcb_lots(id:2,update:{station:"inspect"}){id} }`,
		`query { pcb_lots { id } }`,
	} {
		if _, err := r.ExecuteGraphQL(ctx, map[string]any{"query": q}); err == nil {
			t.Fatal("accepted", q)
		}
	}
	if _, _, err = r.ProposeWrite(ctx, map[string]any{}); err == nil {
		t.Fatal("separate write proposal")
	}
	if _, _, err = f.s.watchMetricInput(ctx, f.m); err == nil {
		t.Fatal("unmentioned names")
	}
	if _, err = newWatchControlPlane(f.s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "delete"}); err == nil {
		t.Fatal("delete")
	}
	names, err := f.s.visibleObjectiveNames(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range names {
		r.allowed[id] = true
	}
	if _, ok, err := f.s.watchMetricInput(ctx, f.m); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err = insertMetricWatch(t, f.s, ctx, "fallback", nil); err == nil {
		t.Fatal("replaced an objective with an alert")
	}
	bad := map[string]any{"query": nil, "metric": map[string]any{"metric_id": f.m["metric_id"], "threshold": "[object Object]", "op": "lte", "objective": f.m["objective"]}}
	if _, err = insertMetricWatch(t, f.s, ctx, "x", bad); err == nil || r.submitted.Load() {
		t.Fatal("malformed threshold consumed a write")
	}
	if _, err = insertMetricWatch(t, f.s, ctx, "x", map[string]any{"query": nil, "metric": f.m}); err != nil {
		t.Fatal(err)
	}
	answer, err := f.s.objectiveConfirmation(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"5 minutes", "UTC", "Minimize queued panels", "at most 45", "inspection time at most 90", "Inbox only if", "your approval"} {
		if !strings.Contains(answer, target) {
			t.Fatal(answer)
		}
	}
	if strings.Contains(answer, "45 number") || objectiveAmount("25", "cents") != "25 cents" {
		t.Fatal(answer)
	}
	revoked := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
	if answer, e := f.s.objectiveConfirmation(revoked, r); e == nil || answer != "" {
		t.Fatal("confirmation available after access loss")
	}
	if _, e := f.s.objectiveConfirmation(approvalUserCtx("bob"), r); e == nil {
		t.Fatal("confirmation exposed to another caller")
	}
	if _, err = insertMetricWatch(t, f.s, ctx, "x", map[string]any{"query": nil, "metric": f.m}); err == nil {
		t.Fatal("overwrote an existing watch")
	}
	if _, err = insertMetricWatch(t, f.s, ctx, "another", map[string]any{"query": nil, "metric": f.m}); err != errObjectiveSubmitted {
		t.Fatal("second insert must be blocked", err)
	}
	lead := leadRunner{service: f.s, conf: cfg}
	if _, e := lead.setupObjective(f.ctx, gjagent.Request{}, gjagent.DelegateRequest{Objective: true}); e == nil {
		t.Fatal("setup without private turn")
	}
	if _, e := lead.setupObjective(ctx, gjagent.Request{TaskID: "another"}, gjagent.DelegateRequest{Objective: true}); e == nil {
		t.Fatal("setup on a task")
	}
	f.count(t, 0)
	f.check(t, 0)
}

func TestObjectiveRestoresWriteBoundary(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	base, err := newServiceAgentRuntime(f.s, agentConfigFromService(f.s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	rt := &objectiveRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime)}
	ctx := context.WithValue(f.ctx, objectiveSetupKey{}, rt)
	calls := 0
	ctx = gjagent.WithStepJournal(ctx, func(ctx context.Context, name string, input any, effect bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
		calls++
		if name != "graphql" || !effect {
			t.Fatal(name, effect)
		}
		return json.RawMessage(`{"data":{"gj_watch":{"id":"saved"}}}`), nil
	})
	if _, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": `mutation { gj_watch(insert:{name:"first"}){id} }`}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": `mutation { gj_watch(insert:{name:"second"}){id} }`}); err != errObjectiveSubmitted || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestObjectiveCheckpoint(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	row, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Keep the queue below 45 panels."}
	run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.dispatch = &taskDispatch{delegates: new(taskqueue.Queue)}
	defer func() { s.dispatch = nil }()
	runner := runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
		calls++
		ctx.Value(objectiveSetupKey{}).(*objectiveRuntime).saved.Store("verified")
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Saved."}, nil
	})
	for i, id := range []string{"original", "original", "replacement"} {
		j := s.chatJournal(run.journal.id)
		j.token, j.distribute = run.journal.token, true
		setup := &objectiveRuntime{allowed: map[string]bool{id: true}}
		ctx := j.lane(context.WithValue(owner, objectiveSetupKey{}, setup), "lead")
		d := gjagent.DelegateRequest{Index: 1, Question: req.Instruction, Objective: true}
		resp, err := checkpointWorker(ctx, d, runner, req)
		if i < 2 && (err != nil || resp.Answer != "Saved." || setup.saved.Load() != "verified") || i == 2 && err == nil || calls != 1 {
			t.Fatalf("attempt %d, local calls %d, answer %q: %v", i, calls, resp.Answer, err)
		}
	}
}

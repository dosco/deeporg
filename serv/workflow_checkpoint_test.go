package serv

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const startCheckpointMutation = `mutation StartCheckpoint($input:JSON!){ gj_workflow_execution(insert:$input) {id status result_json error} }`

func deployCheckpoint(t *testing.T, s *graphjinService) {
	t.Helper()
	for _, name := range []string{"dunning_review", "dunning_resolution"} {
		src, err := os.ReadFile("../examples/saas-ops/workflows/" + name + ".js")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.fs.Put("/workflows/"+name+".js", src); err != nil {
			t.Fatal(err)
		}
	}
	s.invalidateWorkflowRegistry()
}

func workflowFixture(t *testing.T) (*graphjinService, context.Context, map[string]any) {
	t.Helper()
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Core.Tasks.Enabled = true
		c.Core.Workflows.Capabilities = map[string]bool{"read": true}
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance leads"}, {Name: "Support", Group: "Support leads"}}
		c.ReviewDelegations = []ReviewDelegation{backgroundOwner("owner", "org", "user")}
	})
	deployCheckpoint(t, s)
	ctx := metricMember("owner", "org")
	return s, ctx, map[string]any{"workflow_name": "dunning_review", "checkpoint_key": "batch-123", "variables": map[string]any{"invoices": []any{
		map[string]any{"id": "inv-private", "status": "failed", "attempts": 3},
		map[string]any{"id": "retry-id", "status": "failed", "attempts": 1},
		map[string]any{"id": "paid-id", "status": "paid", "attempts": 4},
	}}}
}

func checkpointDraft(t *testing.T, s *graphjinService, ctx context.Context, input map[string]any) *humanReview {
	t.Helper()
	out := reviewGraph(t, s, ctx, startCheckpointMutation, map[string]any{"input": input})
	id := "question_wf_" + reviewKey(workAccountID(ctx), s.reviewNamespace(ctx), "owner", "", stringMapValue(input, "checkpoint_key"))
	if !strings.Contains(out, id) || strings.Contains(out, "inv-private") {
		t.Fatalf("start: %s", out)
	}
	return mustReview(t, s, id)
}

func sendWorkflowQuestion(t *testing.T, s *graphjinService, ctx context.Context, q *humanReview) map[string]any {
	t.Helper()
	row, err := s.reviewDecision(ctx, q.Namespace, reviewCommand{ID: q.ID, Action: "send_workflow", Version: q.Version})
	if err != nil || row["status"] != reviewWaiting {
		t.Fatalf("send: %v %v", row, err)
	}
	return row
}

func TestWorkflowCheckpointRoundTrip(t *testing.T) {
	s, ctx, input := workflowFixture(t)
	input["task_id"] = workTask(t, s, ctx)
	q := checkpointDraft(t, s, ctx, input)
	if q.Status != reviewDraft || !strings.Contains(string(q.Workflow.State), "inv-private") || q.TaskID == "" {
		t.Fatalf("draft %+v", q)
	}
	expert := metricMember("expert", "org", "Finance leads")
	if out := reviewGraph(t, s, expert, reviewListQuery, nil); strings.Contains(out, q.ID) {
		t.Fatal(out)
	}
	if out := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(out, "send_workflow") || !strings.Contains(out, "dunning_resolution") || strings.Contains(out, "inv-private") {
		t.Fatal(out)
	}
	if copy := checkpointDraft(t, s, ctx, input); copy.Version != q.Version {
		t.Fatal("duplicate changed draft")
	}
	row := sendWorkflowQuestion(t, s, ctx, q)
	if out := reviewGraph(t, s, expert, reviewListQuery, nil); !strings.Contains(out, q.ID) || strings.Contains(out, "inv-private") || strings.Contains(out, "dunning") || strings.Contains(out, "receipt") {
		t.Fatal(out)
	}
	q = answerForBackground(t, s, allowBackground(t, s, ctx, row, "owner"))
	if err := s.continueQueuedReviews(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	q = mustReview(t, s, q.ID)
	if q.Status != reviewDone {
		t.Fatalf("continuation %+v", q)
	}
	msgs, err := s.internalStoreRows(ctx, "messages", `where:{thread_id:{eq:$id},role:{eq:"assistant"}},order_by:{seq:asc}`, "content", map[string]any{"id": q.Thread})
	if err != nil || len(msgs) != 2 {
		t.Fatalf("messages %v %v", msgs, err)
	}
	content := stringMapValue(msgs[1], "content")
	if !strings.Contains(content, "finance_hold") || !strings.Contains(content, "inv-private") || !strings.Contains(content, "retry-id") || strings.Contains(content, "paid-id") {
		t.Fatal(content)
	}
	detail, _ := json.Marshal(s.workflowReviewDetail(ctx, *q))
	if strings.Count(string(detail), "completed") != 2 {
		t.Fatal(string(detail))
	}
	if copy := checkpointDraft(t, s, ctx, input); copy.Status != reviewDone {
		t.Fatal("duplicate replayed work")
	}
}

func TestWorkflowCheckpointGuards(t *testing.T) {
	s, ctx, input := workflowFixture(t)
	if _, err := s.runNamedWorkflow(ctx, "dunning_review", input["variables"], nil); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := s.runNamedWorkflow(ctx, "dunning_resolution", input["variables"], nil); err == nil {
		t.Fatal("direct resumption")
	}
	if _, err := parseWorkflowQuestion(checkpointMarker + ` {"question":"Q","route":"Finance","next":"x","options":["a","b"],"unchecked":1}`); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := s.executeWorkflowStep(ctx, "test", "function main() { return gj.tools.executeGraphql({}); }", nil, ""); err == nil {
		t.Fatal("tools available")
	}
	if _, err := s.executeWorkflowStep(ctx, "test", "function main() { return 'x'.repeat(13000) }", nil, ""); err == nil {
		t.Fatal("oversized result")
	}
	for _, bad := range []context.Context{withAgentCaller(ctx), context.Background()} {
		if _, err := s.runNamedWorkflow(context.WithValue(bad, workflowStartKey{}, workflowStart{key: "unauthorized"}), "dunning_review", input["variables"], nil); err == nil {
			t.Fatal("unauthorized draft")
		}
	}
	def := reviewGraph(t, s, ctx, `query WorkflowDefinition($name:String!){gj_workflow(where:{name:{eq:$name}},limit:1){name code source_hash}}`, map[string]any{"name": "dunning_review"})
	if !strings.Contains(def, checkpointMarker) {
		t.Fatal(def)
	}
	catalog := reviewGraph(t, s, ctx, `query {gj_catalog(where:{kind:{eq:"workflow"}},limit:240){name kind}}`, nil)
	if !strings.Contains(catalog, `"name":"dunning_review"`) {
		t.Fatal(catalog)
	}
	input["expected_source_hash"] = "wrong"
	if out := reviewGraph(t, s, ctx, startCheckpointMutation, map[string]any{"input": input}); !strings.Contains(out, "source changed") {
		t.Fatal(out)
	}
	src, _ := s.fs.Get("/workflows/dunning_review.js")
	input["expected_source_hash"] = hashString(string(src))
	q := checkpointDraft(t, s, ctx, input)
	other := metricMember("owner", "elsewhere")
	if copy := checkpointDraft(t, s, other, input); copy.ID == q.ID {
		t.Fatal("account collision")
	}
	original := input["variables"]
	input["variables"] = map[string]any{"invoices": []any{}}
	if out := reviewGraph(t, s, ctx, startCheckpointMutation, map[string]any{"input": input}); !strings.Contains(out, "already used") {
		t.Fatal(out)
	}
	if err := s.deleteThread(ctx, q.Thread); err != nil {
		t.Fatal(err)
	}
	if _, err := s.runNamedWorkflow(context.WithValue(ctx, workflowStartKey{}, workflowStart{key: "batch-123"}), "dunning_review", original, nil); err != errStepClaimed {
		t.Fatalf("deletion cleared receipt: %v", err)
	}
}

func TestWorkflowCheckpointStale(t *testing.T) {
	for _, name := range []string{"dunning_review", "dunning_resolution", "revoked", "route", "unknown outcome"} {
		t.Run(name, func(t *testing.T) {
			s, ctx, input := workflowFixture(t)
			q := checkpointDraft(t, s, ctx, input)
			row := sendWorkflowQuestion(t, s, ctx, q)
			if slices.Contains(row["actions"].([]string), "redirect") {
				t.Fatal("pinned route can be changed")
			}
			q = answerForBackground(t, s, allowBackground(t, s, ctx, row, "owner"))
			switch name {
			case "revoked":
				s.conf().ReviewDelegations = nil
			case "route":
				s.conf().ReviewRoutes[0].Group = "other"
			case "unknown outcome":
				if err := s.claimWorkflowStep(ctx, q.ID, "resume", "interrupted"); err != nil {
					t.Fatal(err)
				}
			default:
				path := "/workflows/" + name + ".js"
				src, _ := s.fs.Get(path)
				if err := s.fs.Put(path, append(src, []byte("\n// changed")...)); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.continueQueuedReviews(context.Background(), time.Now()); err != nil {
				t.Fatal(err)
			}
			q = mustReview(t, s, q.ID)
			receipt, err := s.workflowReceipt(ctx, q.ID, "resume")
			if err != nil || q.Answer == "" {
				t.Fatalf("lost decision %v %v", q, err)
			}
			actions := s.reviewActions(ctx, *q, time.Now())
			if name == "unknown outcome" {
				if q.Status != reviewFailed || stringMapValue(receipt, "state") != "running" || slices.Contains(actions, "continue") {
					t.Fatalf("uncertain step replayable: %s %+v %v", q.Status, receipt, actions)
				}
			} else if q.Status != reviewReady || q.Attempt != 0 || receipt != nil || slices.Contains(actions, "continue") != (name == "revoked") {
				t.Fatalf("wrong fallback %s %d %v %v", q.Status, q.Attempt, receipt, actions)
			}
		})
	}
}

func TestWorkflowCheckpointRestartAndReplicas(t *testing.T) {
	s, ctx, input := workflowFixture(t)
	db, replica := newSQLiteWatchServiceWithDBAndOptions(t, s.dbs()["app"], s.conf().Core.Sources[0].Path, 20, func(c *Config) {
		c.Agent.Enabled, c.Agent.Lead.Enabled, c.Core.Threads.Enabled, c.Core.Tasks.Enabled = true, true, true, true
		c.ReviewRoutes, c.ReviewDelegations = s.conf().ReviewRoutes, s.conf().ReviewDelegations
	})
	if err := replica.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, replica, db)
	deployCheckpoint(t, replica)
	q := checkpointDraft(t, s, ctx, input)
	row := sendWorkflowQuestion(t, s, ctx, q)
	q = answerForBackground(t, s, allowBackground(t, s, ctx, row, "owner"))
	if again := checkpointDraft(t, replica, ctx, input); again.Version != q.Version {
		t.Fatal("replica reran first step")
	}
	var wg sync.WaitGroup
	for _, svc := range []*graphjinService{s, replica} {
		wg.Add(1)
		go func(svc *graphjinService) {
			defer wg.Done()
			if err := svc.continueQueuedReviews(context.Background(), time.Now()); err != nil {
				t.Error(err)
			}
		}(svc)
	}
	wg.Wait()
	q = mustReview(t, replica, q.ID)
	if q.Status != reviewDone || q.Attempt != 1 {
		t.Fatalf("replica continuation %s %d", q.Status, q.Attempt)
	}
	// Even a stale in-memory worker that missed the final state cannot
	// acquire the execution receipt a second time.
	q.Status = reviewRunning
	if _, err := (workflowResumeRunner{s, *q}).Run(ctx, gjagent.Request{}); err != errStepClaimed {
		t.Fatalf("duplicate resume: %v", err)
	}
}

func TestWorkflowCheckpointWatch(t *testing.T) {
	s, ctx, _ := workflowFixture(t)
	task := workTask(t, s, ctx)
	cp := newWatchControlPlane(s)
	row, err := cp.mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
		"name": "billing_batch", "query": cursorOrdersWatchQuery("billing_batch"), "task_id": task, "delivery_json": map[string]any{"kind": "workflow", "name": "dunning_review"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	row = approveWatchActionForTest(t, cp, ctx, row)
	def := watchRuntimeDefinition{ID: stringMapValue(row, "id"), Name: "billing_batch", Query: cursorOrdersWatchQuery("billing_batch"), DeliveryJSON: `{"kind":"workflow","name":"dunning_review"}`, AccountID: "org", OwnerID: "owner", OwnerRole: "user"}
	dataHash, _, err := s.persistWatchResult(ctx, &def, &core.Result{Data: json.RawMessage(`{"invoices":[{"id":"private","status":"failed","attempts":3}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.processPendingWatchDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventID := watchEventID(def.ID, dataHash)
	events, err := s.internalStoreRows(ctx, "watch_events", `where:{id:{eq:$id}}`, "delivery_status receipt_json", map[string]any{"id": eventID})
	if err != nil || len(events) != 1 || stringMapValue(events[0], "delivery_status") != "delivered" || strings.Contains(jsonMapString(events[0], "receipt_json"), "private") {
		t.Fatalf("events %v %v", events, err)
	}
	q := mustReview(t, s, "question_wf_"+reviewKey("org", "", "owner", def.ID, eventID))
	if q.TaskID != task || q.WatchID != def.ID || !s.reviewWorkCurrent(ctx, *q) {
		t.Fatalf("wrong watch link %v", q)
	}
	// A second queue pass rebuilds the delivery from persisted data.
	if _, err = s.internalStoreMutationRows(ctx, "watch_events", `where:{id:{eq:$id}},update:$input`, "id", map[string]any{"id": eventID, "input": map[string]any{"delivery_status": "pending"}}); err != nil {
		t.Fatal(err)
	}
	if err = s.processPendingWatchDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.internalWatchEventStoreRow(ctx, eventID)
	if err != nil || stringMapValue(duplicate, "delivery_status") != "delivered" || !strings.Contains(jsonMapString(duplicate, "receipt_json"), q.ID) || mustReview(t, s, q.ID).Version != q.Version {
		t.Fatalf("redelivery %+v %v", duplicate, err)
	}
	const path = "/workflows/dunning_resolution.js"
	src, _ := s.fs.Get(path)
	if err = s.fs.Put(path, append(src, []byte("\n// changed")...)); err != nil {
		t.Fatal(err)
	}
	s.invalidateWorkflowRegistry()
	stored, err := s.internalWatchStoreRow(ctx, def.ID)
	if err != nil {
		t.Fatal(err)
	}
	projected := cp.projectWatchRow(ctx, stored, false)
	if projected["action_approval"] == watchReviewApproved || s.reviewWorkCurrent(ctx, *q) {
		t.Fatal("watch approval survived a change to the second step")
	}
}

func TestWorkflowCheckpointFailedPreparation(t *testing.T) {
	s, ctx, input := workflowFixture(t)
	input["variables"] = map[string]any{}
	id := "question_wf_" + reviewKey("org", "", "owner", "", "batch-123")
	for attempt := 0; attempt < 2; attempt++ {
		out := reviewGraph(t, s, ctx, startCheckpointMutation, map[string]any{"input": input})
		if !strings.Contains(out, reviewKey(id, "prepare")) || !strings.Contains(out, "failed") {
			t.Fatal(out)
		}
	}
	if rows, err := s.internalStoreAllRows(ctx, workflowReceipts, "", "id state result_hash", nil); err != nil || len(rows) != 1 || stringMapValue(rows[0], "state") != "failed" || stringMapValue(rows[0], "result_hash") != "" {
		t.Fatalf("failed receipt: %v %v", rows, err)
	}
	if q, err := s.loadReview(ctx, id); q != nil || err != nil {
		t.Fatalf("failed step created a review: %v %v", q, err)
	}
}

func TestWorkflowCheckpointThreadLimit(t *testing.T) {
	s, ctx, input := workflowFixture(t)
	s.conf().Core.Threads.MaxPerOwner = 1
	thread, err := s.createThread(ctx, threadSpec{Title: "An open conversation"})
	if err != nil {
		t.Fatal(err)
	}
	out := reviewGraph(t, s, ctx, startCheckpointMutation, map[string]any{"input": input})
	if !strings.Contains(out, "archive a thread") {
		t.Fatal(out)
	}
	id := "question_wf_" + reviewKey("org", "", "owner", "", "batch-123")
	if receipt, err := s.workflowReceipt(ctx, id, "prepare"); err != nil || receipt != nil {
		t.Fatalf("workflow consumed its key before there was room for a thread: %v %v", receipt, err)
	}
	if _, err := s.updateThread(ctx, stringMapValue(thread, "id"), map[string]any{"status": "archived"}); err != nil {
		t.Fatal(err)
	}
	q := checkpointDraft(t, s, ctx, input)
	// The draft now occupies the final slot. A retry must return it.
	if copy := checkpointDraft(t, s, ctx, input); copy.Version != q.Version {
		t.Fatal("duplicate execution at thread limit")
	}
}

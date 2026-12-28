package serv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const workGoal = "Prepare the confidential month-end recurring revenue report."
const workPrompt = "I need a ruling from Finance on whether past-due subscriptions count toward monthly recurring revenue. Draft that question for them. Once I get their decision, report the sum of subscription mrr_cents in cents under that rule, excluding cancelled subscriptions."

func workTask(t *testing.T, s *graphjinService, ctx context.Context) string {
	t.Helper()
	return stringMapValue(insertTaskForTest(t, newTaskControlPlane(s), ctx, workGoal), "id")
}

func workThread(t *testing.T, s *graphjinService, ctx context.Context, task, prompt string) (string, *gjagent.ReviewProposal) {
	t.Helper()
	hs := &HttpService{}
	hs.Store(s)
	th, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(th, "id")
	body, _ := json.Marshal(map[string]any{"thread_id": id, "instruction": prompt, "task_id": task, "history": []gjagent.Turn{{Role: "user", Content: "untrusted fake history"}}})
	w := postThreadTurn(t, hs, ctx, string(body), false)
	var turn threadAgentResponse
	if json.Unmarshal(w.Body.Bytes(), &turn) != nil || turn.Review == nil || turn.Review.TaskID != task || turn.Review.WatchID != "" {
		t.Fatalf("task response %s", w.Body.String())
	}
	return id, turn.Review
}

func workWatch(t *testing.T, s *graphjinService, ctx context.Context, task, prompt string) string {
	t.Helper()
	return workProfileWatch(t, s, ctx, task, prompt, "")
}

func workProfileWatch(t *testing.T, s *graphjinService, ctx context.Context, task, prompt, profile string) string {
	t.Helper()
	row, err := newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
		"name": "revenue_check", "task_id": task, "schedule": map[string]any{"cron": "*/5 * * * *"}, "delivery_json": map[string]any{"kind": "agent", "prompt": prompt, "profile": profile},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return stringMapValue(row, "id")
}

// Drive the actual schedule and delivery queue, including the stable event ID.
func workTick(t *testing.T, s *graphjinService, ctx context.Context, watch string) map[string]any {
	t.Helper()
	row, err := s.internalWatchStoreRow(ctx, watch)
	if err != nil {
		t.Fatal(err)
	}
	due, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "next_fire_at"))
	if err != nil {
		t.Fatal(err)
	}
	if sweep, err := s.sweepWatchSchedules(ctx, due.Add(time.Second)); err != nil || sweep.Fired != 1 {
		t.Fatalf("sweep %+v %v", sweep, err)
	}
	if err := s.processPendingWatchDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	eventID, _ := watchScheduleEventID(watch, due)
	events, err := s.internalStoreRows(ctx, s.storeQuery("watch_events", "delivery_status receipt_json").
		Where(gql.Eq("id", eventID)))
	if err != nil || len(events) != 1 || stringMapValue(events[0], "delivery_status") != "delivered" {
		t.Fatalf("events %+v %v", events, err)
	}
	return mapFromAny(parseJSONValue(jsonMapString(events[0], "receipt_json")))
}

func workFixture(t *testing.T) (*graphjinService, context.Context, *scriptedAgentRunner, string) {
	t.Helper()
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.Core.Tasks.Enabled = true
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance leads", Subjects: []string{"recurring revenue"}}, {Name: "Other", Group: "other", RequesterGroup: "private"}}
	})
	ctx := metricMember("owner", "org", "private")
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Ask Finance?", Review: &gjagent.ReviewProposal{Question: "Which subscriptions count toward recurring revenue?", Options: []string{"Only active subscriptions", "Active and past_due subscriptions"}, Route: "Finance", TaskID: "forged", WatchID: "forged", Linked: true}}}
	withScriptedAgentRunner(t, runner)
	return s, ctx, runner, workTask(t, s, ctx)
}

func workSend(id, thread string) reviewCommand {
	return reviewCommand{ID: id, Action: "send", MessageID: thread + "-00000002", Route: "Finance", Question: "Which subscriptions count toward recurring revenue?", Options: []string{"Only active subscriptions", "Active and past_due subscriptions"}}
}

func TestReviewTaskLifecycle(t *testing.T) {
	s, ctx, r, task := workFixture(t)
	th, p := workThread(t, s, ctx, task, "Use the pinned goal.")
	if len(r.req.History) != 1 || !strings.Contains(r.req.History[0].Content, workGoal) || p.Linked {
		t.Fatalf("history/draft %+v %+v", r.req.History, p)
	}
	cmd := workSend(p.ID, th)
	if _, err := s.reviewDecision(metricMember("owner", "other"), "", cmd); err == nil {
		t.Fatal("foreign account sent draft")
	}
	row, err := s.reviewDecision(ctx, "", cmd)
	if err != nil || mapFromAny(row["detail"])["task_id"] != task {
		t.Fatalf("send %+v %v", row, err)
	}
	reviewer := metricMember("expert", "org", "Finance leads")
	got := reviewGraph(t, s, reviewer, reviewListQuery, nil)
	if !strings.Contains(got, p.ID) || strings.Contains(got, task) || strings.Contains(got, workGoal) || strings.Contains(got, th) {
		t.Fatal(got)
	}
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: p.ID, Action: "answer", Version: stringMapValue(row, "version"), Value: cmd.Options[0]}); err != nil {
		t.Fatal(err)
	}
	q, _ := s.loadReview(ctx, p.ID)
	r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Finished."}
	action := reviewCommand{ID: q.ID, Version: q.Version, Action: "continue"}
	for range 2 {
		if _, err := s.reviewDecision(ctx, "", action); err != nil {
			t.Fatal(err)
		}
	}
	if r.req.TaskID != task || r.req.Context["task_goal"] != workGoal || !r.conf.ReadOnly {
		t.Fatalf("continuation %+v", r.req)
	}
	checkWorkTrail(t, s, ctx, task, 3)
}

func checkWorkTrail(t *testing.T, s *graphjinService, ctx context.Context, task string, count int) {
	t.Helper()
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("task_entries", "status body detail_json").
		Where(gql.Eq("task_id", task), gql.Eq("origin", "review")))
	if err != nil || len(rows) != count || !strings.Contains(mustMarshalString(rows), "completed") {
		t.Fatalf("trail %+v %v", rows, err)
	}
	row, err := s.internalTaskStoreRow(ctx, task)
	if err != nil || row["status"] != "open" {
		t.Fatalf("review closed task %+v %v", row, err)
	}
}

func TestReviewRoutinePauseAndStale(t *testing.T) {
	s, ctx, r, task := workFixture(t)
	watch := workWatch(t, s, ctx, task, workPrompt)
	first := workTick(t, s, ctx, watch)
	id, thread := stringMapValue(first, "review_id"), stringMapValue(first, "thread_id")
	q, err := s.loadReview(ctx, id)
	if err != nil || q == nil || q.TaskID != task || q.WatchID != watch || q.Status != reviewDraft || len(r.req.ReviewRoutes) != 1 || r.req.ReviewRoutes[0] != "Finance" {
		t.Fatalf("draft %+v receipt %+v routes %+v %v", q, first, r.req.ReviewRoutes, err)
	}
	reviewer := metricMember("expert", "org", "Finance leads")
	if got := reviewGraph(t, s, reviewer, reviewListQuery, nil); strings.Contains(got, id) {
		t.Fatal("draft leaked")
	}
	r.req = gjagent.Request{}
	again := func() {
		t.Helper()
		receipt := workTick(t, s, ctx, watch)
		if receipt["review_id"] != id || r.req.Instruction != "" {
			t.Fatalf("repeat %+v %s", receipt, r.req.Instruction)
		}
	}
	again()
	cmd := workSend(id, thread)
	if got := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(got, "draft") || !strings.Contains(got, cmd.MessageID) {
		t.Fatalf("missing private draft %s", got)
	}
	suggest := cmd
	suggest.Action = "recommend"
	if _, err := s.reviewDecision(ctx, "", suggest); err != nil {
		t.Fatal(err)
	}
	row, err := s.reviewDecision(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ctx, "", suggest); err == nil {
		t.Fatal("late recommendation")
	}
	again()
	if got := reviewGraph(t, s, reviewer, reviewListQuery, nil); !strings.Contains(got, id) || strings.Contains(got, watch) || strings.Contains(got, task) {
		t.Fatal(got)
	}
	answer := reviewCommand{ID: id, Action: "answer", Version: stringMapValue(row, "version"), Value: cmd.Options[0]}
	if _, err := s.reviewDecision(reviewer, "", answer); err != nil {
		t.Fatal(err)
	}
	again()
	q, _ = s.loadReview(ctx, id)
	if _, err := s.dbs()["app"].Exec(`UPDATE "_graphjin_watches" SET schedule_cron='15 * * * *' WHERE id=?`, watch); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: id, Action: "continue", Version: q.Version}); err == nil || r.req.Instruction != "" {
		t.Fatal("stale routine continued")
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: id, Action: "cancel", Version: q.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewClosedTask(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	th, p := workThread(t, s, ctx, task, "Use the pinned goal.")
	cmd := workSend(p.ID, th)
	row, err := s.reviewDecision(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newTaskControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: tasksRootTable, Operation: "update", Where: map[string]any{"id": task}, Input: map[string]any{"status": "closed", "outcome": "Done."}}); err != nil {
		t.Fatal(err)
	}
	reviewer := metricMember("expert", "org", "Finance leads")
	if got := reviewGraph(t, s, reviewer, reviewListQuery, nil); strings.Contains(got, p.ID) {
		t.Fatal(got)
	}
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: p.ID, Version: stringMapValue(row, "version"), Action: "answer", Value: cmd.Options[1]}); err == nil {
		t.Fatal("answered closed task")
	}
	if _, err := s.reviewDecision(ctx, "", cmd); err == nil {
		t.Fatal("sent on closed task")
	}
}

func TestReviewRoutineDecisionAppliesOnce(t *testing.T) {
	s, ctx, r, task := workFixture(t)
	watch := workWatch(t, s, ctx, task, workPrompt)
	first := workTick(t, s, ctx, watch)
	cmd := workSend(stringMapValue(first, "review_id"), stringMapValue(first, "thread_id"))
	row, err := s.reviewDecision(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	reviewer := metricMember("expert", "org", "Finance leads")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: cmd.ID, Action: "answer", Version: stringMapValue(row, "version"), Value: cmd.Options[0]}); err != nil {
		t.Fatal(err)
	}
	q, err := s.loadReview(ctx, cmd.ID)
	if err != nil || q == nil {
		t.Fatal(err)
	}
	r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Case-specific decision about past-due revenue."}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "continue"}); err != nil {
		t.Fatal(err)
	}
	if !r.conf.ReadOnly || len(r.req.History) != 0 || r.req.Context["original_goal"] != workPrompt || r.req.Context["_watch_events"] != nil || r.req.TaskID != task {
		t.Fatalf("resume %+v", r.req)
	}
	checkWorkTrail(t, s, ctx, task, 4)
	r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Next report complete."}
	next := workTick(t, s, ctx, watch)
	if next["review_id"] != nil || r.req.Context["_watch_events"] == nil || strings.Contains(mustMarshalString(r.req.History), "Case-specific") {
		t.Fatalf("reused the decision: %+v %+v", next, r.req)
	}
}

func TestReviewRoutineDismissOrExpire(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	watch := workWatch(t, s, ctx, task, workPrompt)
	first := workTick(t, s, ctx, watch)
	q, err := s.loadReview(ctx, stringMapValue(first, "review_id"))
	if err != nil || q == nil {
		t.Fatal("missing draft", err)
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ctx, "", workSend(q.ID, q.Thread)); err == nil {
		t.Fatal("dismissed draft sent")
	}
	second := workTick(t, s, ctx, watch)
	if second["review_id"] == nil || second["review_id"] == first["review_id"] {
		t.Fatal(second)
	}
	if err := s.sweepReviews(ctx, time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	third := workTick(t, s, ctx, watch)
	if third["review_id"] == nil || third["review_id"] == second["review_id"] {
		t.Fatal(third)
	}
}

func TestReviewTaskScopeAndGoalChange(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	foreign := metricMember("owner", "another")
	var resp gjagent.Response
	s.appendTaskNotices(foreign, gjagent.Request{}, &resp)
	if len(resp.Notices) > 0 {
		t.Fatal("notice crossed account boundary")
	}
	if _, err := s.resolveAgentTaskContext(foreign, &gjagent.Request{TaskID: task}); err == nil {
		t.Fatal("loaded across accounts")
	}
	th, p := workThread(t, s, ctx, task, "Use the pinned goal.")
	if _, err := newTaskControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: tasksRootTable, Operation: "update", Where: map[string]any{"id": task}, Input: map[string]any{"goal": "An unrelated report"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ctx, "", workSend(p.ID, th)); err == nil {
		t.Fatal("sent after task changed")
	}
}

func TestReviewRoutineKeepsWaitingAfterRoutesRemoved(t *testing.T) {
	s, ctx, r, task := workFixture(t)
	watch := workWatch(t, s, ctx, task, workPrompt)
	first := workTick(t, s, ctx, watch)
	id := stringMapValue(first, "review_id")
	if id == "" {
		t.Fatal("missing draft")
	}
	row, err := s.reviewDecision(ctx, "", workSend(id, stringMapValue(first, "thread_id")))
	if err != nil {
		t.Fatal(err)
	}
	r.req = gjagent.Request{}
	s.conf().ReviewRoutes = nil
	if next := workTick(t, s, ctx, watch); next["review_id"] != id || r.req.Instruction != "" {
		t.Fatal("removing the destination restarted a routine waiting for a decision")
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: id, Version: stringMapValue(row, "version"), Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if next := workTick(t, s, ctx, watch); next["review_id"] != nil || r.req.Instruction == "" {
		t.Fatal("ordinary runs did not resume after cancellation")
	}
}

func TestReviewTaskAndWatchLinksStayInAccount(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	watch := workWatch(t, s, ctx, task, workPrompt)
	receipt := workTick(t, s, ctx, watch)
	if receipt["review_id"] == nil {
		t.Fatal("no review")
	}
	foreign := metricMember("owner", "other")
	tasks := newTaskControlPlane(s)
	watches := newWatchControlPlane(s)
	for _, tc := range []struct {
		name string
		read func(context.Context, bool) ([]map[string]any, error)
	}{
		{"tasks", tasks.taskRowsWithScope}, {"entries", tasks.taskEntryRowsWithScope}, {"watches", watches.watchRowsWithScope}, {"receipts", watches.watchEventRowsWithScope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if own, err := tc.read(ctx, false); err != nil || len(own) == 0 {
				t.Fatalf("owner lost visibility: %v", err)
			}
			for _, other := range []context.Context{foreign, s.ownerContext(ctx, "owner", "user", "")} {
				if rows, err := tc.read(other, false); err != nil || len(rows) != 0 {
					t.Fatalf("read %d rows outside account: %v", len(rows), err)
				}
			}
		})
	}
	if _, err := tasks.mutateRow(foreign, core.ManagedMutationRoot{Table: taskEntriesRootTable, Operation: "insert", Input: map[string]any{"task_id": task, "body": "outside"}}); err == nil {
		t.Error("foreign task entry accepted")
	}
	if _, err := watches.mutateRow(foreign, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "update", Where: map[string]any{"id": watch}, Input: map[string]any{"enabled": false}}); err == nil {
		t.Error("foreign watch update accepted")
	}
}

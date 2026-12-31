package serv

import (
	"context"
	"os"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
)

// Only the installation database and Redis are shared. No queue workers run
// on the submitting instance. Simulate loss between the schedule insert and
// its delivery, and between an approval decision and its initial enqueue.
func TestBackgroundTaskHandoff(t *testing.T) {
	server := startTestStoreServer(t)
	d := server.databases(t.TempDir(), "background")
	db := d.create(t, d.store)
	dsn := d.dsn(d.store, false)
	client := testredis.StartRestartableTCP(t, os.Getenv("GJ_TEST_CHAT_DB") != "")
	t.Setenv("DEEPORG_TASK_QUEUE", "handoff")
	t.Setenv("DEEPORG_TASK_QUEUE_URL", "redis://:"+client.Options().Password+"@"+client.Options().Addr)
	t.Setenv("DEEPORG_TASK_QUEUE_TARGET", "")
	t.Setenv("DEEPORG_TASK_QUEUE_HTTP_KEY", "")
	t.Setenv("DEEPORG_REDIS_CLUSTER", "false")
	replicas := make([]*graphjinService, 2)
	for n := range replicas {
		conn := db
		if n != 0 {
			conn = d.open(t, dsn)
		}
		_, s := newSQLiteWatchServiceWithDBAndOptions(t, conn, dsn, 10, func(c *Config) {
			c.Core.Sources[0] = d.source("app", dsn)
			c.Core.Sources[0].Default = true
			c.Core.Threads.Enabled = true
			c.Core.Tasks.Enabled = true
			c.Core.Watches.Runner = "all"
			c.Agent.WriteApproval = gjagent.WriteApprovalRequired
			c.MCP.AllowMutations = true
		})
		disp, err := configuredTaskDispatch(s.conf())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(disp.close)
		s.dispatch = disp
		if err := s.initArtifactsBeforeCore(); err != nil {
			t.Fatal(err)
		}
		startSQLiteWatchCore(t, s, conn)
		replicas[n] = s
	}
	a, b := replicas[0], replicas[1]
	ctx := artifactUserCtx("user_1")
	watch := insertScheduleWatch(t, a, ctx, "queued_digest", map[string]any{"cron": "0 0 * * *", "timezone": "UTC"})
	id := stringMapValue(watch, "id")
	due := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	if _, err := a.internalStoreRows(ctx, a.storeQuery("watches", "id").Where(gql.Eq("id", id)).Update(gql.Values{"next_fire_at": formatWatchFireTime(due)})); err != nil {
		t.Fatal(err)
	}
	eventID, _ := watchScheduleEventID(id, due)
	// Drive a real consumer for one item at a time for deterministic boundaries.
	deliver := func(name string) {
		t.Helper()
		work, stop := context.WithTimeout(context.Background(), 8*time.Second)
		defer stop()
		var result taskqueue.Outcome
		b.dispatch.queue.Work(work, func(ctx context.Context, d taskqueue.Delivery) taskqueue.Outcome {
			result = b.executeWorkRef(ctx, d)
			if result.Err == nil {
				if duplicate := b.executeWorkRef(ctx, d); duplicate.Err != nil {
					result = duplicate
				}
			}
			stop()
			return result
		}, func(err error) { t.Error(err) })
		if work.Err() == context.DeadlineExceeded || result.Err != nil {
			r, e := b.runStoreRow(context.Background(), "run_c_held")
			t.Logf("approval run: %v %v", r, e)
			t.Fatalf("%s delivery: %v %v", name, work.Err(), result.Err)
		}
	}
	sweep := func(name string) {
		t.Helper()
		if out := a.executeSweep(ctx, sweepRef(name)); out.Err != nil {
			t.Fatal(out.Err)
		}
		// Lose every Redis key after enqueue and before consumption.
		// Only the second replica reconstructs the committed work.
		client.Kill(t)
		client.Start(t)
		if out := b.executeSweep(ctx, sweepRef(name)); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	sweep("schedule")
	deliver("schedule")
	row, err := a.internalWatchEventStoreRow(ctx, eventID)
	if err != nil || stringMapValue(row, "delivery_status") != "pending" {
		t.Fatalf("scheduled event: %v %v", row, err)
	}
	claimed, ok, err := a.claimWatchDelivery(ctx, watchDeliveryEventFromRow(row))
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, won, err := b.claimWatchDelivery(ctx, watchDeliveryEventFromRow(row)); err != nil || won {
		t.Fatalf("second replica claimed the same delivery: %v %v", won, err)
	}
	if err := b.recoverWatchClaims(ctx, time.Now().UTC().Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	late := watchDeliveryEventFromRow(claimed)
	late.claim = stringMapValue(claimed, "delivery_status")
	if _, won, err := a.updateWatchDelivery(ctx, late, gql.Values{"delivery_status": "sending:late", "updated_at": storeNow()}); err != nil || won {
		t.Fatalf("recovered claim permitted a late send: %v %v", won, err)
	}
	sweep("delivery")
	deliver("watch")
	if err := a.completeWatchDelivery(ctx, late, "failed", 1, nil); err != nil {
		t.Fatal(err)
	}
	row, err = a.internalWatchEventStoreRow(ctx, eventID)
	if err != nil || stringMapValue(row, "delivery_status") != "delivered" {
		t.Fatalf("watch event: %v %v", row, err)
	}
	thread, err := a.createThread(ctx, threadSpec{Title: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := artifactUserID(ctx)
	if _, err := b.ownedThreadStoreRow(b.ownerContext(context.Background(), owner, "user", workAccountID(ctx)), stringMapValue(thread, "id")); err != nil {
		t.Fatalf("thread owner %s %s: %v %v", owner, workAccountID(ctx), thread, err)
	}
	if err := a.insertStoreRow(ctx, "approvals", map[string]any{"id": "held", "query": approvalTestWrite, "variables_json": "", "actions": "[]", "summary_json": "{}", "preview_json": "{}", "result_json": "", "error": "", "hash": "test", "thread_id": stringMapValue(thread, "id"), "owner_id": owner, "account_id": workAccountID(ctx), "owner_role": "user"}); err != nil {
		t.Fatal(err)
	}
	held, err := a.approvalRow(ctx, "held")
	if err != nil || held == nil {
		t.Fatal("missing approval", err)
	}
	if _, err := a.transitionApproval(ctx, held, approvalChange{from: approvalStatusPending, status: approvalStatusRejected}); err != nil {
		t.Fatal(err)
	}
	sweep("approvals")
	deliver("decision")
	decision, err := a.approvalRow(ctx, "held")
	if err != nil || int64MapValue(decision, "continuation_pending") != 0 {
		t.Fatalf("pending decision: %v %v", decision, err)
	}
	run, err := a.runStoreRow(ctx, "run_c_held")
	if err != nil || stringMapValue(run, "status") != runStatusDone {
		t.Fatalf("approval run: %v %v", run, err)
	}

	// Simulate a lost agent process after persisting the routine's input but
	// before its first call. A report runner supplies a deterministic answer.
	routineEvent := "we:scheduled-report"
	if err := a.insertStoreRow(ctx, "watch_events", map[string]any{
		"id": routineEvent, "watch_id": id, "delivery_status": "sending:lost",
		"delivery_json": nullableJSONString(`{"kind":"agent","prompt":"Report the value."}`),
		"data_json":     nullableJSONString(`{"metric":{"op":"report"},"value":71}`),
		"owner_id":      owner, "account_id": workAccountID(ctx),
	}); err != nil {
		t.Fatal(err)
	}
	origin := runOrigin{Origin: approvalOriginRoutine, WatchID: id, EventID: routineEvent}
	routineOwner := withRunOrigin(a.ownerContext(context.Background(), owner, "user", workAccountID(ctx)), origin)
	opts := threadRunOptions{RunID: watchRoutineRunID(routineEvent), Display: "Queued report", Background: &backgroundTurn{Routine: true}}
	req := gjagent.Request{Instruction: "Report the value."}
	if _, err := a.prepareThreadRunWith(routineOwner, stringMapValue(thread, "id"), &req, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := a.internalStoreRows(ctx, a.storeQuery("runs", "id").Where(gql.Eq("id", opts.RunID)).Update(gql.Values{"lease_until_ms": 1})); err != nil {
		t.Fatal(err)
	}
	sweep("threads")
	deliver("resumed routine")
	run, err = a.runStoreRow(ctx, opts.RunID)
	if err != nil || stringMapValue(run, "status") != runStatusDone {
		t.Fatalf("resumed routine: %v %v", run, err)
	}
	row, err = a.internalWatchEventStoreRow(ctx, routineEvent)
	if err != nil || stringMapValue(row, "delivery_status") != "delivered" {
		t.Fatalf("routine delivery: %v %v", row, err)
	}

	// Queue a verification and an outcome using the same two replicas.
	saveTaskVerificationQuery(t, a, ctx, "late_orders")
	if err := a.insertStoreRow(ctx, "tasks", map[string]any{
		"id": "verify", "goal": "No late orders", "status": "verifying", "outcome": "Checked",
		"verify_status": "pending", "verify_after": due.Format(time.RFC3339),
		"verify_json": nullableJSONString(`{"saved_query_name":"late_orders","expect":{"path":"orders","op":"empty"}}`),
		"owner_id":    owner, "owner_role": "user", "account_id": workAccountID(ctx),
	}); err != nil {
		t.Fatal(err)
	}
	sweep("verification")
	deliver("verification")
	task, err := a.internalTaskStoreRow(ctx, "verify")
	if err != nil || stringMapValue(task, "verify_status") != "verified" {
		t.Fatalf("verification: %v %v", task, err)
	}
	if err := a.insertStoreRow(ctx, "approvals", map[string]any{
		"id": "checked", "query": approvalTestWrite, "hash": "checked", "status": approvalStatusExecuted,
		"variables_json": "", "actions": "[]", "summary_json": "{}", "preview_json": "{}", "result_json": "", "error": "",
		"owner_id": owner, "owner_role": "user", "account_id": workAccountID(ctx),
		"outcome_status": outcomePending, "outcome_due_at": notificationTime(due),
		"expect_json": mustMarshalString(approvalExpectation{Query: "query { orders { count_id } }", Path: "orders.0.count_id", Op: "eq", Value: 0, WithinHours: 1}),
	}); err != nil {
		t.Fatal(err)
	}
	sweep("outcomes")
	deliver("outcome")
	checked, err := a.approvalRow(ctx, "checked")
	if err != nil || stringMapValue(checked, "outcome_status") != outcomeHit {
		t.Fatalf("outcome: %v %v", checked, err)
	}
}

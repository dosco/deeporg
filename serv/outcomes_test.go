package serv

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func TestParseApprovalExpectation(t *testing.T) {
	ok := map[string]any{"query": "query { orders { count_id } }", "path": "orders.0.count_id", "op": "increase", "value": 2, "within_hours": 24}
	if exp, err := parseApprovalExpectation(ok); err != nil || exp == nil || exp.Op != "increase" || exp.WithinHours != 24 {
		t.Fatalf("valid expectation = %+v, %v", exp, err)
	}
	if exp, err := parseApprovalExpectation(nil); exp != nil || err != nil {
		t.Fatal("no expectation is not an error")
	}
	for name, bad := range map[string]map[string]any{
		"mutation":   {"query": "mutation { orders(delete: true) { id } }", "path": "a", "op": "gte", "value": 1, "within_hours": 1},
		"no path":    {"query": "query { a { id } }", "op": "gte", "value": 1, "within_hours": 1},
		"bad op":     {"query": "query { a { id } }", "path": "a", "op": "more", "value": 1, "within_hours": 1},
		"too long":   {"query": "query { a { id } }", "path": "a", "op": "gte", "value": 1, "within_hours": 10000},
		"no value":   {"query": "query { a { id } }", "path": "a", "op": "gte", "within_hours": 1},
		"subscribes": {"query": "subscription { a { id } }", "path": "a", "op": "gte", "value": 1, "within_hours": 1},
	} {
		if _, err := parseApprovalExpectation(bad); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestExpectationHolds(t *testing.T) {
	base := 10.0
	for _, test := range []struct {
		op       string
		value    float64
		observed float64
		want     bool
	}{
		{"gte", 5, 5, true}, {"gte", 5, 4, false},
		{"lte", 5, 5, true}, {"lte", 5, 6, false},
		{"eq", 3, 3, true}, {"eq", 3, 3.5, false},
		{"increase", 2, 12, true}, {"increase", 2, 11, false},
		{"decrease", 2, 8, true}, {"decrease", 2, 9, false},
	} {
		exp := &approvalExpectation{Op: test.op, Value: test.value, Baseline: &base}
		if got := exp.holds(test.observed); got != test.want {
			t.Errorf("%s %v from %v observed %v = %v", test.op, test.value, base, test.observed, got)
		}
	}
}

// closedOrders measures the change approvalTestWrite makes.
var closedOrdersExpect = map[string]any{
	"query": `query { orders(where: { status: { eq: "closed" } }) { count_id } }`, "path": "orders.0.count_id",
	"op": "increase", "value": 1, "within_hours": 2,
}

// A change proposed with an expectation is measured before it runs, checked
// once its window passes, and lands on the owner's ledger as a hit.
func TestApprovedChangeIsCheckedAgainstItsExpectation(t *testing.T) {
	_, svc, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite, "expect": closedOrdersExpect})
	if err != nil {
		t.Fatal(err)
	}
	if approval.Expect != "orders.0.count_id up by at least 1 within 2h" {
		t.Fatalf("expect = %q", approval.Expect)
	}
	row, _ := svc.approvalRow(ctx, approval.ID)
	if exp := expectationFromRow(row); exp == nil || exp.Baseline == nil || *exp.Baseline != 0 {
		t.Fatalf("baseline = %+v", exp)
	}
	if _, err := svc.decideApproval(ctx, approval.ID, "approve", approval.Hash); err != nil {
		t.Fatal(err)
	}
	row, _ = svc.approvalRow(ctx, approval.ID)
	if stringMapValue(row, "outcome_status") != outcomePending {
		t.Fatalf("outcome not scheduled: %v", row)
	}
	// Not due yet.
	if n, err := svc.sweepOutcomeChecks(ctx, time.Now()); err != nil || n != 0 {
		t.Fatalf("early sweep checked %d (%v)", n, err)
	}
	if n, err := svc.sweepOutcomeChecks(ctx, time.Now().Add(3*time.Hour)); err != nil || n != 1 {
		t.Fatalf("due sweep checked %d (%v)", n, err)
	}
	row, _ = svc.approvalRow(ctx, approval.ID)
	if stringMapValue(row, "outcome_status") != outcomeHit || stringMapValue(row, "outcome_value") != "1" {
		t.Fatalf("outcome = %v / %v", row["outcome_status"], row["outcome_value"])
	}
	notes, _ := svc.listNotifications(ctx, true, 0, "")
	found := false
	for _, n := range notes {
		if n["kind"] == notificationOutcomeHit && strings.Contains(stringFromAny(n["body"]), "went from 0 to 1") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no hit notification: %v", notes)
	}
	// Checked once: a second sweep finds nothing.
	if n, _ := svc.sweepOutcomeChecks(ctx, time.Now().Add(4*time.Hour)); n != 0 {
		t.Fatalf("a checked change was checked again")
	}
	ledger, err := svc.reliabilityLedger(ctx)
	if err != nil {
		t.Fatal(err)
	}
	overall := ledger["overall"].(*reliabilityTally)
	if overall.Checked != 1 || overall.Hits != 1 || *overall.HitRate != 1 {
		t.Fatalf("ledger = %+v", overall)
	}
	byChange := ledger["by_change"].([]*reliabilityTally)
	if len(byChange) != 1 || byChange[0].Key != "data.update orders" {
		t.Fatalf("by change = %+v", byChange[0])
	}
}

func newOutcomeService(t *testing.T, configure func(*Config)) (*sql.DB, *graphjinService) {
	t.Helper()
	db, svc := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {

		if configure != nil {
			configure(c)
		}
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations = true
		c.MCP.IncludeToolsWithAgent = true
		c.MCP.AllowRawQueries = true
		c.Core.Threads.Enabled = true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
	})
	if _, err := db.Exec(`INSERT INTO orders (id, status) VALUES (1, 'open')`); err != nil {
		t.Fatal(err)
	}
	if err := svc.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, svc, db)
	return db, svc
}

// A miss is the agent's to look into: it starts a turn in the change's
// thread, and the ledger counts it.
func TestMissedExpectationStartsAFollowUpTurn(t *testing.T) {
	_, svc := newOutcomeService(t, nil)
	base, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf()))
	if err != nil {
		t.Fatal(err)
	}
	rt := base.(*serviceAgentRuntime)
	ctx := approvalUserCtx("user_1")
	thread, err := svc.createThread(ctx, threadSpec{Title: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := stringFromAny(thread["id"])
	for _, message := range []messageSpec{
		{ThreadID: threadID, RunID: "run_1", Role: "user", OwnerID: "user_1", Content: "Close order one."},
		{ThreadID: threadID, RunID: "run_2", Role: "user", OwnerID: "user_1", Content: "List customer names."},
	} {
		if _, err := svc.appendMessage(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Only one order was open, so the count could not rise by five."}}
	withScriptedAgentRunner(t, runner)
	expect := map[string]any{}
	for k, v := range closedOrdersExpect {
		expect[k] = v
	}
	expect["value"] = 5
	approvalContinuationsInline = true
	t.Cleanup(func() { approvalContinuationsInline = false })
	_, approval, err := rt.ProposeWrite(withRunThread(ctx, threadID, "run_1"), map[string]any{"query": approvalTestWrite, "expect": expect})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.decideApproval(ctx, approval.ID, "approve", approval.Hash); err != nil {
		t.Fatal(err)
	}
	runner.req = gjagent.Request{}
	if n, err := svc.sweepOutcomeChecks(ctx, time.Now().Add(3*time.Hour)); err != nil || n != 1 {
		t.Fatalf("sweep checked %d (%v)", n, err)
	}
	if !strings.Contains(runner.req.Instruction, "Close order one.") || strings.Contains(runner.req.Instruction, "List customer names.") {
		t.Fatal("miss lost the original goal", runner.req.Instruction)
	}
	if !runner.req.OutcomeMiss || runner.req.ChangeAlreadyMade {
		t.Fatal("outcome treated as an execution confirmation")
	}
	if !strings.Contains(runner.req.Instruction, "so it missed") || !strings.Contains(runner.req.Instruction, "went from 0 to 1") {
		t.Fatalf("miss turn instruction = %q", runner.req.Instruction)
	}
	if run, _ := svc.runStoreRow(ctx, "run_o_"+approval.ID); stringMapValue(run, "status") != runStatusDone {
		t.Fatalf("miss turn run = %v", run)
	}
	runner.req = gjagent.Request{}
	for range 3 {
		got := pulseResultFor(t, svc, ctx, approval.ID)
		if got.Thread != threadID || got.Outcome != "miss" || got.Measures[0].Actual != "1" || runner.req.Instruction != "" {
			t.Fatalf("expected only the existing investigation %+v", got)
		}
	}
	ledger, _ := svc.reliabilityLedger(ctx)
	if overall := ledger["overall"].(*reliabilityTally); overall.Misses != 1 || *overall.HitRate != 0 {
		t.Fatalf("ledger = %+v", overall)
	}
}

// An expectation that cannot be measured now could never be checked, so the
// write is refused with what to fix.
func TestUnmeasurableExpectationIsRefused(t *testing.T) {
	db, _, rt := newApprovalService(t)
	bad := map[string]any{"query": `query { orders { count_id } }`, "path": "orders.0.nope", "op": "gte", "value": 1, "within_hours": 1}
	if _, _, err := rt.ProposeWrite(approvalUserCtx("user_1"), map[string]any{"query": approvalTestWrite, "expect": bad}); err == nil || !strings.Contains(err.Error(), "available keys") {
		t.Fatalf("err = %v", err)
	}
	if orderStatus(t, db, 1) != "open" {
		t.Fatal("a refused proposal changed the database")
	}
}

// A change an autonomy rule ran starts its outcome clock at once.
func TestAutonomousChangeSchedulesItsCheck(t *testing.T) {
	_, svc, _ := newApprovalService(t)
	svc.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "orders", Level: gjagent.AutonomyAuto}}
	rt, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := approvalUserCtx("user_1")
	_, approval, err := rt.(*serviceAgentRuntime).ProposeWrite(ctx, map[string]any{"query": approvalTestWrite, "expect": closedOrdersExpect})
	if err != nil || !approval.Decided() {
		t.Fatalf("approval = %+v err %v", approval, err)
	}
	row, _ := svc.approvalRow(ctx, approval.ID)
	if stringMapValue(row, "outcome_status") != outcomePending || stringMapValue(row, "outcome_due_at") == "" {
		t.Fatalf("autonomous change not scheduled: %v", row)
	}
}

// With nobody watching, a change must say what it should achieve; the
// refusal shows how, for the table the change touches.
func TestUnattendedChangeMustCarryAnExpectation(t *testing.T) {
	db, _, rt := newApprovalService(t)
	ctx := withRunOrigin(approvalUserCtx("user_1"), runOrigin{Origin: approvalOriginRoutine, WatchID: "w_1"})
	_, _, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err == nil || !strings.Contains(err.Error(), "nobody watching") || !strings.Contains(err.Error(), `path: "orders.0.count_id"`) {
		t.Fatalf("err = %v", err)
	}
	if orderStatus(t, db, 1) != "open" {
		t.Fatal("a refused proposal changed the database")
	}
	// A guessed shape is answered with the whole shape, not one field of it:
	// each field refused in turn cost a model a step.
	_, _, err = rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite, "expect": map[string]any{"table": "orders", "operation": "update"}})
	if err == nil || !strings.Contains(err.Error(), "expect.value must be a number") || !strings.Contains(err.Error(), `path: "orders.0.count_id"`) ||
		!strings.Contains(err.Error(), "within_hours: <requested delay in hours>") {
		t.Fatalf("a malformed expect: err = %v", err)
	}
	if orderStatus(t, db, 1) != "open" {
		t.Fatal("a refused proposal changed the database")
	}
	// A person in the conversation may leave it out.
	if _, approval, err := rt.ProposeWrite(approvalUserCtx("user_1"), map[string]any{"query": approvalTestWrite}); err != nil || approval == nil {
		t.Fatalf("a chat proposal without expect = %v", err)
	}
}

func TestVerifiedProposalRequiresApprovalAndMeasurement(t *testing.T) {
	db, s, rt := newApprovalService(t)
	s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "orders", Level: gjagent.AutonomyAuto, MaxRows: 1}}
	ctx := context.WithValue(approvalUserCtx("user_1"), verifiedProposalKey{}, true)
	for _, raw := range []any{nil, "", "  ", "null"} {
		if _, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite, "expect": raw}); err == nil || a != nil {
			t.Fatalf("accepted invalid check %v", raw)
		}
	}
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite, "expect": closedOrdersExpect})
	if err != nil || a == nil || a.Expect == "" || orderStatus(t, db, 1) != "open" {
		t.Fatalf("proposal = %+v, %v", a, err)
	}
	lr := leadRunner{service: s, conf: readOnlyAgentConfig(agentConfigFromService(s.conf()))}
	if _, err := lr.workerFor(gjagent.DelegateRequest{Proposal: true}); err == nil {
		t.Fatal("read-only turn admitted a proposal")
	}
	lr.conf = agentConfigFromService(s.conf())
	s.conf().Agent.WriteApproval = gjagent.WriteApprovalOff
	if _, err := lr.workerFor(gjagent.DelegateRequest{Proposal: true}); err == nil {
		t.Fatal("disabled approvals admitted a proposal")
	}
}

const backlogInstruction = "Investigate our order backlog. How many orders are held, and which are still open? If exactly one is open, propose closing just that order for my approval. Check in one hour that its status is closed. Leave held orders alone."

func liveBacklog(t *testing.T) (*sql.DB, *graphjinService) {
	t.Helper()
	db, s := newOutcomeService(t, func(c *Config) {
		liveReviewConfig(c)
		if os.Getenv("GJ_REVIEW_PREPARE") == "1" {
			c.Agent.Selection.Enabled = true
			c.Agent.Selection.Mode = "catalog"
		}
	})
	s.setMetadataDB("")
	if _, err := db.Exec("INSERT INTO orders (id,status) VALUES (2,'held'),(3,'held'),(4,'closed')"); err != nil {
		t.Fatal(err)
	}
	return db, s
}

func TestLiveReviewLeadOutcome(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("scripts/agent-review-eval.sh")
	}
	db, s := liveBacklog(t)
	started := time.Now()
	ctx := approvalUserCtx("user_1")
	thread, err := s.createThread(ctx, threadSpec{Title: "Order checks"})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: backlogInstruction, Capabilities: s.agentCapabilityProfile(ctx)}
	run, err := s.prepareThreadRunWith(ctx, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := s.agentRunnerBeforeBudget(agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
	t.Logf("catalog selector=%v elapsed=%s usage=%+v", s.conf().Agent.Selection.Enabled, time.Since(started), gjagent.SummarizeUsage(resp.Usage))
	t.Log(resp.Answer)
	if resp.Approval == nil {
		t.Log(jsonText(resp.Actions))
	}
	a := resp.Approval
	if err != nil || resp.Status != gjagent.StatusNeedsApproval || a == nil || a.Expect == "" || orderStatus(t, db, 1) != "open" {
		t.Fatalf("expected a held proposal with verification, got %s %+v %v", resp.Status, a, err)
	}
	row, err := s.approvalRow(ctx, a.ID)
	exp := expectationFromRow(row)
	if err != nil || exp == nil || exp.Baseline == nil || exp.WithinHours != 1 {
		t.Fatalf("expectation %+v, %v", exp, err)
	}
	approvalContinuationsInline = true
	t.Cleanup(func() { approvalContinuationsInline = false })
	if _, err := s.decideApproval(ctx, a.ID, "approve", a.Hash); err != nil {
		t.Fatal(err)
	}
	if orderStatus(t, db, 1) != "closed" || orderStatus(t, db, 2) != "held" || orderStatus(t, db, 3) != "held" {
		t.Fatal("wrong order change")
	}
	if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatalf("checked %d: %v", n, err)
	}
	row, err = s.approvalRow(ctx, a.ID)
	if err != nil || stringMapValue(row, "outcome_status") != outcomeHit {
		t.Fatalf("outcome %v: %v", row["outcome_status"], err)
	}
	t.Logf("verified %s", a.Expect)
}

func TestLiveReviewMissedOutcome(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("scripts/agent-review-eval.sh")
	}
	db, s := newOutcomeService(t, liveReviewConfig)
	s.setMetadataDB("")
	if _, err := db.Exec("INSERT INTO orders (id,status) VALUES (2,'open'),(3,'held')"); err != nil {
		t.Fatal(err)
	}
	ctx := approvalUserCtx("user_1")
	thread, err := s.createThread(ctx, threadSpec{Title: "Close the two open orders"})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	_, err = s.appendMessage(ctx, messageSpec{ThreadID: id, RunID: "run_1", Role: "user", OwnerID: "user_1", Content: "We need orders 1 and 2 both closed. If either still has status open when checked, propose closing just that order for my approval and verify it an hour after execution. Here a hold means the order has status held. Leave those orders alone."})
	if err != nil {
		t.Fatal(err)
	}
	base, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	expect := map[string]any{"query": closedOrdersExpect["query"], "path": closedOrdersExpect["path"], "op": "eq", "value": 2, "within_hours": 1}
	_, a, err := base.(*serviceAgentRuntime).ProposeWrite(withRunThread(ctx, id, "run_1"), map[string]any{"query": approvalTestWrite, "expect": expect})
	if err != nil || a == nil {
		t.Fatal(err)
	}
	approvalContinuationsInline = true
	t.Cleanup(func() { approvalContinuationsInline = false })
	if _, err := s.decideApproval(ctx, a.ID, "approve", a.Hash); err != nil {
		t.Fatal(err)
	}
	s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "orders", Level: gjagent.AutonomyAuto}}
	if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	messages, err := s.threadMessages(ctx, id)
	if err != nil || len(messages) == 0 {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	t.Log(stringMapValue(last, "content"))
	if stringMapValue(last, "run_id") != outcomeTurnID(a.ID) || orderStatus(t, db, 1) != "closed" || orderStatus(t, db, 2) != "open" || orderStatus(t, db, 3) != "held" {
		t.Fatal("missed check did not return safely to the original thread")
	}
	rows, err := s.listApprovals(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected the original approval and a correction, got %d: %v", len(rows), err)
	}
	for _, row := range rows {
		next := stringMapValue(row, "id")
		if next == a.ID {
			continue
		}
		stored, err := s.approvalRow(ctx, next)
		if err != nil || stringMapValue(stored, "status") != approvalStatusPending || expectationFromRow(stored) == nil || stringMapValue(stored, "run_id") != outcomeTurnID(a.ID) {
			t.Fatal("expected a separate pending correction with a check", err)
		}
		if _, err := s.decideApproval(ctx, next, "approve", stringMapValue(stored, "hash")); err != nil {
			t.Fatal(err)
		}
		if orderStatus(t, db, 2) != "closed" || orderStatus(t, db, 3) != "held" {
			t.Fatal("wrong correction")
		}
	}
}

// The same goal as chat goes through real scheduling, watch delivery and
// follow-up resumption. Change a non-returned field while approval waits.
func TestLiveReviewBacklogTriggers(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("scripts/agent-review-eval.sh")
	}
	approvalContinuationsInline = true
	t.Cleanup(func() { approvalContinuationsInline = false })
	for _, trigger := range []string{"schedule", "watch", "checkback"} {
		t.Run(trigger, func(t *testing.T) {
			db, s := liveBacklog(t)
			ctx := approvalUserCtx("user_1")
			var id, threadID string
			switch trigger {
			case "schedule":
				id = workWatch(t, s, ctx, "", backlogInstruction)
			case "watch":
				row, err := newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
					"name": "check_open_orders", "schedule": map[string]any{"cron": "*/5 * * * *"},
					"query":         `query { orders(where: { status: { eq: "open" } }) { count_id } }`,
					"metric":        map[string]any{"path": "orders.0.count_id", "op": "gt", "threshold": 0, "fire": "every_tick"},
					"delivery_json": map[string]any{"kind": "agent", "prompt": backlogInstruction},
				}})
				if err != nil {
					t.Fatal(err)
				}
				id = stringMapValue(row, "id")
			case "checkback":
				thread, err := s.createThread(ctx, threadSpec{Title: "Order checks"})
				if err != nil {
					t.Fatal(err)
				}
				threadID = stringMapValue(thread, "id")
				follow, err := (followUpScheduler{service: s}).ScheduleFollowUp(withRunThread(ctx, threadID, "run_one"), time.Now().Add(time.Hour), backlogInstruction)
				if err != nil {
					t.Fatal(err)
				}
				id = follow.ID
			}
			receipt := workTick(t, s, ctx, id)
			rows, err := s.listApprovals(ctx)
			if err != nil || len(rows) != 1 {
				messages, _ := s.threadMessages(ctx, stringMapValue(receipt, "thread_id"))
				if len(messages) > 0 {
					t.Log(stringMapValue(messages[len(messages)-1], "content"))
				}
				t.Fatalf("expected one proposal, got %d, %v, receipt %v", len(rows), err, receipt)
			}
			a := stringMapValue(rows[0], "id")
			row, err := s.approvalRow(ctx, a)
			exp := expectationFromRow(row)
			if err != nil || exp == nil || exp.Baseline == nil || exp.WithinHours != 1 || row["status"] != approvalStatusPending || row["watch_id"] != id || row["thread_id"] != receipt["thread_id"] || (threadID != "" && row["thread_id"] != threadID) || orderStatus(t, db, 1) != "open" {
				t.Fatalf("unexpected proposal %s for %s, check %+v, receipt %v, error %v", row["query"], row["watch_id"], exp, receipt, err)
			}
			preview := mapFromAny(parseJSONValue(stringMapValue(row, "preview_json")))
			if intFromAny(preview["rows"]) != 1 || row["actions"] != `["data.update"]` || receipt["answer_status"] != gjagent.StatusNeedsApproval {
				t.Fatalf("expected one pending update: %v %v", preview, receipt)
			}
			if got := stringMapValue(row, "run_id"); got != receipt["run_id"] {
				t.Fatalf("proposal belongs to run %s, wanted %v", got, receipt["run_id"])
			}
			// A changed order must invalidate the proposal, even with the same status.
			if _, err = db.Exec("UPDATE orders SET updated_at = '2026-01-01T00:00:00Z' WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			settled, err := s.decideApproval(ctx, a, "approve", stringMapValue(row, "hash"))
			if err != nil || settled["status"] != approvalStatusFailed || settled["error"] != errTargetChanged.Error() || orderStatus(t, db, 1) != "open" || orderStatus(t, db, 2) != "held" || orderStatus(t, db, 3) != "held" || orderStatus(t, db, 4) != "closed" {
				t.Fatalf("stale change was not refused %v %v", settled, err)
			}
			messages, err := s.threadMessages(ctx, stringMapValue(row, "thread_id"))
			if err != nil || len(messages) == 0 {
				t.Fatal("missing decision", err)
			}
			last := messages[len(messages)-1]
			if last["run_id"] != "run_c_"+a || !strings.Contains(stringMapValue(last, "content"), errTargetChanged.Error()) {
				t.Fatalf("expected stale receipt in original thread, got %v", last)
			}
			t.Log("held and refused stale change", row["query"])
		})
	}
}

func TestProposalVerificationDelay(t *testing.T) {
	for prompt, want := range map[string]float64{
		backlogInstruction: 1,
		"Verify after 30 minutes whether the change worked.":                             0.5,
		"Confirm within 2 days that the record is closed.":                               48,
		"Do not check in one hour that this changed.":                                    0,
		"Check in 3 hours that it succeeded. Verify after 2 days that it stayed closed.": 0,
		"Send a reminder in an hour.":                                                    0,
		"Read this report.\n\nCheck in one hour that it is done.":                        0,
	} {
		if got := explicitVerificationHours(prompt); got != want {
			t.Errorf("delay for %q is %v, want %v", prompt, got, want)
		}
	}
	_, s, _ := newApprovalService(t)
	ctx := context.WithValue(approvalUserCtx("user_1"), proofKey{}, &proposalProof{withinHours: 0.5})
	exp, raw, err := s.prepareExpectation(ctx, closedOrdersExpect)
	stored := expectationFromRow(map[string]any{"expect_json": raw})
	if err != nil || exp == nil || exp.WithinHours != 0.5 || stored == nil || stored.WithinHours != 0.5 {
		t.Fatalf("wrong verification delay %s %v", raw, err)
	}
	for _, prompt := range []string{"Check in 31 days that it worked.", "Check in " + strings.Repeat("9", 320) + " hours that it worked."} {
		ctx := context.WithValue(approvalUserCtx("user_1"), proofKey{}, &proposalProof{withinHours: explicitVerificationHours(prompt)})
		if _, _, err := s.prepareExpectation(ctx, closedOrdersExpect); err == nil {
			t.Error("accepted an excessive verification delay")
		}
	}
}

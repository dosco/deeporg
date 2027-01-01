package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type monitorFixture struct {
	t    *testing.T
	s    *graphjinService
	db   *sql.DB
	ctx  context.Context
	rt   *serviceAgentRuntime
	args map[string]any
	id   string
}

func newMonitor(t *testing.T, checks int, recover bool) *monitorFixture {
	t.Helper()
	s, db, ctx, rt, m := metricOutcomeFixture(t, scenarioTable)
	db.SetMaxOpenConns(1)
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	f := &monitorFixture{t: t, s: s, db: db, ctx: ctx, rt: rt, args: scenarioArgs(m.ID)}
	f.exec(ddl)
	if err = s.gj().ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	floor, _, err := s.learnMetric(ctx, "", "all revenue", "sum mrr_cents on subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	req := f.request()
	req["constraints"] = []any{map[string]any{"metric_id": floor.ID, "op": "gte", "value": "1700000"}}
	req["options"].([]any)[2] = map[string]any{"name": "restore", "variables": map[string]any{"id": 1, "amount": 1460000}}
	req["monitor"] = map[string]any{"checks": checks, "recover": recover}
	req["select"] = "partial"
	req["rationale"] = "Keep a revenue floor"
	return f
}
func (f *monitorFixture) request() map[string]any {
	return f.args["expect"].(map[string]any)["scenarios"].(map[string]any)
}
func (f *monitorFixture) exec(q string) {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.ctx, q); err != nil {
		f.t.Fatal(err)
	}
}
func (f *monitorFixture) amount(id, want int) {
	f.t.Helper()
	var got int
	if err := f.db.QueryRowContext(f.ctx, "SELECT mrr_cents FROM subscriptions WHERE id=?", id).Scan(&got); err != nil || got != want {
		f.t.Fatal(got, want, err)
	}
}
func (f *monitorFixture) row(id string) map[string]any {
	f.t.Helper()
	row, err := f.s.approvalRow(f.ctx, id)
	if err != nil || row == nil {
		f.t.Fatal(id, err)
	}
	return row
}
func (f *monitorFixture) history(id string) *core.DecisionHistory {
	f.t.Helper()
	row := f.row(id)
	h := f.s.scenarioHistory(f.ctx, row, time.Now())
	if h == nil {
		f.t.Fatalf("no history for %s status %v outcome %v", id, row["status"], row["outcome_status"])
	}
	return h
}
func (f *monitorFixture) start() {
	f.t.Helper()
	out, ap, err := f.rt.ProposeWrite(f.ctx, f.args)
	if err != nil || ap == nil {
		f.t.Fatal(err, out)
	}
	f.id = ap.ID
	if h := f.history(ap.ID); h.Monitor == nil || h.Monitor.EveryHours != 2 || !strings.Contains(ap.Summary, "all limits") || strings.HasSuffix(ap.Summary, ".") {
		f.t.Fatal(h, ap.Summary)
	}
	if _, err = f.s.decideApproval(f.ctx, ap.ID, "approve", ap.Hash); err != nil {
		f.t.Fatal(err)
	}
	f.amount(2, 290000)
}
func (f *monitorFixture) sweep(at time.Time, want int) {
	f.t.Helper()
	if n, err := f.s.sweepOutcomeChecks(f.ctx, at); err != nil || n != want {
		f.t.Fatal(n, err)
	}
}
func (f *monitorFixture) count(want int) {
	f.t.Helper()
	if approvals, err := f.s.listApprovals(f.ctx); err != nil || len(approvals) != want {
		f.t.Fatal(len(approvals), err)
	}
}

func TestScenarioMonitorRecovery(t *testing.T) {
	f := newMonitor(t, 3, true)
	f.start()
	at := time.Now().Add(3 * time.Hour)
	stale := f.row(f.id)
	f.sweep(at, 1)
	if _, ok := f.s.claimOutcomeCheck(f.ctx, stale, at); ok {
		t.Fatal("old job stole next scheduled check")
	}
	f.sweep(at.Add(time.Hour), 0)
	h := f.history(f.id)
	if len(h.Events) != 4 || h.Events[3].Kind != "hit" || len(h.Events[3].Measures) != 2 || h.Events[3].Measures[1].Actual != "1750000" || f.row(f.id)["outcome_status"] != outcomePending {
		t.Fatalf("first check %+v", h.Events)
	}
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	f.sweep(at.Add(3*time.Hour), 1)
	f.sweep(at.Add(7*time.Hour), 0)
	f.count(2)
	h = f.history(f.id)
	if len(h.Events) != 5 || h.RecoveryStatus != "proposed" || h.RecoveryApproval == "" {
		t.Fatalf("recovery %q %q events %+v", h.RecoveryStatus, h.RecoveryApproval, h.Events)
	}
	e := h.Events[4]
	if e.Kind != "miss" || !e.Measures[0].Check.Met || e.Measures[1].Check.Met || e.Measures[1].Check.Gap != "50000" || e.Measures[1].Difference != "-100000" || e.Measures[1].Actual != "1650000" {
		t.Fatal(e)
	}
	child := f.row(h.RecoveryApproval)
	next := f.history(h.RecoveryApproval)
	if child["status"] != "pending" || next.RecoveryOf != f.id || next.Selection != "restore" || len(next.Events) != 1 || next.Comparison.Best != "restore" || !next.Comparison.Complete || child["hash"] == f.row(f.id)["hash"] {
		t.Fatal(child["status"], next)
	}
	f.amount(1, 1360000)
	for _, ctx := range []context.Context{withAgentCaller(f.ctx), approvalUserCtx("bob")} {
		if _, err := f.s.decideApproval(ctx, next.ID, "approve", stringMapValue(child, "hash")); err == nil {
			t.Fatal("untrusted approval")
		}
	}
	if _, err := f.s.decideApproval(f.ctx, next.ID, "approve", stringMapValue(f.row(f.id), "hash")); err == nil {
		t.Fatal("reused original approval")
	}
	f.amount(1, 1360000)
	if _, err := f.s.decideApproval(f.ctx, next.ID, "approve", stringMapValue(child, "hash")); err != nil {
		t.Fatal(err)
	}
	f.amount(1, 1460000)
	if _, err := f.s.decideApproval(f.ctx, next.ID, "approve", stringMapValue(child, "hash")); err == nil {
		t.Fatal("double approval")
	}
	if got := f.history(next.ID); got.Events[2].Receipt == nil || got.Events[2].Receipt.ID == h.Events[2].Receipt.ID {
		t.Fatal("missing independent receipt")
	}
	if f.history(f.id).Events[4].Kind != "miss" {
		t.Fatal("parent rewritten")
	}
}
func TestScenarioMonitorSchedule(t *testing.T) {
	for _, tc := range []string{"complete", "observe_only", "infeasible", "changed_definition", "disabled", "rejected", "stale", "scope", "no_receipt", "tampered"} {
		t.Run(tc, func(t *testing.T) {
			f := newMonitor(t, 2, tc != "observe_only")
			f.start()
			at := time.Now().Add(3 * time.Hour)
			if tc == "complete" {
				f.sweep(at, 1)
				f.sweep(at.Add(24*time.Hour), 1)
				f.sweep(at.Add(48*time.Hour), 0)
				h := f.history(f.id)
				if len(h.Events) != 5 || h.Events[4].Kind != "hit" || f.row(f.id)["outcome_status"] != "hit" {
					t.Fatal(h.Events)
				}
				f.count(1)
				return
			}
			f.exec("UPDATE subscriptions SET mrr_cents=310000 WHERE id=2")
			switch tc {
			case "infeasible":
				f.exec("UPDATE subscriptions SET mrr_cents=100000 WHERE id=1")
			case "changed_definition":
				if _, _, err := f.s.learnMetric(f.ctx, "", "all revenue", "sum mrr_cents on subscriptions where status = past_due"); err != nil {
					t.Fatal(err)
				}
			case "disabled":
				f.s.conf().Agent.ReadOnly = true
			case "no_receipt":
				f.exec("UPDATE _graphjin_approvals SET result_json='{}'")
			case "tampered":
				f.exec("UPDATE _graphjin_approvals SET summary_json=replace(summary_json,'Keep a revenue floor','changed')")
			}
			f.sweep(at, 1)
			row := f.row(f.id)
			if tc == "changed_definition" || tc == "no_receipt" || tc == "tampered" {
				if row["outcome_status"] != outcomeError || f.s.scenarioHistory(f.ctx, row, time.Now()) != nil {
					t.Fatal(row["outcome_status"])
				}
				f.count(1)
				return
			}
			h := f.history(f.id)
			if h.Events[3].Kind != "miss" || h.Events[3].Measures[0].Actual != "310000" {
				t.Fatal(h.Events)
			}
			if expected, stop := map[string]string{"observe_only": "", "infeasible": "infeasible", "disabled": "unavailable"}[tc]; stop {
				if h.RecoveryApproval != "" || h.RecoveryStatus != expected {
					t.Fatal(h.RecoveryStatus)
				}
				f.count(1)
				return
			}
			child := f.row(h.RecoveryApproval)
			if tc == "scope" {
				for _, ctx := range []context.Context{approvalUserCtx("bob"), core.WithRequestAccess(f.ctx, core.RequestAccess{Sources: map[string]bool{}})} {
					view := f.s.authorizedApproval(ctx, row, time.Now())
					if view["decision_history"] != nil || strings.Contains(mustMarshalString(view), "scenario_checks") || strings.Contains(mustMarshalString(view), h.RecoveryApproval) {
						t.Fatal("private observation leaked")
					}
				}
				return
			}
			action, want := "reject", "rejected"
			if tc == "stale" {
				f.exec("UPDATE subscriptions SET mrr_cents=1400000 WHERE id=1")
				action, want = "approve", "failed"
			}
			result, err := f.s.decideApproval(f.ctx, h.RecoveryApproval, action, stringMapValue(child, "hash"))
			if err != nil || result["status"] != want {
				t.Fatal(err, result)
			}
			f.amount(2, 310000)
		})
	}
}

func TestScenarioMonitorCrashAndClaim(t *testing.T) {
	f := newMonitor(t, 1, true)
	f.start()
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	at := time.Now().Add(3 * time.Hour)
	old, ok := f.s.claimOutcomeCheck(f.ctx, f.row(f.id), at)
	if !ok {
		t.Fatal("claim")
	}
	f.exec("CREATE TRIGGER interrupt_draft BEFORE INSERT ON _graphjin_approvals BEGIN SELECT RAISE(ABORT,'crash'); END")
	f.s.checkOutcome(f.ctx, old, at)
	f.count(1)
	if f.row(f.id)["outcome_status"] != outcomeChecking {
		t.Fatal("partial settlement")
	}
	f.exec("DROP TRIGGER interrupt_draft")
	second, ok := f.s.claimOutcomeCheck(f.ctx, f.row(f.id), at.Add(outcomeClaimStale+time.Minute))
	if !ok {
		t.Fatal("takeover")
	}
	f.s.checkOutcome(f.ctx, old, at)
	f.count(1)
	f.s.checkOutcome(f.ctx, second, at.Add(outcomeClaimStale+time.Minute))
	f.s.checkOutcome(f.ctx, old, at)
	f.count(2)
	f.amount(1, 1360000)
	if f.history(f.id).RecoveryApproval == "" {
		t.Fatal("missing proposal")
	}
}

func TestScenarioMonitorInputs(t *testing.T) {
	f := newMonitor(t, 1, true)
	for _, bad := range []any{map[string]any{}, map[string]any{"checks": 33}, map[string]any{"checks": -1}, map[string]any{"checks": 1.5}, map[string]any{"checks": 1, "approve": true}, map[string]any{"checks": 1, "recover": "yes"}} {
		f.request()["monitor"] = bad
		if _, a, err := f.rt.ProposeWrite(f.ctx, f.args); a != nil || err == nil {
			t.Fatal(bad, a, err)
		}
	}
	f.request()["monitor"] = map[string]any{"checks": 2}
	for _, hours := range []float64{0.01, 361} {
		f.args["expect"].(map[string]any)["within_hours"] = hours
		if _, a, err := f.rt.ProposeWrite(f.ctx, f.args); a != nil || !errors.Is(err, errScenarioMonitor) {
			t.Fatal(hours, a, err)
		}
	}
	f.count(0)
}

func TestScenarioMonitorConcurrentSettlement(t *testing.T) {
	f := newMonitor(t, 2, true)
	f.s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: gjagent.CapabilityActionDataUpdate, Table: "subscriptions", Level: gjagent.AutonomyAuto, MaxRows: 1}}
	f.start()
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	at := time.Now().Add(3 * time.Hour)
	claimed, ok := f.s.claimOutcomeCheck(f.ctx, f.row(f.id), at)
	if !ok {
		t.Fatal("claim")
	}
	// Even duplicate deliveries with the *same* claim must only publish
	// one recovery. No matching autonomy rule can apply it.
	var wg sync.WaitGroup
	ready := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-ready
			f.s.checkOutcome(f.ctx, claimed, at)
		})
	}
	close(ready)
	wg.Wait()
	f.count(2)
	h := f.history(f.id)
	if len(h.Events) != 4 || h.Events[3].Kind != "miss" || h.RecoveryStatus != "proposed" || f.row(h.RecoveryApproval)["status"] != approvalStatusPending {
		t.Fatal(h)
	}
	f.amount(1, 1360000)
}

func TestScenarioMonitorDamagedJournal(t *testing.T) {
	f := newMonitor(t, 2, true)
	f.start()
	at := time.Now().Add(3 * time.Hour)
	f.sweep(at, 1)
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	f.exec("UPDATE _graphjin_approvals SET summary_json=json_set(summary_json,'$.scenario_checks','damaged')")
	f.sweep(at.Add(3*time.Hour), 1)
	f.sweep(at.Add(24*time.Hour), 0)
	row := f.row(f.id)
	if row["outcome_status"] != outcomeError || !strings.Contains(stringMapValue(row, "summary_json"), "damaged") || f.s.scenarioHistory(f.ctx, row, at) != nil {
		t.Fatal("invalid journal must stop the schedule and preserve the evidence")
	}
	f.count(1)
	f.amount(1, 1360000)
}

func TestScenarioMonitorGuide(t *testing.T) {
	f := newMonitor(t, 3, true)
	b, err := os.ReadFile("../docs/SCENARIOS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(b), "## Monitor every limit and propose recovery")
	_, example, _ := strings.Cut(section, "```json\n")
	example, _, _ = strings.Cut(example, "\n```")
	primary := f.args["expect"].(map[string]any)["metric_id"].(string)
	secondary := f.request()["constraints"].([]any)[0].(map[string]any)["metric_id"].(string)
	example = strings.NewReplacer("OVERDUE_REVISION", primary, "REVENUE_REVISION", secondary).Replace(example)
	f.args = nil
	if err = json.Unmarshal([]byte(example), &f.args); err != nil {
		t.Fatal(err)
	}
	f.start()
	at := time.Now().Add(3 * time.Hour)
	f.sweep(at, 1)
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	f.sweep(at.Add(2*time.Hour), 1)
	h := f.history(f.id)
	if h.Monitor.Checks != 3 || !h.Monitor.Recover || h.RecoveryStatus != "proposed" || h.Events[4].Measures[1].Check.Gap != "50000" || f.history(h.RecoveryApproval).Selection != "restore" {
		t.Fatal(h)
	}
	f.amount(1, 1360000)
}

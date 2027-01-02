package serv

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestObjectiveRecoveryGuard(t *testing.T) {
	for _, reason := range []string{"reject", "changed_capacity", "paused", "different_definition", "new_tick", "metric_removed"} {
		t.Run(reason, func(t *testing.T) {
			f := newObjectiveFixture(t, 2)
			f.save(t)
			row := f.proposal(t)
			id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
			decision := "approve"
			switch reason {
			case "reject":
				decision = "reject"
			case "changed_capacity", "new_tick":
				if _, err := f.db.Exec("UPDATE pcb_lots SET machine_minutes=85 WHERE id=3"); err != nil {
					t.Fatal(err)
				}
				if reason == "new_tick" {
					if st := f.tick(t, 1); !st.Breached || st.Objective.ApprovalID != "" || st.Objective.Rejected != 2 {
						t.Fatal(st)
					}
					if _, err := f.db.Exec("UPDATE pcb_lots SET machine_minutes=10 WHERE id=3"); err != nil {
						t.Fatal(err)
					}
				}
			case "paused", "different_definition":
				patch := map[string]any{"enabled": false}
				if reason == "different_definition" {
					f.m["threshold"] = "70"
					patch = map[string]any{"metric": f.m}
				}
				if _, err := newWatchControlPlane(f.s).mutateRow(f.ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "update", Where: map[string]any{"id": map[string]any{"eq": f.id}}, Input: patch}); err != nil {
					t.Fatal(err)
				}
			case "metric_removed":
				if err := f.s.undoMetric(f.ctx, "", stringMapValue(f.m, "metric_id")); err != nil {
					t.Fatal(err)
				}
				if state := f.tick(t, 0); state.Objective.Status != "unavailable" || state.HasValue || state.LastError == "" {
					t.Fatal(state)
				}
			}
			result, err := f.s.decideApproval(f.ctx, id, decision, hash)
			if reason == "reject" {
				if err != nil || result["status"] != approvalStatusRejected {
					t.Fatal(err, result)
				}
				f.tick(t, 0)
			} else if err == nil && result["status"] != approvalStatusFailed {
				t.Fatal("stale decision", result)
			}
			if _, err = f.s.decideApproval(f.ctx, id, "repair", hash); err == nil {
				t.Fatal("generic repair bypass")
			}
			var station string
			if err = f.db.QueryRow("SELECT station FROM pcb_lots WHERE id=2").Scan(&station); err != nil || station != "queue" {
				t.Fatal(station, err)
			}
			f.count(t, 1)
		})
	}
}

func TestObjectiveProactive(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	f.m["threshold"] = "75"
	f.m["objective"].(map[string]any)["when"] = "even_when_healthy"
	f.save(t)
	st := f.tick(t, 1)
	if st.Breached || st.Objective.Status != "opportunity" || st.Objective.ApprovalID == "" {
		t.Fatal(st)
	}
	f.count(t, 1)
	f.tick(t, 0)
	f.check(t, 0)
}

func TestObjectiveDrift(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	f.m["threshold"] = "75"
	f.save(t)
	if st := f.tick(t, 0); st.Breached || st.Objective.Status != "healthy" || st.Objective.Trials != 0 {
		t.Fatal(st)
	}
	if _, err := f.db.Exec("UPDATE pcb_lots SET panels=52 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	f.proposal(t)
	if _, err := f.db.Exec("UPDATE pcb_lots SET panels=42 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if st := f.tick(t, 1); st.Breached || st.Objective.Status != "healthy" || st.Objective.ApprovalID != "" {
		t.Fatal(st)
	}
	f.count(t, 1)
}

func TestObjectiveSameTick(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	f.save(t)
	row, err := f.s.internalWatchStoreRow(f.ctx, f.id)
	if err != nil {
		t.Fatal(err)
	}
	sched, err := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
	if err != nil {
		t.Fatal(err)
	}
	now := f.due.Add(time.Second)
	failed := &watchMetricReading{State: watchMetricState{LastCheckedAt: formatWatchFireTime(f.due), Objective: &watchObjectiveState{Status: "unavailable"}}, Err: errObjectiveUnavailable}
	if claimed, e := f.s.commitWatchCheckpoint(f.ctx, f.s.scheduleTickWrite(row, sched.next(now), failed, time.Time{})); e != nil || !claimed {
		t.Fatal(claimed, e)
	}
	for _, want := range []bool{true, false} {
		inserted, _, e := f.s.fireWatchSchedule(f.ctx, row, sched, stringMapValue(row, "next_fire_at"), f.due, now)
		if e != nil || inserted != want {
			t.Fatal(inserted, e)
		}
	}
	f.count(t, 1)
}

func TestObjectiveClaim(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	f.save(t)
	if _, err := f.db.Exec("CREATE TRIGGER deny_proposal BEFORE INSERT ON _graphjin_approvals BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.sweepWatchSchedules(f.ctx, f.due.Add(time.Second)); err == nil {
		t.Fatal("missed interrupted checkpoint")
	}
	f.count(t, 0)
	if st := metricWatchState(t, f.s, f.ctx, f.id); st.Objective.Fingerprint != "" {
		t.Fatal(st)
	}
	if _, err := f.db.Exec("DROP TRIGGER deny_proposal"); err != nil {
		t.Fatal(err)
	}
	row, err := f.s.internalWatchStoreRow(f.ctx, f.id)
	if err != nil {
		t.Fatal(err)
	}
	sched, err := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	fired := make(chan bool, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			inserted, _, e := f.s.fireWatchSchedule(f.ctx, row, sched, stringMapValue(row, "next_fire_at"), f.due, f.due.Add(time.Second))
			if e != nil {
				t.Error(e)
			}
			fired <- inserted
		}()
	}
	wg.Wait()
	close(fired)
	count := 0
	for ok := range fired {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatal("fired", count, metricWatchState(t, f.s, f.ctx, f.id))
	}
	events, err := f.s.internalStoreAllRows(f.ctx, f.s.storeQuery("watch_events", "id data_json"))
	if err != nil || len(events) != 1 || !strings.Contains(jsonMapString(events[0], "data_json"), "projected") {
		t.Fatal(events, err)
	}
	f.count(t, 1)
	f.check(t, 0)
}

func TestObjectiveValidation(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	for _, input := range []map[string]any{
		{"query": "query{pcb_lots{id}}"},
		{"variables_json": map[string]any{"key": 1}},
		{"condition_js": "true"},
		{"lifecycle": "ephemeral"},
		{"delivery_json": map[string]any{"kind": "inbox", "digest": map[string]any{"window": "1h"}}},
		{"delivery_json": map[string]any{"kind": "agent", "prompt": "do it"}},
	} {
		input["metric"] = f.m
		if input["query"] == nil {
			input["query"] = nil
		}
		if _, err := insertMetricWatch(t, f.s, f.ctx, "invalid", input); err == nil {
			t.Errorf("accepted %v", input)
		}
	}
	for _, bad := range []map[string]any{{"when": "auto"}, {"automatic": true}, {"prefer": "ascending"}, {"constraints": []any{map[string]any{"metric_id": "x", "op": "lte", "threshold": 1.2}}}, {"actions": []any{}}, {"actions": nil}, {"constraints": nil}} {
		spec := map[string]any{"when": "even_when_healthy", "prefer": "min"}
		for k, v := range bad {
			spec[k] = v
		}
		m := map[string]any{"metric_id": "x", "op": "lte", "threshold": "1", "objective": spec}
		if _, _, err := parseWatchMetricInput(m); err == nil {
			t.Fatal("accepted", m)
		}
	}
	for _, ctx := range []struct {
		who   string
		agent bool
	}{{"bob", false}, {"alice", true}} {
		c := approvalUserCtx(ctx.who)
		if ctx.agent {
			c = withAgentCaller(c)
		}
		if _, err := insertMetricWatch(t, f.s, c, "denied", map[string]any{"query": nil, "metric": f.m}); err == nil {
			t.Fatal("unauthorized watch")
		}
	}
	f.count(t, 0)
}

func TestObjectiveIntegerBounds(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	bound := f.m["objective"].(map[string]any)["constraints"].([]any)[0].(map[string]any)
	for _, field := range []map[string]any{f.m, bound} {
		field["threshold"] = float64(1 << 53)
		if _, _, err := f.s.watchMetricInput(f.ctx, f.m); err == nil {
			t.Fatal("accepted an unsafe unquoted integer")
		}
		field["threshold"] = "9007199254740993"
	}
	m, _, err := f.s.watchMetricInput(f.ctx, f.m)
	if err != nil || m.Threshold != "9007199254740993" || m.Objective.Constraints[0].Threshold != "9007199254740993" {
		t.Fatal(m, err)
	}
}

func TestObjectiveWatchAPI(t *testing.T) {
	for _, mode := range []string{"raw", "fluent"} {
		t.Run(mode, func(t *testing.T) {
			f := newObjectiveFixture(t, 2)
			var res *core.Result
			var err error
			if mode == "raw" {
				g, ok := core.LookupGuide("go:objectives")
				if !ok {
					t.Fatal("missing guide")
				}
				_, query, found := strings.Cut(g.Limits[0], "mutation {")
				if !found {
					t.Fatal("missing watch example")
				}
				res, err = f.s.gj().GraphQL(f.ctx, "mutation {"+query, nil, nil)
			} else {
				res, err = gql.From("gj_watch").Insert(gql.Values{"name": "inspection_target", "schedule": gql.Values{"cron": "*/15 * * * *", "timezone": "UTC"}, "metric": gql.Values{"metric_name": "queued panels", "op": "lte", "threshold": "44", "objective": gql.Values{"when": "on_drift", "prefer": "min", "constraints": []any{gql.Values{"metric_name": "inspection time", "op": "lte", "threshold": "90"}}}}, "delivery_json": gql.Values{"kind": "inbox"}}).Returning("id", "status", "enabled", "metric_state", "next_fire_at").Run(f.ctx, f.s.gj())
			}
			if err != nil || res == nil || len(res.Errors) != 0 {
				t.Fatal(err, res)
			}
			var data struct {
				Watch struct{ ID string } `json:"gj_watch"`
			}
			if json.Unmarshal(res.Data, &data) != nil || data.Watch.ID == "" {
				t.Fatal(string(res.Data))
			}
			f.id = data.Watch.ID
			row, err := f.s.internalWatchStoreRow(f.ctx, f.id)
			if err != nil {
				t.Fatal(err)
			}
			m, ok := parseWatchMetricJSON(jsonMapString(row, "metric_json"))
			if !ok || m.MetricID != f.m["metric_id"] || m.Threshold != "44" || len(m.Objective.Constraints) != 1 {
				t.Fatal(m)
			}
			setWatchNextFire(t, f.db, f.id, f.due)
			f.proposal(t)
		})
	}
}

// This is the mixed fluent and raw comparison from docs/OBJECTIVES.md.
func TestObjectiveInspectionExample(t *testing.T) {
	f := newObjectiveFixture(t, 2)
	queue, vars, err := gql.Outcome(gql.From("pcb_lots").Database("app").
		Where(gql.Eq("station", "queue")).Select("sum_panels")).AtMost(44).Build()
	if err != nil {
		t.Fatal(err)
	}
	o := core.Objective{
		Source: "app", Improve: true,
		Measures: []core.ScenarioMeasure{
			{Name: "queued", Prefer: "min", Outcome: core.ReviewQuery{
				Query: queue.String(), Variables: vars,
			}},
			{Name: "minutes", Outcome: core.ReviewQuery{
				Query: `query @outcome(at_most:90) {
					pcb_lots(where:{station:{eq:"inspect"}}) @database(name:"app") {
						sum_machine_minutes
					}
				}`,
			}},
		},
	}
	report, err := f.s.gj().DiscoverOpportunities(f.ctx, o)
	if err != nil || report.Trials != 2 || report.Rejected != 1 || report.Recommendation == nil {
		t.Fatal(report, err)
	}
	winner := report.Recommendation
	if string(winner.Step.ID) != "2" || winner.Projected.Metrics[0].Total != "42" || winner.Projected.Metrics[1].Total != "80" {
		t.Fatal(winner)
	}
	f.check(t, 0)
	f.count(t, 0)
}

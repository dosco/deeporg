package serv

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

type objectiveFixture struct {
	s   *graphjinService
	db  *sql.DB
	ctx context.Context
	d   scenarioDomain
	m   map[string]any
	id  string
	due time.Time
}

func newObjectiveFixture(t *testing.T, index int, config ...func(*Config)) *objectiveFixture {
	t.Helper()
	d := scenarioDomains[index]
	changes := []struct {
		field         string
		before, after any
	}{{"reviewer", "unassigned", "team"}, {"shift_no", 2, 1}, {"station", "queue", "inspect"}, {"matched", 0, 1}}
	change := changes[index]
	s, db, ctx := newMetricFixture(t, func(c *Config) {
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations = true
		c.MCP.IncludeToolsWithAgent = true
		c.MCP.AllowRawQueries = true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		c.Core.Tables = append(c.Core.Tables, core.Table{Name: d.table, Source: "app", ScenarioSafe: true})
		c.GoalPlanning.Actions = []GoalActionConfig{{Name: "assign", GoalTableConfig: GoalTableConfig{Source: "app", Table: d.table}, Require: map[string]any{change.field: change.before}, Set: map[string]any{change.field: change.after}}}
		for _, edit := range config {
			edit(c)
		}
	}, d.seed)
	// Set the source units before learning metrics. Both coffee metrics
	// measure the same column, and an entry count needs no column unit.
	var measures []measureBinding
	seen := make(map[string]bool)
	for i, m := range []domainMeasure{d.primary, d.limit} {
		fields := strings.Fields(m.formula)
		if fields[0] == "sum" && !seen[fields[1]] {
			seen[fields[1]] = true
			measures = append(measures, measureBinding{Database: "app", Schema: "main", Table: d.table, Column: fields[1], Unit: d.units[i]})
		}
	}
	if err := s.saveOperating(ctx, "installation", operatingLayer{operatingSettings: operatingSettings{Measures: measures}}); err != nil {
		t.Fatal(err)
	}
	saved := d.metrics(t, s, ctx)
	if saved[0].Rule.Unit != d.units[0] {
		t.Fatal("primary unit", saved[0].Rule.Unit)
	}
	ops := map[string]string{"at_most": "lte", "at_least": "gte"}
	m := map[string]any{"metric_id": saved[0].ID, "op": ops[d.primary.bound], "threshold": d.primary.target, "objective": map[string]any{"when": "on_drift", "prefer": d.prefer, "constraints": []any{map[string]any{"metric_id": saved[1].ID, "op": ops[d.limit.bound], "threshold": d.limit.target}}}}
	return &objectiveFixture{s: s, db: db, ctx: ctx, m: m, d: d, due: time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)}
}
func (f *objectiveFixture) save(t *testing.T) {
	t.Helper()
	row, err := insertMetricWatch(t, f.s, f.ctx, "standing", map[string]any{"query": nil, "metric": f.m})
	if err != nil {
		t.Fatal(err)
	}
	f.id = stringMapValue(row, "id")
	setWatchNextFire(t, f.db, f.id, f.due)
	f.count(t, 0)
}
func (f *objectiveFixture) count(t *testing.T, n int) {
	t.Helper()
	if approvals, err := f.s.listApprovals(f.ctx); err != nil || len(approvals) != n {
		t.Fatalf("approvals %d want %d: %v", len(approvals), n, err)
	}
}
func (f *objectiveFixture) tick(t *testing.T, want int) watchMetricState {
	t.Helper()
	result, err := f.s.sweepWatchSchedules(f.ctx, f.due.Add(time.Second))
	f.due = f.due.Add(5 * time.Minute)
	state := metricWatchState(t, f.s, f.ctx, f.id)
	if err != nil || result.Fired != want || state.Objective == nil {
		t.Fatalf("sweep %+v: %v, state %+v %+v", result, err, state, state.Objective)
	}
	return state
}
func (f *objectiveFixture) proposal(t *testing.T) map[string]any {
	t.Helper()
	st := f.tick(t, 1)
	if !st.Breached || st.Objective.Status != "drift" || st.Objective.Trials != 2 || st.Objective.Rejected != 1 || st.Objective.ApprovalID == "" {
		t.Fatal(st, st.Objective)
	}
	f.count(t, 1)
	row, err := f.s.approvalRow(f.ctx, st.Objective.ApprovalID)
	if err != nil || row["status"] != approvalStatusPending || !strings.Contains(approvalSummaryText(row), fmt.Sprintf("(%d)", f.d.winner)) {
		t.Fatal(row, err)
	}
	return row
}
func (f *objectiveFixture) check(t *testing.T, idx int) {
	t.Helper()
	m := mustWatchMetric(t, f.m)
	o, e := f.s.resolveObjective(f.ctx, m)
	if e != nil {
		t.Fatal(e)
	}
	for i, b := range []domainMeasure{f.d.primary, f.d.limit} {
		r, e := f.s.readMetricOutcome(f.ctx, "", o.Measures[i].Outcome)
		if e != nil || r.Current.Total != b.totals[idx] {
			t.Fatalf("%s %s want %s: %v", b.name, r.Current.Total, b.totals[idx], e)
		}
	}
}
func TestObjectiveDomains(t *testing.T) {
	for i, d := range scenarioDomains {
		t.Run(d.name, func(t *testing.T) {
			f := newObjectiveFixture(t, i)
			// The artifact store and the business data share this single
			// connection. The final comparison must join the goal transaction.
			f.db.SetMaxOpenConns(1)
			ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
			defer cancel()
			f.ctx = ctx
			f.save(t)
			row := f.proposal(t)
			f.tick(t, 0)
			f.count(t, 1)
			f.check(t, 0)
			id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
			for _, other := range []context.Context{approvalUserCtx("bob"), withAgentCaller(f.ctx)} {
				if _, err := f.s.decideApproval(other, id, "approve", hash); err == nil {
					t.Fatal("unauthorized approval")
				}
			}
			if _, err := f.s.decideApproval(f.ctx, id, "approve", "wrong"); err == nil {
				t.Fatal("bad proof")
			}
			result, e := f.s.decideApproval(f.ctx, id, "approve", hash)
			if e != nil || result["status"] != approvalStatusExecuted {
				t.Fatalf("approval %v %v", result, e)
			}
			f.check(t, d.winner)
			if _, err := f.s.decideApproval(f.ctx, id, "approve", hash); err == nil {
				t.Fatal("reapplied")
			}
			if state := f.tick(t, 1); state.Breached || state.Objective.Status != "healthy" || state.Objective.ApprovalID != "" {
				t.Fatal(state)
			}
			f.tick(t, 0)
			f.count(t, 1)
		})
	}
}

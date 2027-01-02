package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

func TestFeasibilityJointPlan(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	// The two new orders must both be paid. Express shipping costs less
	// but misses the paid-count constraint. Already paid orders may ship.
	if _, err := db.Exec("INSERT INTO orders VALUES(3,2,'new')"); err != nil {
		t.Fatal(err)
	}
	o.Measures[1].Outcome.Query = `query @outcome(at_least:3){orders(where:{status:{eq:"paid"}}){count_id}}`
	q := core.ObjectiveSearch{Source: o.Source, Measures: o.Measures}
	r, err := g.PlanObjectives(ctx, q)
	if err != nil || r.Status != "feasible" || r.Trials != 17 || len(r.Choices) != 18 || len(r.Frontier) != 1 || r.Best != r.Frontier[0] {
		t.Fatal(r, err)
	}
	for _, c := range r.Choices {
		seen := map[string]bool{}
		for _, step := range c.Steps {
			if seen[string(step.ID)] {
				t.Fatal("double assignment", c)
			}
			seen[string(step.ID)] = true
		}
		if c.Name == r.Best && (len(c.Steps) != 2 || c.Cost != 2 || !seen["1"] || !seen["3"] || c.Metrics[1].Total != "3") {
			t.Fatal(c)
		}
	}
	again, err := g.PlanObjectives(ctx, q)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("unstable snapshot", err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM orders WHERE status='new'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	q.MaxTrials = 16
	if limited, e := g.PlanObjectives(ctx, q); e != nil || limited.Status != "limited" || limited.Best != "" || len(limited.Choices)+len(limited.Conflicts)+len(limited.Limits) > 0 {
		t.Fatal(limited, e)
	}
	q.MaxTrials = 0
	q.MaxSteps = 1
	if single, e := g.PlanObjectives(ctx, q); e != nil || single.Status != "infeasible" || single.Trials != 5 || len(single.Conflicts) != 2 || single.Limits[0].Witness != "" || single.Best != "" {
		t.Fatal(single, e)
	}
	q.MaxSteps = 2
	restricted, _ := core.WithGoalPolicy(ctx, core.GoalPolicy{AllowedActions: []string{"express"}})
	if x, e := g.PlanObjectives(restricted, q); e != nil || x.Status != "infeasible" || x.Trials != 3 || x.Limits[1].Gap != "2" {
		t.Fatal(x, e)
	}
	q.Actions = []string{}
	if x, e := g.PlanObjectives(ctx, q); e != nil || x.Trials != 0 || x.Status != "infeasible" {
		t.Fatal(x, e)
	}
	q.Actions = []string{"accept"}
	q.Measures = q.Measures[:1]
	q.Measures[0].Prefer = ""
	q.Measures[0].Outcome.Query = `query @outcome(at_most:2){orders(where:{status:{eq:"new"}}){count_id}}`
	if x, e := g.PlanObjectives(ctx, q); e != nil || x.Best != "baseline" || x.Trials != 3 || x.Limits[0].Headroom != "2" {
		t.Fatal(x, e)
	}
}

func TestFeasibilitySafety(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	q := core.ObjectiveSearch{Source: o.Source, Measures: o.Measures}
	expectError := func(c context.Context, query core.ObjectiveSearch, want error) {
		t.Helper()
		r, e := g.PlanObjectives(c, query)
		if e == nil || want != nil && !errors.Is(e, want) || !reflect.DeepEqual(r, core.FeasibilityReport{}) {
			t.Fatal(r, e)
		}
	}
	budget, _ := core.WithDatabaseCallBudget(ctx, 1)
	expectError(budget, q, core.ErrDatabaseCallBudgetExceeded)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	expectError(cancelled, q, context.Canceled)
	p, _ := core.WithGoalPolicy(ctx, core.GoalPolicy{Require: []core.GoalFact{{Source: "main", Table: "orders", ID: 2, Values: map[string]any{"status": "paid"}}}})
	expectError(p, q, nil)
	for _, bad := range []core.ObjectiveSearch{{}, {Source: "main", Measures: o.Measures, MaxSteps: 5}, {Source: "main", Measures: o.Measures, MaxTrials: 33}, {Source: "main", Measures: o.Measures, Actions: []string{"bad name"}}, {Source: "main", Measures: append(o.Measures, o.Measures...)}} {
		expectError(ctx, bad, nil)
	}
	for k, v := range map[string]string{"waiting": "-1", "wrong": "5", "ready": "1e1"} {
		bad := q
		bad.Reserve = map[string]string{k: v}
		expectError(ctx, bad, core.ErrObjectiveSearch)
	}
	unsafe, _, user := fixture(t, core.OptionSetStateMachines(goalMachine()))
	if _, err := unsafe.PlanObjectives(user, q); !errors.Is(err, core.ErrObjectiveSearch) {
		t.Fatal(err)
	}
	readOnly := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"main": false}})
	if x, e := g.PlanObjectives(readOnly, q); e != nil || x.Trials != 0 || x.Best != "" {
		t.Fatal(x, e)
	}
	// A failure after a successful trial must discard every result and let
	// another caller immediately reuse the single SQLite connection.
	if _, e := db.Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON orders WHEN new.status='paid' BEGIN SELECT RAISE(ABORT,'blocked'); END`); e != nil {
		t.Fatal(e)
	}
	expectError(ctx, q, nil)
	var n int
	if e := db.QueryRow("SELECT count(*) FROM orders WHERE status='shipped'").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestFeasibilityMultipleTables(t *testing.T) {
	db, e := sql.Open("sqlite3", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, e = db.Exec(`CREATE TABLE jobs(id INTEGER PRIMARY KEY, phase TEXT);
 CREATE TABLE parts(id INTEGER PRIMARY KEY, phase TEXT);
 INSERT INTO jobs VALUES(1,'open'); INSERT INTO parts VALUES(1,'free');`); e != nil {
		t.Fatal(e)
	}
	conf := &core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Tables: []core.Table{{Name: "jobs", Source: "main", ScenarioSafe: true}, {Name: "parts", Source: "main", ScenarioSafe: true}}}
	one := core.StateMachine{Source: "main", Table: "jobs", Column: "phase", Initial: "open", Transitions: []core.StateTransition{{Name: "beginJob", From: "open", To: "started"}}}
	two := core.StateMachine{Source: "main", Table: "parts", Column: "phase", Initial: "free", Transitions: []core.StateTransition{{Name: "reservePart", From: "free", To: "held"}}}
	q := core.ObjectiveSearch{Source: "main", Measures: []core.ScenarioMeasure{
		{Name: "started", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:1){jobs(where:{phase:{eq:"started"}}){count_id}}`}},
		{Name: "held", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:1){parts(where:{phase:{eq:"held"}}){count_id}}`}},
	}}
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	for _, cost := range []int{2, math.MaxInt} {
		g, err := core.NewGraphJin(conf, db, core.OptionSetStateMachines(one, two), core.OptionSetGoalCosts(map[string]int{"beginJob": cost}))
		if err != nil {
			t.Fatal(err)
		}
		r, err := g.PlanObjectives(ctx, q)
		g.Close()
		if cost == math.MaxInt {
			if !errors.Is(err, core.ErrObjectiveSearch) || r.Best != "" {
				t.Fatal(r, err)
			}
		} else if err != nil || r.Status != "feasible" || r.Trials != 3 || r.Best == "" || r.Choices[2].Cost != 3 || !r.Choices[2].Eligible {
			t.Fatal(r, err)
		}
	}
}

// Two queues independently prefer the largest job. On the same machine those
// choices conflict. Compare the feasible trade-offs in both priority orders.
func TestFeasibilitySharedCapacity(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE lots(id INTEGER PRIMARY KEY, stage TEXT, urgent INTEGER, standard INTEGER, minutes INTEGER);
 INSERT INTO lots VALUES(1,'queued',40,0,60),(2,'queued',20,0,30),(3,'queued',0,50,60),(4,'queued',0,25,30)`); err != nil {
		t.Fatal(err)
	}
	cfg := &core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Tables: []core.Table{{Name: "lots", Source: "main", ScenarioSafe: true}}}
	machine := core.StateMachine{Source: "main", Table: "lots", Column: "stage", Initial: "queued", Transitions: []core.StateTransition{{Name: "inspect", From: "queued", To: "assigned"}}}
	g, err := core.NewGraphJin(cfg, db, core.OptionSetStateMachines(machine))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	urgent := core.ScenarioMeasure{Name: "urgent", Prefer: "max", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:20){lots(where:{stage:{eq:"assigned"}}){sum_urgent}}`}}
	standard := core.ScenarioMeasure{Name: "standard", Prefer: "max", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:25){lots(where:{stage:{eq:"assigned"}}){sum_standard}}`}}
	minutes := core.ScenarioMeasure{Name: "time", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:90){lots(where:{stage:{eq:"assigned"}}){sum_minutes}}`}}
	for _, test := range []struct {
		first, second core.ScenarioMeasure
		key1, key2    string
	}{{urgent, standard, "1", "4"}, {standard, urgent, "2", "3"}} {
		q := core.ObjectiveSearch{Source: "main", Measures: []core.ScenarioMeasure{test.first, test.second, minutes}}
		r, err := g.PlanObjectives(ctx, q)
		if err != nil || r.Status != "feasible" || r.Trials != 15 || len(r.Frontier) != 2 || r.Best == "" || r.Limits[2].Headroom != "30" {
			t.Fatal(r, err)
		}
		for _, c := range r.Choices {
			if c.Name == r.Best && (len(c.Steps) != 2 || string(c.Steps[0].ID) != test.key1 || string(c.Steps[1].ID) != test.key2 || c.Metrics[2].Total != "90") {
				t.Fatal(c)
			}
		}
		q.Reserve = map[string]string{"time": "31"}
		r, err = g.PlanObjectives(ctx, q)
		if err != nil || r.Status != "infeasible" || len(r.Conflicts) != 1 || len(r.Conflicts[0]) != 3 || r.Limits[2].Gap != "1" || r.Limits[2].RequiredLimit != "91" || r.Limits[2].MaxReserve != "30" {
			t.Fatal(r, err)
		}
		q.Reserve = map[string]string{"urgent": "21"}
		r, err = g.PlanObjectives(ctx, q)
		if err != nil || r.Status != "infeasible" {
			t.Fatal(r, err)
		}
		for _, l := range r.Limits {
			if l.Name == "urgent" && (l.Gap != "1" || l.RequiredLimit != "19" || l.MaxReserve != "20") {
				t.Fatal(l)
			}
		}
	}
	// Every proper prefix must be rolled back even when a deeper trial
	// fails. A trigger on the third assignment changes an earlier row.
	if _, err := db.Exec(`CREATE TRIGGER change_prior AFTER UPDATE OF stage ON lots
	WHEN NEW.id=3 AND NEW.stage='assigned' AND (SELECT count(*) FROM lots WHERE stage='assigned')=3
	BEGIN UPDATE lots SET stage='queued' WHERE id=1; END`); err != nil {
		t.Fatal(err)
	}
	q := core.ObjectiveSearch{Source: "main", Measures: []core.ScenarioMeasure{urgent, standard, minutes}}
	if r, e := g.PlanObjectives(ctx, q); !errors.Is(e, core.ErrMatchCount) || !reflect.DeepEqual(r, core.FeasibilityReport{}) {
		t.Fatalf("inconsistent prefix returned a report: %+v %v", r, e)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM lots WHERE stage='queued'").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}

}

package gql_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

func TestPlanEvidence(t *testing.T) {
	g, db, ctx, o := objectiveEngine(t)
	q := core.ObjectiveSearch{Source: o.Source, Measures: o.Measures}
	r, e, err := g.ExplainObjectives(ctx, q)
	if err != nil || r.Best == "" || e.Fingerprint == "" || len(e.Rules) != 2 {
		t.Fatal(r, e.Rules, err)
	}
	plain, err := g.PlanObjectives(ctx, q)
	if err != nil || !reflect.DeepEqual(r, plain) {
		t.Fatal("planner divergence", err)
	}
	for _, c := range r.Choices {
		for _, m := range c.Metrics {
			v, err := e.Calculation(c.Name, m.Name)
			if err != nil || v.VerifyArithmetic() != nil || !reflect.DeepEqual(m.Check, v.Check) || m.Total != v.Current.Total {
				t.Fatal(c.Name, m.Name, v, err)
			}
		}
	}
	if _, err = e.Calculation("missing", "ready"); !errors.Is(err, core.ErrPlanEvidence) {
		t.Fatal(err)
	}
	if _, err = e.Calculation(r.Best, "missing"); !errors.Is(err, core.ErrPlanEvidence) {
		t.Fatal(err)
	}
	valid, err := e.Calculation(r.Best, "ready")
	if err != nil || len(valid.Contributions) != 2 {
		t.Fatal(valid, err)
	}
	for _, tamper := range []func(*core.OutcomeReport){
		func(v *core.OutcomeReport) { v.Current.Total = "9" },
		func(v *core.OutcomeReport) { v.Current.Rows++ },
		func(v *core.OutcomeReport) { v.Baseline.Total = "42" },
		func(v *core.OutcomeReport) { v.Delta = "1.0" },
		func(v *core.OutcomeReport) { v.Contributions[0].After = "0" },
		func(v *core.OutcomeReport) { v.Contributions[0].Kind = "left" },
		func(v *core.OutcomeReport) { v.Contributions[1].ID = v.Contributions[0].ID },
		func(v *core.OutcomeReport) { v.Check.Met = !v.Check.Met },
		func(v *core.OutcomeReport) { v.Check.Gap = "-1" },
	} {
		v, _ := e.Calculation(r.Best, "ready")
		tamper(&v)
		if v.VerifyArithmetic() == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
	raw, _ := json.Marshal(e)
	var detached core.PlanEvidence
	if json.Unmarshal(raw, &detached) != nil {
		t.Fatal("metadata")
	}
	if _, err = detached.Calculation(r.Best, "ready"); err == nil {
		t.Fatal("trusted serialized evidence")
	}
	if _, _, err = g.VerifyObjectives(ctx, q, e.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if _, _, err = g.VerifyObjectives(ctx, q, "forged"); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal(err)
	}
	// Change a contributor's identity but leave all sums and counts unchanged.
	if _, err = db.Exec("UPDATE orders SET id=22 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if x, y, err := g.VerifyObjectives(ctx, q, e.Fingerprint); !errors.Is(err, core.ErrReviewedDataChanged) || x.Best != "" || y.Fingerprint != "" {
		t.Fatal(x, y, err)
	}
	if _, _, err = g.VerifyObjectives(ctx, q, ""); err == nil {
		t.Fatal("missing fingerprint")
	}
	tight, _ := core.WithDatabaseCallBudget(ctx, 1)
	if _, x, err := g.ExplainObjectives(tight, q); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) || x.Fingerprint != "" {
		t.Fatal(x, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, x, err := g.ExplainObjectives(cancelled, q); err == nil || x.Fingerprint != "" {
		t.Fatal(x, err)
	}
	q.MaxTrials = 1
	if x, y, err := g.ExplainObjectives(ctx, q); err != nil || x.Status != "limited" || y.Fingerprint != "" {
		t.Fatal(x, y, err)
	}
	if db.Stats().InUse != 0 {
		t.Fatal("connection leaked")
	}
}

func TestPlanEvidenceScenarios(t *testing.T) {
	_, _, _, target, p := scenarioFixture(t)
	// A registered state machine forbids this direct edit. Use an explicitly
	// safe ordinary table to check the same raw and fluent outcomes.
	_, db, c := fixture(t)
	engine, err := core.NewGraphJin(&core.Config{Sources: []core.SourceConfig{{Name: "main", Type: "sqlite", Kind: "database", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Tables: []core.Table{{Name: "orders", Source: "main", ScenarioSafe: true}}}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	r, e, err := engine.ExplainScenarios(c, target, p)
	if err != nil || r.Best != "process" || e.Fingerprint == "" {
		t.Fatal(r, err)
	}
	for _, opt := range r.Options {
		for _, m := range opt.Metrics {
			v, err := e.Calculation(opt.Name, m.Name)
			if err != nil || v.VerifyArithmetic() != nil || v.Current.Total != m.Total {
				t.Fatal(opt, v, err)
			}
		}
	}
	if _, err = e.Calculation("missing", "paid"); err == nil {
		t.Fatal("no targets")
	}
}

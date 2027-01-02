package core

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
)

var ErrPlanEvidence = errors.New("decision evidence requires a complete search and a measured choice")

// PlanEvidence lives only for the authorized caller of one search. Reopen
// with a fresh search and compare Fingerprint before interpreting a choice ID.
// It is a change detector, never a credential or permission to execute.
type PlanEvidence struct {
	Fingerprint string         `json:"fingerprint,omitempty"`
	Rules       []DecisionRule `json:"rules,omitempty"`
	names       []string
	specs       []outcomeSpec
	values      map[string][]outcomeSet
	hashes      map[string]string
}

type DecisionRule struct {
	Name      string `json:"name"`
	Table     string `json:"table"`
	Key       string `json:"key"`
	Aggregate string `json:"aggregate"`
	Column    string `json:"column"`
}

func (e *PlanEvidence) begin(specs []outcomeSpec, base []outcomeSet, hash string) {
	if e == nil {
		return
	}
	e.specs = specs
	e.values = make(map[string][]outcomeSet)
	e.hashes = make(map[string]string)
	e.record("baseline", base, hash)
}

func (e *PlanEvidence) record(name string, values []outcomeSet, hash string) {
	if e == nil {
		return
	}
	e.values[name], e.hashes[name] = values, hash
}

func (e *PlanEvidence) seal(ctx context.Context, measures []ScenarioMeasure, input, report any) error {
	scope, err := mutationReviewScope(ctx, nil)
	if err != nil {
		return err
	}
	for i, s := range e.specs {
		e.names = append(e.names, measures[i].Name)
		e.Rules = append(e.Rules, DecisionRule{measures[i].Name, s.table, s.key, s.op, s.column})
	}
	raw, err := json.Marshal([]any{"decision-evidence-v1", scope, input, report, e.Rules, e.hashes})
	if err != nil {
		return err
	}
	if !SourceAccessStillCurrent(ctx) {
		return ErrReviewedDataChanged
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	e.Fingerprint = receiptHash(raw)
	return nil
}

// Calculation returns a fresh copy of all visible summands, including zeros,
// exits and unchanged rows. No database read, re-ranking or model is involved.
func (e PlanEvidence) Calculation(choice, measure string) (OutcomeReport, error) {
	rows, ok := e.values[choice]
	if !ok || e.Fingerprint == "" {
		return OutcomeReport{}, ErrPlanEvidence
	}
	for i, name := range e.names {
		if name != measure || i >= len(rows) {
			continue
		}
		current := rows[i]
		current.reading.Label = choice
		var before *outcomeSet
		if choice != "baseline" {
			b := e.values["baseline"][i]
			b.reading.Label = "baseline"
			before = &b
		}
		return e.specs[i].reconcile(before, current), nil
	}
	return OutcomeReport{}, ErrPlanEvidence
}

// VerifyArithmetic independently checks a full contribution list against
// the readings and bound. This does not authenticate provenance or freshness.
// Sparse change-only reports (such as MetricChange) require the omitted rows.
func (r OutcomeReport) VerifyArithmetic() error {
	bad := ErrPlanEvidence
	count := strings.HasPrefix(r.Measure, "count_")
	if len(r.Contributions) > 2*maxOutcomeRows || (!count && !strings.HasPrefix(r.Measure, "sum_")) || r.Measure == "sum_" || r.Measure == "count_" {
		return bad
	}
	s := outcomeSpec{source: r.Source, schema: r.Schema, table: r.Table}
	if r.Check != nil {
		c := r.Check
		if len(c.Target) > 82 {
			return bad
		}
		n, ok := new(big.Int).SetString(c.Target, 10)
		if !ok || n.String() != c.Target || (c.Operator != "at_least" && c.Operator != "at_most") {
			return bad
		}
		s.boundOp, s.bound = c.Operator, c.Target
	}
	var old, now big.Int
	seen := map[string]bool{}
	base, cur := outcomeSet{values: map[string]string{}}, outcomeSet{values: map[string]string{}}
	add := func(key, v string, set *outcomeSet, total *big.Int) bool {
		if v == "" {
			return true
		}
		if len(v) > 1024 {
			return false
		}
		n, ok := new(big.Int).SetString(v, 10)
		if !ok || n.String() != v || count && v != "1" {
			return false
		}
		total.Add(total, n)
		set.values[key] = v
		return true
	}
	for _, row := range r.Contributions {
		key := string(goalScalar(row.ID))
		if key == "" || key != string(row.ID) || seen[key] || row.Before == "" && row.After == "" || r.Baseline == nil && row.Before != "" {
			return bad
		}
		seen[key] = true
		if !add(key, row.Before, &base, &old) || !add(key, row.After, &cur, &now) {
			return bad
		}
	}
	if len(base.values) > maxOutcomeRows || len(cur.values) > maxOutcomeRows {
		return bad
	}
	var before *outcomeSet
	if r.Baseline != nil {
		base.reading = OutcomeReading{r.Baseline.Label, len(base.values), old.String()}
		if base.reading != *r.Baseline {
			return bad
		}
		before = &base
	}
	cur.reading = OutcomeReading{r.Current.Label, len(cur.values), now.String()}
	expected := s.reconcile(before, cur)
	if cur.reading != r.Current || r.Delta != expected.Delta || !reflect.DeepEqual(r.Check, expected.Check) {
		return bad
	}
	for i, c := range r.Contributions {
		want := expected.Contributions[i]
		if string(c.ID) != string(want.ID) || c.Kind != want.Kind || c.Delta != want.Delta {
			return bad
		}
	}
	return nil
}

// ExplainObjectives collects the arithmetic for all tested choices in the
// original search transaction. A limited result has no inspectable evidence.
func (g *GraphJin) ExplainObjectives(ctx context.Context, q ObjectiveSearch) (FeasibilityReport, PlanEvidence, error) {
	var e PlanEvidence
	r, err := g.planObjectives(ctx, q, &e)
	if err == nil && r.Status != "limited" {
		err = e.seal(ctx, q.Measures, q, r)
	}
	if err != nil {
		return FeasibilityReport{}, PlanEvidence{}, err
	}
	return r, e, nil
}

// VerifyObjectives repeats the whole search with current permissions, including
// rejected alternatives. Never use a previous result as an input to ranking.
func (g *GraphJin) VerifyObjectives(ctx context.Context, q ObjectiveSearch, fingerprint string) (FeasibilityReport, PlanEvidence, error) {
	if fingerprint == "" {
		return FeasibilityReport{}, PlanEvidence{}, ErrPlanEvidence
	}
	r, e, err := g.ExplainObjectives(ctx, q)
	if err == nil && e.Fingerprint != fingerprint {
		return FeasibilityReport{}, PlanEvidence{}, ErrReviewedDataChanged
	}
	return r, e, err
}

// ExplainScenarios is the equivalent evidence view for explicit bindings.
// Incomplete searches produce no inspectable evidence.
func (g *GraphJin) ExplainScenarios(ctx context.Context, targets RowReview, plan ScenarioPlan) (ScenarioReport, PlanEvidence, error) {
	var e PlanEvidence
	engine, err := g.getEngine()
	if err != nil {
		return ScenarioReport{}, e, err
	}
	plan.RequireSafeTable = true
	r, err := g.runScenarioSnapshot(ctx, targets, scenarioReview{plan: plan, evidence: &e})
	if err == nil && engine != g.Load() {
		err = ErrReviewedDataChanged
	}
	if err != nil {
		return ScenarioReport{}, PlanEvidence{}, err
	}
	if !r.Complete {
		return r, PlanEvidence{}, nil
	}
	if err = e.seal(ctx, plan.Measures, []any{targets.Source, targets.Namespace, targets.Root, plan}, r); err != nil {
		return ScenarioReport{}, PlanEvidence{}, err
	}
	return r, e, nil
}

package core

import (
	"context"
	"encoding/json"
	"slices"
)

// ObjectiveProjection includes the direct change to the measurements and a
// separate search from the projected state. Actions can appear or disappear.
// Lost references Before, Gained references After. Plan numbers are local.
type ObjectiveProjection struct {
	Impact         MetricAnalysis      `json:"impact"`
	Before         FeasibilityReport   `json:"before"`
	After          FeasibilityReport   `json:"after"`
	Protection     ObjectiveProtection `json:"protection"`
	BeforeEvidence PlanEvidence        `json:"before_evidence"`
	AfterEvidence  PlanEvidence        `json:"after_evidence"`
}

type objectiveProjection struct {
	q      ObjectiveSearch
	result ObjectiveProjection
}

// ProjectObjectives re-discovers eligible assignments on both sides of a
// filtered edit inside one rollback-only transaction. As with AnalyzeImpact,
// derive targets from the same mutation. The edit does not reserve capacity.
func (g *GraphJin) ProjectObjectives(ctx context.Context, targets RowReview, mutation string, q ObjectiveSearch) (ObjectiveProjection, error) {
	var zero ObjectiveProjection
	if err := q.validate(ctx); err != nil {
		return zero, err
	}
	if q.Source != targets.Source || q.Namespace != targets.Namespace {
		return zero, ErrObjectiveSearch
	}
	engine, err := g.getEngine()
	if err != nil {
		return zero, err
	}
	p := objectiveProjection{q: q}
	a := &p.result
	a.Impact = MetricAnalysis{Kind: "projected", Table: targets.Root}
	plan := ScenarioPlan{RequireSafeTable: true, Mutation: mutation, Measures: q.Measures, Options: []ScenarioOption{{Name: "edit", Variables: targets.Variables}}}
	_, err = g.runScenarioSnapshot(ctx, targets, scenarioReview{plan: plan, analysis: &a.Impact, projection: &p})
	if err != nil {
		return zero, err
	}
	if g.Load() != engine || !SourceAccessStillCurrent(ctx) {
		return zero, ErrReviewedDataChanged
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	if a.Before.Status == "limited" || a.After.Status == "limited" {
		return ObjectiveProjection{Protection: ObjectiveProtection{Status: "unknown"}}, nil
	}
	if err = a.BeforeEvidence.seal(ctx, q.Measures, q, a.Before); err != nil {
		return zero, err
	}
	if err = a.AfterEvidence.seal(ctx, q.Measures, []any{q, a.BeforeEvidence.Fingerprint, mutation, targets.Variables}, a.After); err != nil {
		return zero, err
	}
	a.Protection = comparePossibilities(a.Before, a.After)
	return *a, nil
}

func (p *objectiveProjection) search(ctx context.Context, s *scenarioSnapshot, after bool) error {
	search := scenarioSnapshot{g: s.g, engine: s.engine, db: s.db, tx: s.tx, requireSafe: true, target: RowReview{Source: p.q.Source, Namespace: p.q.Namespace}}
	a := &p.result
	report, proof := &a.Before, &a.BeforeEvidence
	if after {
		if a.Before.Status == "limited" {
			return nil
		}
		report, proof = &a.After, &a.AfterEvidence
	}
	var err error
	*report, err = search.searchObjectives(ctx, p.q, proof)
	return err
}

// Compare sets by registered action and record, never by ordinal, total or
// winner. A different order of visible records cannot create a new option.
func comparePossibilities(before, after FeasibilityReport) ObjectiveProtection {
	key := func(c ObjectiveChoice) string {
		var steps []string
		for _, s := range c.Steps {
			b, _ := json.Marshal([]any{s.Source, s.Schema, s.Table, s.ID, s.Action})
			steps = append(steps, string(b))
		}
		slices.Sort(steps)
		b, _ := json.Marshal(steps)
		return string(b)
	}
	a, b := map[string]bool{}, map[string]bool{}
	var p ObjectiveProtection
	for _, c := range before.Choices {
		if c.Eligible {
			p.Before++
			a[key(c)] = true
		}
	}
	for _, c := range after.Choices {
		if !c.Eligible {
			continue
		}
		k := key(c)
		b[k] = true
		if !a[k] {
			p.Gained = append(p.Gained, c.Name)
		}
		var rows []ObjectiveRow
		for _, step := range c.Steps {
			rows = append(rows, objectiveRow(step))
		}
		p.include(rows)
	}
	for _, c := range before.Choices {
		if c.Eligible && !b[key(c)] {
			p.Lost = append(p.Lost, c.Name)
		}
	}
	p.classify()
	return p
}

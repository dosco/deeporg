package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// Objective describes one current primary outcome and up to three constraints.
// Every outcome has a bound. The primary preference determines the direction
// of improvement. Set Improve to look for gains even while all bounds hold.
// A nil Actions slice considers every eligible registered action.
type Objective struct {
	Source, Namespace string
	Measures          []ScenarioMeasure
	Improve           bool
	Actions           []string
}

// ObjectiveReport distinguishes an unmet objective from an incomplete search.
// A recommendation describes a simulated change, never permission to apply it.
type ObjectiveReport struct {
	Status         string         `json:"status"`
	Current        ScenarioResult `json:"current"`
	Trials         int            `json:"trials"`
	Rejected       int            `json:"rejected"`
	Recommendation *Opportunity   `json:"recommendation,omitempty"`
	Fingerprint    string         `json:"fingerprint"`
}

type Opportunity struct {
	Step      GoalStep       `json:"step"`
	Projected ScenarioResult `json:"projected"`
}

var ErrObjective = errors.New("objective requires current bounded outcomes and an explicitly scenario-safe primary table")

// DiscoverOpportunities checks each visible primary-table row, including those
// outside today's aggregate. Only single, fixed, local actions are tried.
func (g *GraphJin) DiscoverOpportunities(ctx context.Context, o Objective) (ObjectiveReport, error) {
	engine, err := g.getEngine()
	if err != nil {
		return ObjectiveReport{}, err
	}
	db, ok := engine.GetDatabase(o.Source)
	if !ok || !scenarioSource(db) {
		return ObjectiveReport{}, ErrObjective
	}
	owned, err := db.beginReviewedTransaction(ctx)
	if err != nil {
		return ObjectiveReport{}, err
	}
	var report ObjectiveReport
	err = owned.runPreview(ctx, func(c context.Context) error {
		var e error
		report, e = g.objectiveTx(c, engine, db, owned.tx, o)
		return e
	})
	if err != nil {
		return ObjectiveReport{}, err
	}
	return report, nil
}

// VerifyOpportunityTx repeats the full comparison on the transaction supplied
// by WithGoalStepCheck. The host must still check its own standing instruction.
func (g *GraphJin) VerifyOpportunityTx(ctx context.Context, db *sql.DB, tx *sql.Tx, o Objective, fingerprint string, step GoalStep) error {
	engine, err := g.getEngine()
	if err != nil {
		return err
	}
	source, ok := engine.GetDatabase(o.Source)
	if !ok || !scenarioSource(source) || db != source.db || tx == nil || fingerprint == "" {
		return ErrObjective
	}
	report, err := g.objectiveTx(ctx, engine, source, tx, o)
	if err != nil {
		return err
	}
	if report.Fingerprint != fingerprint || report.Recommendation == nil || !report.Recommendation.Matches(step) {
		return ErrReviewedDataChanged
	}
	return nil
}

// Matches allows a different GraphQL alias, but no different effects or guards.
func (o Opportunity) Matches(step GoalStep) bool {
	s := o.Step
	return s.Source == step.Source && s.Schema == step.Schema && s.Table == step.Table && sameGoalValue(s.ID, step.ID) && s.Action == step.Action && s.Cost == step.Cost &&
		maps.EqualFunc(s.Before, step.Before, sameGoalValue) && maps.EqualFunc(s.After, step.After, sameGoalValue)
}

func (g *GraphJin) objectiveTx(ctx context.Context, engine *graphjinEngine, db *dbContext, tx *sql.Tx, o Objective) (report ObjectiveReport, err error) {
	if g.Load() != engine || ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil || len(o.Measures) == 0 || len(o.Measures) > 4 || o.Measures[0].Prefer == "" || len(o.Actions) > maxGoalActions {
		return report, ErrObjective
	}
	if p := goalPolicyFrom(ctx); p != nil && len(p.facts) > 0 {
		return report, errGoalPolicy
	}
	for _, name := range o.Actions {
		if !graph.ValidName(name) {
			return report, ErrObjective
		}
	}
	ctx = WithoutDataCache(withSourceAccessTransaction(ctx, db.db, tx))
	ctx, err = WithDatabaseCallBudget(ctx, 1024)
	if err != nil {
		return report, err
	}
	defer func() {
		if databaseCallDenied(ctx) {
			err = errors.Join(err, ErrDatabaseCallBudgetExceeded)
		}
	}()
	s := scenarioSnapshot{g: g, engine: engine, db: db, tx: tx, requireSafe: true, target: RowReview{Source: o.Source, Namespace: o.Namespace}}
	ctx, cancel, err := s.bindMeasures(ctx, o.Measures)
	defer cancel()
	if err != nil {
		return report, err
	}
	for i, m := range s.measures {
		if m.boundOp == "" || i > 0 && o.Measures[i].Prefer != "" || m.historical {
			return report, ErrObjective
		}
		if h := engine.managedQueryHandlers[o.Source]; h != nil {
			for _, table := range h.ManagedQueryTables() {
				if strings.EqualFold(table.Name, m.table) {
					return report, ErrObjective
				}
			}
		}
	}
	primary := s.measures[0]
	s.target.Root, s.target.Keys = primary.table, []string{primary.key}
	if !s.safeTable(primary.schema, primary.table) {
		return report, ErrObjective
	}
	scope, err := mutationReviewScope(ctx, nil)
	if err != nil {
		return report, err
	}
	base, proof, err := s.read(ctx)
	if err != nil {
		return report, err
	}
	plan := ScenarioPlan{Measures: o.Measures}
	report.Current = s.evaluate(plan, "baseline", 0, base, base)
	report.Status = "healthy"
	if !report.Current.Eligible {
		report.Status = "drift"
	}
	evidence := []any{"objective-v1", scope, o, proof}
	if p := goalPolicyFrom(ctx); p != nil {
		evidence = append(evidence, p.digest)
	}
	if !report.Current.Eligible || o.Improve {
		candidates, limited, err := s.objectiveActions(ctx, o)
		if err != nil {
			return report, err
		}
		if limited {
			report.Status = "limited"
		} else {
			for _, a := range candidates {
				step := a.step(a.row.current)
				result, hash, e := s.tryOpportunity(ctx, a, plan, base)
				if e != nil {
					return report, e
				}
				report.Trials++
				evidence = append(evidence, []any{step, a.action.generation, a.variables, hash})
				if !result.Eligible {
					report.Rejected++
					continue
				}
				best := report.Current
				if report.Recommendation != nil {
					best = report.Recommendation.Projected
				}
				// Candidates are already in cost, action and key order. On a tie
				// keep the incumbent, including the option of doing nothing.
				if best.Eligible {
					delta := outcomeDelta(best.Metrics[0].Total, result.Metrics[0].Total)
					if delta == "0" || (delta[0] == '-') != (o.Measures[0].Prefer == "min") {
						continue
					}
				}
				report.Recommendation = &Opportunity{Step: step, Projected: result}
				if report.Current.Eligible {
					report.Status = "opportunity"
				}
			}
		}
	}
	if g.Load() != engine || !SourceAccessStillCurrent(ctx) {
		return report, ErrReviewedDataChanged
	}
	report.Fingerprint = goalDigest(evidence, report)
	if report.Fingerprint == "" {
		return report, ErrObjective
	}
	return report, ctx.Err()
}

const maxObjectiveRows = 64
const maxObjectiveTrials = 32

func (s *scenarioSnapshot) objectiveActions(ctx context.Context, o Objective) ([]*goalAction, bool, error) {
	m := s.measures[0]
	// Reuse the outcome compiler's independent count and key reconciliation.
	// Both identifiers were resolved and authorized by bindMeasures.
	if !graph.ValidName(m.key) {
		return nil, false, ErrObjective
	}
	doc, err := ParseDocument(fmt.Sprintf("query @outcome { %s%s { count(column:%s) } }", m.table, dataTableLocation(m.source, m.schema), m.key))
	if err != nil {
		return nil, false, err
	}
	st, err := s.state(ctx, doc, nil)
	if err != nil {
		return nil, false, err
	}
	d, err := st.dataDirectives()
	if err != nil {
		return nil, false, err
	}
	spec, err := st.resolveOutcomeOn(ctx, false, d, s.tx)
	if err != nil {
		return nil, false, err
	}
	pool := *s
	pool.measures = []outcomeSpec{spec}
	values, _, err := pool.read(ctx)
	if errors.Is(err, ErrOutcomeLimit) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	ids := values[0].values
	if len(ids) > maxObjectiveRows {
		return nil, true, nil
	}
	vis := metadataVisibility{s.engine, ctx, st.role, true}
	actions := s.engine.visibleActions(ctx, vis)
	var candidates []*goalAction
	for _, key := range slices.Sorted(maps.Keys(ids)) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		r := &goalRow{id: json.RawMessage(key), name: m.table}
		if err := st.resolveGoalTable(graph.Field{Name: m.table}, r, vis, m.source, m.schema); err != nil {
			return nil, false, err
		}
		fields := goalValues{m.key: nil}
		for _, info := range actions {
			if !goalPolicyFrom(ctx).permits(info.Name) || o.Actions != nil && !slices.Contains(o.Actions, info.Name) {
				continue
			}
			a := st.inferGoalAction(ctx, r, vis, s.engine.actions[info.Name])
			if a == nil {
				continue
			}
			r.candidates = append(r.candidates, a)
			maps.Copy(fields, a.guards)
			maps.Copy(fields, a.effects)
			if len(fields) > maxGoalFields || len(r.candidates) > maxGoalActions {
				return nil, true, nil
			}
		}
		if len(r.candidates) == 0 {
			continue
		}
		if err := r.buildGoalRead(fields); err != nil {
			return nil, false, err
		}
		r.current, err = st.readGoalRow(ctx, r, s.tx)
		if err != nil {
			return nil, false, err
		}
		for f := range fields {
			if r.current[f] == nil {
				return nil, false, errGoalRow
			}
		}
		if err := st.filterGoalPermissions(ctx, r); err != nil {
			return nil, false, err
		}
		for _, a := range r.candidates {
			r.want = a.guards
			if !r.satisfied() {
				continue
			}
			r.want = a.effects
			if r.satisfied() {
				continue
			}
			candidates = append(candidates, a)
			if len(candidates) > maxObjectiveTrials {
				return nil, true, nil
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b *goalAction) int {
		if a.action.goalCost != b.action.goalCost {
			return a.action.goalCost - b.action.goalCost
		}
		return strings.Compare(a.action.spec.Name, b.action.spec.Name)
	})
	return candidates, false, nil
}

func (s *scenarioSnapshot) tryOpportunity(ctx context.Context, a *goalAction, plan ScenarioPlan, base []outcomeSet) (ScenarioResult, string, error) {
	var values []outcomeSet
	var fingerprint string
	s.doc = a.action.spec.Document
	err := withMutationSavepoint(ctx, s.tx, s.db.dbtype, func(c context.Context, _ *sql.Tx) error {
		write := c
		if a.action.transition != nil {
			write = context.WithValue(c, stateTransitionKey{}, a.action.transition)
		}
		if e := s.trialUpdate(write, a.variables, true, true); e != nil {
			return e
		}
		st, e := s.state(c, a.row.read, a.row.vars)
		if e != nil {
			return e
		}
		if e = st.authorizeDataRole(c); e != nil {
			return e
		}
		after, e := st.readGoalRow(c, a.row, s.tx)
		if e != nil {
			return e
		}
		expected := maps.Clone(a.row.current)
		maps.Copy(expected, a.effects)
		if !maps.EqualFunc(expected, after, sameGoalValue) {
			return ErrMatchCount
		}
		values, fingerprint, e = s.read(c)
		if e != nil {
			return e
		}
		return errTrialRollback
	})
	if err != errTrialRollback {
		return ScenarioResult{}, "", err
	}
	return s.evaluate(plan, a.action.spec.Name, 1, base, values), fingerprint, nil
}

package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// ObjectiveSearch compares sets of actions across measured tables on one
// source. A nil Actions permits all otherwise eligible actions. Measures are
// ordered by priority. Bounds constrain the final snapshot, not the ranking.
// MaxSteps defaults to 4 independent assignments, MaxTrials to 32 sets.
type ObjectiveSearch struct {
	Source, Namespace string
	Measures          []ScenarioMeasure
	Actions           []string
	// Reserve tightens named bounds by a nonnegative integer in their stored
	// units, e.g. extra minutes needed for a rush job. It changes no readings.
	Reserve             map[string]string
	MaxSteps, MaxTrials int
}

// FeasibilityReport describes a bounded search, never a write authorization.
// Choices starts with the unchanged baseline. Best, Frontier and limit witnesses
// reference choice names. Limited results deliberately carry no conclusions.
type FeasibilityReport struct {
	Status    string            `json:"status"` // feasible, infeasible or limited
	MaxSteps  int               `json:"max_steps"`
	Trials    int               `json:"trials"`
	Choices   []ObjectiveChoice `json:"choices,omitempty"`
	Best      string            `json:"best,omitempty"`
	Frontier  []string          `json:"frontier,omitempty"`
	Conflicts [][]string        `json:"conflicts,omitempty"`
	Limits    []ObjectiveLimit  `json:"limits,omitempty"`
}

type ObjectiveChoice struct {
	ScenarioResult
	Steps []GoalStep `json:"steps,omitempty"`
	Cost  int        `json:"cost"`
}

// ObjectiveLimit gives the tightest attainable bound with every OTHER bound
// held fixed. An absent witness means the other bounds already conflict.
// A positive Gap is a hypothetical change to that bound, never permission.
type ObjectiveLimit struct {
	Name          string `json:"name"`
	Witness       string `json:"witness,omitempty"`
	Attainable    string `json:"attainable,omitempty"`
	Gap           string `json:"gap,omitempty"`
	Headroom      string `json:"headroom,omitempty"`
	Original      string `json:"original,omitempty"`
	Reserve       string `json:"reserve,omitempty"`
	RequiredLimit string `json:"required_limit,omitempty"`
	MaxReserve    string `json:"max_reserve,omitempty"`
}

var ErrObjectiveSearch = errors.New("objective search requires 1–4 current local measures, scenario-safe actions, 1–4 steps and 1–32 trials")

// PlanObjectives tests every allowed subset of distinct rows up to MaxSteps.
// Each assignment must be possible at baseline. This does not model arbitrary
// orderings or transitions enabled by another step. Trials always roll back.
func (g *GraphJin) PlanObjectives(ctx context.Context, q ObjectiveSearch) (FeasibilityReport, error) {
	return g.planObjectives(ctx, q, nil)
}

func (q *ObjectiveSearch) validate(ctx context.Context) error {
	if q.MaxSteps == 0 {
		q.MaxSteps = 4
	}
	if q.MaxTrials == 0 {
		q.MaxTrials = maxObjectiveTrials
	}
	if len(q.Reserve) > len(q.Measures) || len(q.Measures) < 1 || len(q.Measures) > 4 || len(q.Actions) > maxGoalActions || q.MaxSteps < 1 || q.MaxSteps > 4 || q.MaxTrials < 1 || q.MaxTrials > maxObjectiveTrials || ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil {
		return ErrObjectiveSearch
	}
	if p := goalPolicyFrom(ctx); p != nil && len(p.facts) > 0 {
		return errGoalPolicy
	}
	for _, name := range q.Actions {
		if !graph.ValidName(name) {
			return ErrObjectiveSearch
		}
	}
	return nil
}

func (g *GraphJin) planObjectives(ctx context.Context, q ObjectiveSearch, proof *PlanEvidence) (FeasibilityReport, error) {
	if err := q.validate(ctx); err != nil {
		return FeasibilityReport{}, err
	}
	engine, err := g.getEngine()
	if err != nil {
		return FeasibilityReport{}, err
	}
	db, ok := engine.GetDatabase(q.Source)
	if !ok || !scenarioSource(db) {
		return FeasibilityReport{}, ErrObjectiveSearch
	}
	ctx, err = WithDatabaseCallBudget(WithoutDataCache(ctx), 1024)
	if err != nil {
		return FeasibilityReport{}, err
	}
	owned, err := db.beginReviewedTransaction(ctx)
	if err != nil {
		return FeasibilityReport{}, err
	}
	var result FeasibilityReport
	err = owned.runPreview(ctx, func(c context.Context) error {
		s := scenarioSnapshot{g: g, engine: engine, db: db, tx: owned.tx, requireSafe: true, target: RowReview{Source: q.Source, Namespace: q.Namespace}}
		var err error
		result, err = s.searchObjectives(withSourceAccessTransaction(c, db.db, owned.tx), q, proof)
		return err
	})
	if databaseCallDenied(ctx) {
		err = errors.Join(err, ErrDatabaseCallBudgetExceeded)
	}
	if err != nil {
		return FeasibilityReport{}, err
	}
	if g.Load() != engine || !SourceAccessStillCurrent(ctx) {
		return FeasibilityReport{}, ErrReviewedDataChanged
	}
	if err := ctx.Err(); err != nil {
		return FeasibilityReport{}, err
	}
	return result, nil
}

func (s *scenarioSnapshot) searchObjectives(ctx context.Context, q ObjectiveSearch, proof *PlanEvidence) (FeasibilityReport, error) {
	ctx, cancel, err := s.bindMeasures(ctx, q.Measures)
	defer cancel()
	if err != nil {
		return FeasibilityReport{}, err
	}
	original := make(map[string]string)
	for i, measure := range q.Measures {
		value, ok := q.Reserve[measure.Name]
		if !ok {
			continue
		}
		m := &s.measures[i]
		if m.boundOp == "" || len(value) > 80 {
			return FeasibilityReport{}, ErrObjectiveSearch
		}
		n, ok := new(big.Int).SetString(value, 10)
		if !ok || n.Sign() < 0 || n.String() != value {
			return FeasibilityReport{}, ErrObjectiveSearch
		}
		original[measure.Name] = m.bound
		if m.boundOp == "at_most" {
			n.Neg(n)
		}
		bound, _ := new(big.Int).SetString(m.bound, 10)
		m.bound = bound.Add(bound, n).String()
	}
	if len(original) != len(q.Reserve) {
		return FeasibilityReport{}, ErrObjectiveSearch
	}
	seen := map[[2]string]bool{}
	var candidates []*goalAction
	limited := FeasibilityReport{Status: "limited", MaxSteps: q.MaxSteps}
	for i, m := range s.measures {
		if m.historical || m.boundOp == "" && q.Measures[i].Prefer == "" {
			return FeasibilityReport{}, ErrObjectiveSearch
		}
		key := [2]string{m.schema, m.table}
		if seen[key] {
			continue
		}
		seen[key] = true
		if !s.safeTable(m.schema, m.table) || s.managedObjectiveTable(m) {
			return FeasibilityReport{}, ErrObjectiveSearch
		}
		pool := *s
		pool.measures = []outcomeSpec{m}
		actions, overflow, e := pool.objectiveActions(ctx, Objective{Actions: q.Actions})
		if e != nil {
			return FeasibilityReport{}, e
		}
		if overflow || len(actions)+len(candidates) > q.MaxTrials {
			return limited, nil
		}
		candidates = append(candidates, actions...)
	}
	sets, ok := objectiveSets(candidates, q.MaxSteps, q.MaxTrials)
	if !ok {
		return limited, nil
	}
	base, baseHash, err := s.read(ctx)
	if err != nil {
		return FeasibilityReport{}, err
	}
	proof.begin(s.measures, base, baseHash)
	plan := ScenarioPlan{Measures: q.Measures}
	r := FeasibilityReport{MaxSteps: q.MaxSteps}
	r.Choices = append(r.Choices, ObjectiveChoice{ScenarioResult: s.evaluate(plan, "baseline", 0, base, base)})
	// Each nested savepoint adds exactly one assignment. Reuse the
	// already checked prefix, then undo the child before visiting a sibling.
	var evaluate func(context.Context, []objectiveTrial) error
	evaluate = func(c context.Context, trials []objectiveTrial) error {
		for _, trial := range trials {
			if err := c.Err(); err != nil {
				return err
			}
			var choice ObjectiveChoice
			for _, a := range trial.set {
				step := a.step(a.row.current)
				if step.Cost > math.MaxInt-choice.Cost {
					return fmt.Errorf("%w: action cost overflow", ErrObjectiveSearch)
				}
				choice.Cost += step.Cost
				choice.Steps = append(choice.Steps, step)
			}
			err := s.simulateAssignment(c, trial.set, func(child context.Context, values []outcomeSet, hash string) error {
				r.Trials++
				choice.ScenarioResult = s.evaluate(plan, fmt.Sprintf("plan_%d", r.Trials), len(trial.set), base, values)
				proof.record(choice.Name, values, hash)
				r.Choices = append(r.Choices, choice)
				return evaluate(child, trial.children)
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := evaluate(ctx, sets); err != nil {
		return FeasibilityReport{}, err
	}
	r.analyze()
	r.applyReserves(q, original)
	return r, ctx.Err()
}

func (r *FeasibilityReport) applyReserves(q ObjectiveSearch, original map[string]string) {
	for i := range r.Limits {
		l := &r.Limits[i]
		if n, ok := q.Reserve[l.Name]; ok {
			l.Original, l.Reserve = original[l.Name], n
			if l.Witness == "" {
				continue
			}
			// Include the requested reserve when stating the external limit.
			// A negative maximum means even zero reserve is infeasible.
			capacity, _ := new(big.Int).SetString(l.Attainable, 10)
			amount, _ := new(big.Int).SetString(n, 10)
			for _, m := range r.Choices[0].Metrics {
				if m.Name != l.Name {
					continue
				}
				if m.Check.Operator == "at_most" {
					l.RequiredLimit = capacity.Add(capacity, amount).String()
					l.MaxReserve = outcomeDelta(l.Attainable, l.Original)
				} else {
					l.RequiredLimit = capacity.Sub(capacity, amount).String()
					l.MaxReserve = outcomeDelta(l.Original, l.Attainable)
				}
				if l.MaxReserve[0] == '-' {
					l.MaxReserve = ""
				}
			}
		}
	}
}

type objectiveTrial struct {
	set      []*goalAction
	children []objectiveTrial
}

// Enumerate in stable discovery order. Competing assignments to the same
// primary key are mutually exclusive. Stop before any write if over budget.
func objectiveSets(candidates []*goalAction, steps, trials int) ([]objectiveTrial, bool) {
	var visit func(int, []*goalAction) ([]objectiveTrial, bool)
	visit = func(start int, prefix []*goalAction) ([]objectiveTrial, bool) {
		if len(prefix) == steps {
			return nil, true
		}
		var out []objectiveTrial
		for i := start; i < len(candidates); i++ {
			a := candidates[i]
			// objectiveActions shares one goalRow across all actions on that key.
			if slices.ContainsFunc(prefix, func(b *goalAction) bool { return a.row == b.row }) {
				continue
			}
			if trials == 0 {
				return nil, false
			}
			trials--
			next := append(slices.Clone(prefix), a)
			children, ok := visit(i+1, next)
			if !ok {
				return nil, false
			}
			out = append(out, objectiveTrial{set: next, children: children})
		}
		return out, true
	}
	return visit(0, nil)
}

// The parent savepoint contains all but the last assignment. Guard the new
// row against earlier effects and recheck every assigned row before measuring.
func (s *scenarioSnapshot) simulateAssignment(ctx context.Context, set []*goalAction, visit func(context.Context, []outcomeSet, string) error) error {
	err := withMutationSavepoint(ctx, s.tx, s.db.dbtype, func(c context.Context, _ *sql.Tx) error {
		a := set[len(set)-1]
		if len(set) > 1 {
			if err := s.verifyAssignment(c, a, a.row.current); err != nil {
				return err
			}
		}
		trial := *s
		trial.doc = a.action.spec.Document
		trial.target.Root = a.row.table.Name
		trial.target.Keys = []string{a.row.table.PrimaryCols[0].Name}
		write := c
		if a.action.transition != nil {
			write = context.WithValue(c, stateTransitionKey{}, a.action.transition)
		}
		if err := trial.trialUpdate(write, a.variables, true, true); err != nil {
			return err
		}
		for _, a := range set {
			expected := maps.Clone(a.row.current)
			maps.Copy(expected, a.effects)
			if err := s.verifyAssignment(c, a, expected); err != nil {
				return err
			}
		}
		values, fingerprint, err := s.read(c)
		if err != nil {
			return err
		}
		if err := visit(c, values, fingerprint); err != nil {
			return err
		}
		return errTrialRollback
	})
	if err == errTrialRollback {
		return nil
	}
	return err
}

func (s *scenarioSnapshot) verifyAssignment(ctx context.Context, a *goalAction, want goalValues) error {
	st, e := s.state(ctx, a.row.read, a.row.vars)
	if e != nil {
		return e
	}
	if e = st.authorizeDataRole(ctx); e != nil {
		return e
	}
	after, e := st.readGoalRow(ctx, a.row, s.tx)
	if e != nil {
		return e
	}
	if !maps.EqualFunc(want, after, sameGoalValue) {
		return ErrMatchCount
	}
	return nil
}

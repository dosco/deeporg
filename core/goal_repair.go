package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/planner"
)

// GoalRepair explains how an approved route compares to a fresh proposal.
// Removed and Added are one-based positions in the original and new plans.
// PreviousCost covers only the original uncommitted steps. Only "review"
// supplies a fingerprint for a new approval.
type GoalRepair struct {
	Status       string     `json:"status"`
	Reason       string     `json:"reason,omitempty"`
	Completed    []GoalStep `json:"completed"`
	PreviousCost int        `json:"previousCost"`
	Plan         *GoalPlan  `json:"plan,omitempty"`
	Removed      []int      `json:"removed,omitempty"`
	Added        []int      `json:"added,omitempty"`
}

// PlanGoalRepair is read-only. Use the trusted original run, request and
// identity. A current route returns "resume" or "verified". A stale one
// returns "review", "satisfied", "impossible" or "limited". The solver
// excludes actions already committed for the same target in this lineage.
func (g *GraphJin) PlanGoalRepair(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, run GoalRun) (GoalRepair, error) {
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return GoalRepair{}, errors.Join(ErrGoalRecovery, err)
	}
	defer cancel()
	repair, _, err := s.goalRepair(WithoutDataCache(ctx), g, run)
	return repair, err
}

// PrepareGoalRepair rechecks the original receipts and a separately approved
// replacement before reserving a new run. Serialize with all attempts on the
// predecessor. Retire it when claiming the new approval, then use ResumeGoal.
// Never treat a fingerprint as authorization or accept a client-supplied run.
func (g *GraphJin) PrepareGoalRepair(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, run GoalRun, approved, id string) (GoalRun, error) {
	if approved == "" || id == "" || id == run.ID || len(id) > 256 {
		return GoalRun{}, ErrReviewedDataChanged
	}
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return GoalRun{}, errors.Join(ErrGoalRecovery, err)
	}
	defer cancel()
	ctx = WithoutDataCache(ctx)
	repair, m, err := s.goalRepair(ctx, g, run)
	if err != nil {
		return GoalRun{}, err
	}
	if repair.Status != "review" || m.plan.Fingerprint != approved || g.Load() != s.gj {
		return GoalRun{}, ErrReviewedDataChanged
	}
	return s.reserveGoalRun(ctx, g, m, id)
}

func (s *gstate) goalRepair(ctx context.Context, g *GraphJin, run GoalRun) (GoalRepair, goalModel, error) {
	p, err := s.reconcileGoal(ctx, g, run)
	if err != nil {
		return GoalRepair{}, goalModel{}, err
	}
	r := GoalRepair{Completed: slices.Clone(run.Steps[:p.prefix]), Reason: p.reason}
	for _, step := range run.Steps[p.prefix:] {
		r.PreviousCost += step.Cost
	}
	if p.reason == "" {
		r.Status = "resume"
		if p.prefix == len(run.Steps) {
			// A source can change during receipt reads. Use the same fresh
			// final verification as InspectGoalRun before reporting success.
			if err := s.checkGoalRows(ctx, p.model.rows); err != nil {
				return GoalRepair{}, goalModel{}, err
			}
			if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
				return GoalRepair{}, goalModel{}, ErrReviewedDataChanged
			}
			r.Status = "verified"
		}
		return r, goalModel{}, nil
	}

	// Reuse precisely the rows and permitted candidates from reconciliation.
	// Filtering before search lets a more expensive safe alternative win.
	m := goalModel{rows: p.model.rows, excluded: slices.Clone(run.Excluded)}
	for _, step := range r.Completed {
		m.excluded = append(m.excluded, step.Target+"."+step.Action)
	}
	slices.Sort(m.excluded)
	m.excluded = slices.Compact(m.excluded)
	if err := m.solve(ctx); err != nil {
		return GoalRepair{}, goalModel{}, err
	}
	if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
		return GoalRepair{}, goalModel{}, ErrReviewedDataChanged
	}
	r.Plan = &m.plan
	if m.plan.Status != planner.Found {
		r.Status = m.plan.Status
		return r, m, nil
	}
	actions := make([]string, len(m.choices))
	generations := make([]string, len(m.choices))
	for i, a := range m.choices {
		actions[i] = goalActionDigest(a, m.plan.Steps[i])
		generations[i] = a.action.generation
	}
	r.Removed, r.Added = goalRouteDiff(run.Actions, p.prefix, actions)
	if len(actions) == 0 {
		r.Status = "satisfied"
		return r, m, nil
	}
	r.Status = "review"
	// A normal preview of the same steps cannot authorize a repair. Bind the
	// predecessor, its exact progress and the new evidence to this decision.
	m.plan.Fingerprint = goalDigest("goal-repair-v1", p.digest, p.prefix, m.excluded, goalStateDigest(m.rows), actions, generations)
	if m.plan.Fingerprint == "" {
		return GoalRepair{}, goalModel{}, ErrGoalRecovery
	}
	return r, m, nil
}

// A longest common subsequence keeps an unchanged suffix visible even when
// earlier steps moved. On equal matches remove the earlier old step first.
// Action proofs include the target, guards, effects, costs and before values.
func goalRouteDiff(old []string, prefix int, next []string) (removed, added []int) {
	var lengths [maxGoalSteps + 1][maxGoalSteps + 1]int
	for i := len(old) - 1; i >= prefix; i-- {
		for j := len(next) - 1; j >= 0; j-- {
			if old[i] == next[j] {
				lengths[i][j] = 1 + lengths[i+1][j+1]
			} else {
				lengths[i][j] = max(lengths[i+1][j], lengths[i][j+1])
			}
		}
	}
	for i, j := prefix, 0; i < len(old) || j < len(next); {
		switch {
		case i < len(old) && j < len(next) && old[i] == next[j]:
			i++
			j++
		case j == len(next) || i < len(old) && lengths[i+1][j] >= lengths[i][j+1]:
			removed = append(removed, i+1)
			i++
		default:
			added = append(added, j+1)
			j++
		}
	}
	return removed, added
}

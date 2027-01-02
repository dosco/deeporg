package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
)

type goalStepCheckKey struct{}

// WithGoalStepCheck installs a trusted host precondition inside each step's
// serializable transaction, including resumed and repaired runs. The check
// must leave the transaction unchanged and have no external effects. Use
// reads or VerifyOpportunityTx, which rolls back each trial. Return an error
// to stop before the receipt and mutation.
func WithGoalStepCheck(ctx context.Context, check func(context.Context, *sql.DB, *sql.Tx, GoalStep) error) context.Context {
	return context.WithValue(ctx, goalStepCheckKey{}, check)
}

type goalTransactionKey struct{}

// WithGoalTransactionScope lets a trusted host share the target transaction
// with its grant checks when the installation and target use one connection.
func WithGoalTransactionScope(ctx context.Context, bind func(context.Context, *sql.DB, *sql.Tx) context.Context) context.Context {
	return context.WithValue(ctx, goalTransactionKey{}, bind)
}

// GoalExecution records the committed prefix even on error. A replacement
// plan always needs its own review. Do not retry an uncertain commit.
type GoalExecution struct {
	Completed   []GoalStep `json:"completed"`
	Verified    bool       `json:"verified"`
	Replan      *GoalPlan  `json:"replan,omitempty"`
	Unconfirmed *GoalStep  `json:"unconfirmed,omitempty"`
}

// ApplyReviewedGoal is for trusted approval handlers. The host must authorize
// and claim the decision exactly once, enforce its lifetime, and supply the
// stored fingerprint. GraphQL exposes planning only. Never accept a fingerprint
// from an untrusted caller as authorization to run a plan.
func (g *GraphJin) ApplyReviewedGoal(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, approved string) (GoalExecution, error) {
	result := GoalExecution{Completed: []GoalStep{}}
	if approved == "" || ctx.Value(operationJournalKey{}) != nil {
		return result, ErrReviewedDataChanged
	}
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return result, err
	}
	defer cancel()
	ctx = WithoutDataCache(ctx)
	m, err := s.goalModel(ctx)
	if err != nil {
		return result, err
	}
	if m.plan.Fingerprint != approved {
		result.Replan = &m.plan
		return result, ErrReviewedDataChanged
	}
	return s.executeGoal(ctx, g, m, result, nil)
}

type goalStepReceipt func(context.Context, *sql.Tx, int) error

func (s *gstate) executeGoal(ctx context.Context, g *GraphJin, m goalModel, result GoalExecution, receipt goalStepReceipt) (GoalExecution, error) {
	// Do not silently choose a different route on stale evidence. Recompute
	// once with fresh permissions and report the exact committed prefix.
	stale := func() (GoalExecution, error) {
		fresh, err := s.goalModelFor(ctx, m.excluded)
		if err != nil {
			return result, errors.Join(ErrReviewedDataChanged, err)
		}
		result.Replan = &fresh.plan
		return result, ErrReviewedDataChanged
	}
	for i, a := range m.choices {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if i > 0 {
			if err := s.checkGoalRows(ctx, m.rows); err != nil {
				if errors.Is(err, ErrReviewedDataChanged) {
					return stale()
				}
				return result, err
			}
		}
		if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
			return result, ErrReviewedDataChanged
		}
		uncertain, err := s.applyGoalStep(ctx, g, a, m.plan.Steps[i], receipt, len(result.Completed))
		if err != nil {
			if uncertain {
				result.Unconfirmed = &m.plan.Steps[i]
				return result, err
			}
			if errors.Is(err, ErrReviewedDataChanged) || errors.Is(err, ErrMatchCount) {
				return stale()
			}
			return result, err
		}
		result.Completed = append(result.Completed, m.plan.Steps[i])
		maps.Copy(a.row.current, a.effects)
	}
	if err := s.checkGoalRows(ctx, m.rows); err != nil {
		if errors.Is(err, ErrReviewedDataChanged) {
			return stale()
		}
		return result, err
	}
	if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
		return result, ErrReviewedDataChanged
	}
	result.Verified = true
	return result, nil
}

func (s *gstate) checkGoalRows(ctx context.Context, rows []*goalRow) error {
	if len(rows) > 0 {
		if err := s.checkGoalFacts(ctx, rows[0], nil); err != nil {
			return err
		}
	}
	for _, r := range rows {
		now, err := s.readGoalRow(ctx, r, nil)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(now, r.current, sameGoalValue) {
			return ErrReviewedDataChanged
		}
	}
	return nil
}

// The target read, registered mutation and postcondition share one serializable
// transaction. Do not hold a connection while inspecting another source.
func (s *gstate) applyGoalStep(ctx context.Context, g *GraphJin, a *goalAction, step GoalStep, receipt goalStepReceipt, index int) (bool, error) {
	r := a.row
	return r.db.runWriteTransaction(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(c context.Context, tx *sql.Tx) error {
		if bind, _ := c.Value(goalTransactionKey{}).(func(context.Context, *sql.DB, *sql.Tx) context.Context); bind != nil {
			c = bind(c, r.db.db, tx)
		}
		before, err := s.readGoalRow(c, r, tx)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(before, r.current, sameGoalValue) || g.Load() != s.gj || !SourceAccessStillCurrent(c) {
			return ErrReviewedDataChanged
		}
		if r.db.dbtype == "mysql" || r.db.dbtype == "mariadb" {
			if err := requireInnoDB(c, tx, r.table); err != nil {
				return err
			}
		}
		if check, _ := c.Value(goalStepCheckKey{}).(func(context.Context, *sql.DB, *sql.Tx, GoalStep) error); check != nil {
			if err := check(c, r.db.db, tx, step); err != nil {
				return err
			}
		}
		if err := s.checkGoalFacts(c, r, tx); err != nil {
			return err
		}
		// Acquire the durable marker before dispatch. A racing recovery
		// cannot run the same step, even if the row later changes back.
		if receipt != nil {
			if err := receipt(c, tx, index); err != nil {
				return err
			}
		}
		req, err := s.gj.documentRequest(a.action.spec.Document, a.variables, &RequestConfig{Tx: tx, ns: &s.r.namespace})
		if err != nil {
			return err
		}
		write := context.WithValue(c, matchTransactionKey{}, tx)
		if a.action.transition != nil {
			write = context.WithValue(write, stateTransitionKey{}, a.action.transition)
		}
		res, err := s.gj.queryWithResult(write, req)
		if err != nil {
			return err
		}
		if res.role != s.role || len(res.Errors) != 0 {
			return ErrMatchCount
		}
		after, err := s.readGoalRow(c, r, tx)
		if err != nil {
			return err
		}
		maps.Copy(before, a.effects)
		if !maps.EqualFunc(before, after, sameGoalValue) {
			return ErrMatchCount
		}
		if err := s.checkGoalFacts(c, r, tx); err != nil {
			return err
		}
		if g.Load() != s.gj || !SourceAccessStillCurrent(c) {
			return ErrReviewedDataChanged
		}
		return c.Err()
	})
}

func sameGoalValue(a, b json.RawMessage) bool { return bytes.Equal(a, b) }

package core

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"maps"
)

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
	// Do not silently choose a different route on stale evidence. Recompute
	// once with fresh permissions and report the exact committed prefix.
	stale := func() (GoalExecution, error) {
		fresh, err := s.goalModel(ctx)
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
		uncertain, err := s.applyGoalStep(ctx, g, a)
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
func (s *gstate) applyGoalStep(ctx context.Context, g *GraphJin, a *goalAction) (bool, error) {
	r := a.row
	// Pin the connection through cleanup. Some SQLite drivers leave a
	// transaction open after a failed COMMIT even though sql.Tx is done.
	conn, err := r.db.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close() //nolint:errcheck
	tx, err := databaseBegin(ctx, conn, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return false, err
	}
	ready := false
	err = RunCacheTransaction(ctx, tx, func(c context.Context) error {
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
		if g.Load() != s.gj || !SourceAccessStillCurrent(c) {
			return ErrReviewedDataChanged
		}
		if err := c.Err(); err != nil {
			return err
		}
		ready = true
		return nil
	})
	unknown := ready && err != nil && !errors.Is(err, ErrDatabaseCallBudgetExceeded)
	if unknown && r.db.dbtype == "sqlite" {
		// Infrastructure recovery only, never replay an action. A successful
		// rollback confirms that the transaction had not committed.
		if _, cleanupErr := conn.ExecContext(context.Background(), "ROLLBACK"); cleanupErr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		} else {
			unknown = false
		}
	}
	return unknown, err
}

func sameGoalValue(a, b json.RawMessage) bool { return bytes.Equal(a, b) }

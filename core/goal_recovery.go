package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"time"
)

// GoalRun is the trusted host's durable copy of an approved route. Keep it
// private, together with the exact request, grant, approval and expiry.
type GoalRun struct {
	ID          string     `json:"id"`
	Fingerprint string     `json:"fingerprint"`
	Steps       []GoalStep `json:"steps"`
	Request     string     `json:"request"`
	States      []string   `json:"states"`
	Actions     []string   `json:"actions"`
	// A source used only for a prerequisite has no writable receipt. Bind
	// such a run to the original engine to prevent alias redirection.
	Generation string `json:"generation,omitempty"`
	// A repaired run cannot reuse a target/action already committed by
	// any of its predecessors. Omit on original runs to preserve old proofs.
	Excluded []string `json:"excluded,omitempty"`
}

// ErrGoalRecovery means Core cannot prove the committed prefix. Never
// recreate a missing receipt or infer progress from a matching business row.
var ErrGoalRecovery = errors.New("goal progress could not be confirmed")

// GoalReceipts adapts a trusted host's existing private receipt table.
// Insert must enforce a unique key. Advance must match the exact prior proof
// and change exactly one row inside tx. Read must return sql.ErrNoRows for
// an absent key. Never delete proofs while a run can resume.
type GoalReceipts struct {
	Insert  func(ctx context.Context, tx *sql.Tx, id, proof string) error
	Read    func(ctx context.Context, id string) (string, error)
	Advance func(ctx context.Context, tx *sql.Tx, id, prior, next string) error
}

type goalReceiptsKey struct{}
type goalReceiptProvider func(context.Context, *sql.DB, string, string, bool) (GoalReceipts, error)

// WithGoalReceipts selects host-managed receipts for a source. The last
// argument permits provisioning only during preparation. Return a zero
// GoalReceipts to use Core's standard mutation receipt table.
func WithGoalReceipts(ctx context.Context, provider func(ctx context.Context, db *sql.DB, source, kind string, prepare bool) (GoalReceipts, error)) context.Context {
	return context.WithValue(ctx, goalReceiptsKey{}, goalReceiptProvider(provider))
}

func (db *dbContext) goalReceipts(ctx context.Context, prepare bool) (GoalReceipts, error) {
	if provider, _ := ctx.Value(goalReceiptsKey{}).(goalReceiptProvider); provider != nil {
		r, err := provider(ctx, db.db, db.name, db.dbtype, prepare)
		if err != nil {
			return GoalReceipts{}, err
		}
		if r.Insert != nil || r.Read != nil || r.Advance != nil {
			if r.Insert == nil || r.Read == nil || r.Advance == nil {
				return GoalReceipts{}, ErrGoalRecovery
			}
			return r, nil
		}
	}
	commands, err := db.mutationReceiptCommands(ctx)
	if err != nil {
		return GoalReceipts{}, err
	}
	return GoalReceipts{
		Insert: commands.claim,
		Read: func(ctx context.Context, id string) (string, error) {
			return commands.lookup(ctx, db.db, id)
		},
		Advance: commands.advance,
	}, nil
}

func goalDigest(values ...any) string {
	raw, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return receiptHash(raw)
}

func (s *gstate) goalRunRequest(ctx context.Context) (string, error) {
	scope, err := mutationReviewScope(ctx, s.r.requestconfig)
	if err != nil {
		return "", err
	}
	if p := goalPolicyFrom(ctx); p != nil {
		scope = goalDigest("goal-scope-v1", scope, p.digest)
	}
	return goalDigest("goal-request-v1", scope, s.role, s.r.namespace, s.r.query, s.r.vars), nil
}

func goalStateDigest(rows []*goalRow) string {
	state := make([]any, 0, len(rows))
	for _, r := range rows {
		state = append(state, []any{r.name, r.db.name, r.db.dbtype, r.table.Schema, r.table.Name, r.id, r.current})
	}
	return goalDigest(state)
}

func goalActionDigest(a *goalAction, step GoalStep) string {
	return goalDigest(step, a.action.spec.Document.String(), a.variables, a.guards, a.effects, a.action.transition != nil)
}

// Each source stores one proof of the last committed global step on that
// source. A marker also binds the route to the physical destination across
// engine restarts. Repointing an alias cannot create a marker on resume.
type goalMarker struct {
	db        *dbContext
	store     GoalReceipts
	id, proof string
}

func (r GoalRun) markers(ctx context.Context, s *gstate, prepare bool) (map[string]*goalMarker, string, error) {
	digest := goalDigest("goal-run-v1", r)
	if digest == "" {
		return nil, "", ErrGoalRecovery
	}
	markers := make(map[string]*goalMarker)
	for _, step := range r.Steps {
		if markers[step.Source] != nil {
			continue
		}
		db, ok := s.gj.GetDatabase(step.Source)
		if !ok || !db.supportsGoals() || s.gj.conf.Resolved.Databases[step.Source].ReadOnly ||
			!SourceAccessAllowed(ctx, step.Source, true) || !SourceAccessStillCurrent(ctx) {
			return nil, "", ErrReviewedDataChanged
		}
		store, err := db.goalReceipts(ctx, prepare)
		if err != nil {
			return nil, "", err
		}
		id := goalDigest("goal-progress-v1", r.ID, step.Source)
		markers[step.Source] = &goalMarker{db: db, store: store, id: id, proof: goalDigest(digest, id, 0)}
	}
	return markers, digest, nil
}

// PrepareGoalRun revalidates an exact review before reserving private
// receipts. It never runs a business action. Use a unique, stable execution
// ID. Persist the returned run atomically with the host's approval claim.
func (g *GraphJin) PrepareGoalRun(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, approved, id string) (GoalRun, error) {
	if id == "" || len(id) > 256 || approved == "" || ctx.Value(operationJournalKey{}) != nil {
		return GoalRun{}, ErrReviewedDataChanged
	}
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return GoalRun{}, err
	}
	defer cancel()
	m, err := s.goalModel(ctx)
	if err != nil {
		return GoalRun{}, err
	}
	if m.plan.Fingerprint != approved || len(m.choices) == 0 || g.Load() != s.gj {
		return GoalRun{}, ErrReviewedDataChanged
	}
	return s.reserveGoalRun(ctx, g, m, id)
}

func (s *gstate) reserveGoalRun(ctx context.Context, g *GraphJin, m goalModel, id string) (GoalRun, error) {
	request, err := s.goalRunRequest(ctx)
	if err != nil {
		return GoalRun{}, err
	}
	r := GoalRun{ID: id, Fingerprint: m.plan.Fingerprint, Steps: m.plan.Steps, Request: request, Excluded: m.excluded}
	for _, row := range m.rows {
		if !slices.ContainsFunc(r.Steps, func(step GoalStep) bool { return step.Source == row.db.name }) {
			r.Generation = m.choices[0].action.generation
			break
		}
	}
	r.States = append(r.States, goalStateDigest(m.rows))
	for i, a := range m.choices {
		r.Actions = append(r.Actions, goalActionDigest(a, r.Steps[i]))
		maps.Copy(a.row.current, a.effects)
		r.States = append(r.States, goalStateDigest(m.rows))
	}
	if request == "" || slices.Contains(r.States, "") || slices.Contains(r.Actions, "") {
		return GoalRun{}, ErrGoalRecovery
	}
	markers, _, err := r.markers(ctx, s, true)
	if err != nil {
		return GoalRun{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(markers)) {
		marker := markers[name]
		if err := marker.reserve(ctx); err != nil {
			return GoalRun{}, err
		}
	}
	if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
		return GoalRun{}, ErrReviewedDataChanged
	}
	return r, nil
}

func (m *goalMarker) reserve(ctx context.Context) error {
	if m.db.dbtype == "sqlite" || m.db.dbtype == "sqlite3" {
		// A reservation has a stable key and proof. Retry the entire attempt
		// after lock contention before any business action can run.
		// Vary the delay so concurrent preparers do not reacquire locks in step.
		delays := []time.Duration{20 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}
		for i, delay := range delays {
			delays[i] += rand.N(delay)
		}
		policy := retryPolicy{delays: delays, shouldRetry: isSQLiteLockError}
		return retryOperationWithPolicy(ctx, policy, func() error { return m.reserveOnce(ctx) })
	}
	return m.reserveOnce(ctx)
}

func (m *goalMarker) reserveOnce(ctx context.Context) error {
	got, err := m.store.Read(ctx, m.id)
	if errors.Is(err, sql.ErrNoRows) {
		_, writeErr := m.db.runWriteTransaction(ctx, nil, func(c context.Context, tx *sql.Tx) error {
			return m.store.Insert(c, tx, m.id, m.proof)
		})
		// A concurrent preparer may have inserted the same reservation.
		got, err = m.store.Read(ctx, m.id)
		if err != nil {
			return errors.Join(err, writeErr)
		}
	}
	if err != nil {
		return err
	}
	if got != m.proof {
		return ErrIdempotencyConflict
	}
	return nil
}

// ResumeGoal applies only the remaining approved suffix. The host must
// authorize every invocation, enforce the original expiry and serialize
// attempts. The caller supplies its own stored run, never client input.
func (g *GraphJin) ResumeGoal(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, run GoalRun) (GoalExecution, error) {
	return g.recoverGoal(ctx, query, vars, rc, run, true)
}

// InspectGoalRun reconciles committed receipts and current rows without
// executing steps. Use it when an interrupted approval has expired.
func (g *GraphJin) InspectGoalRun(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, run GoalRun) (GoalExecution, error) {
	return g.recoverGoal(ctx, query, vars, rc, run, false)
}

func (g *GraphJin) recoverGoal(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, run GoalRun, apply bool) (GoalExecution, error) {
	result := GoalExecution{Completed: []GoalStep{}}
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return result, errors.Join(ErrGoalRecovery, err)
	}
	defer cancel()
	ctx = WithoutDataCache(ctx)
	// A competing preparation can briefly lock the SQLite receipt database.
	// Reconcile the durable prefix before another attempt, preserving the
	// original budget, deadline and step checks. Never retry an uncertain
	// commit or a missing or inconsistent receipt.
	policy := retryPolicy{delays: defaultRetryPolicy.delays, shouldRetry: func(err error) bool {
		if !apply || result.Unconfirmed != nil || len(result.Completed) >= len(run.Steps) ||
			errors.Is(err, ErrGoalRecovery) || errors.Is(err, ErrReviewedDataChanged) || !isSQLiteLockError(err) {
			return false
		}
		db, ok := s.gj.GetDatabase(run.Steps[len(result.Completed)].Source)
		return ok && (db.dbtype == "sqlite" || db.dbtype == "sqlite3")
	}}
	err = retryOperationWithPolicy(ctx, policy, func() error {
		var attemptErr error
		result, attemptErr = s.recoverGoalOnce(ctx, g, run, apply)
		return attemptErr
	})
	return result, err
}

func (s *gstate) recoverGoalOnce(ctx context.Context, g *GraphJin, run GoalRun, apply bool) (GoalExecution, error) {
	result := GoalExecution{Completed: []GoalStep{}}
	p, err := s.reconcileGoal(ctx, g, run)
	if err != nil {
		return result, err
	}
	result.Completed = slices.Clone(run.Steps[:p.prefix])
	if p.reason != "" {
		result.Replan = &p.model.plan
		return result, ErrReviewedDataChanged
	}
	if !apply && p.prefix < len(run.Steps) {
		return result, nil
	}
	return s.executeGoal(ctx, g, p.model, result, func(c context.Context, tx *sql.Tx, i int) error {
		marker := p.markers[run.Steps[i].Source]
		next := goalDigest(p.digest, marker.id, i+1)
		if err := marker.store.Advance(c, tx, marker.id, marker.proof, next); err != nil {
			return errors.Join(ErrGoalRecovery, err)
		}
		marker.proof = next
		return nil
	})
}

type goalProgress struct {
	model          goalModel
	markers        map[string]*goalMarker
	digest, reason string
	prefix         int
}

// Both recovery and repair require an authorized, contiguous receipt chain.
// A coincidental postcondition is never evidence of a committed step.
func (s *gstate) reconcileGoal(ctx context.Context, g *GraphJin, run GoalRun) (goalProgress, error) {
	var p goalProgress
	n := len(run.Steps)
	if run.ID == "" || run.Fingerprint == "" || n == 0 || n > maxGoalSteps || len(run.States) != n+1 || len(run.Actions) != n || ctx.Value(operationJournalKey{}) != nil {
		return p, ErrGoalRecovery
	}
	m, err := s.goalModelFor(ctx, run.Excluded)
	if err != nil {
		return p, errors.Join(ErrGoalRecovery, err)
	}
	request, err := s.goalRunRequest(ctx)
	if err != nil {
		return p, errors.Join(ErrGoalRecovery, err)
	}
	if request == "" || request != run.Request || g.Load() != s.gj {
		return p, errors.Join(ErrGoalRecovery, ErrReviewedDataChanged)
	}
	p.markers, p.digest, err = run.markers(ctx, s, false)
	if err != nil {
		return p, errors.Join(ErrGoalRecovery, err)
	}
	p.prefix, err = run.progress(ctx, p.markers, p.digest)
	if err != nil {
		return p, err
	}
	if err := ctx.Err(); err != nil {
		return goalProgress{}, errors.Join(ErrGoalRecovery, err)
	}
	if g.Load() != s.gj || !SourceAccessStillCurrent(ctx) {
		return goalProgress{}, errors.Join(ErrGoalRecovery, ErrReviewedDataChanged)
	}
	p.model = m
	switch {
	case run.Generation != "" && run.Generation != s.gj.actions[run.Steps[0].Action].generation:
		p.reason = "prerequisite_reloaded"
	case goalStateDigest(m.rows) != run.States[p.prefix]:
		p.reason = "state_changed"
	case len(m.choices) != n-p.prefix:
		p.reason = "route_changed"
	default:
		for i, a := range m.choices {
			if goalActionDigest(a, m.plan.Steps[i]) != run.Actions[p.prefix+i] {
				p.reason = "route_changed"
				break
			}
		}
	}
	return p, nil
}

func (r GoalRun) progress(ctx context.Context, markers map[string]*goalMarker, digest string) (int, error) {
	last := map[string]int{}
	prefix := 0
	for _, source := range slices.Sorted(maps.Keys(markers)) {
		m := markers[source]
		got, err := m.store.Read(ctx, m.id)
		if err != nil {
			return 0, errors.Join(ErrGoalRecovery, err)
		}
		if got == m.proof {
			continue
		}
		for i, step := range r.Steps {
			if step.Source == source && got == goalDigest(digest, m.id, i+1) {
				last[source] = i + 1
				prefix = max(prefix, i+1)
				m.proof = got
				break
			}
		}
		if last[source] == 0 {
			return 0, ErrGoalRecovery
		}
	}
	// The individual source positions must describe one contiguous prefix.
	for i, step := range r.Steps[:prefix] {
		if last[step.Source] < i+1 {
			return 0, ErrGoalRecovery
		}
	}
	return prefix, nil
}

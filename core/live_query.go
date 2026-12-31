package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"
)

type liveAuditKey struct{}

type liveQueries struct {
	active atomic.Int64
	mu     sync.Mutex
	byView map[chan struct{}]map[string]bool
}

func (l *liveQueries) attach(view chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byView == nil {
		l.byView = make(map[chan struct{}]map[string]bool)
	}
	l.byView[view] = nil
	l.active.Add(1)
}

func (l *liveQueries) detach(view chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byView, view)
	l.active.Add(-1)
}

func (l *liveQueries) update(view chan struct{}, audit ExecutionAudit) {
	var deps map[string]bool
	if !audit.Partial && len(audit.Fragments) > 0 {
		deps = make(map[string]bool)
		for _, f := range audit.Fragments {
			if f.Opaque || len(f.Uses) == 0 {
				deps = nil
				break
			}
			for _, t := range f.Uses {
				deps[DBTableRef(f.Source, t.Table).DependencyKey()] = true
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.byView[view]; ok {
		l.byView[view] = deps
	}
}

func (l *liveQueries) invalidate(refs []RowRef) {
	if l.active.Load() == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for signal, deps := range l.byView {
		relevant := deps == nil
		for _, ref := range refs {
			relevant = relevant || deps[DBTableRef(ref.Scope, ref.Table).DependencyKey()]
		}
		if relevant {
			select {
			case signal <- struct{}{}:
			default:
			}
		}
	}
}

// LiveQuery returns the initial view and recomputes it when a relevant write
// invalidates local dependencies. A periodic full refresh accounts for
// external writers, engine reloads and incomplete dependency information.
// Pass the last checkpoint to resume a still-valid view.
func (g *GraphJin) LiveQuery(ctx context.Context, query string, vars json.RawMessage, keys map[string]string, checkpoint *QuerySyncState, reconcile time.Duration) (<-chan QueryChangeBatch, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("live query needs a key for each list root")
	}
	if _, err := g.getEngine(); err != nil {
		return nil, err
	}
	if reconcile <= 0 {
		reconcile = 5 * time.Second
	}
	vars, keys = cloneBytes(vars), maps.Clone(keys)
	out := make(chan QueryChangeBatch)
	go func() {
		defer close(out)
		ticker := time.NewTicker(reconcile)
		defer ticker.Stop()
		signal := make(chan struct{}, 1)
		var engine *graphjinEngine
		defer func() {
			if engine != nil {
				engine.liveQueries.detach(signal)
			}
		}()
		for {
			current, err := g.getEngine()
			if err != nil {
				select {
				case out <- QueryChangeBatch{Changes: QueryChanges{Reset: true}, Err: err}:
				case <-ctx.Done():
				}
				return
			}
			if engine != current {
				if engine != nil {
					engine.liveQueries.detach(signal)
				}
				engine = current
				engine.liveQueries.attach(signal)
			}
			// Mark dependencies unknown during the read so a change to a
			// newly discovered child cannot slip between read and registration.
			engine.liveQueries.update(signal, ExecutionAudit{})
			var audit ExecutionAudit
			observer, _ := ctx.Value(executionAuditKey{}).(func(context.Context, ExecutionAudit))
			observed := WithExecutionAudit(ctx, func(c context.Context, a ExecutionAudit) {
				audit = a
				if observer != nil {
					observer(c, a)
				}
			})
			observed = context.WithValue(observed, liveAuditKey{}, func(_ context.Context, a ExecutionAudit) { audit = a })
			changes, next, err := g.SyncQuery(observed, query, vars, nil, keys, checkpoint)
			engine.liveQueries.update(signal, audit)
			if err == nil && !SourceAccessStillCurrent(ctx) {
				changes, next, err = QueryChanges{Reset: true}, nil, errUnavailableSourceTable
			}
			if err != nil || changes.Reset || hasListChanges(checkpoint, next) {
				select {
				case out <- QueryChangeBatch{Changes: changes, Checkpoint: next, Err: err}:
				case <-ctx.Done():
					return
				case <-g.done:
					return
				}
			}
			if err != nil {
				return
			}
			checkpoint = next
			select {
			case <-ticker.C:
			case <-signal:
			case <-ctx.Done():
				return
			case <-g.done:
				return
			}
		}
	}()
	return out, nil
}

func hasListChanges(prior, next *QuerySyncState) bool {
	if prior == nil || next == nil || len(prior.roots) != len(next.roots) {
		return true
	}
	for root, view := range next.roots {
		old, exists := prior.roots[root]
		if !exists || !maps.Equal(old.digests, view.digests) || len(old.order) != len(view.order) {
			return true
		}
		for i, key := range view.order {
			if old.order[i] != key {
				return true
			}
		}
	}
	return false
}

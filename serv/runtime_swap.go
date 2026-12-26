package serv

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/dosco/graphjin/core/v4"
)

// runtimeSwapLock is held for writing while a config apply publishes a new
// runtime. The runtime itself is read without it (see runtimeSnapshot), so a
// reader never races a commit. Readers that run beside requests, such as
// projection refreshes and the system roots' read handlers, hold it for
// reading so that one pass sees one runtime throughout and the commit does
// not close the engine it is using.
//
// It prefers readers: a reader never waits for a commit that is only waiting
// its turn, so a reader may take it again while it holds it (a projection
// refresh runs GraphQL that reaches a system root's read handler). A commit
// waits until no reader holds it. sync.RWMutex blocks new readers once a
// writer waits, which deadlocks that nested read.
type runtimeSwapLock struct {
	mu      sync.Mutex
	cond    *sync.Cond
	readers int
	writing bool
}

func (l *runtimeSwapLock) init() {
	if l.cond == nil {
		l.cond = sync.NewCond(&l.mu)
	}
}

// RLock waits only while a commit is writing.
func (l *runtimeSwapLock) RLock() {
	l.mu.Lock()
	l.init()
	for l.writing {
		l.cond.Wait()
	}
	l.readers++
	l.mu.Unlock()
}

func (l *runtimeSwapLock) RUnlock() {
	l.mu.Lock()
	l.init()
	l.readers--
	if l.readers == 0 {
		l.cond.Broadcast()
	}
	l.mu.Unlock()
}

// Lock waits until nobody reads or writes.
func (l *runtimeSwapLock) Lock() {
	l.mu.Lock()
	l.init()
	for l.writing || l.readers > 0 {
		l.cond.Wait()
	}
	l.writing = true
	l.mu.Unlock()
}

func (l *runtimeSwapLock) Unlock() {
	l.mu.Lock()
	l.init()
	l.writing = false
	l.cond.Broadcast()
	l.mu.Unlock()
}

// swapGuardedQueryHandler runs a system root's read handler under the live
// service's runtime swap lock. The engine calls these from its own
// goroutines, for subscriptions too, so they may run while a config apply
// commits.
//
// Only read handlers are guarded. A mutation handler may apply a config
// (gj_config) and so commit itself, which would wait for its own read.
type swapGuardedQueryHandler struct {
	handler core.ManagedQueryHandler
	live    *graphjinService
}

func (h swapGuardedQueryHandler) ManagedQueryTables() []core.ManagedTable {
	h.live.runtimeSwapMu.RLock()
	defer h.live.runtimeSwapMu.RUnlock()
	return h.handler.ManagedQueryTables()
}

func (h swapGuardedQueryHandler) NanoDBQueryFilter(ctx context.Context, table string, columns []string) (func(core.NanoRow) bool, bool) {
	projected, ok := h.handler.(core.ManagedQueryProjection)
	if !ok {
		return nil, false
	}
	h.live.runtimeSwapMu.RLock()
	defer h.live.runtimeSwapMu.RUnlock()
	return projected.NanoDBQueryFilter(ctx, table, columns)
}

func (h swapGuardedQueryHandler) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
	h.live.runtimeSwapMu.RLock()
	defer h.live.runtimeSwapMu.RUnlock()
	return h.handler.ExecuteManagedQuery(ctx, req)
}

// guardQuery wraps a read handler for registration on the engine.
func (s *graphjinService) guardQuery(handler core.ManagedQueryHandler) core.ManagedQueryHandler {
	return swapGuardedQueryHandler{handler: handler, live: s.liveService()}
}

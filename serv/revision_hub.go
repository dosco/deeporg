package serv

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/redis/go-redis/v9"
)

// One reader per service, shared by projections, workers and connected tabs.
// Local writes wake just the affected domains. Reconcile the active keys in
// batches for writes by another process, without a subscription per viewer.
type revisionHub struct {
	mu        sync.Mutex
	listeners map[*revisionListener]bool
	byKey     map[string]map[*revisionListener]bool
	runs      map[string]map[chan struct{}]bool
	localRuns map[string]int
	dirty     map[string]bool
	wake      chan struct{}
	stop      context.CancelFunc
	closed    bool
}

type revisionListener struct {
	keys    map[string]string // durable revision key -> caller's topic
	ready   chan struct{}
	last    map[string]int64
	pending map[string]int64
	initial bool
}

func (s *graphjinService) listenRevisions(keys map[string]string) *revisionListener {
	s = s.liveService()
	h := &s.revisions
	l := &revisionListener{keys: keys, ready: make(chan struct{}, 1), last: make(map[string]int64), initial: true}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(l.ready)
		return l
	}
	if h.listeners == nil {
		h.listeners = make(map[*revisionListener]bool)
		h.byKey = make(map[string]map[*revisionListener]bool)
		h.dirty = make(map[string]bool)
	}
	h.listeners[l] = true
	if h.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.stop = cancel
		h.wake = make(chan struct{}, 1)
		s.revisionSignalWG.Add(1)
		go s.readRevisions(ctx, h.wake)
	}
	for k := range keys {
		if h.byKey[k] == nil {
			h.byKey[k] = make(map[*revisionListener]bool)
		}
		h.byKey[k][l] = true
		h.dirty[k] = true
	}
	h.signal()
	return l
}

func (h *revisionHub) signal() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *revisionHub) changed(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.byKey[key]) != 0 {
		h.dirty[key] = true
		h.signal()
	}
}

func (h *revisionHub) remove(l *revisionListener) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.listeners, l)
	for k := range l.keys {
		delete(h.byKey[k], l)
		if len(h.byKey[k]) == 0 {
			delete(h.byKey, k)
			delete(h.dirty, k)
		}
	}
	if len(h.listeners) == 0 && h.stop != nil {
		h.stop()
		h.stop = nil
		clear(h.dirty)
	}
}

func (h *revisionHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	clear(h.byKey)
	for _, waiters := range h.runs {
		for ch := range waiters {
			close(ch)
		}
	}
	clear(h.runs)
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	for l := range h.listeners {
		close(l.ready)
		delete(h.listeners, l)
	}
}

// Drain every topic that changed while the reader was busy. Never block a
// writer on an HTTP client or drop the last update in a burst.
func (h *revisionHub) drain(l *revisionListener) map[string]int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := l.pending
	l.pending = nil
	return p
}

// Reuse the existing watch coordinator when Redis is configured. The
// payload is only a key. Receivers always read the durable revision themselves.
func (s *graphjinService) revisionChanged(ctx context.Context, key string) {
	s.revisions.changed(key)
	if coord, ok := s.currentWatchCoordinator().(*redisWatchCoordinator); ok {
		wake, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		_ = coord.client.Publish(wake, coord.prefix+":revisions", key).Err()
	}
}

func (s *graphjinService) readRevisions(ctx context.Context, wake <-chan struct{}) {
	defer s.revisionSignalWG.Done()
	const recovery = 2 * time.Second
	ticker := time.NewTicker(recovery)
	defer ticker.Stop()
	var messages <-chan *redis.Message
	if coord, ok := s.currentWatchCoordinator().(*redisWatchCoordinator); ok {
		sub := coord.client.Subscribe(ctx, coord.prefix+":revisions")
		defer sub.Close() //nolint:errcheck
		if _, err := sub.ReceiveTimeout(ctx, time.Second); err == nil {
			messages = sub.Channel()
			ticker.Reset(30 * time.Second) // repair missed publishes or a Redis reconnect
		}
	}
	var retry <-chan time.Time
	for {
		all := false
		select {
		case <-ctx.Done():
			return
		case <-retry:
			retry = nil
			all = true
		case <-ticker.C:
			all = true
		case msg, ok := <-messages:
			if !ok {
				messages = nil
				ticker.Reset(recovery)
			} else {
				s.revisions.changed(msg.Payload)
			}
			continue
		case <-wake:
			// Coalesce writes from one operation, including those that update
			// both a projection and a private console revision.
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
		if err := s.refreshRevisions(ctx, all); err != nil && ctx.Err() == nil {
			if retry == nil {
				retry = time.After(time.Second)
			}
			if s.log != nil {
				s.log.Warnf("read store revisions: %v", err)
			}
		}
	}
}

func (s *graphjinService) refreshRevisions(ctx context.Context, all bool) error {
	h := &s.revisions
	h.mu.Lock()
	if ctx.Err() != nil {
		h.mu.Unlock()
		return ctx.Err()
	}
	values := make(map[string]int64)
	listeners := make(map[*revisionListener]bool)
	if all {
		for k := range h.byKey {
			h.dirty[k] = true
		}
	}
	for k := range h.dirty {
		values[k] = 0
		for l := range h.byKey[k] {
			listeners[l] = true
		}
	}
	clear(h.dirty)
	h.mu.Unlock()
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil
	}
	s.runtimeSwapMu.RLock()
	defer s.runtimeSwapMu.RUnlock()
	for batch := range slices.Chunk(keys, 200) {
		rows, err := s.internalStoreAllRowsOrdered(ctx, s.storeQuery("revisions", "domain revision").Where(gql.In("domain", batch)), "domain")
		if err != nil {
			// Preserve the whole baseline if the next wake precedes the retry.
			h.mu.Lock()
			for k := range values {
				if len(h.byKey[k]) != 0 {
					h.dirty[k] = true
				}
			}
			h.mu.Unlock()
			return err
		}
		for _, row := range rows {
			values[stringMapValue(row, "domain")] = int64MapValue(row, "revision")
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for l := range listeners {
		if !h.listeners[l] {
			continue
		}
		for k, topic := range l.keys {
			v, read := values[k]
			if !read || (!l.initial && l.last[k] == v) {
				continue
			}
			l.last[k] = v
			if l.pending == nil {
				l.pending = make(map[string]int64)
			}
			l.pending[topic] = v
		}
		l.initial = false
		if l.pending != nil {
			select {
			case l.ready <- struct{}{}:
			default:
			}
		}
	}
	return nil
}

// Run events already have durable sequence numbers. A local wake is enough:
// each reader resumes at its own cursor, including after coalesced writes.
func (h *revisionHub) followRun(id string) (<-chan struct{}, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	wake := make(chan struct{}, 1)
	if h.closed {
		close(wake)
		return wake, func() {}
	}
	if h.runs == nil {
		h.runs = make(map[string]map[chan struct{}]bool)
	}
	if h.runs[id] == nil {
		h.runs[id] = make(map[chan struct{}]bool)
	}
	h.runs[id][wake] = true
	return wake, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.runs[id], wake)
		if len(h.runs[id]) == 0 {
			delete(h.runs, id)
		}
	}
}

// While this service owns the run, every event is signaled locally. Wake
// readers on exit too, even if ownership was lost before a terminal event.
func (h *revisionHub) executing(id string) func() {
	h.mu.Lock()
	if h.localRuns == nil {
		h.localRuns = make(map[string]int)
	}
	h.localRuns[id]++
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		h.localRuns[id]--
		if h.localRuns[id] == 0 {
			delete(h.localRuns, id)
		}
		h.mu.Unlock()
		h.runChanged(id)
	}
}

func (h *revisionHub) executingHere(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.localRuns[id] > 0
}

func (h *revisionHub) runChanged(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for wake := range h.runs[id] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// Runtime publication can replace both the policy and the backing store.
func (h *revisionHub) runtimeChanged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for l := range h.listeners {
		if l.keys["console-access"] == "check" {
			l.pending = map[string]int64{"config": 1}
			select {
			case l.ready <- struct{}{}:
			default:
			}
		}
	}
}

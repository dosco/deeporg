package serv

import (
	"net/http"
	"sync"
	"time"
)

// retiredRuntimeMaxWait caps how long a config apply keeps the connections
// it replaced open for requests that started before it. A stream (a
// WebSocket, an SSE feed) counts as one long request, so without a cap its
// old connections would stay open for as long as it does.
const retiredRuntimeMaxWait = 5 * time.Minute

// runtimeUsers counts the users of one runtime: HTTP requests and agent runs
// that started while it was live. A config apply closes the connections it
// replaced only once that count reaches zero (or retiredRuntimeMaxWait
// passes), so a request that read the old engine or a connection just before
// the apply does not find it closed halfway through.
//
// A nil *runtimeUsers counts nothing; staged views have none.
type runtimeUsers struct {
	mu      sync.Mutex
	n       int
	retired bool
	idle    chan struct{} // closed once retired and n is zero
}

func (u *runtimeUsers) enter() {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.n++
	u.mu.Unlock()
}

func (u *runtimeUsers) leave() {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.n--
	if u.n == 0 && u.retired && u.idle != nil {
		close(u.idle)
		u.idle = nil
	}
	u.mu.Unlock()
}

// retire marks the runtime replaced and returns a channel that closes when
// its last user leaves.
func (u *runtimeUsers) retire() <-chan struct{} {
	done := make(chan struct{})
	if u == nil {
		close(done)
		return done
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.retired {
		// Already retired by an earlier apply (snapshots that differ only in a
		// setting share a count); that apply waits on it.
		close(done)
		return done
	}
	u.retired = true
	if u.n == 0 {
		close(done)
		return done
	}
	u.idle = done
	return done
}

// useRuntime counts the caller as a user of the live runtime until release
// is called.
func (s *graphjinService) useRuntime() (release func()) {
	users := s.liveService().runtime().users
	users.enter()
	return users.leave
}

// withRuntimeUse counts every request as a user of the runtime that was live
// when it arrived. The service behind hs is read per request, as the routes
// do.
func withRuntimeUse(hs *HttpService, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s, ok := hs.Load().(*graphjinService); ok && s != nil {
			defer s.useRuntime()()
		}
		next.ServeHTTP(w, r)
	})
}

// closeWhenIdle runs closeOld once every user of old has finished, or after
// retiredRuntimeMaxWait, or at once when the service shuts down. Shutdown
// waits for it (see flushRetiredRuntimes).
func (s *graphjinService) closeWhenIdle(old *runtimeSnapshot, closeOld func()) {
	live := s.liveService()
	idle := old.users.retire()
	select {
	case <-idle:
		// Nothing started before the apply is still running.
		closeOld()
		return
	default:
	}
	stop := live.retiredStop()
	live.retiredWG.Add(1)
	go func() {
		defer live.retiredWG.Done()
		timer := time.NewTimer(retiredRuntimeMaxWait)
		defer timer.Stop()
		select {
		case <-idle:
		case <-timer.C:
			if live.log != nil {
				live.log.Warnf("closing replaced database connections while requests that started before the config change are still running (waited %s)", retiredRuntimeMaxWait)
			}
		case <-stop:
		}
		closeOld()
	}()
}

func (s *graphjinService) retiredStop() chan struct{} {
	s.retiredMu.Lock()
	defer s.retiredMu.Unlock()
	if s.retiredStopCh == nil {
		s.retiredStopCh = make(chan struct{})
	}
	return s.retiredStopCh
}

// flushRetiredRuntimes closes the connections earlier config applies are
// still keeping open, and waits until they are closed.
func (s *graphjinService) flushRetiredRuntimes() {
	stop := s.retiredStop()
	s.retiredMu.Lock()
	select {
	case <-stop:
	default:
		close(stop)
	}
	s.retiredMu.Unlock()
	s.retiredWG.Wait()
}

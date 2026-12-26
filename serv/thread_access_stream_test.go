package serv

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestProtectedStreamClosesBeforeItsRunnerReturns(t *testing.T) {
	s := &graphjinService{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	unblock := make(chan struct{})
	defer close(unblock)
	done := make(chan struct{})
	w := httptest.NewRecorder()
	go func() {
		defer close(done)
		s.streamProtectedTurn(ctx, w, w, func(emit threadRunEmit) (gjagent.Response, error) {
			close(started)
			<-unblock
			emit(1, "result", map[string]any{"answer": "Private data"})
			return gjagent.Response{}, nil
		})
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked response waited for its runner")
	}
	if got := w.Body.String(); got != "" {
		t.Fatalf("revoked response emitted %q", got)
	}
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func TestTaskDispatchReviewAcrossReplicas(t *testing.T) {
	sender, owner, runner, q := queuedReview(t)
	db, receiver := newSQLiteWatchServiceWithDBAndOptions(t, sender.dbs()["app"], sender.conf().Core.Sources[0].Path, 20, func(c *Config) {
		c.Core.Threads.Enabled, c.Core.Tasks.Enabled = true, true
		c.ReviewRoutes, c.ReviewDelegations = sender.conf().ReviewRoutes, sender.conf().ReviewDelegations
	})
	// The queued row predates Redis. Starting the dispatcher must discover it.
	rc := startRedisUnixForTest(t)
	queue, err := taskqueue.New(rc, "shared-test")
	if err != nil {
		t.Fatal(err)
	}
	dispatch := &taskDispatch{queue: queue, delegates: queue.Lane("delegates"), background: queue.Recurring(backgroundPeriods()), redis: rc, name: "shared-test", workers: 2, secret: []byte(strings.Repeat("x", 32))}
	sender.dispatch = dispatch
	receiver.dispatch = &taskDispatch{name: dispatch.name, secret: dispatch.secret, redis: rc, queue: queue, delegates: queue.Lane("delegates"), background: queue.Recurring(backgroundPeriods())}
	if err := receiver.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, receiver, db)
	mux := http.NewServeMux()
	svc := &HttpService{}
	svc.Store(receiver)
	if _, err := routesHandler(svc, mux, nil); err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(mux)
	t.Cleanup(backend.Close)
	origin, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(origin)
	reviewID := (workRef{reviewTaskKind, q.ID, q.Version}).taskID()
	var calls atomic.Int32
	// Simulate losing the first response after the other replica committed it.
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Header.Get("X-Task-ID") == reviewID && resp.StatusCode == http.StatusNoContent && calls.Add(1) == 1 {
			resp.StatusCode = http.StatusBadGateway
		}
		return nil
	}
	edge := httptest.NewTLSServer(proxy)
	t.Cleanup(edge.Close)
	dispatch.http, dispatch.target = edge.Client(), edge.URL+taskDispatchPath
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sender.revisionConsumerWG.Add(1)
	go sender.runTaskQueue(ctx)
	for calls.Load() < 2 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	sender.revisionConsumerWG.Wait()
	got := mustReview(t, receiver, q.ID)
	if calls.Load() != 2 || got.Status != reviewDone || got.Attempt != 1 || runner.req.Instruction == "" || !got.owned(runner.ctx) || !runner.conf.ReadOnly {
		t.Fatalf("HTTP responses %d, review %s, model attempts %d", calls.Load(), got.Status, got.Attempt)
	}
	rows, err := receiver.threadMessages(owner, got.Thread)
	if err != nil || len(rows) != 4 {
		t.Fatalf("expected exactly one new turn, got %d messages, %v", len(rows), err)
	}
}

func TestTaskDispatchRejectsUnsignedAndRevokedWork(t *testing.T) {
	s, _, runner, q := queuedReview(t)
	s.dispatch = &taskDispatch{name: "auth-test", secret: []byte(strings.Repeat("s", 32))}
	ref := workRef{reviewTaskKind, q.ID, q.Version}
	b, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	job := taskqueue.Delivery{ID: ref.taskID(), Attempt: 1, Body: string(b)}
	req := httptest.NewRequest(http.MethodPost, taskDispatchPath, strings.NewReader(job.Body))
	w := httptest.NewRecorder()
	s.taskDispatchHTTP(w, req)
	if w.Code != http.StatusUnauthorized || mustReview(t, s, q.ID).Status != reviewQueued {
		t.Fatal("unsigned task was accepted")
	}
	s.conf().ReviewDelegations = nil
	if result := s.executeWorkRef(context.Background(), job); result.Err != nil {
		t.Fatal(result.Err)
	}
	got := mustReview(t, s, q.ID)
	if got.Status != reviewReady || got.Delegation != nil || !got.ManualOnly || got.Attempt != 0 || runner.req.Instruction != "" {
		t.Fatal("revoked authority allowed the task to run")
	}
}

func TestTaskDispatchRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		code      int
		header    string
		permanent bool
		delay     time.Duration
	}{
		{429, "35", false, 35 * time.Second}, {408, "", false, 0}, {503, "", false, 0}, {401, "", true, 0}, {302, "", true, 0},
	} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", tc.header)
			w.WriteHeader(tc.code)
		}))
		d := &taskDispatch{http: server.Client(), target: server.URL}
		out := d.post(context.Background(), taskqueue.Delivery{ID: "test", Attempt: 1, Body: "{}"})
		server.Close()
		if out.Err == nil || out.Permanent != tc.permanent || out.RetryAfter != tc.delay {
			t.Fatalf("code %d: %+v", tc.code, out)
		}
	}
}

func TestTaskDispatchEnqueuesCommittedVersionAndRebuildsAfterRedisLoss(t *testing.T) {
	s, owner, _, q := queuedReview(t)
	const name = "redis-loss"
	connect := func() *taskDispatch {
		client := startRedisUnixForTest(t)
		queue, err := taskqueue.New(client, name)
		if err != nil {
			t.Fatal(err)
		}
		return &taskDispatch{queue: queue, redis: client, name: name}
	}
	s.dispatch = connect()
	stale := *q
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	if err := s.saveReview(owner, &stale); !errors.Is(err, errReviewStale) {
		t.Fatalf("stale save: %v", err)
	}
	const due = "deeporg:tq:{redis-loss}:due"
	id := (workRef{reviewTaskKind, q.ID, q.Version}).taskID()
	assertOne := func() {
		ids, err := s.dispatch.redis.ZRange(owner, due, 0, -1).Result()
		if err != nil || len(ids) != 1 || ids[0] != id {
			t.Fatalf("queued versions: %v, %v", ids, err)
		}
	}
	assertOne()
	// A new, empty Redis has neither dedup receipts nor work notifications.
	s.dispatch = connect()
	if err := s.reconcileReviewDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertOne()
}

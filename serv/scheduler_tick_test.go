package serv

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"go.uber.org/zap"
)

func TestExternalSchedulerTickHTTP(t *testing.T) {
	const token = "test-scheduler-token-00000000000000"
	t.Setenv("DEEPORG_SCHEDULER_MODE", "external")
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", token)
	t.Setenv("DEEPORG_TASK_QUEUE", "")
	cfg, err := configureScheduler(false)
	if err != nil {
		t.Fatal(err)
	}
	db, replicas := newScheduleWatchReplicas(t, 2)
	handlers := make([]http.Handler, len(replicas))
	for i, svc := range replicas {
		svc.scheduler.config = cfg
		svc.conf().Core.Watches.Runner = "all"
		svc.log = zap.NewNop().Sugar()
		hs := &HttpService{}
		hs.Store(svc)
		handlers[i], err = routesHandler(hs, http.NewServeMux(), nil)
		if err != nil {
			t.Fatal(err)
		}
	}

	owner := artifactUserCtx("user_1")
	// Use the real GraphQL entry point and make one occurrence overdue.
	created, err := replicas[0].gj().GraphQL(owner, `mutation {
		gj_watch(insert: {
			name: "monday_report"
			schedule: { cron: "30 16 * * 1", timezone: "America/Vancouver" }
			delivery_json: { kind: "inbox" }
		}) { id }
	}`, nil, &core.RequestConfig{})
	if err != nil || len(created.Errors) != 0 {
		t.Fatalf("create schedule: %+v, %v", created, err)
	}
	watch, err := replicas[0].internalStoreAllRows(owner, replicas[0].storeQuery("watches", "id"))
	if err != nil || len(watch) != 1 {
		t.Fatalf("find schedule: %+v, %v", watch, err)
	}
	id := stringMapValue(watch[0], "id")
	due := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	setWatchNextFire(t, db, id, due)
	futureRow := insertScheduleWatch(t, replicas[0], owner, "future_report", map[string]any{"cron": "30 16 * * 1"})
	futureID := stringMapValue(futureRow, "id")
	future := time.Now().UTC().Truncate(time.Minute).Add(time.Hour)
	setWatchNextFire(t, db, futureID, future)

	request := func(handler http.Handler, method, secret string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, schedulerTickPath, nil)
		if secret != "" {
			r.Header.Set(schedulerTokenHeader, secret)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	for _, tc := range []struct {
		method, secret string
		want           int
	}{
		{http.MethodPost, "", http.StatusUnauthorized},
		{http.MethodPost, "wrong", http.StatusUnauthorized},
		{http.MethodGet, token, http.StatusMethodNotAllowed},
	} {
		if res := request(handlers[0], tc.method, tc.secret); res.Code != tc.want {
			t.Fatalf("request returned %d, want %d", res.Code, tc.want)
		}
	}
	if events := watchEventIDs(t, db); len(events) != 0 {
		t.Fatalf("unauthorized request fired events: %v", events)
	}

	// Both instances can wake up at the same time. No background worker is running.
	status := make(chan int, len(handlers))
	for _, handler := range handlers {
		go func() { status <- request(handler, http.MethodPost, token).Code }()
	}
	for range handlers {
		if got := <-status; got != http.StatusNoContent {
			t.Fatalf("tick returned %d", got)
		}
	}
	eventID, _ := watchScheduleEventID(id, due)
	if events := watchEventIDs(t, db); len(events) != 1 || events[0] != eventID {
		t.Fatalf("tick events: %v", events)
	}
	event, err := replicas[0].internalWatchEventStoreRow(owner, eventID)
	if err != nil || stringMapValue(event, "delivery_status") != "delivered" {
		t.Fatalf("tick returned before delivery: %+v, %v", event, err)
	}
	if got := storedWatchNextFire(t, db, futureID); got != formatWatchFireTime(future) {
		t.Fatalf("tick moved a future schedule: %s", got)
	}
	if res := request(handlers[1], http.MethodPost, token); res.Code != http.StatusNoContent || res.Body.Len() != 0 {
		t.Fatalf("retried tick: %d, %q", res.Code, res.Body.String())
	}
	if events := watchEventIDs(t, db); len(events) != 1 {
		t.Fatalf("retried tick fired again: %v", events)
	}
}

func TestSchedulerConfiguration(t *testing.T) {
	t.Setenv("DEEPORG_TASK_QUEUE", "")
	t.Setenv("DEEPORG_SCHEDULER_MODE", "")
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", "")
	if cfg, err := configureScheduler(false); err != nil || cfg.external || cfg.http {
		t.Fatalf("default configuration: %+v, %v", cfg, err)
	}
	if cfg, err := configureScheduler(true); err != nil || !cfg.external || cfg.http {
		t.Fatalf("CLI configuration: %+v, %v", cfg, err)
	}
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", strings.Repeat("t", 32))
	if _, err := configureScheduler(false); err == nil {
		t.Fatal("a token alone enabled external scheduling")
	}
	t.Setenv("DEEPORG_SCHEDULER_MODE", "external")
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", "too short")
	if _, err := configureScheduler(false); err == nil {
		t.Fatal("accepted a short token")
	}
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", "")
	t.Setenv("DEEPORG_TASK_QUEUE", "conflict")
	if _, err := configureScheduler(false); err == nil {
		t.Fatal("accepted two schedulers for the same installation")
	}
}

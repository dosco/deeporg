package serv

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

func TestFirstRoutineRequiresSeparateReviewAndKeepsApprovedQuery(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		workMetricConfig(c)
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance reviewers"}}
	})
	owner := metricMember("owner", "acct")
	finance := metricMember("reviewer", "acct", "Finance reviewers")
	foreign := metricMember("reviewer", "another", "Finance reviewers")
	req := firstRoutineRequest{
		RequestID: "request", Route: "Finance",
		Plan: firstRoutinePlan{Name: "Active MRR", Goal: "Sum active subscription cents",
			Query:   `query { subscriptions(where:{status:{eq:"active"}}) { sum_mrr_cents } }`,
			Cadence: "weekly", Day: "1", Time: "09:00", Timezone: "UTC"},
	}
	row, err := s.sendFirstRoutine(owner, req)
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(row, "id")
	if _, err = s.reviewDecision(owner, "", reviewCommand{ID: id, Action: "schedule_routine", Version: stringMapValue(row, "version")}); !errors.Is(err, errReviewAccess) {
		t.Fatalf("scheduled before review: %v", err)
	}
	answer := reviewCommand{ID: id, Action: "answer", Version: stringMapValue(row, "version"), Value: firstRoutineApprove}
	for _, ctx := range []context.Context{owner, foreign} {
		if _, err := s.reviewDecision(ctx, "", answer); !errors.Is(err, errReviewAccess) {
			t.Fatalf("unauthorized answer: %v", err)
		}
	}
	if _, err := s.reviewDecision(finance, "", answer); err != nil {
		t.Fatal(err)
	}
	row, err = s.firstRoutineStatus(owner, id)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := s.internalWatchStoreRow(owner, watchID("owner", req.Plan.Name))
	if err != nil || watch != nil {
		t.Fatalf("review alone created a watch: %v, %v", watch, err)
	}
	cmd := reviewCommand{ID: id, Action: "schedule_routine", Version: stringMapValue(row, "version")}
	row, err = s.reviewDecision(owner, "", cmd)
	if err != nil || stringMapValue(row, "status") != reviewDone {
		t.Fatalf("schedule: %+v, %v", row, err)
	}
	if _, err := s.reviewDecision(owner, "", cmd); err != nil {
		t.Fatalf("retry: %v", err)
	}
	id = watchID("owner", req.Plan.Name)
	root := core.ManagedMutationRoot{Table: watchesRootTable, Operation: "update",
		Where: map[string]any{"id": map[string]any{"eq": id}}}
	root.Input = map[string]any{"query": "query { subscriptions { count_id } }"}
	h := newWatchControlPlane(s)
	if _, err := h.mutateRow(owner, root); err == nil {
		t.Fatal("ordinary update changed the approved calculation")
	}
	root.Input = map[string]any{"enabled": false}
	if _, err := h.mutateRow(owner, root); err != nil {
		t.Fatalf("pause: %v", err)
	}
	watch, err = s.internalWatchStoreRow(owner, id)
	if err != nil || watchRowRunnable(watch) || stringMapValue(watch, "query") != req.Plan.Query {
		t.Fatalf("pause changed the calculation or kept the watch running: %+v, %v", watch, err)
	}
	if _, err := s.metricJob(owner, "owner", "acct", workMetricID("", id)); !errors.Is(err, errReviewAccess) {
		t.Fatal("a fixed report cannot use a different published calculation")
	}
}

func TestFirstRoutineScheduleAndScalarValue(t *testing.T) {
	plan := firstRoutinePlan{Name: "Orders", Goal: "Count active orders", Query: "query { open: orders { total: count_id } }",
		Cadence: "weekly", Day: "1", Time: "09:00", Timezone: "America/New_York"}
	schedule, metric, err := plan.validate()
	if err != nil || metric.Path != "open.0.total" || schedule.Cron != "0 9 * * 1" {
		t.Fatalf("plan: %+v %+v %v", schedule, metric, err)
	}
	next := schedule.next(time.Date(2026, 3, 7, 17, 0, 0, 0, time.UTC))
	if !next.Equal(time.Date(2026, 3, 9, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("not Monday at 9 after DST: %s", next)
	}
	var data any
	if err := decodeJSONUseNumber([]byte(`{"open":[{"total":9007199254740993}]}`), &data); err != nil {
		t.Fatal(err)
	}
	obs, err := metric.observe(data)
	if err != nil || obs.Value != "9007199254740993" {
		t.Fatalf("exact value: %+v, %v", obs, err)
	}
	state, crossings := metric.evaluate(watchMetricState{}, obs, next)
	_, repeat := metric.evaluate(state, obs, next.AddDate(0, 0, 7))
	if len(crossings) != 1 || len(repeat) != 1 || state.Breached {
		t.Fatal("a repeated value should report again without a threshold alert")
	}
}

func TestFirstRoutineSweepRecoversOnlyRecordedWatches(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		workMetricConfig(c)
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance reviewers"}}
	})
	owner := metricMember("owner", "acct")
	reviewer := metricMember("reviewer", "acct", "Finance reviewers")
	row, err := s.sendFirstRoutine(owner, firstRoutineRequest{
		RequestID: "interrupted", Route: "Finance",
		Plan: firstRoutinePlan{Name: "Active MRR", Goal: "Sum active subscription cents",
			Query:   `query { subscriptions(where:{status:{eq:"active"}}) { sum_mrr_cents } }`,
			Cadence: "daily", Time: "09:00", Timezone: "UTC"},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(row, "id")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{
		ID: id, Version: stringMapValue(row, "version"), Action: "answer", Value: firstRoutineApprove,
	}); err != nil {
		t.Fatal(err)
	}
	markInterrupted := func() {
		t.Helper()
		q, err := s.loadReview(owner, id)
		if err != nil || q == nil {
			t.Fatalf("load review: %v", err)
		}
		q.Status, q.RoutineSetup.WatchID, q.RetryAt = reviewRunning, "", time.Now().Add(-time.Minute)
		if err := s.saveReview(owner, q); err != nil {
			t.Fatal(err)
		}
		if err := s.sweepReviews(context.Background(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	markInterrupted()
	row, err = s.firstRoutineStatus(owner, id)
	if err != nil || stringMapValue(row, "status") != reviewRunning {
		t.Fatalf("an unwritten watch should remain retryable: %+v, %v", row, err)
	}
	watch, err := s.internalWatchStoreRow(owner, watchID("owner", "Active MRR"))
	if err != nil || watch != nil {
		t.Fatalf("the sweep must not create a watch: %+v, %v", watch, err)
	}
	row, err = s.reviewDecision(owner, "", reviewCommand{
		ID: id, Version: stringMapValue(row, "version"), Action: "schedule_routine",
	})
	if err != nil || stringMapValue(row, "status") != reviewDone {
		t.Fatalf("retry: %+v, %v", row, err)
	}
	watchID := stringMapValue(mapFromAny(row["detail"]), "watch_id")
	markInterrupted()
	row, err = s.firstRoutineStatus(owner, id)
	if err != nil || watchID == "" || stringMapValue(row, "status") != reviewDone ||
		stringMapValue(mapFromAny(row["detail"]), "watch_id") != watchID {
		t.Fatalf("the sweep should finish the review for the recorded watch: %+v, %v", row, err)
	}
}

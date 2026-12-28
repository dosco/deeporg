package taskqueue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4/internal/testredis"
	"github.com/redis/go-redis/v9"
)

func testQueue(t *testing.T) (*Queue, redis.UniversalClient) {
	t.Helper()
	return namedTestQueue(t, fmt.Sprintf("test-%d", time.Now().UnixNano()))
}

func namedTestQueue(t *testing.T, name string) (*Queue, redis.UniversalClient) {
	t.Helper()
	var c redis.UniversalClient
	if seed := os.Getenv("DEEPORG_TEST_QUEUE_CLUSTER"); seed != "" {
		opts, err := redis.ParseClusterURL(seed)
		if err != nil {
			t.Fatal(err)
		}
		c = redis.NewClusterClient(opts)
		t.Cleanup(func() { _ = c.Close() })
	} else {
		c = testredis.Start(t)
	}
	q, err := New(c, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Del(context.Background(), q.keys...).Err(); err != nil {
			t.Error(err)
		}
	})
	return q, c
}

func mustClaim(t *testing.T, q *Queue, attempt int) *Delivery {
	t.Helper()
	d, err := q.claim(context.Background())
	if err != nil || d == nil || d.Attempt != attempt {
		t.Fatalf("claim %d = %+v, %v", attempt, d, err)
	}
	return d
}

func TestQueueTakeoverAndLateSettlement(t *testing.T) {
	q, c := testQueue(t)
	ctx := context.Background()
	for range 2 {
		if err := q.Enqueue(ctx, "task", "reference", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Enqueue(ctx, "task", "another reference", 0); err == nil {
		t.Fatal("reused ID changed payload")
	}
	const consumers = 12
	var wg sync.WaitGroup
	winners := make(chan *Delivery, consumers)
	for range consumers {
		wg.Go(func() {
			d, err := q.claim(ctx)
			if err != nil {
				t.Error(err)
			} else if d != nil {
				winners <- d
			}
		})
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("claims %d", len(winners))
	}
	stale := <-winners
	// Simulate the first process dying and the lease reaching its deadline.
	if err := c.ZAdd(ctx, q.keys[0], redis.Z{Score: 1, Member: "task"}).Err(); err != nil {
		t.Fatal(err)
	}
	current := mustClaim(t, q, 2)
	for _, op := range []string{"renew", "retry", "dead", "done"} {
		if err := q.transition(ctx, stale, op, 5); !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("stale %s = %v", op, err)
		}
	}
	if err := q.transition(ctx, current, "done", ""); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, "task", "reference", 0); err != nil {
		t.Fatal(err)
	}
	if d, err := q.claim(ctx); err != nil || d != nil {
		t.Fatalf("completed task redelivered: %v %v", d, err)
	}
}

func TestQueueRetryDelayAndCrashLimit(t *testing.T) {
	q, c := testQueue(t)
	ctx := context.Background()
	if err := q.Enqueue(ctx, "late", "same body", time.Hour); err != nil {
		t.Fatal(err)
	}
	if d, err := q.claim(ctx); err != nil || d != nil {
		t.Fatalf("early delivery %v %v", d, err)
	}
	if err := q.Enqueue(ctx, "now", "same body", 0); err != nil {
		t.Fatal(err)
	}
	d := mustClaim(t, q, 1)
	if err := q.handle(ctx, d, func(context.Context, Delivery) Outcome {
		return Outcome{Err: errors.New("busy"), RetryAfter: time.Hour}
	}); err != nil {
		t.Fatal(err)
	}
	if d, err := q.claim(ctx); err != nil || d != nil {
		t.Fatalf("ignored retry delay: %v %v", d, err)
	}
	for n := 2; n <= maxAttempts+1; n++ {
		if err := c.ZAdd(ctx, q.keys[0], redis.Z{Score: 1, Member: "now"}).Err(); err != nil {
			t.Fatal(err)
		}
		if n <= maxAttempts {
			mustClaim(t, q, n)
		}
	}
	if d, err := q.claim(ctx); err != nil || d != nil {
		t.Fatalf("exhausted job redelivered: %v %v", d, err)
	}
	dead, err := c.XRange(ctx, q.keys[5], "-", "+").Result()
	if err != nil || len(dead) != 1 || dead[0].Values["id"] != "now" {
		t.Fatalf("dead letters: %v %v", dead, err)
	}
}

func TestQueueLongHandlerRenewsAndShutdownRedelivers(t *testing.T) {
	q, c := testQueue(t)
	q.lease = 300 * time.Millisecond
	ctx := context.Background()
	if err := q.Enqueue(ctx, "a", "b", 0); err != nil {
		t.Fatal(err)
	}
	d := mustClaim(t, q, 1)
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- q.handle(work, d, func(ctx context.Context, d Delivery) Outcome { <-ctx.Done(); return Outcome{Err: ctx.Err()} })
	}()
	time.Sleep(2 * q.lease)
	if other, err := q.claim(ctx); err != nil || other != nil {
		t.Fatalf("live job reclaimed: %v %v", other, err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown: %v", err)
	}
	if err := c.ZAdd(ctx, q.keys[0], redis.Z{Score: 1, Member: "a"}).Err(); err != nil {
		t.Fatal(err)
	}
	mustClaim(t, q, 2)
}

// Leave the process from inside the handler. No shutdown hook, acknowledgement,
// lease cleanup or shared Go state can help the replacement consumer.
func TestQueueReclaimsAfterProcessExit(t *testing.T) {
	if name := os.Getenv("DEEPORG_TEST_CRASH_QUEUE"); name != "" {
		var c redis.UniversalClient
		if seed := os.Getenv("DEEPORG_TEST_QUEUE_CLUSTER"); seed != "" {
			opts, err := redis.ParseClusterURL(seed)
			if err != nil {
				t.Fatal(err)
			}
			c = redis.NewClusterClient(opts)
		} else {
			c = redis.NewClient(&redis.Options{Network: "unix", Addr: os.Getenv("DEEPORG_TEST_CRASH_SOCKET")})
		}
		q, err := New(c, name)
		if err != nil {
			t.Fatal(err)
		}
		q.lease = 300 * time.Millisecond
		d := mustClaim(t, q, 1)
		if err := q.handle(t.Context(), d, func(context.Context, Delivery) Outcome { os.Exit(23); return Outcome{} }); err != nil {
			t.Fatal(err)
		}
		t.Fatal("worker survived")
	}
	name := fmt.Sprintf("crash-%d", time.Now().UnixNano())
	q, client := namedTestQueue(t, name)
	if err := q.Enqueue(t.Context(), "job", "ref", 0); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestQueueReclaimsAfterProcessExit$")
	cmd.Env = append(os.Environ(), "DEEPORG_TEST_CRASH_QUEUE="+name)
	if single, ok := client.(*redis.Client); ok {
		cmd.Env = append(cmd.Env, "DEEPORG_TEST_CRASH_SOCKET="+single.Options().Addr)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("worker exit: %v %s", err, out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		d, err := q.claim(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if d != nil {
			if d.ID != "job" || d.Attempt != 2 {
				t.Fatalf("unexpected replay: %+v", d)
			}
			if err := q.transition(t.Context(), d, "done", ""); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("replacement worker never received the job")
}

func TestRecurringFailoverAndIndependentDelegates(t *testing.T) {
	root, c := testQueue(t)
	ctx := context.Background()
	periods := map[string]time.Duration{"tick": time.Hour}
	sweep, other := root.Recurring(periods), root.Recurring(periods)
	workers := root.Lane("delegates")
	for _, q := range []*Queue{sweep, workers} {
		t.Cleanup(func() {
			if err := c.Del(ctx, q.keys...).Err(); err != nil {
				t.Error(err)
			}
		})
	}
	for _, pair := range []struct {
		q  *Queue
		id string
	}{{root, "lead"}, {sweep, "tick"}, {workers, "child"}} {
		if err := pair.q.Enqueue(ctx, pair.id, pair.id, 0); err != nil {
			t.Fatal(err)
		}
		if got := mustClaim(t, pair.q, 1); got.ID != pair.id {
			t.Fatalf("wrong lane %s", got.ID)
		}
	}
	crash := func() {
		if err := c.ZAdd(ctx, sweep.keys[0], redis.Z{Score: 1, Member: "tick"}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	for attempt := 2; attempt <= maxAttempts+2; attempt++ {
		crash()
		d := mustClaim(t, other, attempt)
		if err := sweep.RegisterRecurring(ctx, map[string]string{"tick": "tick"}); err != nil {
			t.Fatal(err)
		}
		if got, err := sweep.claim(ctx); err != nil || got != nil {
			t.Fatalf("live lease lost %v %v", got, err)
		}
		if attempt == maxAttempts+2 {
			if err := other.handle(ctx, d, func(context.Context, Delivery) Outcome { return Outcome{} }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := sweep.RegisterRecurring(ctx, map[string]string{"tick": "tick"}); err != nil {
		t.Fatal(err)
	}
	if got, err := sweep.claim(ctx); err != nil || got != nil {
		t.Fatalf("registration disturbed next tick %v %v", got, err)
	}
	crash()
	mustClaim(t, sweep, 1)
}

func TestQueueReconcileDurableRowAfterRetryLimit(t *testing.T) {
	q, c := testQueue(t)
	ctx := t.Context()
	if err := q.Reconcile(ctx, "job", "version", 0); err != nil {
		t.Fatal(err)
	}
	old := mustClaim(t, q, 1)
	if err := q.transition(ctx, old, "dead", "unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := q.Reconcile(ctx, "job", "version", 0); err != nil {
		t.Fatal(err)
	}
	if job, err := q.claim(ctx); job != nil || err != nil {
		t.Fatalf("ignored cooldown: %v %v", job, err)
	}
	if err := c.ZIncrBy(ctx, q.keys[4], -120000, "job").Err(); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, "job", "version", 0); err != nil {
		t.Fatal(err)
	}
	if job, err := q.claim(ctx); job != nil || err != nil {
		t.Fatalf("ignored deduplication: %v %v", job, err)
	}
	if err := q.Reconcile(ctx, "job", "version", 0); err != nil {
		t.Fatal(err)
	}
	mustClaim(t, q, 1)
	if err := q.transition(ctx, old, "done", ""); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("late acknowledgement: %v", err)
	}
}

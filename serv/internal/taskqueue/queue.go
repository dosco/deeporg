// Package taskqueue coordinates at-least-once work over Redis or Valkey.
// Handlers own authorization and the durable record of their effects.
package taskqueue

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	jitter "math/rand/v2"
	"regexp"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed transitions.lua
var transitions string
var script = redis.NewScript(transitions)
var validName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,100}$`)
var ErrLeaseLost = errors.New("task lease lost")

const maxAttempts = 8
const maxDelay = 30 * 24 * time.Hour

type Queue struct {
	client  redis.Scripter
	keys    []string
	lease   time.Duration
	periods map[string]time.Duration
}

// New shares the same namespace between replicas of one installation.
func New(client redis.Scripter, name string) (*Queue, error) {
	if !validName.MatchString(name) {
		return nil, errors.New("invalid queue namespace")
	}
	prefix := "deeporg:tq:{" + name + "}:"
	var keys []string
	for _, suffix := range []string{"due", "bodies", "attempts", "owners", "terminal", "dead"} {
		keys = append(keys, prefix+suffix)
	}
	return &Queue{client: client, keys: keys, lease: time.Minute}, nil
}

type Delivery struct {
	ID      string
	Body    string
	Attempt int
	token   string
}

// Lane reserves consumer capacity in the same cluster slot. In particular,
// a parent waiting for a child must not occupy the last child consumer.
func (q *Queue) Lane(name string) *Queue {
	child := *q
	child.keys = make([]string, len(q.keys))
	for n, k := range q.keys {
		child.keys[n] = k + ":" + name
	}
	return &child
}

// Recurring uses the usual claim and renewal path. One entry per recurring
// operation survives crashes, without creating a terminal ID for every tick.
// The period map is fixed before any consumers start.
func (q *Queue) Recurring(periods map[string]time.Duration) *Queue {
	jobs := q.Lane("background")
	jobs.periods = periods
	jobs.lease = 12 * time.Second
	return jobs
}

func (q *Queue) Enqueue(ctx context.Context, id, body string, delay time.Duration) error {
	return q.enqueue(ctx, id, body, delay, false)
}

// Reconcile is for a versioned, still-pending installation row whose handler
// claims it conditionally. The store can supersede a stale Redis tombstone
// after a cooldown. Ordinary Enqueue retains its full deduplication window.
func (q *Queue) Reconcile(ctx context.Context, id, body string, delay time.Duration) error {
	return q.enqueue(ctx, id, body, delay, true)
}

func (q *Queue) enqueue(ctx context.Context, id, body string, delay time.Duration, reconcile bool) error {
	if id == "" || len(id) > 256 || len(body) > 64*1024 || delay < 0 || delay > maxDelay {
		return errors.New("invalid task ID, body or delay")
	}
	return script.Run(ctx, q.client, q.keys, "enqueue", id, body, delay.Milliseconds(), reconcile).Err()
}

// RegisterRecurring restores the small, fixed set of sweep jobs in one
// round trip, without resetting the next tick or stealing an active lease.
func (q *Queue) RegisterRecurring(ctx context.Context, bodies map[string]string) error {
	if len(bodies) == 0 {
		return nil
	}
	if len(bodies) > 64 {
		return errors.New("too many recurring tasks")
	}
	args := make([]any, 1, 1+2*len(bodies))
	args[0] = "register"
	for id, body := range bodies {
		if q.periods[id] <= 0 || len(id) > 256 || len(body) > 1024 {
			return errors.New("invalid recurring task")
		}
		args = append(args, id, body)
	}
	return script.Run(ctx, q.client, q.keys, args...).Err()
}

func (q *Queue) claim(ctx context.Context) (*Delivery, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	owner := hex.EncodeToString(token[:])
	items, err := script.Run(ctx, q.client, q.keys, "claim", owner, q.lease.Milliseconds(), maxAttempts, q.periods != nil).Slice()
	if err != nil || len(items) == 0 {
		return nil, err
	}
	if len(items) != 3 {
		return nil, errors.New("invalid task claim")
	}
	id, idOK := items[0].(string)
	body, bodyOK := items[1].(string)
	attempt, attemptOK := items[2].(int64)
	if !idOK || !bodyOK || !attemptOK {
		return nil, errors.New("invalid task record")
	}
	return &Delivery{ID: id, Body: body, Attempt: int(attempt), token: owner}, nil
}

func (q *Queue) transition(ctx context.Context, d *Delivery, op string, value any) error {
	n, err := script.Run(ctx, q.client, q.keys, op, d.ID, d.token, value).Int()
	if err == nil && n != 1 {
		return ErrLeaseLost
	}
	return err
}

// Outcome describes the handler's disposition. A nil error acknowledges the job.
// Errors retry with capped jitter unless Permanent is set. Reasons written
// to Redis should contain status codes or classifications, never response data.
type Outcome struct {
	Err        error
	Permanent  bool
	RetryAfter time.Duration
}

type Handler func(context.Context, Delivery) Outcome

func (q *Queue) handle(ctx context.Context, d *Delivery, handler Handler) error {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	renewed := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(q.lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-stopped:
				renewed <- nil
				return
			case <-work.Done():
				renewed <- work.Err()
				return
			case <-ticker.C:
				if err := q.transition(work, d, "renew", q.lease.Milliseconds()); err != nil {
					cancel()
					renewed <- err
					return
				}
			}
		}
	}()
	result := deliver(work, handler, *d)
	close(stopped)
	if err := <-renewed; err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if interval := q.periods[d.ID]; interval > 0 {
		if result.Err != nil {
			interval = max(interval, time.Second)
		}
		if err := q.transition(ctx, d, "repeat", interval.Milliseconds()); err != nil {
			return err
		}
		return result.Err
	}
	if result.Err == nil {
		return q.transition(ctx, d, "done", "")
	}
	if result.Permanent || d.Attempt >= maxAttempts {
		return q.transition(ctx, d, "dead", fmt.Sprintf("%.200s", result.Err.Error()))
	}
	delay := time.Duration(jitter.Int64N(int64(time.Second << min(d.Attempt-1, 7))))
	delay = max(delay, min(result.RetryAfter, maxDelay))
	return q.transition(ctx, d, "retry", delay.Milliseconds())
}

// Work runs one bounded consumer until shutdown. Run multiple consumers for
// concurrency. Claiming another task happens only after the prior handler exits.
func (q *Queue) Work(ctx context.Context, handler Handler, report func(error)) {
	consecutiveErrors := 0
	for ctx.Err() == nil {
		d, err := q.claim(ctx)
		if err == nil && d != nil {
			err = q.handle(ctx, d, handler)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if report != nil {
				report(err)
			} else {
				slog.Warn("task queue", "error", err)
			}
			consecutiveErrors = min(consecutiveErrors+1, 5)
		} else {
			consecutiveErrors = 0
			if d != nil {
				continue
			}
		}
		base := 250 * time.Millisecond << consecutiveErrors
		timer := time.NewTimer(base + time.Duration(jitter.Int64N(int64(base))))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// A failing in-process handler follows the same retry policy as a lost HTTP response.
func deliver(ctx context.Context, handler Handler, d Delivery) (out Outcome) {
	defer func() {
		if recover() != nil {
			out = Outcome{Err: errors.New("task handler panicked")}
		}
	}()
	return handler(ctx, d)
}

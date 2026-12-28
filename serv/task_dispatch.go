package serv

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
	"github.com/redis/go-redis/v9"
	"google.golang.org/api/idtoken"
)

const taskDispatchPath = "/internal/deeporg/tasks"
const reviewTaskKind = "review.continue"

type workRef struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

func (r workRef) taskID() string { return reviewKey(r.Kind, r.ID, r.Version) }

type taskDispatch struct {
	background   *taskqueue.Queue
	receiptRetry sync.Map // source name -> next time to attempt receipt DDL
	queue        *taskqueue.Queue
	delegates    *taskqueue.Queue
	redis        redis.UniversalClient
	name         string
	workers      int
	target       string
	secret       []byte
	http         *http.Client
}

func (d *taskDispatch) close() {
	if d.http != nil {
		d.http.CloseIdleConnections()
	}
	_ = d.redis.Close()
}

func taskQueueURL(conf *Config) string {
	if os.Getenv("DEEPORG_TASK_QUEUE") == "" {
		return ""
	}
	if address := os.Getenv("DEEPORG_TASK_QUEUE_URL"); address != "" {
		return address
	}
	return conf.Redis.URL
}

func configuredTaskDispatch(conf *Config) (*taskDispatch, error) {
	name := os.Getenv("DEEPORG_TASK_QUEUE")
	if name == "" {
		return nil, nil
	}
	address := taskQueueURL(conf)
	if address == "" {
		return nil, errors.New("task queue needs a Redis URL")
	}
	var err error
	d := &taskDispatch{name: name, workers: 1, secret: []byte(os.Getenv("DEEPORG_TASK_QUEUE_HTTP_KEY"))}
	if v := os.Getenv("DEEPORG_TASK_QUEUE_WORKERS"); v != "" {
		d.workers, err = strconv.Atoi(v)
		if err != nil || d.workers < 0 || d.workers > 64 {
			return nil, errors.New("task queue workers must be between 0 and 64")
		}
	}
	if len(d.secret) > 0 && len(d.secret) < 32 {
		return nil, errors.New("task queue HTTP key must be at least 32 bytes")
	}
	if origin := os.Getenv("DEEPORG_TASK_QUEUE_TARGET"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" || len(d.secret) == 0 {
			return nil, errors.New("task queue HTTP dispatch needs an HTTPS origin and a shared HTTP key")
		}
		d.target = "https://" + u.Host + taskDispatchPath
		d.http = &http.Client{}
		if audience := os.Getenv("DEEPORG_TASK_QUEUE_OIDC_AUDIENCE"); audience != "" {
			d.http, err = idtoken.NewClient(context.Background(), audience)
			if err != nil {
				return nil, fmt.Errorf("task queue OIDC identity: %w", err)
			}
		}
		d.http.Timeout = 15 * time.Minute
		d.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	d.redis, err = openRedisClient(address)
	if err != nil {
		return nil, err
	}
	d.queue, err = taskqueue.New(d.redis, name)
	if err != nil {
		_ = d.redis.Close()
		return nil, err
	}
	d.delegates = d.queue.Lane("delegates")
	d.background = d.queue.Recurring(backgroundPeriods())
	return d, nil
}

// A lead can wait for delegates without occupying their slots. Recurring
// scans retain capacity even when all regular workers are busy.
func (s *graphjinService) runTaskQueue(ctx context.Context) {
	defer s.revisionConsumerWG.Done()
	d := s.dispatch
	if d.workers == 0 {
		return
	}
	handle := s.executeWorkRef
	if d.target != "" {
		handle = d.post
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	for _, q := range []*taskqueue.Queue{d.queue, d.delegates, d.background} {
		for range d.workers {
			workers.Go(func() {
				q.Work(ctx, handle, func(err error) {
					if s.log != nil {
						s.log.Warnf("task dispatcher: %v", err)
					}
				})
			})
		}
	}
	d.registerBackground(ctx, s)
}

func (s *graphjinService) enqueueReview(ctx context.Context, q *humanReview) error {
	d := s.liveService().dispatch
	if d == nil || q.Status != reviewQueued || q.Namespace != s.reviewNamespace(context.Background()) {
		return nil
	}
	ref := workRef{reviewTaskKind, q.ID, q.Version}
	return d.enqueue(ctx, ref, q.RetryAt)
}

func (d *taskDispatch) enqueue(ctx context.Context, ref workRef, runAt time.Time) error {
	b, err := json.Marshal(ref)
	if err != nil {
		return err
	}
	queue := d.queue
	if ref.Kind == sweepJob {
		queue = d.background
	}
	if ref.Kind == workerJob {
		queue = d.delegates
	}
	return queue.Reconcile(ctx, ref.taskID(), string(b), max(time.Until(runAt), 0))
}

// Rebuild delivery from committed work after an enqueue error or Redis data
// loss. The row version is the same on a normal enqueue and on reconciliation.
func (s *graphjinService) reconcileReviewDeliveries(ctx context.Context) error {
	if s.conf().artifactSourceReadOnly() {
		return nil
	}
	// The recurring review task owns the scan lease. An interrupted scan
	// leaves committed rows eligible for the next pass.
	rows, err := s.readReviews(ctx, gql.Eq("state", "queued"))
	if err != nil {
		return err
	}
	for i := range rows {
		if rows[i].Namespace == s.reviewNamespace(ctx) {
			if err = s.enqueueReview(ctx, &rows[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *graphjinService) executeWorkRef(ctx context.Context, d taskqueue.Delivery) taskqueue.Outcome {
	var r workRef
	if json.Unmarshal([]byte(d.Body), &r) != nil || r.ID == "" || r.Version == "" || d.ID != r.taskID() {
		return taskqueue.Outcome{Permanent: true, Err: errors.New("invalid task reference")}
	}
	defer s.useRuntime()()
	switch r.Kind {
	case reviewTaskKind:
		return s.executeReviewDelivery(ctx, r)
	case sweepJob:
		return s.executeSweep(ctx, r)
	case scheduleJob, verificationJob, outcomeJob:
		return s.executeDueWork(ctx, r)
	case watchJob:
		return s.executeWatchDelivery(ctx, r)
	case approvalJob:
		return s.executeApprovalDelivery(ctx, r)
	case workerJob:
		return s.executeWorkerDelivery(ctx, r)
	case chatJob:
		return s.executeChatDelivery(ctx, r)
	default:
		return taskqueue.Outcome{Permanent: true, Err: errors.New("unknown task kind")}
	}
}

func (s *graphjinService) executeReviewDelivery(ctx context.Context, r workRef) taskqueue.Outcome {
	if !s.threadsEnabled() || s.conf().artifactSourceReadOnly() {
		return taskqueue.Outcome{Err: errors.New("review store unavailable")}
	}
	q, err := s.loadReview(ctx, r.ID)
	if err != nil {
		return taskqueue.Outcome{Err: errors.New("review read failed")}
	}
	if q == nil || q.Version != r.Version || q.Status != reviewQueued {
		return taskqueue.Outcome{}
	}
	if q.Namespace != s.reviewNamespace(ctx) {
		return taskqueue.Outcome{Permanent: true, Err: errors.New("wrong queue namespace")}
	}
	if delay := time.Until(q.RetryAt); delay > 0 {
		return taskqueue.Outcome{Err: errors.New("review deferred"), RetryAfter: delay}
	}
	if err = s.continueQueuedReview(ctx, q, time.Now().UTC()); err != nil && !errors.Is(err, errReviewStale) {
		return taskqueue.Outcome{Err: errors.New("review continuation failed")}
	}
	return taskqueue.Outcome{}
}

func (d *taskDispatch) signature(ts, id, attempt, body string) []byte {
	mac := hmac.New(sha256.New, d.secret)
	fmt.Fprintf(mac, "POST\n%s\n%s\n%s\n%s\n%s\n%s", taskDispatchPath, d.name, ts, id, attempt, body)
	return mac.Sum(nil)
}

func (d *taskDispatch) post(ctx context.Context, job taskqueue.Delivery) taskqueue.Outcome {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.target, strings.NewReader(job.Body))
	if err != nil {
		return taskqueue.Outcome{Err: errors.New("invalid task endpoint"), Permanent: true}
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	attempt := strconv.Itoa(job.Attempt)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Task-ID", job.ID)
	req.Header.Set("X-Task-Attempt", attempt)
	req.Header.Set("X-Task-Time", ts)
	req.Header.Set("X-Task-Signature", hex.EncodeToString(d.signature(ts, job.ID, attempt, job.Body)))
	resp, err := d.http.Do(req)
	if err != nil {
		return taskqueue.Outcome{Err: errors.New("HTTP delivery interrupted")}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	code := resp.StatusCode
	if code >= 200 && code < 300 {
		return taskqueue.Outcome{}
	}
	retry := code == 408 || code == 429 || code >= 500
	return taskqueue.Outcome{Err: fmt.Errorf("HTTP status %d", code), Permanent: !retry, RetryAfter: taskRetryAfter(resp.Header.Get("Retry-After"))}
}

func taskRetryAfter(header string) time.Duration {
	if n, err := strconv.ParseInt(header, 10, 64); err == nil && n >= 0 {
		return time.Duration(min(n, 30*24*3600)) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		return min(max(time.Until(t), 0), 30*24*time.Hour)
	}
	return 0
}

func (s *graphjinService) taskDispatchHTTP(w http.ResponseWriter, req *http.Request) {
	d := s.dispatch
	if d == nil || len(d.secret) == 0 {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ts, id, attempt := req.Header.Get("X-Task-Time"), req.Header.Get("X-Task-ID"), req.Header.Get("X-Task-Attempt")
	n, err := strconv.ParseInt(ts, 10, 64)
	now := time.Now().Unix()
	if err != nil || n < now-60 || n > now+60 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 4096))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	sig, err := hex.DecodeString(req.Header.Get("X-Task-Signature"))
	if err != nil || !hmac.Equal(sig, d.signature(ts, id, attempt, string(b))) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	result := s.executeWorkRef(req.Context(), taskqueue.Delivery{ID: id, Body: string(b)})
	switch {
	case result.Err == nil:
		w.WriteHeader(http.StatusNoContent)
	case result.Permanent:
		w.WriteHeader(http.StatusUnprocessableEntity)
	default:
		if result.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(result.RetryAfter.Seconds())+1))
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

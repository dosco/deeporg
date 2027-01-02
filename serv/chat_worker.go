package serv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

const (
	workerJob       = "chat.delegate"
	chatWorkerKind  = "chat_worker_v1"
	workerHeartbeat = 3 * time.Second
)

// The parent holds the run lease. A worker may reserve steps only under that
// same token. Never recover a stalled worker by issuing another simultaneous
// call: abandon the parent attempt so takeover reconciles pending proofs first.
type workerInput struct {
	Operating                 *gjagent.OperatingContext `json:",omitempty"`
	DocumentReads             bool
	ProposalReads             bool
	Run, Token, Name, Version string
	Index                     int
	ReadOnly                  bool
	Request                   gjagent.Request
	Prefetch                  []string
	Observed                  any
}
type workerResult struct {
	Evidence []proposalRead
	Reads    []documentRead
	Response gjagent.Response
	Events   []gjagent.ActionEvent
	Audits   []core.ExecutionAudit
	Watches  []string
	Failure  string
}

func decodeWorker(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

func (j *chatJournal) delegate(ctx context.Context, d *taskDispatch, question gjagent.DelegateRequest, req gjagent.Request, name string) (gjagent.Response, error) {
	var empty gjagent.Response
	id := reviewKey(j.id, name, question.Question, strconv.FormatBool(question.ReadOnly))
	ref := workRef{workerJob, id, reviewKey(j.token, id)}
	job := workerInput{ProposalReads: workerReads(ctx) != nil, Operating: req.Operating, DocumentReads: turnDocumentReads(ctx) != nil, Run: j.id, Token: j.token, Name: name, Version: ref.Version, Index: question.Index, ReadOnly: question.ReadOnly, Request: req, Prefetch: req.PrefetchCatalogIDs, Observed: req.ObservedRows}
	raw, err := json.Marshal(job)
	if err != nil {
		return empty, j.fail(err)
	}
	queued := "queued:" + ref.Version
	working := "working:" + ref.Version
	err = j.txn(ctx, func(tx *sql.Tx) error {
		if _, e := j.lock(ctx, tx, false); e != nil {
			return e
		}
		// A completed result can outlive the lead that requested it. Only reset
		// unfinished work from an older, fenced parent.
		var state string
		e := j.st.statement(privateWorkerState).Row(ctx, tx, chatWorkerKind, id).Scan(&state)
		if e == nil {
			if state == "done" || state == queued || state == working {
				return nil
			}
			_, e = j.st.statement(authDelete).Exec(ctx, tx, chatWorkerKind, id)
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		_, e = j.st.statement(privateInsertWorker).Exec(ctx, tx, chatWorkerKind, id, j.id, queued, string(raw), time.Now().UnixMilli())
		return e
	})
	if err != nil {
		return empty, j.fail(err)
	}
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	var last, outage time.Time
	for {
		var state string
		var updated int64
		err = j.st.statement(privateWorkerLease).Row(ctx, j.st.db, chatWorkerKind, id).Scan(&state, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, j.fail(errChatFenced)
		}
		if err != nil {
			return empty, j.fail(err)
		}
		switch state {
		case "done":
			row, e := j.st.get(ctx, chatWorkerKind, id)
			if e != nil || row == nil || row.stateKey != "done" {
				return empty, j.fail(errChatUnavailable)
			}
			var result workerResult
			if decodeWorker(row.data, &result) != nil {
				return empty, j.fail(errChatChanged)
			}
			if !core.SourceAccessStillCurrent(ctx) || j.authorized != nil && !j.authorized() {
				return empty, j.fail(errChatAccess)
			}
			if j.audit != nil {
				for _, a := range result.Audits {
					j.audit.record(ctx, a)
				}
			}
			for _, w := range result.Watches {
				recordWatchCreated(ctx, w)
			}
			if question.Observer != nil {
				for _, event := range result.Events {
					question.Observer(event)
				}
			}
			if result.Failure != "" {
				return result.Response, errors.New(result.Failure)
			}
			turnDocumentReads(ctx).add(result.Reads...)
			workerReads(ctx).add(result.Evidence...)
			return result.Response, nil
		case queued:
			// Re-offer the same ID after lost Redis state. No second execution can
			// pass the conditional claim, even after an uncertain enqueue.
			if time.Since(last) > 2*time.Second {
				if e := d.enqueue(ctx, ref, time.Time{}); e != nil {
					// The input already committed. Keep this lead and its
					// existing checkpoints through a brief Redis outage.
					if outage.IsZero() {
						outage = time.Now()
					}
					if time.Since(outage) > 5*workerHeartbeat {
						return empty, j.fail(errChatUnavailable)
					}
				} else {
					outage = time.Time{}
				}
				last = time.Now()
			}
		case working:
			if time.Since(time.UnixMilli(updated)) > 5*workerHeartbeat {
				return empty, j.fail(errChatUnavailable)
			}
		case "access":
			return empty, j.fail(errChatAccess)
		case "uncertain":
			return empty, j.fail(errChatUncertain)
		case "changed":
			return empty, j.fail(errChatChanged)
		case "retry":
			return empty, j.fail(errChatUnavailable)
		default:
			return empty, j.fail(errChatFenced)
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-tick.C:
		}
	}
}

func (s *graphjinService) executeWorkerDelivery(ctx context.Context, ref workRef) taskqueue.Outcome {
	retry := taskqueue.Outcome{Err: errChatUnavailable}
	if !s.threadsEnabled() || s.conf().artifactSourceReadOnly() {
		return retry
	}
	db, kind, ok := s.threadDB()
	if !ok {
		return retry
	}
	st := newSQLAuthStore(db, kind, s.conf().Core.EffectiveArtifactsConfig().Schema)
	row, err := st.get(ctx, chatWorkerKind, ref.ID)
	if err != nil {
		return retry
	}
	if row == nil || row.stateKey != "queued:"+ref.Version {
		return taskqueue.Outcome{}
	}
	var job workerInput
	if decodeWorker(row.data, &job) != nil || job.Version != ref.Version || reviewKey(job.Token, ref.ID) != ref.Version {
		return taskqueue.Outcome{Permanent: true, Err: errChatChanged}
	}
	j := s.chatJournal(job.Run)
	j.token = job.Token
	working := "working:" + ref.Version
	var thread string
	var in chatInput
	err = j.txn(ctx, func(tx *sql.Tx) error {
		if _, e := j.lock(ctx, tx, false); e != nil {
			return e
		}
		res, e := st.statement(privateClaimWorker).Exec(ctx, tx, chatWorkerKind, ref.ID, j.id, row.stateKey, working, time.Now().UnixMilli())
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errChatFenced
		}
		var raw []byte
		if e = st.statement(privateInputData).Row(ctx, tx, chatInputKind, j.id).Scan(&thread, &raw); e != nil {
			return e
		}
		return json.Unmarshal(raw, &in)
	})
	if errors.Is(err, errChatFenced) || errors.Is(err, context.Canceled) {
		return taskqueue.Outcome{}
	}
	if err != nil {
		return retry
	}
	result, state := s.runChatWorker(ctx, j, ref.ID, working, thread, in, job)
	data, err := json.Marshal(result)
	if err != nil {
		return retry
	}
	err = j.txn(ctx, func(tx *sql.Tx) error {
		if _, e := j.lock(ctx, tx, false); e != nil {
			return e
		}
		_, e := st.statement(privateTransitionWorker).Exec(ctx, tx, chatWorkerKind, ref.ID, working, state, string(data))
		return e
	})
	if err != nil && !errors.Is(err, errChatFenced) {
		return retry
	}
	return taskqueue.Outcome{}
}

func (s *graphjinService) runChatWorker(ctx context.Context, j *chatJournal, id, working, thread string, in chatInput, job workerInput) (workerResult, string) {
	var out workerResult
	owner, grant, err := s.chatOwner(in)
	if err != nil {
		return out, "access"
	}
	row, err := s.threadStoreRow(ctx, thread)
	if err != nil {
		return out, "retry"
	}
	row = effectiveBotThread(row, in.BotID)
	if _, _, err = s.validateChatOwner(owner, grant, in, row, j.id); err != nil {
		return out, "access"
	}
	j.authorized = s.checkRunGrant(in)
	conf := agentConfigFromService(s.conf())
	if b := in.Background; b != nil {
		owner = backgroundAgent(owner)
		if b.ReviewID != "" {
			conf = s.reviewAgentConfig()
		} else if b.Origin.WatchID != "" {
			conf = watchRoutineAgentConfig(s.conf())
		}
	}
	if threadHasSource(row) {
		conf = readOnlyAgentConfig(conf)
	}
	if job.ReadOnly {
		conf.ReadOnly = true
	}
	runner, err := newGraphJinAgentRunner(s, conf)
	if err != nil {
		return out, "retry"
	}
	owner = withWatchCreatedRecorder(withAgentCaller(withRunSpeaker(withThreadBot(owner, row, in.Profile, in.Inputs.Isolated), thread, j.id, in.Inputs.Bot)))
	owner = context.WithValue(owner, auditDelegateKey{}, job.Index)
	worker, cancel := context.WithCancel(owner)
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	done := make(chan struct{})
	go func(worker context.Context) {
		defer close(done)
		tick := time.NewTicker(workerHeartbeat)
		defer tick.Stop()
		for {
			select {
			case <-worker.Done():
				return
			case <-tick.C:
			}
			st, e := j.runStatus(worker)
			if e != nil || st != runStatusRunning || !j.authorized() {
				cancel()
				return
			}
			res, e := j.st.writeExec(worker, j.st.statement(privateUpdateWorker), chatWorkerKind, id, working, time.Now().UnixMilli())
			if e != nil {
				cancel()
				return
			}
			if n, e := res.RowsAffected(); e != nil || n != 1 {
				cancel()
				return
			}
		}
	}(worker)
	defer func() { cancel(); <-done }()
	var mu sync.Mutex
	req := job.Request
	req.Operating = job.Operating
	req.PrefetchCatalogIDs, req.ObservedRows = job.Prefetch, job.Observed
	req.Capabilities = s.agentCapabilityProfile(owner)
	req.Observer = func(event gjagent.ActionEvent) { mu.Lock(); defer mu.Unlock(); out.Events = append(out.Events, event) }
	if !s.conf().Core.Threads.DisableExecutionAudit {
		worker = core.WithExecutionAudit(worker, func(_ context.Context, a core.ExecutionAudit) {
			mu.Lock()
			defer mu.Unlock()
			out.Audits = append(out.Audits, a)
		})
	}
	if job.DocumentReads {
		worker = context.WithValue(worker, documentReadsKey{}, new(documentReads))
	}
	if job.ProposalReads {
		worker = context.WithValue(worker, proposalReadsKey{}, new(proposalProof))
	}
	out.Response, err = runner.Run(j.lane(worker, job.Name), req)
	out.Evidence = workerReads(worker).snapshot()
	out.Reads = turnDocumentReads(worker).snapshot()
	if worker.Err() != nil {
		return workerResult{}, "retry"
	}
	if !j.authorized() || !core.SourceAccessStillCurrent(worker) {
		return workerResult{}, "access"
	}
	if failure := j.failure(); failure != nil {
		switch {
		case errors.Is(failure, errChatAccess):
			return workerResult{}, "access"
		case errors.Is(failure, errChatChanged):
			return workerResult{}, "changed"
		case errors.Is(failure, errChatUncertain):
			return workerResult{}, "uncertain"
		default:
			return workerResult{}, "retry"
		}
	}
	if err != nil {
		out.Failure = gjagent.SanitizeText(err.Error(), configuredAgentSecret(conf))
	}
	out.Watches = watchesCreatedIn(owner)
	return out, "done"
}

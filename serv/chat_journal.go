package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	chatRunPrefix = "run_chat_"
	chatJob       = "chat.resume"
	chatInputKind = "chat_input_v1"
	chatStepKind  = "chat_step_v1"
	chatEventKind = "chat_event_v1"
)

var (
	errChatUnavailable = errors.New("Chat recovery is waiting for the installation store.")
	errChatFenced      = errors.New("chat attempt lost ownership")
	errChatUncertain   = errors.New("This run stopped with an unconfirmed write. Check the destination before retrying.")
	errChatChanged     = errors.New("The saved chat execution no longer matches its checkpoint.")
	errChatAccess      = errors.New("The original chat permissions are no longer available.")
)

type chatInput struct {
	BotMemoryVersion          string                    `json:",omitempty"`
	Document                  *documentChatRequest      `json:",omitempty"`
	Operating                 *gjagent.OperatingContext `json:",omitempty"`
	BotID                     string                    `json:",omitempty"`
	Background                *backgroundTurn           `json:",omitempty"`
	TaskPin                   string
	TaskHistory               []gjagent.Turn
	Request                   gjagent.Request
	Profile                   *gjagent.ProfileInstructions
	Inputs                    auditInputs
	Owner, Account            string
	Role, Scope, Grant        string
	Config, Namespace, Choice string
	Stream                    bool
	MCP                       bool
}
type chatJournal struct {
	st         *sqlAuthStore
	id, token  string
	s          *graphjinService
	authorized func() bool
	distribute bool
	audit      *runAuditRecorder
	mu         sync.Mutex
	firstErr   error
}
type chatLane struct {
	j     *chatJournal
	name  string
	mu    sync.Mutex
	calls map[string]int
}
type chatLaneKey struct{}

func (j *chatJournal) lane(ctx context.Context, name string) context.Context {
	l := &chatLane{j: j, name: name, calls: make(map[string]int)}
	return gjagent.WithStepJournal(context.WithValue(ctx, chatLaneKey{}, l), l.step)
}
func checkpointWorker(ctx context.Context, d gjagent.DelegateRequest, runner graphjinAgentRunner, req gjagent.Request) (gjagent.Response, error) {
	l, _ := ctx.Value(chatLaneKey{}).(*chatLane)
	if l == nil {
		return runner.Run(ctx, req)
	}
	name := "worker." + strconv.Itoa(d.Index)
	// Keep any eligible definitions with the private worker checkpoint. A
	// recovered delegation can feed the same document draft without rerunning it.
	type checkpoint struct {
		gjagent.Response
		Reads       []documentRead `json:"document_reads,omitempty"`
		Evidence    []proposalRead `json:"proposal_reads,omitempty"`
		ObjectiveID string         `json:"objective_id,omitempty"`
	}
	parent := turnDocumentReads(ctx)
	evidence := workerReads(ctx)
	key := []any{d.Question, d.ReadOnly}
	binding, _ := ctx.Value(accessHistoryWorkerKey{}).(string)
	if binding != "" {
		// A recovered private read must still have the same authority.
		key = append(key, binding)
	}
	if d.KeepOpen {
		key = append(key, "keep_open")
	}
	if d.ReplyTo != nil {
		key = append(key, "reply", d.ReplyTo.Index, documentHash(req.Context))
	}
	setup, _ := ctx.Value(objectiveSetupKey{}).(*objectiveRuntime)
	if d.Objective {
		if setup == nil {
			return gjagent.Response{}, errWatchObjective
		}
		key = append(key, "objective", documentHash(req.Instruction, req.Context, setup.allowed))
	}
	if d.Feasibility {
		w, ok := runner.(feasibilityWorker)
		if !ok || !req.FeasibilityOnly || req.PlanMode != d.PlanMode || w.rt.mode != d.PlanMode {
			return gjagent.Response{}, errObjectiveUnavailable
		}
		key = append(key, "feasibility", documentHash(req.PlanMode, req.Instruction, req.Context, w.rt.allowed, proposalScope(ctx, "", "", "")))
	}
	if d.Analysis != "" {
		w, ok := runner.(analysisWorker)
		if !ok || req.Analysis != d.Analysis || w.rt.mode != d.Analysis || !w.rt.current(ctx) {
			return gjagent.Response{}, errAnalysisUnavailable
		}
		key = append(key, d.Analysis, documentHash(req.Instruction, req.Context, w.rt.scope))
	}
	if d.Compare {
		w, ok := runner.(comparisonWorker)
		if !ok {
			return gjagent.Response{}, errScenarioUnavailable
		}
		key = append(key, "compare", documentHash(proofFrom(ctx).snapshot(), w.runtime.catalog.revisions))
	}
	if d.Proposal || d.StatedChange {
		key = append(key, "proposal", d.Proposal, documentHash(proofFrom(ctx).snapshot()))
	}
	result, err := gjagent.Checkpoint(ctx, name, key, false, func() (checkpoint, error) {
		if parent != nil {
			ctx = context.WithValue(ctx, documentReadsKey{}, new(documentReads))
		}
		if evidence != nil {
			ctx = context.WithValue(ctx, proposalReadsKey{}, new(proposalProof))
		}
		var resp gjagent.Response
		var err error
		// Keep proposals and objective setup with the lead. Remote workers
		// do not carry the private approval, measurement or setup guards.
		if dispatch := l.j.s.liveService().dispatch; binding == "" && !d.KeepOpen && d.ReplyTo == nil && !d.Compare && !d.Feasibility && d.Analysis == "" && !d.Objective && !d.Proposal && !d.StatedChange && l.j.distribute && dispatch != nil && dispatch.delegates != nil {
			resp, err = l.j.delegate(ctx, dispatch, d, req, name)
		} else {
			resp, err = runner.Run(l.j.lane(ctx, name), req)
		}
		saved := checkpoint{Response: resp, Reads: turnDocumentReads(ctx).snapshot(), Evidence: workerReads(ctx).snapshot()}
		if d.Objective {
			saved.ObjectiveID, _ = setup.saved.Load().(string)
		}
		return saved, err
	})
	if err == nil {
		if d.Objective && result.ObjectiveID != "" {
			setup.saved.Store(result.ObjectiveID)
			setup.submitted.Store(true)
		}
		parent.add(result.Reads...)
		evidence.add(result.Evidence...)
	}
	return result.Response, err
}
func (j *chatJournal) txn(ctx context.Context, call func(*sql.Tx) error) error {
	_, err := storeWithBusyRetry(ctx, j.st.dbType, func() (bool, error) { return true, storeTransaction(ctx, j.st.db, j.st.dbType, call) })
	return err
}

// Taking the run's write lock serializes reservations, takeover, and settlement
// across processes. No remote work takes place inside this transaction.
func (j *chatJournal) lock(ctx context.Context, tx *sql.Tx, terminal bool) (string, error) {
	q := j.st.statement(privateLockRun)
	if _, err := q.Exec(ctx, tx, j.id); err != nil {
		return "", err
	}
	status, err := j.runStatus(withStoreTx(ctx, tx))
	if err != nil {
		return "", err
	}
	if !terminal && status == runStatusCancelRequested {
		return "", context.Canceled
	}
	if status != runStatusRunning && !(terminal && status == runStatusCancelRequested) {
		return "", errChatFenced
	}
	return status, nil
}
func (j *chatJournal) failure() error { j.mu.Lock(); defer j.mu.Unlock(); return j.firstErr }
func (j *chatJournal) fail(err error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.firstErr == nil {
		j.firstErr = err
	}
	return j.firstErr
}

func (l *chatLane) step(ctx context.Context, name string, input any, effect bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	l.mu.Lock()
	sequence := name
	if effect {
		sequence = "effect"
	}
	n := l.calls[sequence]
	l.calls[sequence]++
	l.mu.Unlock()
	j := l.j
	if !core.SourceAccessStillCurrent(ctx) || j.authorized != nil && !j.authorized() {
		return nil, j.fail(errChatAccess)
	}
	if err := j.failure(); err != nil {
		return nil, err
	}
	step := j.id + "." + reviewKey(l.name, sequence, strconv.Itoa(n))
	inputJSON, err := json.Marshal(input)
	if err != nil {
		return nil, j.fail(err)
	}
	sig := reviewKey(name, string(inputJSON))
	guarded := effect && name == "graphql"
	mutation := chatMutation{j: j, step: step, sig: sig, expected: "pending"}
	if guarded {
		mutation.expected = "plan:" + sig
	}
	var saved []byte
	var exists bool
	err = j.txn(ctx, func(tx *sql.Tx) error {
		if _, err := j.lock(ctx, tx, false); err != nil {
			return err
		}
		var state string
		err := j.st.statement(privateStepData).Row(ctx, tx, chatStepKind, step).Scan(&state, &saved)
		if err == nil {
			if state == "pending" {
				return errChatUncertain
			}
			if !effect && state == "started:"+sig {
				return nil
			}
			if guarded && state == "read:"+sig {
				return mutation.save(ctx, tx, state, mutation.expected, nil)
			}
			if guarded && state == mutation.expected {
				if len(saved) != 0 && (json.Unmarshal(saved, &mutation.prepared) != nil || mutation.prepared.Marker == "") {
					return errChatChanged
				}
				return nil
			}
			if state != sig && state != "written:"+sig {
				return errChatChanged
			}
			exists = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// A replay whose shape changed must never issue a previously
		// confirmed write at a new position in the program.
		if effect && j.authorized != nil {
			var prior int
			err := j.st.statement(privatePriorStep).Row(ctx, tx, chatStepKind, j.id, "written:"+sig).Scan(&prior)
			if err == nil {
				return errChatChanged
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		state = "started:" + sig
		if effect {
			state = mutation.expected
		}
		// Usage and document edits live entirely in this store. Keep them in the same transaction
		// as its checkpoint so no crash leaves a paid run ambiguous.
		if effect && (name == usageCheckpoint || name == documentCheckpoint) {
			local := withStoreTx(ctx, tx)
			if name == documentCheckpoint {
				local = withAccessTx(local, j.st.db, tx)
			}
			saved, err = call(local)
			if err != nil {
				return err
			}
			state, exists = "written:"+sig, true
		}
		_, err = j.st.statement(privateInsertStep).Exec(ctx, tx, chatStepKind, step, j.id, state, string(saved))
		return err
	})
	if err != nil {
		return nil, j.fail(err)
	}
	if exists {
		return saved, nil
	}
	confirmedWrite := effect
	callCtx := ctx
	if guarded {
		parent := ctx
		args, _ := input.(map[string]any)
		callCtx = core.WithGuardedOperationJournal(ctx, stringArg(args, "query"), func() error {
			err := j.txn(parent, func(tx *sql.Tx) error {
				if _, err := j.lock(parent, tx, false); err != nil {
					return err
				}
				_, err := j.st.statement(privateSetStepState).Exec(parent, tx, "read:"+sig, chatStepKind, step)
				return err
			})
			if err != nil {
				return j.fail(err)
			}
			confirmedWrite = false
			return nil
		}, mutation.execute, func() error {
			if mutation.prepared.Marker != "" {
				return j.fail(errChatChanged)
			}
			err := j.txn(parent, func(tx *sql.Tx) error {
				if _, err := j.lock(parent, tx, false); err != nil {
					return err
				}
				_, err := j.st.statement(privateMarkPending).Exec(parent, tx, chatStepKind, step)
				return err
			})
			if err != nil {
				return j.fail(err)
			}
			return nil
		})
	}
	// The operation guard belongs only to the tool call. The store queries
	// used to settle it must never consume the same reservation.
	out, err := call(callCtx)
	// A model may turn a failed delegation into a plausible answer. Never
	// checkpoint it over a retryable failure from a nested journal step.
	if failure := j.failure(); failure != nil {
		return nil, failure
	}
	if err != nil {
		if confirmedWrite {
			return nil, j.fail(errChatUncertain)
		}
		return nil, err
	}
	if mutation.saved {
		// The worker result already committed with the business rows.
		return out, nil
	}
	err = j.txn(ctx, func(tx *sql.Tx) error {
		if _, err := j.lock(ctx, tx, false); err != nil {
			return err
		}
		state := sig
		if confirmedWrite {
			state = "written:" + sig
		}
		_, err := j.st.statement(privateSaveStep).Exec(ctx, tx, state, string(out), chatStepKind, step)
		if err == nil && mutation.receipt != nil {
			return mutation.confirm(ctx, tx, *mutation.receipt)
		}
		return err
	})
	if err != nil {
		return nil, j.fail(err)
	}
	return out, nil
}

func (s *graphjinService) chatJournal(runID string) *chatJournal {
	db, kind, ok := s.threadDB()
	if !ok {
		return nil
	}
	st := newSQLAuthStore(db, kind, s.conf().Core.EffectiveArtifactsConfig().Schema)
	token := taskRandomHex()
	if !strings.HasPrefix(runID, chatRunPrefix) {
		token = backgroundTokenPrefix + token
	}
	return &chatJournal{st: st, id: runID, token: token, s: s}
}

func (j *chatJournal) deadline() int64 {
	return time.Now().Add(time.Duration(j.s.conf().Core.EffectiveThreadsConfig().RunLeaseSeconds) * time.Second).UnixMilli()
}

func (j *chatJournal) appendMessage(ctx context.Context, tx *sql.Tx, spec messageSpec) error {
	spec.RunID = j.id
	_, err := j.s.appendMessage(withStoreTx(ctx, tx), spec)
	return err
}

func (j *chatJournal) start(ctx context.Context, r *threadRun, in chatInput, shown, storedProfile string) error {
	j.distribute = in.Grant != ""
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	now := storeNow()
	return j.txn(ctx, func(tx *sql.Tx) error {
		res, err := j.st.statement(privateClaimThread).Exec(ctx, tx, j.id, now, now, now, threadTitleFrom(shown), r.threadID, storedProfile)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errThreadBusy
		}
		err = j.s.insertRunForReplica(withStoreTx(ctx, tx), r.thread, j.id, j.token)
		if err != nil {
			return err
		}
		_, err = j.st.statement(privateInsertStep).Exec(ctx, tx, chatInputKind, j.id, r.threadID, hashString(in.Namespace), string(raw))
		if err != nil {
			return err
		}
		return j.appendMessage(ctx, tx, messageSpec{ThreadID: r.threadID, Role: "user", SpeakerID: r.inputs.Initiator, Content: shown, AccountID: stringMapValue(r.thread, "account_id"), OwnerID: stringMapValue(r.thread, "owner_id")})
	})
}

func (j *chatJournal) event(ctx context.Context, tx *sql.Tx, kind string, payload any) (int64, error) {
	ctx = withStoreTx(ctx, tx)
	rows, err := j.s.internalStoreRows(ctx, j.s.storeQuery("run_events", "seq").
		Where(gql.Eq("run_id", j.id)).
		OrderBy(gql.Desc("seq")).
		Limit(1))
	if err != nil {
		return 0, err
	}
	seq := int64(1)
	if len(rows) > 0 {
		seq += int64MapValue(rows[0], "seq")
	}
	return seq, j.s.appendRunEvent(ctx, j.id, seq, kind, payload)
}

// Ax rebuilds the lead and worker action logs during replay. Keep a single
// progress event for each logical action, including newly completed work.
func (j *chatJournal) action(ctx context.Context, event gjagent.ActionEvent, payload any) (int64, error) {
	index := event.Index
	if event.Source == "lead" && event.Delegate > 0 {
		index = 0
	} // parallel lead indices are wall-clock ordered
	id := j.id + "." + reviewKey(strconv.Itoa(event.Delegate), strconv.Itoa(index), event.Source, event.Tool, event.Status)
	var seq int64
	err := j.txn(ctx, func(tx *sql.Tx) error {
		if _, err := j.lock(ctx, tx, false); err != nil {
			return err
		}
		var exists int
		err := j.st.statement(privateStepExists).Row(ctx, tx, chatEventKind, id).Scan(&exists)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = j.st.statement(privateInsertEvent).Exec(ctx, tx, chatEventKind, id, j.id, "")
		if err != nil {
			return err
		}
		seq, err = j.event(ctx, tx, "action", payload)
		return err
	})
	if err == nil && seq != 0 {
		j.s.liveService().revisions.runChanged(j.id)
	}
	return seq, err
}

type chatSettlement struct {
	response               gjagent.Response
	state                  string
	result                 any
	resultSeq, completeSeq int64
}

func (j *chatJournal) heartbeat(ctx context.Context) (string, error) {
	_, err := j.st.writeExec(ctx, j.st.statement(privateRenewRun), j.deadline(), j.id, j.token)
	if err != nil {
		return "", err
	}
	return j.runStatus(ctx)
}

func (j *chatJournal) runStatus(ctx context.Context) (string, error) {
	rows, err := j.s.internalStoreRows(ctx, j.s.storeQuery("runs", "replica status").Where(gql.Eq("id", j.id)).Limit(1))
	if err != nil {
		return "", err
	}
	if len(rows) != 1 || stringMapValue(rows[0], "replica") != j.token {
		return runStatusFailed, errChatFenced
	}
	return stringMapValue(rows[0], "status"), nil
}

// The answer, terminal stream events, usage, release of the thread and removal
// of private checkpoints commit together. A lost commit response is harmless.
func (j *chatJournal) finish(ctx context.Context, r *threadRun, state, reason string, resp gjagent.Response, audit string) (settled chatSettlement, err error) {
	err = j.txn(ctx, func(tx *sql.Tx) error {
		status, err := j.lock(ctx, tx, true)
		if err != nil {
			return err
		}
		var pending int
		if err := j.st.statement(privateCountSteps).Row(ctx, tx, chatStepKind, j.id).Scan(&pending); err != nil {
			return err
		}
		if pending > 0 {
			state, reason = runStatusFailed, errChatUncertain.Error()
			resp = gjagent.Response{Status: gjagent.StatusError, Answer: reason}
		} else if status == runStatusCancelRequested {
			state, reason = runStatusCancelled, ""
			resp = gjagent.Response{Status: state, Answer: "Stopped."}
		}
		messageStatus := resp.Status
		if state != runStatusDone {
			messageStatus = state
		}
		content := documentMessageContent(resp)
		if err := j.appendMessage(ctx, tx, messageSpec{ThreadID: r.threadID, Role: "assistant", SpeakerID: r.inputs.Bot, Status: messageStatus, Content: content, ResponseJSON: j.s.storedResponseJSON(resp), OwnerID: stringMapValue(r.thread, "owner_id"), AccountID: stringMapValue(r.thread, "account_id")}); err != nil {
			return err
		}
		public := publicBlueprintChatResponse(resp)
		safe := gjagent.SanitizeValue(public, configuredAgentSecret(agentConfigFromService(j.s.conf())))
		stored := safe
		if resp.DocumentSelection != nil || resp.PermissionContext || resp.BlueprintDraft != nil {
			stored = documentEventResponse(resp)
		}
		if settled.resultSeq, err = j.event(ctx, tx, "result", stored); err != nil {
			return err
		}
		if settled.completeSeq, err = j.event(ctx, tx, "complete", map[string]string{"status": state}); err != nil {
			return err
		}
		storeCtx := withStoreTx(ctx, tx)
		if err := j.s.finishRunWithAudit(storeCtx, j.id, state, reason, documentEventResponse(resp), audit); err != nil {
			return err
		}
		if err := j.s.releaseThreadRun(storeCtx, r.threadID, j.id); err != nil {
			return err
		}
		// The same commit that releases the run makes its cleanup visible.
		if _, err := j.s.internalStoreRows(storeCtx, j.s.storeQuery(chatCleanupTable, "id").
			Where(gql.Eq("run_id", j.id)).
			Update(map[string]any{"ready": 1})); err != nil {
			return err
		}
		_, err = j.st.statement(privateDeleteRun).Exec(ctx, tx, chatInputKind, j.id, chatStepKind, chatEventKind, j.id, chatWorkerKind)
		settled.response, settled.result, settled.state = public, safe, state
		return err
	})
	if err == nil && settled.completeSeq != 0 {
		j.s.liveService().revisions.runChanged(j.id)
		j.s.consoleChanged(ctx, "runs", stringMapValue(r.thread, "account_id"), stringMapValue(r.thread, "owner_id"))
	}
	return settled, err
}

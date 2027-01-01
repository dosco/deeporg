package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

// A run can also be written by a different replica.
const runEventRecoveryInterval = 3 * time.Second

// These fields are handled only by the service. A UI choice is tied to
// the revision the user saw and is never an instruction for a model.
type agentThreadRef struct {
	PermissionsOnly      bool                 `json:"permissions_only,omitempty" jsonschema:"description=Inspect or preview account access in the private access panel. Send only instruction and permissions_only. This mode has no business tools or thread history."`
	DocumentSelection    *documentChatRequest `json:"document_selection,omitempty" jsonschema:"description=Attach a saved document (whole=true) or a block or cell or Markdown range to a private web thread. A whole document is read-only. Defaults to a read-only question. Set edit to true for an explicit scoped edit."`
	BotID                string               `json:"bot_id,omitempty" jsonschema:"description=Use a visible bot on this turn only. Requires an ordinary web thread."`
	ThreadID             string               `json:"thread_id,omitempty" jsonschema:"description=Run the turn in this thread (create it with the gj_thread GraphQL root). Its stored history replaces any history in the body\\, and the turn is stored with its run."`
	MetricChoiceRevision string               `json:"metric_choice_revision,omitempty" jsonschema:"description=For a team choice button send the displayed metric_choices revision with thread_id and the corresponding team reply. A stale choice cannot run a different calculation."`
}

// threadAgentResponse is the agent response of a threaded run, tagged with the
// thread and run it belongs to.
type threadAgentResponse struct {
	gjagent.Response
	ThreadID string `json:"thread_id"`
	RunID    string `json:"run_id"`
}

func (s1 *HttpService) AgentRuns(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, s1.apiV1AgentRuns(), ah)
}

func (s1 *HttpService) AgentRunsWithNS(ah auth.HandlerFunc, ns string) http.Handler {
	return apiV1Handler(s1, &ns, s1.apiV1AgentRuns(), ah)
}

// apiV1AgentRuns serves a running turn's live actions:
//
//	GET  /api/v1/agent/runs/{id}/events  stream a run's events (SSE), resumable with ?after=
//	POST /api/v1/agent/runs/{id}/cancel  cancel a run on any replica
//
// Threads, their messages and runs are the gj_thread, gj_thread_message and
// gj_thread_run GraphQL roots; a turn starts at POST /api/v1/agent.
func (s1 *HttpService) apiV1AgentRuns() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Content-Type", "application/json")
		if !s.threadsEnabled() {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "agent threads are disabled"})
			return
		}
		if err := s.checkGraphJinInitialized(); err != nil {
			renderErr(w, err)
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		if _, ok := artifactUserID(ctx); !ok {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "agent runs require a signed-in user"})
			return
		}
		path, _ := strings.CutPrefix(r.URL.Path, routeAgentRuns)
		s.handleAgentRunsREST(ctx, w, r, strings.Trim(path, "/"))
	})
}

func (s *graphjinService) handleAgentRunsREST(ctx context.Context, w http.ResponseWriter, r *http.Request, path string) {
	runID, action, _ := strings.Cut(path, "/")
	switch {
	case runID != "" && action == "events" && r.Method == http.MethodGet:
		s.streamRunEvents(ctx, w, r, runID)
	case runID != "" && action == "cancel" && r.Method == http.MethodPost:
		row, err := s.requestRunCancel(ctx, runID)
		writeThreadResult(w, http.StatusAccepted, row, err)
	default:
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func writeThreadResult(w http.ResponseWriter, status int, data any, err error) {
	if err != nil {
		writeJSONStatus(w, threadErrorStatus(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSONStatus(w, status, map[string]any{"data": data})
}

func threadErrorStatus(err error) int {
	switch {
	case errors.Is(err, errDocumentAccess), errors.Is(err, errThreadNotFound), errors.Is(err, errRunNotFound), errors.Is(err, errThreadSourceUnavailable), errors.Is(err, errProfileNotFound):
		return http.StatusNotFound
	case errors.Is(err, errThreadBusy), errors.Is(err, errProfileSkillUnavailable):
		return http.StatusConflict
	case errors.Is(err, errThreadLimit):
		return http.StatusTooManyRequests
	default:
		return http.StatusBadRequest
	}
}

// streamRunEvents replays a run's stored events after the Last-Event-ID (or
// ?after=N) and follows new ones until the run finishes. Any replica can serve
// it, because the events live in the store.
func (s *graphjinService) streamRunEvents(ctx context.Context, w http.ResponseWriter, r *http.Request, runID string) {
	run, err := s.runForCaller(ctx, runID)
	if err != nil {
		writeThreadResult(w, http.StatusOK, nil, err)
		return
	}
	thread, err := s.ownedThreadStoreRow(ctx, stringMapValue(run, "thread_id"))
	if err != nil {
		writeThreadResult(w, http.StatusOK, nil, errRunNotFound)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": "streaming unsupported"})
		return
	}
	after := int64(0)
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	} else if v := r.URL.Query().Get("after"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	}
	startSSE(w)
	hub := &s.liveService().revisions
	changed, unsubscribe := hub.followRun(runID)
	defer unsubscribe()
	recovery := time.NewTimer(runEventRecoveryInterval)
	defer recovery.Stop()
	for {
		events, err := s.runEventsAfter(ctx, runID, after)
		if err != nil {
			writeSSE(w, flusher, 0, "error", map[string]any{"error": err.Error()})
			return
		}
		if len(events) > 0 {
			if !core.SourceAccessStillCurrent(ctx) {
				return
			}
			if _, err := s.threadSource(ctx, thread); err != nil {
				writeSSE(w, flusher, 0, "error", map[string]any{"error": err.Error()})
				return
			}
		}
		for _, event := range events {
			writeSSERaw(w, flusher, event.Seq, event.Kind, event.Payload)
			after = event.Seq
			if event.Kind == "complete" {
				return
			}
		}
		if len(events) == 0 {
			row, err := s.runStoreRow(ctx, runID)
			if err != nil || row == nil {
				return
			}
			if status := stringMapValue(row, "status"); runIsTerminal(status) {
				// Settlement can commit between the empty event read and the
				// terminal status read. Deliver any newly committed answer.
				events, e := s.runEventsAfter(ctx, runID, after)
				if e != nil {
					return
				}
				if _, e = s.threadSource(ctx, thread); e != nil || !core.SourceAccessStillCurrent(ctx) {
					return
				}
				for _, event := range events {
					writeSSERaw(w, flusher, event.Seq, event.Kind, event.Payload)
					if event.Kind == "complete" {
						return
					}
				}
				// Legacy lost runs have no persisted complete event.
				writeSSE(w, flusher, 0, "complete", map[string]any{"status": status})
				return
			}
		}
		var remote <-chan time.Time
		if !hub.executingHere(runID) {
			recovery.Reset(runEventRecoveryInterval)
			remote = recovery.C
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changed:
			if !ok {
				return
			}
		case <-remote:
		}
	}
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, seq int64, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	writeSSERaw(w, flusher, seq, event, data)
}

func writeSSERaw(w http.ResponseWriter, flusher http.Flusher, seq int64, event string, data []byte) {
	if seq > 0 {
		_, _ = fmt.Fprintf(w, "id: %d\n", seq)
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	flusher.Flush()
}

// agentThreadTurn serves POST /api/v1/agent with a thread_id: the turn is
// recorded in the thread and streamed (SSE) or returned (JSON) as usual.
func (s *graphjinService) agentThreadTurn(ctx context.Context, w http.ResponseWriter, r *http.Request,
	ref agentThreadRef, req gjagent.Request, taskWarm taskWarmStart, start time.Time,
) {
	threadID := ref.ThreadID
	thread, err := s.ownedThreadStoreRow(ctx, threadID)
	if err != nil {
		writeThreadResult(w, http.StatusOK, nil, err)
		return
	}
	conf := agentConfigFromService(s.conf())
	protected := threadHasSource(thread) || ref.DocumentSelection != nil
	if protected {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if threadHasSource(thread) || ref.DocumentSelection != nil && !ref.DocumentSelection.Edit {
		conf = readOnlyAgentConfig(conf)
	}
	runner, err := s.agentRunnerBeforeBudget(conf)
	if err != nil {
		info, publicErr := agentPublicFailure(conf, err)
		writeJSONStatus(w, agentHTTPStatus(err), gjagent.Response{Status: gjagent.StatusError, Answer: publicErr.Error(), Errors: []gjagent.ErrorInfo{info}})
		return
	}
	opts := threadRunOptions{Interactive: true, BotID: ref.BotID, Document: ref.DocumentSelection}
	if s.dispatch != nil {
		opts.Chat = &chatInput{TaskPin: taskWarm.reviewPin, TaskHistory: taskWarm.history, Choice: ref.MetricChoiceRevision, Stream: isSSERequest(r)}
	}
	run, err := s.prepareThreadRunFor(ctx, thread, &req, opts)
	if err != nil {
		writeThreadResult(w, http.StatusOK, nil, err)
		return
	}
	execute := s.chatExecutor(ctx, run, req, taskWarm, runner, ref.MetricChoiceRevision, start)
	var emit threadRunEmit
	sse := isSSERequest(r)
	if sse {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": "streaming unsupported"})
			return
		}
		startSSE(w)
		writeSSE(w, flusher, 0, "run", map[string]any{"thread_id": threadID, "run_id": run.runID})
		if protected {
			s.streamProtectedTurn(ctx, w, flusher, execute)
			return
		}
		// Parallel delegations and the streamed reply may write concurrently.
		var writeMu sync.Mutex
		emit = func(seq int64, kind string, payload any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			if r.Context().Err() == nil {
				writeSSE(w, flusher, seq, kind, payload)
			}
		}
	}
	resp, runErr := execute(emit)

	if sse {
		return
	}
	status := http.StatusOK
	if runErr != nil {
		status = agentHTTPStatus(runErr)
	}
	writeJSONStatus(w, status, threadAgentResponse{Response: resp, ThreadID: threadID, RunID: run.runID})
}

func (s *graphjinService) chatExecutor(ctx context.Context, run *threadRun, req gjagent.Request, taskWarm taskWarmStart, runner graphjinAgentRunner, choice string, start time.Time) func(threadRunEmit) (gjagent.Response, error) {
	protected := threadHasSource(run.thread) || run.document != nil
	if !protected {
		ctx = context.WithValue(ctx, connectorAccessKey{}, connectorWebChat)
	}
	runner = s.taskMetricRunner(ctx, req, runner)
	// The thread replaces client history. Keep only the server's task prefix.
	if req.TaskID != "" {
		req.History = append(taskWarm.history, req.History...)
	}
	if !protected && (req.TaskID == "" || taskWarm.reviewPin != "") && len(req.Context) == 0 && privateMetricThread(ctx, run.thread) {
		s.setReviewDestinations(ctx, &req)
	}
	if !protected {
		runner = metricChat{s: s, next: runner, thread: run.thread, priorRuns: run.inputs.PriorRuns, choiceRevision: choice}
	}
	runner = s.withBudgets(runner)
	settle := func(ctx context.Context, resp gjagent.Response, err error) (gjagent.Response, error) {
		resp, err = s.settleAgentResponse(ctx, req, taskWarm, resp, err)
		if err == nil && !protected && !resp.PermissionContext && !req.PermissionHistory {
			s.prepareReviewDraft(ctx, req, &resp)
			if resp.Review != nil && req.TaskID != "" {
				resp.Review.TaskID = req.TaskID
				resp.Review.ID = linkedReviewID(resp.Review.ID, taskWarm.reviewPin)
			}
		}
		return resp, err
	}
	return func(emit threadRunEmit) (gjagent.Response, error) {
		resp, runErr := run.execute(ctx, runner, req, settle, emit)
		if errors.Is(runErr, errChatFenced) || (run.journal != nil && !run.committed) {
			return resp, runErr
		}
		s.appendTaskTrailEntry(ctx, req, resp, time.Since(start), runErr)
		audit := resp
		audit.BlueprintDraft = nil
		auditErr := runErr
		if protected || resp.PermissionContext {
			// Runtime events have their own readers, outside thread permissions.
			audit = gjagent.Response{Status: resp.Status, Usage: resp.Usage}
			if auditErr != nil {
				auditErr = errors.New("Inbox conversation failed")
			}
		}
		recordAgentRuntimeEvent(s, ctx, req, audit, taskWarm, time.Since(start), auditErr)
		return resp, runErr
	}
}

// A sourced turn has no partial output. Closing its response on revoked
// access does not have to wait for the model. Run settlement and replay keep
// using the shared thread store.
func (s *graphjinService) streamProtectedTurn(ctx context.Context, w http.ResponseWriter, flusher http.Flusher,
	execute func(threadRunEmit) (gjagent.Response, error)) {
	type frame struct {
		seq  int64
		kind string
		body any
	}
	frames := make(chan frame, 2)
	release := s.useRuntime()
	go func() {
		defer release()
		defer close(frames)
		execute(func(seq int64, kind string, body any) {
			select {
			case <-ctx.Done():
			case frames <- frame{seq, kind, body}:
			}
		})
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case next, ok := <-frames:
			if !ok || ctx.Err() != nil || !core.SourceAccessStillCurrent(ctx) {
				return
			}
			writeSSE(w, flusher, next.seq, next.kind, next.body)
		}
	}
}

// settleAgentResponse turns a runner result into the response a caller sees:
// notices on success, a sanitized public error on failure.
func (s *graphjinService) settleAgentResponse(ctx context.Context, req gjagent.Request, taskWarm taskWarmStart, resp gjagent.Response, err error) (gjagent.Response, error) {
	agentConf := agentConfigFromService(s.conf())
	if err != nil {
		info, publicErr := agentPublicFailure(agentConf, err)
		return gjagent.Response{Status: gjagent.StatusError, Errors: []gjagent.ErrorInfo{info}}, publicErr
	}
	s.appendWatchNotices(ctx, &resp)
	s.appendTaskNotices(ctx, req, &resp)
	s.appendAnnotationNotices(ctx, &resp)
	appendTaskContextNotice(taskWarm, &resp)
	return sanitizeAgentResponse(agentConf, resp), nil
}

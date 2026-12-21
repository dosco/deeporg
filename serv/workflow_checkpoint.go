package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v3"
	"github.com/dosco/graphjin/core/v3"
)

const (
	checkpointMarker   = "// @deeporg-checkpoint"
	resumeMarker       = "// @deeporg-resume"
	maxCheckpointBytes = 12 * 1024
)

type workflowStartKey struct{}
type workflowStepKey struct{}
type workflowStart struct{ key, task, watch, actionHash string }
type workflowStartResult struct {
	ExecutionID string `json:"execution_id"`
	ReviewID    string `json:"review_id"`
	ThreadID    string `json:"thread_id"`
	Status      string `json:"status"`
}

type workflowQuestion struct {
	Next     string   `json:"next"`
	Route    string   `json:"route"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// The private document is the only durable copy of the intermediate JSON.
// Never put it in a review projection, notification or watch delivery result.
type workflowCheckpoint struct {
	Name, SourceHash, Next, NextHash, WatchAction string
	State                                         json.RawMessage
}

func workflowHeader(src string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(workflowCodeWithoutMeta(src)), "\n")
	return strings.TrimSpace(line)
}

func parseWorkflowQuestion(header string) (workflowQuestion, error) {
	var d workflowQuestion
	dec := json.NewDecoder(strings.NewReader(strings.TrimPrefix(header, checkpointMarker)))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || !workflowNameRe.MatchString(d.Next) || len(d.Options) < 2 || !validReviewQuestion(d.Question, d.Options) || !validMetricGroup(d.Route) {
		return d, errors.New("invalid workflow checkpoint: declare next, route, question and two to six distinct options")
	}
	return d, nil
}

func (s *graphjinService) dispatchWorkflow(ctx context.Context, wf core.CatalogWorkflow, src string, personal bool, input any, ns *string) (any, error) {
	start, _ := ctx.Value(workflowStartKey{}).(workflowStart)
	header := workflowHeader(src)
	if strings.HasPrefix(header, resumeMarker) {
		return nil, errors.New("this workflow can only resume from a reviewed checkpoint")
	}
	if strings.HasPrefix(header, checkpointMarker) {
		if personal || wf.SourceHash != hashString(src) {
			return nil, errors.New("checkpoint requires a current deployed workflow")
		}
		if ns != nil && *ns != s.reviewNamespace(ctx) {
			return nil, errReviewAccess
		}
		d, err := parseWorkflowQuestion(header)
		if err != nil {
			return nil, err
		}
		return s.startWorkflowReview(ctx, wf, src, d, start, input)
	}
	if strings.Contains(src, checkpointMarker) || strings.Contains(src, resumeMarker) {
		return nil, errors.New("place the workflow checkpoint directive first, after optional workflow metadata")
	}
	if start.watch == "" && (start.key != "" || start.task != "") {
		return nil, errors.New("this workflow has no review checkpoint")
	}
	return s.newMCPServerWithContext(ctx).runWorkflowScript(ctx, wf.Name, src, input, ns)
}

func (s *graphjinService) canStartWorkflowReview(ctx context.Context, route string) bool {
	role := runtimeRoleClass(ctx)
	return s.conf().workflowsEnabled() && slices.Contains(s.reviewRouteNames(ctx), route) &&
		systemRootAllowed(s.conf(), "gj_workflow_execution", systemActionInsert, role) && !controlPlaneTableReadOnly(s.conf(), s.metadataDB(), "gj_workflow_execution") &&
		systemRootAllowed(s.conf(), threadsRootTable, systemActionInsert, role) && !controlPlaneTableReadOnly(s.conf(), s.metadataDB(), threadsRootTable)
}

// Resolve both files as the owner. A reviewer's personal overlay cannot
// hide, redirect or replace the continuation. Check the actual source bytes
// even when the workflow registry still holds an earlier filesystem snapshot.
func (s *graphjinService) workflowReviewPin(ctx context.Context, q humanReview, pin string, row map[string]any) (string, bool) {
	w := q.Workflow
	if q.owned(ctx) {
		if !s.canStartWorkflowReview(ctx, q.Route) {
			return "", false
		}
	} else {
		ctx = s.ownerContext(ctx, q.Owner, "user", q.Account)
	}
	route, ok := s.reviewRoute(q.Route)
	if !ok || route.Group != q.Group {
		return "", false
	}
	first, src, personal, err := s.resolveWorkflowForContext(ctx, w.Name)
	if err != nil || personal || first.SourceHash != w.SourceHash || hashString(src) != w.SourceHash {
		return "", false
	}
	next, err := s.checkpointTarget(ctx, w.Name, w.Next)
	if err != nil || next.SourceHash != w.NextHash {
		return "", false
	}
	if q.WatchID != "" {
		proposal, err := s.watchActionProposal(ctx, stringMapValue(row, "query"), stringMapValue(row, "saved_query_name"),
			jsonMapString(row, "variables_json"), jsonMapString(row, "enrich_json"),
			jsonMapString(row, "delivery_json"), jsonMapString(row, "absence_json"))
		evidence := mapFromAny(parseJSONValue(jsonMapString(row, "evidence_json")))
		if err != nil || proposal.Hash != w.WatchAction || proposal.WorkflowName != w.Name ||
			proposal.ResumeSourceHash != w.NextHash || watchActionApproval(evidence, proposal) != watchReviewApproved {
			return "", false
		}
		pin = reviewKey(pin, w.WatchAction)
	}
	return reviewKey(pin, w.Name, w.SourceHash, w.Next, w.NextHash, q.Route, route.Group, route.RequesterGroup), true
}

func (s *graphjinService) checkpointTarget(ctx context.Context, first, name string) (core.CatalogWorkflow, error) {
	next, src, personal, err := s.resolveWorkflowForContext(ctx, name)
	if err != nil || personal || first == name || workflowHeader(src) != resumeMarker || hashString(src) != next.SourceHash {
		return core.CatalogWorkflow{}, errors.New("checkpoint requires a distinct deployed workflow marked // @deeporg-resume")
	}
	return next, nil
}

func (s *graphjinService) startWorkflowReview(ctx context.Context, wf core.CatalogWorkflow, src string, d workflowQuestion, start workflowStart, input any) (*workflowStartResult, error) {
	if !validReviewText(start.key, 160) {
		return nil, errors.New("use gj_workflow_execution with a stable checkpoint_key (1–160 bytes)")
	}
	if !s.canStartWorkflowReview(ctx, d.Route) {
		return nil, errReviewAccess
	}
	owner, _ := artifactUserID(ctx)
	account, _ := identityVarString(ctx, "account_id")
	ns := s.reviewNamespace(ctx)
	id := reviewKey(account, ns, owner, start.watch, start.key)
	route, _ := s.reviewRoute(d.Route)
	next, err := s.checkpointTarget(ctx, wf.Name, d.Next)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	q := humanReview{
		ID: "question_wf_" + id, Thread: "th_wf_" + id, Run: "run_wf_" + id[:32], Owner: owner, Account: account, Namespace: ns,
		Status: reviewDraft, Created: now, Expires: now.Add(reviewExpiry), TaskID: start.task, WatchID: start.watch,
		Goal: "Continue " + wf.Name + " with " + d.Next, GoalSeq: 1,
		Route: d.Route, Group: route.Group, Options: d.Options, Question: d.Question,
		Workflow: &workflowCheckpoint{Name: wf.Name, Next: d.Next, SourceHash: wf.SourceHash, NextHash: next.SourceHash, WatchAction: start.actionHash},
	}
	if start.watch != "" {
		row, err := s.internalWatchStoreRow(ctx, start.watch)
		if err != nil || !matchesThreadOwner(row, owner, account) {
			return nil, errReviewAccess
		}
		q.TaskID = stringMapValue(row, "task_id")
	}
	var current bool
	q.WorkPin, current = s.reviewWorkPin(ctx, q)
	if !current {
		return nil, errReviewStale
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, errReviewInput
	}
	fingerprint := reviewKey(q.WorkPin, q.TaskID, string(payload))
	// Check capacity before consuming a run key. A duplicate can still
	// return the original draft when it occupies the last free slot.
	err = s.enforceThreadLimit(ctx, owner)
	if err == nil {
		err = s.claimWorkflowStep(ctx, q.ID, "prepare", fingerprint)
	}
	if err != nil {
		if !errors.Is(err, errStepClaimed) && !errors.Is(err, errThreadLimit) {
			return nil, err
		}
		r, readErr := s.workflowReceipt(ctx, q.ID, "prepare")
		if readErr != nil {
			return nil, readErr
		}
		if r == nil {
			return nil, err
		}
		if stringMapValue(r, "fingerprint") != fingerprint {
			return nil, errors.New("checkpoint_key already used with different inputs or workflow versions")
		}
		if stringMapValue(r, "state") == "failed" {
			return nil, fmt.Errorf("first step failed (receipt %s). Check the script and input before starting with a new key", stringMapValue(r, "id"))
		}
		old, err := s.loadReview(ctx, q.ID)
		if err != nil || old == nil || !old.owned(ctx) || old.Namespace != ns || stringMapValue(r, "state") != "completed" {
			return nil, errStepClaimed
		}
		if old.expired(now) {
			old.Status = reviewExpired
		}
		return &workflowStartResult{id, old.ID, old.Thread, old.Status}, nil
	}
	state, err := s.executeWorkflowStep(ctx, wf.Name, src, input, ns)
	if finishErr := s.finishWorkflowStep(ctx, q.ID, "prepare", state, err == nil); finishErr != nil {
		return nil, finishErr
	}
	if err != nil {
		return nil, fmt.Errorf("%w (receipt %s)", err, reviewKey(q.ID, "prepare"))
	}
	// The step has a completed receipt. Finish saving the private draft
	// even if the client disconnected while waiting for the response.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	q.Workflow.State = state
	if !s.reviewWorkCurrent(ctx, q) {
		return nil, errReviewStale
	}
	if _, err = s.createThread(ctx, threadSpec{ID: q.Thread, Title: "Workflow · " + wf.Name}); err != nil {
		return nil, err
	}
	answer := fmt.Sprintf("%s paused before %s. Check the question for %s before sending. Your workflow data stays private.", wf.Name, d.Next, d.Route)
	resp := gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: answer, Review: &gjagent.ReviewProposal{
		ID: q.ID, Question: q.Question, Options: q.Options, Route: q.Route, TaskID: q.TaskID, WatchID: q.WatchID, Linked: true,
	}}
	if _, err = s.appendMessage(ctx, messageSpec{
		ThreadID: q.Thread, Role: "assistant", Content: answer, RunID: q.Run, Status: string(resp.Status),
		ResponseJSON: s.storedResponseJSON(resp), OwnerID: owner, AccountID: account,
	}); err != nil {
		return nil, err
	}
	q.addEvent("draft", owner, "", now)
	if err = s.saveReview(ctx, &q); err != nil {
		return nil, err
	}
	s.recordTaskReview(ctx, q)
	s.notify(ctx, notification{
		OwnerID: owner, AccountID: account, Kind: "review", Severity: notificationSeverityAction,
		Title: "Check a workflow question before sending", RefKind: "review", RefID: q.ID,
		Link: "/user/inbox", DedupeKey: "review:" + q.ID + ":" + q.Version,
	})
	return &workflowStartResult{id, q.ID, q.Thread, q.Status}, nil
}

func (s *graphjinService) executeWorkflowStep(ctx context.Context, name, src string, input any, ns string) (json.RawMessage, error) {
	ctx = context.WithValue(ctx, workflowStepKey{}, true)
	out, err := s.newMCPServerWithContext(ctx).runWorkflowScript(ctx, name, src, input, &ns)
	if err != nil {
		// A script may include its private input in an exception. This
		// message can also reach watch delivery and runtime diagnostics.
		return nil, fmt.Errorf("checkpoint step %s failed; inspect the deployed script and input", name)
	}
	data, err := json.Marshal(out)
	if err != nil || len(data) > maxCheckpointBytes || string(data) == "null" {
		return nil, errors.New("checkpoint step must return a non-null JSON result up to 12 KiB")
	}
	return data, nil
}

type workflowResumeRunner struct {
	service *graphjinService
	review  humanReview
}

func (r workflowResumeRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	s, q := r.service, r.review
	w := q.Workflow
	choice := slices.Index(q.Options, q.Answer)
	var state any
	if choice < 0 || q.Status != reviewRunning || !q.owned(ctx) || q.Namespace != req.Namespace || !s.reviewWorkCurrent(ctx, q) || json.Unmarshal(w.State, &state) != nil {
		return gjagent.Response{}, errReviewStale
	}
	// Only the committed choice crosses the boundary. No conversation,
	// free-form reviewer text, tool references or serialized JavaScript.
	next, src, personal, err := s.resolveWorkflowForContext(ctx, w.Next)
	if err != nil || personal || next.SourceHash != w.NextHash || hashString(src) != w.NextHash || workflowHeader(src) != resumeMarker {
		return gjagent.Response{}, errReviewStale
	}
	input := map[string]any{"state": state, "answer": q.Answer, "choice_index": choice, "execution_id": strings.TrimPrefix(q.ID, "question_wf_")}
	if err = validateWorkflowInput(WorkflowMeta{Variables: workflowVariablesFromCatalog(next.Variables)}, input); err != nil {
		return gjagent.Response{}, err
	}
	prev, err := s.workflowReceipt(ctx, q.ID, "prepare")
	if err != nil || stringMapValue(prev, "state") != "completed" || stringMapValue(prev, "result_hash") != hashString(string(w.State)) {
		return gjagent.Response{}, errReviewStale
	}
	if err = s.claimWorkflowStep(ctx, q.ID, "resume", reviewKey(q.WorkPin, string(w.State), q.Answer)); err != nil {
		return gjagent.Response{}, err
	}
	result, err := s.executeWorkflowStep(ctx, w.Next, src, input, q.Namespace)
	if finishErr := s.finishWorkflowStep(ctx, q.ID, "resume", result, err == nil); finishErr != nil {
		return gjagent.Response{}, finishErr
	}
	if err != nil {
		return gjagent.Response{}, err
	}
	// Preserve numeric literals exactly. Deep nesting should not inflate
	// a bounded result into a large chat message.
	pretty, _ := json.MarshalIndent(result, "", "  ")
	if len(pretty) > 2*maxCheckpointBytes {
		pretty = result
	}
	answer := fmt.Sprintf("%s finished after %s chose %q.\n\n```json\n%s\n```", w.Next, q.Route, q.Answer, pretty)
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer}, nil
}

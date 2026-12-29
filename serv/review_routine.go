package serv

import (
	"context"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Called with the routine's thread claimed. The same watch definition has
// one outstanding decision, even across processes. Independent watch queries,
// event storage and other routines sharing the thread continue as usual.
func (s *graphjinService) routineReview(ctx context.Context, run *threadRun, def watchRuntimeDefinition, cfg watchAgentConfig, req *gjagent.Request) (*humanReview, error) {
	if cfg.Once || !privateReviewThread(ctx, run.thread, def.ID) || !s.notificationsEnabled() {
		return nil, nil
	}
	// Removing a route must not restart an outstanding decision. Check the
	// stored pause before asking whether a new draft is possible.
	row, err := s.internalWatchStoreRow(ctx, def.ID)
	if err != nil {
		return nil, err
	}
	if row == nil || jsonMapString(row, "delivery_json") != def.DeliveryJSON || stringMapValue(row, "query") != def.Query ||
		jsonMapString(row, "variables_json") != def.VariablesJSON || jsonMapString(row, "enrich_json") != def.EnrichJSON {
		return nil, nil
	}
	ns := s.reviewNamespace(ctx)
	q := &humanReview{Owner: def.OwnerID, Account: def.AccountID, Namespace: ns, Thread: run.threadID, Run: run.runID, WatchID: def.ID, TaskID: stringMapValue(row, "task_id"), Goal: cfg.Prompt}
	pin, ok := s.reviewPinWithWatch(ctx, *q, row)
	if !ok {
		return nil, nil
	}
	q.WorkPin = pin
	// A removed profile sends later events to the watch's own thread.
	// Respect a pending decision in the original home thread there too.
	sourceThread := q.Thread
	if cfg.Profile != "" && cfg.ThreadID == "" {
		sourceThread = profileHomeThreadID(q.Owner, cfg.Profile)
	}
	rows, err := s.readReviews(ctx, gql.And(gql.Eq("thread_id", sourceThread), gql.Eq("requester", reviewKey(q.Account, q.Namespace, q.Owner)), gql.In("state", []string{"draft", "needs_review", "needs_context", "queued", "ready", "running", "failed"})))
	if err != nil {
		return nil, err
	}
	for i := range rows {
		prev := &rows[i]
		if prev.owned(ctx) && prev.Namespace == ns && prev.Thread == sourceThread && prev.WatchID == q.WatchID && prev.WorkPin == pin && !prev.expired(time.Now()) {
			return prev, nil
		}
	}
	if cfg.Profile != stringMapValue(run.thread, "profile") {
		return nil, nil
	}
	if cfg.Profile != "" {
		if run.runAs == nil || cfg.ThreadID != "" {
			return nil, nil
		}
		q.Profile, q.ServicePin = cfg.Profile, s.serviceReviewPin(cfg.Profile, req.Profile)
		if q.ServicePin == "" {
			return nil, nil
		}
	}
	s.setReviewDestinations(ctx, req)
	if !req.HasReviewDestination() {
		return nil, nil
	}
	req.Namespace = ns
	return q, nil
}

type waitingRoutine struct{}

func (waitingRoutine) Run(context.Context, gjagent.Request) (gjagent.Response, error) {
	return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "The watch is still monitoring. This routine is waiting for an existing decision in your Inbox."}, nil
}

// A routine draft is private until the owner explicitly sends it from
// chat or the Inbox. Do not store the triggering data in the review.
func (s *graphjinService) settleRoutineReview(ctx context.Context, req gjagent.Request, q *humanReview, resp gjagent.Response, err error) (gjagent.Response, error) {
	resp, err = s.watchRoutineSettle(req)(ctx, resp, err)
	if err != nil || q == nil {
		resp.Review = nil
		return resp, err
	}
	if q.ID != "" {
		resp.Review = &gjagent.ReviewProposal{ID: q.ID, TaskID: q.TaskID, WatchID: q.WatchID, Linked: true}
		return resp, nil
	}
	if resp.Status != gjagent.StatusNeedsClarification || resp.Review == nil || len(s.autonomousChangesInRun(ctx, q.Run)) != 0 || !s.reviewWorkCurrent(ctx, *q) {
		resp.Review = nil
		return resp, nil
	}
	s.prepareReviewDraftForWork(ctx, req, &resp, true)
	p := resp.Review
	if p == nil || p.Question == "" {
		resp.Review = nil
		return resp, nil
	}
	p.ID = linkedReviewID(p.ID, q.WorkPin)
	p.TaskID, p.WatchID = q.TaskID, q.WatchID
	now := time.Now().UTC()
	q.Knowledge = p.Knowledge
	q.ID, q.Question, q.Options, q.Route = p.ID, p.Question, p.Options, p.Route
	q.Status, q.Created, q.Expires = reviewDraft, now, now.Add(reviewExpiry)
	if err := s.saveReview(ctx, q); err != nil {
		resp.Review = nil
		return resp, err
	}
	s.recordTaskReview(ctx, *q)
	return resp, nil
}

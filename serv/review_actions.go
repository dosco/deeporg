package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	// Leave room for a paired response to each claim or context request.
	reviewCoordinationLimit = 32

	reviewDraft     = "draft"
	reviewWaiting   = "needs_review"
	reviewContext   = "needs_context"
	reviewQueued    = "queued"
	reviewReady     = "ready"
	reviewRunning   = "running"
	reviewDone      = "completed"
	reviewFailed    = "failed"
	reviewCancelled = "cancelled"
	reviewExpired   = "expired"
)

type reviewCommand struct {
	ID, Action, Version, Route, Value, MessageID, Question, Target string
	Reviewer                                                       string
	Options                                                        []string
}

func (s *graphjinService) sendReview(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	routes := s.reviewRouteNames(ctx)
	if cmd.Target == "knowledge" {
		if len(cmd.Options) > 0 {
			return nil, errReviewInput
		}
		actor, _ := artifactUserID(ctx)
		routes = s.knowledgeRoutes(ctx, actor)
	}
	if !validReviewQuestion(cmd.Question, cmd.Options) {
		return nil, errReviewInput
	}
	owner, _ := artifactUserID(ctx)
	var named *reviewRecipient
	if cmd.Reviewer != "" {
		if cmd.Action != "send" || cmd.Route != "" || cmd.Target != "" || !s.canAskAccountMember(ctx) {
			return nil, errReviewInput
		}
		person, recipient := s.reviewRecipientForEmail(ctx, owner, normalizeEmail(cmd.Reviewer))
		if person == nil {
			return nil, errReviewAccess
		}
		named = &reviewRecipient{ID: recipient, Created: person.CreatedAt, Instance: person.InstanceID}
		cmd.Route = person.Email
	} else if len(routes) == 0 || (cmd.Action == "send" && !slices.Contains(routes, cmd.Route)) {
		return nil, errReviewInput
	}
	account := workAccountID(ctx)
	answer, err := s.feedbackAnswer(ctx, owner, cmd.MessageID)
	if err != nil {
		return nil, errReviewAccess
	}
	thread, run := stringMapValue(answer, "thread_id"), stringMapValue(answer, "run_id")
	source := mapFromAny(parseJSONValue(jsonMapString(answer, "response_json")))
	proposal := mapFromAny(source["review"])
	work := humanReview{ID: cmd.ID, Owner: owner, Account: account, Namespace: ns, Thread: thread, Run: run, TaskID: stringMapValue(proposal, "task_id"), WatchID: stringMapValue(proposal, "watch_id")}
	pin, current := s.reviewWorkPin(ctx, work)
	if run == "" || !current || cmd.ID != linkedReviewID(reviewID(ctx, ns, thread, run), pin) || stringMapValue(proposal, "id") != cmd.ID || boolMapValue(proposal, "linked") {
		return nil, errReviewAccess
	}
	t, err := s.threadStoreRow(ctx, thread)
	if err != nil || !privateReviewThread(ctx, t, work.WatchID) || stringMapValue(t, "status") != "open" {
		return nil, errReviewAccess
	}
	work.WorkPin = pin
	if work.WatchID != "" || cmd.Action == "recommend" {
		existing, err := s.loadReview(ctx, cmd.ID)
		if err != nil {
			return nil, err
		}
		if work.WatchID != "" {
			if existing == nil || !existing.owned(ctx) || existing.Namespace != ns || existing.Run != run || existing.WorkPin != pin || existing.expired(time.Now()) {
				return nil, errReviewStale
			}
			if existing.Status != reviewDraft {
				if cmd.Action == "send" && existing.Status == reviewWaiting && existing.Question == cmd.Question && existing.Route == cmd.Route && existing.namedReviewer() == reviewerValue(named) && slices.Equal(existing.Options, cmd.Options) && (cmd.Target == "knowledge") == existing.Knowledge && (cmd.Target == "ranking") == (existing.Ranking != "") {
					return s.reviewView(ctx, *existing, time.Now()), nil
				}
				return nil, errReviewStale
			}
			work.Version, work.Goal = existing.Version, existing.Goal
			work.Profile, work.ServicePin = existing.Profile, existing.ServicePin
			if work.Profile != stringMapValue(t, "profile") {
				return nil, errReviewStale
			}
		} else if existing != nil {
			return nil, errReviewStale
		}
	}
	if cmd.Action == "recommend" {
		return s.reviewRecommendation(ctx, ns, cmd, work)
	}
	turn, err := s.threadGoal(ctx, thread, run)
	if err != nil {
		return nil, errReviewAccess
	}
	route, _ := s.reviewRouteFor(ctx, cmd.Route)
	now := time.Now().UTC()
	q := work
	q.GoalSeq = intFromAny(turn["seq"])
	if q.WatchID == "" {
		q.Goal = stringMapValue(turn, "content")
	}
	q.Route, q.Group, q.Question, q.Options = cmd.Route, route.Group, cmd.Question, cmd.Options
	q.Reviewer = named
	q.Created, q.Expires, q.Status = now, now.Add(reviewExpiry), reviewWaiting
	if q.GoalSeq < 1 || q.Goal == "" || len(q.Goal) > 12000 {
		return nil, errReviewInput
	}
	if cmd.Target == "knowledge" {
		q.Knowledge = true
		if q.TaskID == "" && q.WatchID == "" {
			key := reviewKey(account, ns, owner, runLabelKey(ctx), knowledgeQuestionKey(q.Question))
			sends := &s.liveService().knowledgeSends
			if _, busy := sends.LoadOrStore(key, struct{}{}); busy {
				return nil, errReviewStale
			}
			defer sends.Delete(key)
			prev, e := s.openKnowledgeQuestion(ctx, ns, q.Question)
			if e != nil || prev != "" && prev != q.ID {
				return nil, errReviewStale
			}
		}
	} else if cmd.Target != "" {
		r := route.Ranking
		if cmd.Target != "ranking" || r == nil || r.Question != q.Question || !slices.Equal(r.options(), q.Options) {
			return nil, errReviewInput
		}
		_, pin, err := s.rankingRead(ns, r)
		if err != nil {
			return nil, err
		}
		q.Ranking = pin
	}
	key := reviewKey(q.Route, q.Group, q.Question, mustMarshalString(q.Options), q.Ranking)
	if q.Knowledge {
		key = reviewKey(key, "knowledge")
	}
	if named != nil {
		key = reviewKey(key, named.ID, named.Instance)
	}
	q.addEvent("send", owner, key, now)
	if err := s.saveReview(ctx, &q); err != nil {
		if errors.Is(err, errReviewStale) {
			if prev, _ := s.loadReview(ctx, q.ID); prev != nil && prev.owned(ctx) && prev.Namespace == ns && len(prev.History) > 0 && prev.History[0].Key == key {
				return s.reviewView(ctx, *prev, now), nil
			}
		}
		return nil, err
	}
	if named != nil {
		s.notifyNamedReviewer(ctx, q, "A question needs your review")
	}
	s.recordTaskReview(ctx, q)
	return s.reviewView(ctx, q, now), nil
}

func (q humanReview) pending() bool {
	return q.Status == reviewDraft || q.Status == reviewWaiting || q.Status == reviewContext
}
func (q humanReview) expired(now time.Time) bool { return q.pending() && !now.Before(q.Expires) }

func (s *graphjinService) reviewActions(ctx context.Context, q humanReview, now time.Time) []string {
	return s.reviewActionsForWork(ctx, q, now, s.reviewWorkCurrent(ctx, q), s.reviewOffer(ctx, q))
}
func (s *graphjinService) reviewActionsForWork(ctx context.Context, q humanReview, now time.Time, current bool, offer *reviewAuthority) []string {
	if q.expired(now) || !s.reviewAllowed(ctx, systemActionUpdate) || s.conf().Agent.ReadOnly {
		return nil
	}
	if q.owned(ctx) {
		if !systemRootAllowed(s.conf(), threadsRootTable, systemActionRead, runtimeRoleClass(ctx)) {
			return nil
		}
		if q.RoutineSetup != nil {
			switch q.Status {
			case reviewReady:
				if s.firstRoutineCanSchedule(ctx, q, now) {
					return []string{"schedule_routine", "cancel"}
				}
				return []string{"cancel"}
			case reviewRunning:
				if s.firstRoutineCanSchedule(ctx, q, now) {
					return []string{"schedule_routine"}
				}
			case reviewContext:
				if s.firstRoutineDestinationCurrent(ctx, q) && len(q.History) < reviewCoordinationLimit {
					return []string{"context", "cancel"}
				}
				return []string{"cancel"}
			case reviewWaiting:
				return []string{"cancel"}
			}
			return nil
		}
		if q.Status == reviewDone {
			return s.decisionActions(ctx, q)
		}
		if q.Status == reviewQueued {
			return []string{"revoke", "cancel"}
		}
		if q.Workflow != nil && q.Status == reviewDraft && current {
			return []string{"send_workflow", "cancel"}
		}
		if q.Status == reviewDraft || !current && (q.pending() || q.Status == reviewReady || q.Status == reviewFailed) {
			return []string{"cancel"}
		}
		if q.pending() {
			out := []string{"cancel"}
			if q.Delegation != nil {
				out = append(out, "revoke")
			} else if offer != nil {
				out = append(out, "delegate")
			}
			if q.namedReviewer().ID != "" {
				if q.Status == reviewContext && s.namedReviewerCurrent(ctx, q) && len(q.History) < reviewCoordinationLimit {
					out = append(out, "context")
				}
			} else if routes := s.questionRoutes(ctx, q); len(routes) > 0 {
				if q.Workflow == nil && q.Ranking == "" && len(q.History) < reviewCoordinationLimit && slices.ContainsFunc(routes, func(name string) bool { return name != q.Route }) {
					out = append(out, "redirect")
				}
				r, ok := s.reviewRouteFor(ctx, q.Route)
				if q.Status == reviewContext && ok && r.Group == q.Group && slices.Contains(routes, q.Route) {
					out = append(out, "context")
				}
			}
			return out
		}
		if q.Status == reviewReady || q.Status == reviewFailed {
			if q.Workflow != nil && q.Status == reviewFailed {
				if receipt, err := s.workflowReceipt(ctx, q.ID, "resume"); err != nil || receipt != nil {
					return []string{"cancel"}
				}
			}
			if s.canResumeReview(ctx, q) && !now.Before(q.RetryAt) {
				return []string{"continue", "cancel"}
			}
			return []string{"cancel"}
		}
		return nil
	}
	if !current || !s.reviewer(ctx, q) || q.Status != reviewWaiting {
		return nil
	}
	user, _ := artifactUserID(ctx)
	if now.Before(q.ClaimUntil) && q.Claimant != user {
		return nil
	}
	actions := []string{"answer"}
	if q.Knowledge && len(q.History) < reviewCoordinationLimit && slices.ContainsFunc(s.questionRoutes(ctx, q), func(n string) bool { return n != q.Route }) {
		actions = append(actions, "redirect")
	}
	if q.RoutineSetup == nil {
		actions = append(actions, "compare")
	}
	if len(q.Options) > 0 {
		actions = append(actions, "match")
	}
	if len(q.History)+2 <= reviewCoordinationLimit {
		actions = append(actions, "ask_context")
		if !now.Before(q.ClaimUntil) {
			actions = append(actions, "claim")
		}
	}
	if q.Claimant == user && now.Before(q.ClaimUntil) {
		actions = append(actions, "pass")
	}
	return actions
}

func (s *graphjinService) reviewView(ctx context.Context, q humanReview, now time.Time) map[string]any {
	if q.BotSkill != nil {
		return s.blueprintSkillReviewView(ctx, q, now)
	}
	if q.Blueprint != nil {
		return s.blueprintReviewView(ctx, q, now)
	}
	mine := q.owned(ctx)
	if !mine && (!s.reviewer(ctx, q) || q.Status != reviewWaiting || q.expired(now)) {
		return nil
	}
	current := s.reviewWorkCurrent(ctx, q)
	if !mine && !current {
		return nil
	}
	offer := s.reviewOffer(ctx, q)
	actions := s.reviewActionsForWork(ctx, q, now, current, offer)
	state := q.Status
	if q.expired(now) {
		state = reviewExpired
	}
	detail := map[string]any{"route": q.Route, "question": q.Question, "options": q.Options, "context": q.Context, "requester_ref": safeArtifactIdentity(q.Owner, false)}
	if names := workspaceTeamNames(ctx); len(names) != 0 {
		detail["route_names"] = names
		if name := names[q.Route]; name != "" {
			detail["route_label"] = name
		}
	}
	if q.Knowledge {
		detail["knowledge"] = true
		if mine && s.canSuggestAnswer(ctx, q) {
			detail["suggest_knowledge"] = true
			detail["access_revision"] = workspaceScope(ctx).version
		}
	}
	if mine && state == reviewDraft || slices.Contains(actions, "redirect") {
		detail["routes"] = append([]string{}, s.questionRoutes(ctx, q)...)
	}
	row := map[string]any{"id": q.ID, "kind": "question", "title": q.Question, "version": q.Version, "status": state, "direction": "incoming",
		"actions": actions, "detail": detail, "created_at": notificationTime(q.Created), "expires_at": notificationTime(q.Expires)}
	if p := q.RoutineSetup; p != nil {
		detail["routine_setup"] = p.Plan
		if mine {
			detail["watch_id"] = p.WatchID
		}
	}
	if q.Status == reviewWaiting && now.Before(q.ClaimUntil) {
		detail["claimed_until"] = notificationTime(q.ClaimUntil)
	}
	if !mine && q.Status == reviewWaiting && q.RoutineSetup == nil {
		if guidance := s.publishedGuidance(ctx, q); guidance != "" {
			detail["guidance"] = guidance
		}
	}
	if mine {
		if q.Status == reviewDone && q.RoutineSetup == nil {
			s.decisionDetails(ctx, q, detail)
		}
		row["direction"] = "outgoing"
		row["thread_id"] = q.Thread
		if slices.Contains(actions, "delegate") {
			detail["background_offer"] = offer.grant.Pin
			detail["background_as"] = q.backgroundAs()
		}
		if q.Delegation != nil {
			detail["background_as"] = q.backgroundAs()
			detail["background_enabled"] = true
		}
		if q.ManualOnly || q.ServicePin != "" {
			detail["manual_only"] = true
		}
		if q.Workflow != nil {
			detail["workflow"] = s.workflowReviewDetail(ctx, q)
		} else if state == reviewDraft && current && s.canAskReview(ctx) {
			// The original assistant message is required for both chat and Inbox.
			messages, err := s.internalStoreRows(ctx, s.storeQuery("messages", "id response_json").
				Where(visibleLabelRows(ctx), gql.Eq("thread_id", q.Thread), gql.Eq("run_id", q.Run), gql.Eq("role", "assistant")).
				Limit(1))
			if err == nil && len(messages) == 1 {
				answer := mapFromAny(parseJSONValue(jsonMapString(messages[0], "response_json")))
				if p := mapFromAny(answer["review"]); stringMapValue(p, "id") == q.ID {
					detail["message_id"] = messages[0]["id"]
					detail["draft"] = p
					if len(s.reviewRouteNames(ctx)) != 0 {
						actions = append(actions, "recommend")
					}
					if len(s.reviewRouteNames(ctx)) != 0 || s.canAskAccountMember(ctx) {
						row["actions"] = append(actions, "send")
					}
				}
			}
		}
		if q.TaskID != "" {
			detail["task_id"] = q.TaskID
		}
		if q.WatchID != "" {
			detail["watch_id"] = q.WatchID
		}
		if !current {
			detail["source_unavailable"] = true
		}
		detail["followup"] = q.Followup
		detail["answer"] = q.Answer
		if q.Attempt > 0 {
			detail["result_run_id"] = q.resumeRun()
		}
		detail["decider_ref"] = safeArtifactIdentity(q.Decider, false)
		history := slices.Clone(q.History)
		for i := range history {
			history[i].Key = ""
		}
		detail["history"] = history
		r, ok := s.reviewRouteFor(ctx, q.Route)
		detail["route_unavailable"] = q.Status != reviewDraft && (!ok || r.Group != q.Group)
		if q.RoutineSetup != nil {
			detail["route_unavailable"] = !s.firstRoutineDestinationCurrent(ctx, q)
		} else if q.Reviewer != nil {
			detail["route_unavailable"] = !s.namedReviewerCurrent(ctx, q)
		}
	}
	return row
}

func (s *graphjinService) reviewDecision(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	if !core.SourceAccessStillCurrent(ctx) || !s.reviewAllowed(ctx, systemActionRead) || !s.reviewAllowed(ctx, systemActionUpdate) {
		return nil, errReviewAccess
	}
	if !strings.HasPrefix(cmd.ID, "question_") {
		return s.nativeReviewDecision(ctx, ns, cmd)
	}
	if !s.threadsEnabled() || s.conf().Agent.ReadOnly {
		return nil, errReviewAccess
	}
	if cmd.Action == "send" || cmd.Action == "recommend" {
		return s.sendReview(ctx, ns, cmd)
	}
	q, err := s.loadReview(ctx, cmd.ID)
	if err == nil && q != nil && q.BotSkill != nil {
		return s.decideBlueprintSkill(ctx, ns, *q, cmd)
	}
	user, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	if err != nil || q == nil || q.Blueprint != nil || q.Account != account || q.Namespace != ns || (!q.owned(ctx) && !s.reviewer(ctx, *q)) {
		return nil, errReviewAccess
	}
	now := time.Now().UTC()
	key := reviewKey(user, cmd.Version, cmd.Action, cmd.Value, cmd.Route)
	if cmd.Action == "delegate" || cmd.Action == "share_decision" {
		key = reviewKey(key, cmd.Target)
	}
	for _, ev := range q.History {
		if ev.Key == key {
			return map[string]any{"id": q.ID, "status": "recorded"}, nil
		}
	}
	if !q.owned(ctx) && !q.pending() {
		return nil, errReviewAccess
	}
	if q.Version != cmd.Version || q.expired(now) {
		return nil, errReviewStale
	}
	offer := s.reviewOffer(ctx, *q)
	if !slices.Contains(s.reviewActionsForWork(ctx, *q, now, s.reviewWorkCurrent(ctx, *q), offer), cmd.Action) {
		return nil, errReviewAccess
	}
	if cmd.Action == "compare" || cmd.Action == "match" {
		return s.assistReview(ctx, *q, cmd)
	}
	if cmd.Action != "delegate" && cmd.Action != "revoke" {
		q.Claimant, q.ClaimUntil = "", time.Time{}
	}
	switch cmd.Action {
	case "share_decision":
		route, _ := s.reviewRouteFor(ctx, q.Route)
		if cmd.Target != s.decisionConsent(*q, route) {
			return nil, errReviewStale
		}
		q.RuleShare, q.CaseOnly = cmd.Target, false
	case "keep_case":
		q.RuleShare, q.CaseOnly = "", true
	case "reconsider":
		q.CaseOnly = false
	case "send_workflow":
		thread, err := s.threadStoreRow(ctx, q.Thread)
		if err != nil || !privateReviewThread(ctx, thread, q.WatchID) || stringMapValue(thread, "status") != "open" {
			return nil, errReviewStale
		}
		q.Status, q.Expires = reviewWaiting, now.Add(reviewExpiry)
	case "delegate":
		if offer == nil || cmd.Target != offer.grant.Pin {
			return nil, errReviewStale
		}
		q.Delegation, q.ManualOnly = &offer.grant, false
	case "revoke":
		q.Delegation, q.ManualOnly = nil, true
		if q.Status == reviewQueued {
			q.Status, q.RetryAt = reviewReady, time.Time{}
		}
	case "claim":
		q.Claimant, q.ClaimUntil = user, now.Add(reviewLease)
	case "pass":
	case "ask_context":
		if !validReviewText(cmd.Value, 400) {
			return nil, errReviewInput
		}
		q.Status, q.Followup = reviewContext, cmd.Value
	case "context":
		r, ok := s.reviewRouteFor(ctx, q.Route)
		destination := ok && r.Group == q.Group
		if q.RoutineSetup != nil {
			destination = s.firstRoutineDestinationCurrent(ctx, *q)
		} else if q.Reviewer != nil {
			destination = s.namedReviewerCurrent(ctx, *q)
		}
		if !destination || !validReviewText(cmd.Value, 600) {
			return nil, errReviewInput
		}
		q.Context, q.Followup, q.Status = cmd.Value, "", reviewWaiting
	case "redirect":
		if cmd.Route == q.Route || !slices.Contains(s.questionRoutes(ctx, *q), cmd.Route) {
			return nil, errReviewAccess
		}
		r, _ := s.reviewRouteFor(ctx, cmd.Route)
		q.Route, q.Group, q.Context, q.Followup, q.Status = r.Name, r.Group, "", "", reviewWaiting
		if q.Delegation != nil {
			q.Delegation, q.ManualOnly = nil, true
		}
	case "answer":
		if !validReviewText(cmd.Value, 400) || (len(q.Options) > 0 && !slices.Contains(q.Options, cmd.Value)) {
			return nil, errReviewInput
		}
		q.Status, q.Answer, q.Decider = reviewReady, cmd.Value, user
		if q.Delegation != nil {
			q.Status = reviewQueued
		}
	case "cancel":
		q.Status, q.Delegation = reviewCancelled, nil
	case "continue":
		return s.resumeReview(ctx, q, key, nil)
	case "schedule_routine":
		return s.scheduleFirstRoutine(ctx, q, key, now)
	default:
		return nil, errReviewInput
	}
	q.addEvent(cmd.Action, user, key, now)
	if err := s.saveReview(ctx, q); err != nil {
		return nil, err
	}
	switch cmd.Action {
	case "send_workflow", "answer", "ask_context", "cancel", "context", "redirect":
		s.recordTaskReview(ctx, *q)
	case "revoke":
		// A queued answer had no ready notification. It now needs the
		// owner, and the task trail must no longer promise a background run.
		if q.Status == reviewReady {
			s.recordTaskReview(ctx, *q)
			s.reviewNotice(ctx, *q)
		}
	}
	if cmd.Action == "answer" || cmd.Action == "ask_context" {
		s.reviewNotice(ctx, *q)
	}
	if view := s.reviewView(ctx, *q, now); view != nil {
		return view, nil
	}
	return map[string]any{"id": q.ID, "status": "recorded"}, nil
}

func (s *graphjinService) reviewNotice(ctx context.Context, q humanReview) {
	title := map[string]string{reviewReady: "A team answered your question", reviewContext: "A team needs more context", reviewDone: "DeepORG continued your work", reviewFailed: "A review needs your attention", reviewExpired: "A review expired"}[q.Status]
	if q.BotSkill != nil {
		recipient := q.BotSkill.Owner
		if q.needsSkillSharing() {
			recipient = q.Owner
		}
		s.markNotificationSeenByKey(ctx, recipient, q.Account, "review:"+q.ID)
		switch q.Status {
		case reviewCancelled:
			title = "A bot skill request was declined or withdrawn"
		case reviewReady:
			title = "Your shared bot skill is ready to use"
			if q.BotSkill.Run != nil {
				title = "Skill updated for new assignments. Running assignments keep their version."
			} else if q.BotSkill.Proposal.Previous != nil {
				title = "Your revised skill is ready to use"
			}
		case reviewExpired:
			title = "A skill review expired"
		default:
			return
		}
	}
	if q.Blueprint != nil && q.Status == reviewCancelled {
		title = "A team check was withdrawn"
	}
	if title == "" {
		return
	}
	link := "/user/inbox"
	if q.RoutineSetup != nil {
		title = "Your routine has a review update"
		link = "/user/routines/setup?review=" + q.ID
	}
	if q.Status == reviewDone {
		link = "/user/agent?thread=" + q.Thread
	}
	s.notify(ctx, notification{OwnerID: q.Owner, AccountID: q.Account, Kind: "review", Severity: notificationSeverityAction,
		Title: title, RefKind: "review", RefID: q.ID, Link: link, DedupeKey: "review:" + q.ID + ":" + q.Version})
}

func (s *graphjinService) questionReviewFilter(ctx context.Context, ns string, states []string) gql.Predicate {
	user, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	requester := gql.Eq("requester", reviewKey(account, ns, user))
	filter := gql.And(requester, gql.In("state", states))
	routes := []string{reviewKey("skill-owner", account, ns, user)}
	if s.blueprintSkillPublisher(ctx) {
		routes = append(routes, reviewKey("skill-publisher", account, ns))
	}
	for _, r := range s.reviewRoutesFor(ctx) {
		if reviewGroup(ctx, r.Group) {
			routes = append(routes, reviewKey(account, ns, r.Name, r.Group))
		}
	}
	if local, _ := localWorkOwner(ctx); local != "" && local == user {
		routes = append(routes, memberReviewAudience(account, ns, local))
	}
	if len(routes) > 0 {
		filter = gql.Or(filter, gql.And(gql.In("audience", routes), gql.Eq("state", "needs_review")))
	}
	filter = gql.Or(filter, gql.And(gql.Eq("audience", reviewKey("blueprint", account, ns, user)), gql.Eq("state", reviewReady)))
	return filter
}

func (s *graphjinService) questionRows(ctx context.Context, ns, id, thread string) ([]map[string]any, error) {
	if !s.threadsEnabled() {
		return nil, nil
	}
	user, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	filter := s.questionReviewFilter(ctx, ns, []string{reviewDraft, reviewWaiting, reviewContext, reviewQueued, reviewReady, reviewRunning, reviewFailed})
	if thread != "" {
		filter = gql.And(gql.Eq("requester", reviewKey(account, ns, user)), gql.Eq("thread_id", thread))
	}
	if id != "" {
		filter = gql.Eq("id", id)
	}
	rows, err := s.readReviews(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	now := time.Now().UTC()
	for _, q := range rows {
		if q.Account != account || q.Namespace != ns || (!q.pending() && q.Status != reviewQueued && q.Status != reviewReady && q.Status != reviewRunning && q.Status != reviewFailed && id == "" && thread == "") {
			continue
		}
		if thread != "" && (!q.owned(ctx) || q.Thread != thread) {
			continue
		}
		if q.owned(ctx) && !systemRootAllowed(s.conf(), threadsRootTable, systemActionRead, runtimeRoleClass(ctx)) {
			continue
		}
		if row := s.reviewView(ctx, q, now); row != nil {
			out = append(out, row)
		}
	}
	return out, nil
}

func decodeReviewCommand(id string, input map[string]any) (reviewCommand, error) {
	for k := range input {
		switch k {
		case "action", "value", "route", "expected_version", "target", "question", "options", "message_id", "reviewer":
		default:
			return reviewCommand{}, errReviewInput
		}
	}
	cmd := reviewCommand{ID: id, Action: stringInput(input, "action", ""), Value: stringInput(input, "value", ""), Route: stringInput(input, "route", ""), Version: stringInput(input, "expected_version", ""), Target: stringInput(input, "target", ""), MessageID: stringInput(input, "message_id", ""), Reviewer: stringInput(input, "reviewer", ""), Question: stringInput(input, "question", "")}
	if v := jsonStringInput(input, "options"); v != "" && json.Unmarshal([]byte(v), &cmd.Options) != nil {
		return cmd, errReviewInput
	}
	if id == "" || cmd.Action == "" || cmd.Action != "send" && cmd.Action != "recommend" && cmd.Version == "" {
		return cmd, errReviewInput
	}
	return cmd, nil
}

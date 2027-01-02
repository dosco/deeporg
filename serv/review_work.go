package serv

import "context"

// A link belongs to the stored answer. Neither the caller nor the model
// chooses which task or watch an existing decision can continue.
func linkedReviewID(id, pin string) string {
	if pin == "" {
		return id
	}
	return "question_" + reviewKey(id, pin)
}

func taskReviewPin(row map[string]any, owner, account string) string {
	if !matchesThreadOwner(row, owner, account) || !taskStatusActive(stringMapValue(row, "status")) {
		return ""
	}
	return taskDefinitionPin(row)
}

func taskDefinitionPin(row map[string]any) string {
	return reviewKey(stringMapValue(row, "id"), stringMapValue(row, "created_at"), stringMapValue(row, "goal"),
		jsonMapString(row, "snapshot_json"), jsonMapString(row, "verify_json"))
}

func (s *graphjinService) canReadReviewTask(ctx context.Context) bool {
	return s.tasksEnabled() && systemRootAllowed(s.conf(), tasksRootTable, systemActionRead, runtimeRoleClass(ctx))
}

// Exclude delivery receipts, cursors, next-fire time and heartbeat updates.
// A changed prompt, query, schedule or task is a different piece of work.
func (s *graphjinService) reviewWorkPin(ctx context.Context, q humanReview) (string, bool) {
	var watch map[string]any
	if q.WatchID != "" {
		if !s.watchesEnabled() {
			return "", false
		}
		var err error
		watch, err = s.internalWatchStoreRow(ctx, q.WatchID)
		if err != nil {
			return "", false
		}
	}
	return s.reviewPinWithWatch(ctx, q, watch)
}

// Bind the exact row used to check the triggering delivery, including its
// task link. A second watch lookup here could silently pin a later edit.
func (s *graphjinService) reviewPinWithWatch(ctx context.Context, q humanReview, row map[string]any) (string, bool) {
	pin := ""
	if q.TaskID != "" {
		if !s.tasksEnabled() || q.owned(ctx) && !s.canReadReviewTask(ctx) {
			return "", false
		}
		task, err := s.internalTaskStoreRow(ctx, q.TaskID)
		if err != nil {
			return "", false
		}
		pin = taskReviewPin(task, q.Owner, q.Account)
		if pin == "" {
			return "", false
		}
	}
	if q.WatchID != "" {
		if !s.watchesEnabled() || q.owned(ctx) && !systemRootAllowed(s.conf(), watchesRootTable, systemActionRead, runtimeRoleClass(ctx)) {
			return "", false
		}
		if stringMapValue(row, "id") != q.WatchID || !matchesThreadOwner(row, q.Owner, q.Account) || !watchRowRunnable(row) || stringMapValue(row, "task_id") != q.TaskID {
			return "", false
		}
		pin = watchReviewPin(row, pin)
	}
	if q.Workflow != nil {
		return s.workflowReviewPin(ctx, q, pin, row)
	}
	return s.withWorkMetricPin(ctx, q, pin)
}

func watchReviewPin(row map[string]any, taskPin string) string {
	parts := []string{taskPin}
	for _, key := range []string{"id", "created_at", "owner_role", "name", "query", "saved_query_name", "condition_js", "schedule_cron", "schedule_tz", "lifecycle"} {
		parts = append(parts, stringMapValue(row, key))
	}
	for _, key := range []string{"delivery_json", "variables_json", "enrich_json", "absence_json", "metric_json"} {
		parts = append(parts, jsonMapString(row, key))
	}
	if watchLifecycle(stringMapValue(row, "lifecycle")) == "ephemeral" {
		parts = append(parts, stringMapValue(row, "lease_expires_at"))
		if revision := watchPermissionRevision(row); revision != "" {
			parts = append(parts, revision)
		}
	}
	return reviewKey(parts...)
}

func (s *graphjinService) reviewWorkCurrent(ctx context.Context, q humanReview) bool {
	if !labelMatches(ctx, q.LabelScope) {
		return false
	}
	if q.RoutineSetup != nil {
		return s.watchesEnabled()
	}
	pin, ok := s.reviewWorkPin(ctx, q)
	return ok && pin == q.WorkPin
}

func privateReviewThread(ctx context.Context, t map[string]any, watchID string) bool {
	if privateMetricThread(ctx, t) {
		return true
	}
	owner, ok := artifactUserID(ctx)
	if !ok || watchID == "" || !matchesThreadOwner(t, owner, workAccountID(ctx)) {
		return false
	}
	if profile := stringMapValue(t, "profile"); profile != "" {
		return stringMapValue(t, "channel") == "web" && stringMapValue(t, "id") == profileHomeThreadID(owner, profile)
	}
	return stringMapValue(t, "channel") == "watch" && stringMapValue(t, "channel_ref") == watchID
}

// The task trail mirrors committed transitions. It contains no private
// conversation, reviewer notes or choice and never changes verification.
func (s *graphjinService) recordTaskReview(ctx context.Context, q humanReview) {
	if q.TaskID == "" || !s.reviewWorkCurrent(ctx, q) {
		return
	}
	body := map[string]string{
		reviewDraft:     "A routine prepared a private question. Check it in your Inbox.",
		reviewWaiting:   "Waiting for a team decision.",
		reviewContext:   "The team asked for more context.",
		reviewQueued:    "A team answered. DeepORG will continue this request in the background.",
		reviewReady:     "A team answered. The work is ready to continue.",
		reviewDone:      "DeepORG finished the read-only follow-up. Check the result in chat.",
		reviewFailed:    "The follow-up could not finish. The answer is saved.",
		reviewCancelled: "The review was cancelled.",
		reviewExpired:   "The review expired.",
	}[q.Status]
	if body == "" {
		return
	}
	// Only the internal origin and fixed event data above may be written here.
	ownerCtx := s.ownerContext(context.WithoutCancel(ctx), q.Owner, "user", q.Account)
	_, _, err := newTaskControlPlane(s).appendTaskEntry(ownerCtx, taskEntrySpec{
		TaskID: q.TaskID, Origin: "review", TraceID: reviewKey(q.ID, q.Version), WatchID: q.WatchID, Status: q.Status, Body: body,
		DetailJSON: mustMarshalString(map[string]string{"review_id": q.ID, "thread_id": q.Thread}),
	})
	if err != nil && s.log != nil {
		s.log.Warnf("review %s: record task entry: %v", q.ID, err)
	}
}

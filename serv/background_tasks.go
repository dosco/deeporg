package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

const (
	sweepJob    = "background.sweep"
	watchJob    = "watch.deliver"
	approvalJob = "approval.continue"
)

func (s *graphjinService) queuedBackground() bool {
	return s != nil && s.liveService().dispatch != nil && s.liveService().dispatch.background != nil
}

// These jobs find committed work, including work whose initial enqueue failed.
// Each job has one stable identity per installation across all replicas.
var backgroundIntervals = map[string]time.Duration{
	"threads":      3 * time.Second,
	"reviews":      threadSweepInterval,
	"cleanup":      2 * time.Second,
	"schedule":     time.Second,
	"delivery":     time.Second,
	"events":       watchEventSweepInterval,
	"recovery":     threadSweepInterval,
	"digest":       watchDigestCheckInterval,
	"verification": taskVerifySweepInterval,
	"outcomes":     outcomeSweepInterval,
	"approvals":    threadSweepInterval,
	"sessions":     deviceCodeGCEvery,
}

func sweepRef(name string) workRef { return workRef{sweepJob, name, "v1"} }

func backgroundPeriods() map[string]time.Duration {
	periods := make(map[string]time.Duration, len(backgroundIntervals))
	for name, d := range backgroundIntervals {
		periods[sweepRef(name).taskID()] = d
	}
	return periods
}

func (s *graphjinService) sweepEnabled(name string) bool {
	if name == "sessions" {
		if s.authLogin == nil {
			return false
		}
		_, ok := s.authLogin.state().(*sqlAuthStore)
		return ok
	}
	if s.conf().artifactSourceReadOnly() {
		return false
	}
	switch name {
	case "threads", "reviews", "cleanup":
		return s.threadsEnabled()
	case "schedule", "delivery", "events", "digest", "recovery":
		return s.watchesEnabled() && strings.EqualFold(strings.TrimSpace(s.conf().Core.EffectiveWatchesConfig().Runner), "all")
	case "verification":
		return s.tasksEnabled()
	case "outcomes":
		return s.approvalsEnabled()
	case "approvals":
		return s.approvalsEnabled() && s.threadsEnabled()
	}
	return false
}

// Registration is idempotent. A replica joining or restoring Redis does not
// move a scheduled time forward or disturb a live consumer's lease.
func (d *taskDispatch) registerBackground(ctx context.Context, s *graphjinService) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		jobs := make(map[string]string, len(backgroundIntervals))
		for name := range backgroundIntervals {
			if s.sweepEnabled(name) {
				ref := sweepRef(name)
				b, _ := json.Marshal(ref) // workRef only contains strings
				jobs[ref.taskID()] = string(b)
			}
		}
		if err := d.background.RegisterRecurring(ctx, jobs); err != nil && ctx.Err() == nil && s.log != nil {
			s.log.Warnf("register background tasks: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *graphjinService) executeSweep(ctx context.Context, r workRef) taskqueue.Outcome {
	if backgroundIntervals[r.ID] == 0 || r != sweepRef(r.ID) || !s.queuedBackground() {
		return taskqueue.Outcome{Permanent: true, Err: errors.New("invalid background task")}
	}
	if !s.sweepEnabled(r.ID) {
		return taskqueue.Outcome{}
	}
	var err error
	now := time.Now().UTC()
	switch r.ID {
	case "threads":
		_, err = s.sweepExpiredRuns(ctx, now)
	case "reviews":
		err = errors.Join(s.sweepReviews(ctx, now), s.reconcileReviewDeliveries(ctx))
	case "cleanup":
		_, err = s.sweepChatReceipts(ctx)
	case "schedule":
		_, err = s.sweepWatchSchedules(ctx, now)
	case "delivery":
		err = s.processPendingWatchDeliveries(ctx)
	case "recovery":
		err = errors.Join(s.expireEphemeralWatches(ctx), s.recoverWatchClaims(ctx, now))
	case "events":
		_, err = s.sweepWatchEvents(ctx)
	case "digest":
		_, err = s.sweepWatchDigests(ctx, now)
		s.notifyLapsedWatchSnoozes(ctx, now)
	case "verification":
		_, err = s.sweepTaskVerifications(ctx, now)
	case "outcomes":
		_, err = s.sweepOutcomeChecks(ctx, now)
	case "approvals":
		err = s.reconcileApprovals(ctx)
	case "sessions":
		err = s.authLogin.state().sweep(ctx, now)
	}
	if err != nil {
		return taskqueue.Outcome{Err: errors.New(r.ID + " sweep failed")}
	}
	return taskqueue.Outcome{}
}

func watchDeliveryRef(row map[string]any) workRef {
	return workRef{watchJob, stringMapValue(row, "id"), reviewKey(stringMapValue(row, "watch_id"), stringMapValue(row, "created_at"), stringMapValue(row, "updated_at"))}
}

func (s *graphjinService) executeWatchDelivery(ctx context.Context, r workRef) taskqueue.Outcome {
	if !s.sweepEnabled("delivery") {
		return taskqueue.Outcome{Err: errors.New("watch delivery unavailable")}
	}
	row, err := s.internalWatchEventStoreRow(ctx, r.ID)
	if err == nil && row != nil && stringMapValue(row, "delivery_status") == "pending" && watchDeliveryRef(row) == r {
		err = s.processWatchDeliveryRow(ctx, row)
	}
	if err != nil {
		return taskqueue.Outcome{Err: errors.New("watch delivery failed")}
	}
	return taskqueue.Outcome{}
}

func approvalRef(row map[string]any) workRef {
	return workRef{approvalJob, stringMapValue(row, "id"), reviewKey(stringMapValue(row, "status"), stringMapValue(row, "decided_at"))}
}

func (s *graphjinService) reconcileApprovals(ctx context.Context) error {
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", "id status decided_at").Where(gql.Eq("continuation_pending", 1)))
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := s.liveService().dispatch.enqueue(ctx, approvalRef(row), time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// The decision is already final. The deterministic run ID fences duplicate
// submissions, including a crash between run insertion and clearing the flag.
func (s *graphjinService) executeApprovalDelivery(ctx context.Context, r workRef) taskqueue.Outcome {
	if !s.sweepEnabled("approvals") {
		return taskqueue.Outcome{Err: errors.New("approval continuation unavailable")}
	}
	failed := taskqueue.Outcome{Err: errors.New("approval continuation failed")}
	row, err := s.approvalRow(ctx, r.ID)
	if err != nil {
		return failed
	}
	if row == nil || int64MapValue(row, "continuation_pending") != 1 || approvalRef(row) != r {
		return taskqueue.Outcome{}
	}
	if stringMapValue(row, "thread_id") != "" && approvalOutcomeText(row) != "" {
		id := "run_c_" + r.ID
		run, err := s.runStoreRow(ctx, id)
		if err != nil {
			return failed
		}
		if run == nil {
			s.runApprovalContinuation(ctx, row)
			run, err = s.runStoreRow(ctx, id)
			if err != nil || run == nil {
				return failed
			}
		}
	}
	_, err = s.internalStoreRows(ctx, s.storeQuery("approvals", "id").Where(gql.Eq("id", r.ID), gql.Eq("decided_at", stringMapValue(row, "decided_at")), gql.Eq("continuation_pending", 1)).Update(gql.Values{"continuation_pending": 0}))
	if err != nil {
		return failed
	}
	return taskqueue.Outcome{}
}

// The periodic task only identifies due rows. A slow query or model call
// must not hold up the clock, lease recovery or unrelated verifications.
const (
	scheduleJob     = "watch.fire"
	verificationJob = "task.verify"
	outcomeJob      = "approval.check"
)

func scheduleRef(row map[string]any) workRef {
	return workRef{scheduleJob, stringMapValue(row, "id"), reviewKey(stringMapValue(row, "next_fire_at"), stringMapValue(row, "updated_at"))}
}
func verificationRef(row map[string]any) workRef {
	return workRef{verificationJob, stringMapValue(row, "id"), reviewKey(stringMapValue(row, "verify_status"), stringMapValue(row, "verify_after"), stringMapValue(row, "updated_at"))}
}
func outcomeRef(row map[string]any) workRef {
	return workRef{outcomeJob, stringMapValue(row, "id"), reviewKey(stringMapValue(row, "outcome_status"), stringMapValue(row, "outcome_due_at"), stringMapValue(row, "outcome_checked_at"))}
}

func (s *graphjinService) executeDueWork(ctx context.Context, r workRef) taskqueue.Outcome {
	now := time.Now().UTC()
	var err error
	switch r.Kind {
	case scheduleJob:
		if !s.sweepEnabled("schedule") {
			break
		}
		var row map[string]any
		row, err = s.internalWatchStoreRow(ctx, r.ID)
		if err != nil || row == nil || scheduleRef(row) != r || !watchRowRunnable(row) {
			break
		}
		raw := stringMapValue(row, "next_fire_at")
		due, ok := parseWatchTime(raw)
		if !ok {
			break
		}
		if due.After(now) {
			return taskqueue.Outcome{Err: errors.New("watch not due"), RetryAfter: due.Sub(now)}
		}
		sched, e := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
		if e != nil {
			err = e
			break
		}
		_, _, err = s.fireWatchSchedule(ctx, row, sched, raw, due, now)
	case verificationJob:
		if !s.sweepEnabled("verification") {
			break
		}
		var row map[string]any
		row, err = s.internalTaskStoreRow(ctx, r.ID)
		if err != nil || row == nil || verificationRef(row) != r {
			break
		}
		_, err = s.verifyDueTasks(ctx, now, []map[string]any{row}, false)
	case outcomeJob:
		if !s.sweepEnabled("outcomes") {
			break
		}
		var row map[string]any
		row, err = s.approvalRow(ctx, r.ID)
		if err != nil || row == nil || outcomeRef(row) != r {
			break
		}
		switch stringMapValue(row, "outcome_status") {
		case "pending":
			if stringMapValue(row, "outcome_due_at") > notificationTime(now) {
				return taskqueue.Outcome{Err: errors.New("outcome not due")}
			}
		case outcomeChecking:
			if stringMapValue(row, "outcome_checked_at") >= notificationTime(now.Add(-outcomeClaimStale)) {
				return taskqueue.Outcome{Err: errors.New("outcome already claimed")}
			}
		default:
			return taskqueue.Outcome{}
		}
		if !s.backgroundWorkspaceMember(ctx, stringMapValue(row, "owner_id"), stringMapValue(row, "account_id"), stringMapValue(row, "owner_role")) {
			break
		}
		if claimed, ok := s.claimOutcomeCheck(ctx, row, now); ok {
			s.checkOutcome(ctx, claimed, now)
		} else {
			err = errors.New("outcome claim failed")
		}
	}
	if err != nil {
		return taskqueue.Outcome{Err: errors.New(r.Kind + " failed")}
	}
	return taskqueue.Outcome{}
}

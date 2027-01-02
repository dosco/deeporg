package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	// Every replica must resolve a schedule's zone the same way, including
	// minimal container images that ship without a system zoneinfo database.
	_ "time/tzdata"

	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	// watchScheduleMaxSleep bounds how long the schedule runner sleeps when it
	// knows of no sooner fire time, so a schedule written by another replica is
	// picked up even when no revision signal or Redis wake-up arrives.
	watchScheduleMaxSleep = 30 * time.Second
	watchScheduleMinSleep = 250 * time.Millisecond

	// cronStarBit is robfig/cron's (unexported) marker for a field written as
	// "*". The fall-back DST rule below keys off it for the hour field.
	cronStarBit = uint64(1) << 63
)

type watchScheduleSweep struct {
	Fired   int
	Soonest time.Time
}

// next returns the first fire time strictly after after, applying the two
// classic cron rules for daylight-saving transitions so a daily job runs
// exactly once per local day:
//
//   - spring forward: a wall-clock time the transition skips (02:30 on a day
//     that jumps 02:00 -> 03:00) fires at the transition instant instead of
//     silently skipping the day.
//   - fall back: a schedule with a fixed hour does not fire again during the
//     repeated hour. Schedules whose hour field is "*" fire in both passes,
//     because those are distinct real hours.
func (sch watchSchedule) next(after time.Time) time.Time {
	if sch.spec == nil {
		return time.Time{}
	}
	cursor := after
	// Each skipped candidate is a fall-back duplicate; a handful at most per
	// transition, so the bound only guards against a pathological zone table.
	for range 512 {
		candidate := sch.spec.Next(cursor)
		limit := candidate
		if limit.IsZero() {
			limit = after.AddDate(5, 0, 0)
		}
		if gapFire, ok := sch.springForwardFire(cursor, limit); ok {
			return gapFire
		}
		if candidate.IsZero() {
			return candidate
		}
		if sch.spec.Hour&cronStarBit == 0 && inRepeatedWallClock(candidate.In(sch.spec.Location)) {
			cursor = candidate
			continue
		}
		return candidate
	}
	return time.Time{}
}

// springForwardFire reports the first forward zone transition in
// (after, until] during which the schedule would have matched a wall-clock
// time that never happened.
func (sch watchSchedule) springForwardFire(after, until time.Time) (time.Time, bool) {
	loc := sch.spec.Location
	cursor := after.In(loc)
	for {
		_, transition := cursor.ZoneBounds()
		if transition.IsZero() || transition.After(until) {
			return time.Time{}, false
		}
		_, offsetBefore := transition.Add(-time.Second).Zone()
		_, offsetAfter := transition.Zone()
		if skipped := offsetAfter - offsetBefore; skipped > 0 {
			// Read in the pre-transition offset, the instants
			// [transition, transition+skipped) are exactly the skipped
			// wall-clock times.
			fixed := *sch.spec
			fixed.Location = time.FixedZone("", offsetBefore)
			matched := fixed.Next(transition.Add(-time.Second))
			if !matched.IsZero() && matched.Before(transition.Add(time.Duration(skipped)*time.Second)) {
				return transition, true
			}
		}
		cursor = transition.In(loc)
	}
}

// inRepeatedWallClock reports whether t falls in the second pass of a
// wall-clock interval that a backward zone transition repeated.
func inRepeatedWallClock(t time.Time) bool {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return false
	}
	_, offset := t.Zone()
	_, offsetBefore := start.Add(-time.Second).Zone()
	repeated := offsetBefore - offset
	return repeated > 0 && t.Sub(start) < time.Duration(repeated)*time.Second
}

// formatWatchFireTime is the canonical stored form of next_fire_at. Text
// dialects compare it as a string, so it is always UTC with second precision.
func formatWatchFireTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func watchRowRunnable(row map[string]any) bool {
	return watchRowRunnableAt(row, time.Now())
}

func watchRowRunnableAt(row map[string]any, now time.Time) bool {
	return boolMapValue(row, "enabled") &&
		watchStatus(stringMapValue(row, "status")) == "active" &&
		watchApproval(stringMapValue(row, "approval")) == "approved" &&
		watchWorkWithinLease(stringMapValue(row, "lifecycle"), stringMapValue(row, "lease_expires_at"), now)
}

func watchWorkWithinLease(lifecycle, expiry string, now time.Time) bool {
	if watchLifecycle(lifecycle) != "ephemeral" {
		return true
	}
	end, ok := parseWatchTime(expiry)
	return ok && now.Before(end)
}

func watchNextEligibleFire(row map[string]any) (time.Time, bool) {
	next, ok := parseWatchTime(stringMapValue(row, "next_fire_at"))
	return next, ok && watchWorkWithinLease(stringMapValue(row, "lifecycle"), stringMapValue(row, "lease_expires_at"), next)
}

func bindWatchEventLease(def *watchRuntimeDefinition, evidence map[string]any) {
	if def.Lifecycle == "ephemeral" {
		evidence["lease_expires_at"] = def.LeaseExpiresAt
		evidence["permission_revision"] = def.PermissionRevision
	}
}

func watchPermissionRevision(row map[string]any) string {
	return stringMapValue(mapFromAny(parseJSONValue(jsonMapString(row, "evidence_json"))), "permission_revision")
}

func watchEventLeaseMatches(row map[string]any, evidence string) bool {
	values := mapFromAny(parseJSONValue(evidence))
	expiry := stringMapValue(values, "lease_expires_at")
	if expiry == "" {
		// Events from before lease revisions were recorded are handled by
		// the live lease check until their watch is edited.
		return watchPermissionRevision(row) == ""
	}
	return watchLifecycle(stringMapValue(row, "lifecycle")) == "ephemeral" &&
		expiry == stringMapValue(row, "lease_expires_at") && stringMapValue(values, "permission_revision") == watchPermissionRevision(row)
}

func watchEventCanRun(row map[string]any, evidence string) bool {
	return (watchLifecycle(stringMapValue(row, "lifecycle")) != "ephemeral" || watchRowRunnable(row)) &&
		watchEventLeaseMatches(row, evidence)
}

// watchScheduleResumeNextFire restarts the clock of a schedule watch that is
// becoming runnable again. Ticks that passed while it was paused are skipped,
// not delivered late.
func watchScheduleResumeNextFire(row map[string]any, runnable bool) (string, bool) {
	if row == nil || !runnable || watchRowRunnable(row) {
		return "", false
	}
	sched, err := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
	if stringMapValue(row, "schedule_cron") == "" || err != nil {
		return "", false
	}
	return formatWatchFireTime(sched.next(time.Now().UTC())), true
}

// watchScheduleEventID is deterministic in (watch, fire time): every replica
// that reaches the same tick derives the same event id, so the event row's
// primary key is what lets exactly one of them fire it.
func watchScheduleEventID(watchID string, due time.Time) (eventID, dataHash string) {
	dataHash = hashString("schedule:" + formatWatchFireTime(due))
	return watchEventID(watchID, dataHash), dataHash
}

// startWatchScheduleRunner starts the time-trigger sweep. It runs on every
// replica that runs watches; the event's primary key decides which replica
// fires each tick, so no leader, lock, or Redis is required.
func (s *graphjinService) startWatchScheduleRunner(parent context.Context) {
	if s != nil && (s.queuedBackground() || s.externalScheduler()) {
		return
	}
	if s == nil || s.conf() == nil || !s.watchesEnabled() || s.gj() == nil {
		return
	}
	cfg := s.conf().Core.EffectiveWatchesConfig()
	if !strings.EqualFold(strings.TrimSpace(cfg.Runner), "all") {
		return
	}
	if _, _, _, _, ok := s.watchDB(); !ok {
		return
	}
	ctx := parent
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	s.addCloseFn(cancel)
	s.ensureWatchCoordinator(ctx)
	s.revisionConsumerWG.Add(1)
	go func() {
		defer s.revisionConsumerWG.Done()
		s.watchScheduleLoop(ctx)
	}()
}

func (s *graphjinService) watchScheduleLoop(ctx context.Context) {
	// Both wake-ups only shorten the wait for a newly written schedule; the
	// bounded sleep below is what correctness relies on.
	revisionChanges := s.revisionSignals(ctx, "watches", false)
	var runnerChanges <-chan struct{}
	if coord := s.currentWatchCoordinator(); coord != nil {
		runnerChanges = coord.SubscribeRunnerChanges(ctx)
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case _, ok := <-revisionChanges:
			if !ok {
				return
			}
		case _, ok := <-runnerChanges:
			if !ok {
				runnerChanges = nil
				continue
			}
		}
		sweep, err := s.sweepWatchSchedules(ctx, time.Now().UTC())
		if err != nil {
			s.recordWatchRunnerError("sweep watch schedules", err, nil)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(watchScheduleSleep(sweep.Soonest, time.Now().UTC()))
	}
}

func watchScheduleSleep(soonest, now time.Time) time.Duration {
	wait := watchScheduleMaxSleep
	if !soonest.IsZero() {
		if until := soonest.Sub(now); until < wait {
			wait = until
		}
	}
	if wait < watchScheduleMinSleep {
		wait = watchScheduleMinSleep
	}
	return wait
}

// sweepWatchSchedules fires every runnable schedule watch whose next_fire_at
// is due at now. Ticks missed while no replica was running are coalesced into
// one fire for the due tick, and the schedule resumes from now.
func (s *graphjinService) sweepWatchSchedules(ctx context.Context, now time.Time) (watchScheduleSweep, error) {
	var out watchScheduleSweep
	if _, _, _, _, ok := s.watchDB(); !ok {
		return out, nil
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("watches", watchStoreFields).Where(gql.Neq("schedule_cron", "")))
	if err != nil {
		return out, err
	}
	now = now.UTC()
	noteNext := func(t time.Time) {
		if !t.IsZero() && (out.Soonest.IsZero() || t.Before(out.Soonest)) {
			out.Soonest = t
		}
	}
	var firstErr error
	for _, row := range rows {
		id := stringMapValue(row, "id")
		if id == "" || stringMapValue(row, "schedule_cron") == "" || !watchRowRunnableAt(row, now) {
			continue
		}
		sched, err := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
		if err != nil {
			// The zone database or parser changed under a stored row; stop
			// the watch with a visible error rather than retry forever.
			s.updateWatchRunnerError(ctx, id, fmt.Errorf("gj_watch %w", err))
			continue
		}
		raw := stringMapValue(row, "next_fire_at")
		due, hasDue := parseWatchTime(raw)
		if !hasDue {
			// Rows written before next_fire_at existed start their clock now.
			next := sched.next(now)
			if _, err := s.advanceWatchSchedule(ctx, id, raw, time.Time{}, next); err != nil && firstErr == nil {
				firstErr = err
			}
			noteNext(next)
			continue
		}
		if due.After(now) {
			noteNext(due)
			continue
		}
		if s.queuedBackground() {
			if err := s.liveService().dispatch.enqueue(ctx, scheduleRef(row), time.Time{}); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		fired, next, err := s.fireWatchSchedule(ctx, row, sched, raw, due, now)
		if err != nil {
			s.recordWatchRunnerError("fire watch schedule", err, map[string]any{"watch_id": id})
			if firstErr == nil {
				firstErr = err
			}
		}
		if fired {
			out.Fired++
		}
		noteNext(next)
	}
	return out, firstErr
}

// fireWatchSchedule commits the event with the clock and metric reading.
func (s *graphjinService) fireWatchSchedule(
	ctx context.Context,
	row map[string]any,
	sched watchSchedule,
	raw string,
	due, now time.Time,
) (bool, time.Time, error) {
	def := watchScheduleDefinition(s, row)
	if !watchWorkWithinLease(def.Lifecycle, def.LeaseExpiresAt, now) ||
		!watchWorkWithinLease(def.Lifecycle, def.LeaseExpiresAt, time.Now()) {
		return false, time.Time{}, nil
	}
	if !s.backgroundWorkspaceMember(ctx, def.OwnerID, def.AccountID, def.OwnerRole) {
		return false, time.Time{}, nil
	}
	ownerCtx := s.watchOwnerContext(ctx, def)
	if def.Lifecycle == "ephemeral" {
		end, _ := parseWatchTime(def.LeaseExpiresAt)
		var cancel context.CancelFunc
		ownerCtx, cancel = context.WithDeadline(ownerCtx, end)
		defer cancel()
	}
	proposal, err := s.watchActionProposal(ownerCtx, def.Query, "", def.VariablesJSON, def.EnrichJSON, def.DeliveryJSON, "")
	if err != nil {
		// Same treatment as a subscription watch whose action no longer
		// resolves: park it for review instead of firing an unbound action.
		if pauseErr := s.pauseWatchForReview(ctx, row, watchReviewPending); pauseErr != nil {
			return false, time.Time{}, pauseErr
		}
		return false, time.Time{}, nil
	}
	evidence := mapFromAny(parseJSONValue(jsonMapString(row, "evidence_json")))
	def.ActionHash = proposal.Hash
	def.ActionRequired = proposal.Required
	def.ActionApproved = watchActionApproval(evidence, proposal) == watchReviewApproved
	def.WorkflowSourceHash = proposal.WorkflowSourceHash

	next := sched.next(now)
	var metricEvent map[string]any
	var reading *watchMetricReading
	var reportAccess *routineReportAccess
	if metric, metered := parseWatchMetricJSON(jsonMapString(row, "metric_json")); metered {
		if metric.Objective != nil {
			return s.fireObjective(ctx, ownerCtx, row, def, proposal, metric, sched, due, now, next)
		}
		state, crossings, evalErr := s.evaluateWatchMetricTick(ownerCtx, row, def, metric, sched, due)
		if !watchWorkWithinLease(def.Lifecycle, def.LeaseExpiresAt, time.Now()) {
			return false, time.Time{}, nil
		}
		reading = &watchMetricReading{State: state, Err: evalErr}
		reportAccess = state.reportAccess
		if evalErr != nil || len(crossings) == 0 {
			claimed, err := s.commitWatchCheckpoint(ctx, s.scheduleTickWrite(row, next, reading, time.Time{}))
			if err != nil {
				return false, time.Time{}, err
			}
			if claimed && evalErr != nil && reportAccess != nil {
				eventID, _ := watchScheduleEventID(def.ID, due)
				s.notifyTeamReportIssue(ctx, def.OwnerID, def.AccountID, def.ID, eventID, "The scheduled calculation couldn’t run. Check the routine in Watches.")
			}
			return false, next, nil
		}
		metricEvent = watchMetricEventPayload(metric, state, crossings)
	}
	input, err := s.watchScheduleEventInput(&def, proposal, sched, due, now, metricEvent, reportAccess)
	if err != nil {
		return false, time.Time{}, err
	}
	if !s.watchLeaseCurrent(ctx, &def) {
		return false, time.Time{}, nil
	}
	claimed, inserted, err := s.commitWatchEvent(ctx, s.scheduleTickWrite(row, next, reading, now), input)
	if err != nil {
		return false, time.Time{}, err
	}
	if !claimed && reading != nil {
		// A replica may already have advanced this tick after seeing no breach.
		// Keep a late crossing only while that exact checkpoint is current.
		latest, err := s.internalWatchStoreRow(ctx, def.ID)
		if err != nil {
			return false, time.Time{}, err
		}
		nextDue, _ := parseWatchTime(stringMapValue(latest, "next_fire_at"))
		lastEvent, _ := parseWatchTime(stringMapValue(latest, "last_fired_at"))
		var current watchMetricState
		_ = json.Unmarshal([]byte(jsonMapString(latest, "metric_state_json")), &current)
		if latest != nil && watchRowRunnable(latest) && watchSnapshot(row) == watchSnapshot(latest) &&
			stringMapValue(latest, "account_id") == def.AccountID && stringMapValue(latest, "owner_id") == def.OwnerID &&
			nextDue.Equal(next) && lastEvent.Before(due) && current.LastCheckedAt == reading.State.LastCheckedAt &&
			s.watchLeaseCurrent(ctx, &def) {
			claimed, inserted, err = s.commitWatchEvent(ctx, s.scheduleTickWrite(latest, next, reading, now), input)
			if err != nil {
				return false, time.Time{}, err
			}
		}
	}
	if !claimed {
		return false, next, nil
	}
	if !s.externalScheduler() {
		ctx = context.WithoutCancel(ctx)
	}
	if err := s.publishScheduledWatchEvent(ctx, &def, input, inserted); err != nil {
		return inserted, next, err
	}
	if err := s.bumpWorkRevision(ctx, "watches", def.AccountID, def.OwnerID); err != nil {
		return inserted, next, err
	}
	s.markWatchChanged("watch schedule fired")
	return inserted, next, nil
}

func (s *graphjinService) scheduleTickWrite(row map[string]any, next time.Time, reading *watchMetricReading, fired time.Time) gql.Query {
	update := map[string]any{"next_fire_at": nil, "updated_at": storeNow()}
	if !next.IsZero() {
		update["next_fire_at"] = formatWatchFireTime(next)
	}
	if reading != nil {
		update["metric_state_json"] = mustMarshalString(reading.State)
		update["last_error"] = ""
		if reading.Err != nil {
			update["last_error"] = "metric: " + reading.Err.Error()
		}
	}
	if !fired.IsZero() {
		update["last_fired_at"] = fired.UTC().Format(time.RFC3339Nano)
		update["last_error"] = ""
		update["failure_count"] = 0
	}
	return s.watchRuntimeWriteTarget(row).Require(gql.Eq("next_fire_at", row["next_fire_at"])).
		Update(update)
}

// watchMetricReading is one replica's reading for the due tick.
type watchMetricReading struct {
	State watchMetricState
	Err   error
}

// advanceWatchSchedule initializes a missing clock and can advance an exact
// observed clock. Firing a tick instead goes through scheduleTickWrite.
func (s *graphjinService) advanceWatchSchedule(ctx context.Context, id, raw string, prev, next time.Time) (bool, error) {
	db, dbType, _, _, ok := s.watchDB()
	if !ok {
		return false, nil
	}
	args := []any{watchScheduleSQLTime(dbType, next)}
	args = append(args, id)
	query := scheduleClaims.first
	if !prev.IsZero() || raw != "" {
		// Text dialects compare against the stored text exactly as read;
		// Postgres compares instants.
		var prevArg any = raw
		if dbType == "postgres" || dbType == "" {
			prevArg = prev.UTC()
		}
		query = scheduleClaims.next
		args = append(args, prevArg)
	}
	res, err := s.internalStoreExec(ctx, db, dbType, query, args...)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func watchScheduleSQLTime(dbType string, t time.Time) any {
	if t.IsZero() {
		return nil
	}
	if dbType == "postgres" || dbType == "" {
		return t.UTC()
	}
	return formatWatchFireTime(t)
}

func watchScheduleDefinition(s *graphjinService, row map[string]any) watchRuntimeDefinition {
	return watchRuntimeDefinition{
		ID:                 stringMapValue(row, "id"),
		Name:               stringMapValue(row, "name"),
		Query:              stringMapValue(row, "query"),
		VariablesJSON:      jsonMapString(row, "variables_json"),
		DeliveryJSON:       jsonMapString(row, "delivery_json"),
		EnrichJSON:         jsonMapString(row, "enrich_json"),
		Lifecycle:          watchLifecycle(stringMapValue(row, "lifecycle")),
		LeaseExpiresAt:     stringMapValue(row, "lease_expires_at"),
		PermissionRevision: watchPermissionRevision(row),
		LeaseOwnerID:       stringMapValue(row, "lease_owner_id"),
		AccountID:          stringMapValue(row, "account_id"),
		OwnerID:            stringMapValue(row, "owner_id"),
		OwnerRole:          s.trustedWatchRunnerRole(stringMapValue(row, "owner_role")),
	}
}

func (s *graphjinService) watchScheduleEventInput(
	def *watchRuntimeDefinition,
	proposal watchActionProposal,
	sched watchSchedule,
	due, now time.Time,
	metricEvent map[string]any,
	reportAccess *routineReportAccess,
) (map[string]any, error) {
	eventID, dataHash := watchScheduleEventID(def.ID, due)
	dueText := formatWatchFireTime(due)
	nowText := now.Format(time.RFC3339Nano)
	payload := map[string]any{
		"kind":                "schedule",
		"watch_id":            def.ID,
		"watch_name":          def.Name,
		"cron":                sched.Cron,
		"timezone":            sched.Timezone,
		"scheduled_for":       dueText,
		"scheduled_for_local": due.In(sched.spec.Location).Format(time.RFC3339),
		"fired_at":            nowText,
	}
	for key, value := range metricEvent {
		payload[key] = value
	}
	dataBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	dataJSON, dataTruncated := s.watchSnapshotJSON(string(dataBytes))
	eventEvidence := map[string]any{
		"watch_id":    def.ID,
		"watch_name":  def.Name,
		"observed_at": nowText,
		"schedule": map[string]any{
			"cron":          sched.Cron,
			"timezone":      sched.Timezone,
			"scheduled_for": dueText,
		},
	}
	bindWatchEventLease(def, eventEvidence)
	if reportAccess != nil {
		eventEvidence["team_report"] = reportAccess
	}
	if def.ActionRequired {
		eventEvidence["action_hash"] = def.ActionHash
		eventEvidence["delivery_kind"] = proposal.Kind
		if def.WorkflowSourceHash != "" {
			eventEvidence["workflow_source_hash"] = def.WorkflowSourceHash
		}
	}
	evidenceJSON := mustMarshalString(eventEvidence)
	_, enrichEnabled := parseWatchEnrichmentConfig(def.EnrichJSON)
	deliveryStatus := "pending"
	if def.ActionRequired && !def.ActionApproved {
		deliveryStatus = "approval_required"
	}
	if enrichEnabled {
		deliveryStatus = "enriching"
	}
	return map[string]any{
		"id": eventID, "watch_id": def.ID, "data_hash": dataHash,
		"data_json": nullableJSONString(dataJSON), "data_truncated": dataTruncated,
		"evidence_json":   nullableJSONString(evidenceJSON),
		"delivery_status": deliveryStatus, "delivery_attempts": 0,
		"delivery_json": nullableJSONString(def.DeliveryJSON), "receipt_json": nil,
		"enrichment_json": nil, "seen": false, "snoozed_until": nil,
		"account_id": def.AccountID, "owner_id": def.OwnerID,
		"created_at": nowText, "updated_at": nowText,
	}, nil
}

func (s *graphjinService) publishScheduledWatchEvent(ctx context.Context, def *watchRuntimeDefinition, input map[string]any, inserted bool) error {
	if !inserted {
		return nil
	}
	eventID := stringMapValue(input, "id")
	dataJSON, evidenceJSON := jsonMapString(input, "data_json"), jsonMapString(input, "evidence_json")
	enrichCfg, enrichEnabled := parseWatchEnrichmentConfig(def.EnrichJSON)
	notify := true
	if enrichEnabled {
		var enrichErr error
		notify, enrichErr = s.enrichWatchEvent(ctx, def, eventID, dataJSON, evidenceJSON, enrichCfg)
		if enrichErr != nil {
			s.recordWatchRunnerError("enrich watch schedule event", enrichErr, map[string]any{"watch_id": def.ID, "event_id": eventID})
		}
	}
	if err := s.pruneWatchEvents(ctx, def); err != nil {
		return err
	}
	if notify {
		s.notifyWatchEventsResourceScope(watchEventScope{OwnerID: def.OwnerID, AccountID: def.AccountID, WatchID: def.ID}, true)
	}
	return nil
}

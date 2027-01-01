package serv

import (
	"context"
	"errors"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The console names a watch by its baseline, never by a private title.
func reportWatchID(owner, capture string) string {
	return watchID(owner, "Report "+capture)
}

func reportScheduleVersion(row map[string]any) string {
	if row == nil {
		return "new"
	}
	return documentHash(stringMapValue(row, "id"), stringMapValue(row, "created_at"), watchDocumentReport(row),
		stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"), boolMapValue(row, "enabled"), stringMapValue(row, "status"), stringMapValue(row, "approval"),
		stringMapValue(row, "lifecycle"), stringMapValue(row, "lease_expires_at"), watchPermissionRevision(row))
}

var errScheduleChanged = errors.New("this schedule changed. Reopen the saved report to review it")

// The editor's version covers the schedule. Guard the row used to validate
// it as well, including a replacement watch created under the same ID.
func (s *graphjinService) saveReportSchedule(ctx context.Context, base, values map[string]any, v *documentView) ([]map[string]any, error) {
	write := s.storeQuery("watches", watchStoreFields)
	if base == nil {
		write = write.Insert(values)
	} else {
		write = write.Where(gql.Eq("id", base["id"])).
			Require(gql.Eq("account_id", base["account_id"]), gql.Eq("owner_id", base["owner_id"]),
				gql.Eq("created_at", base["created_at"]), gql.Eq("updated_at", base["updated_at"])).
			Update(values)
	}
	if v != nil {
		// Core excludes archived heads from updates. If archive won after
		// validation, this guard rolls back the watch too. An unchanged
		// schedule can still be paused after losing document access.
		a := v.Access
		touch := s.storeQuery("documents", "id").ByID(gql.Bind(v.Document.ID)).
			Require(gql.Eq("owner_id", a.owner), gql.Eq("account_id", workAccountID(ctx)),
				gql.Eq("scope_key", a.scope), gql.Eq("access_version", a.version), gql.Eq("revision", v.Head)).
			Update(gql.Values{"schedule_version": taskRandomHex()})
		write = gql.ChangeSet(write, touch)
	}
	rows, err := s.internalStoreRows(ctx, write)
	if errors.Is(err, core.ErrMatchCount) {
		return nil, errScheduleChanged
	}
	return rows, err
}

func (s *graphjinService) reportSchedule(ctx context.Context, ref gjagent.DocumentRef, capture string) (map[string]any, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		return nil, errDocumentAccess
	}
	row, err := s.internalWatchStoreRow(ctx, reportWatchID(owner, capture))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return map[string]any{"version": "new"}, nil
	}
	r := watchDocumentReport(row)
	if !matchesThreadOwner(row, owner, workAccountID(ctx)) || r == nil || r.DocumentRef != ref || r.Capture != capture {
		return nil, errScheduleChanged
	}
	state := reportScheduleSummary(row, r)
	state["version"] = reportScheduleVersion(row)
	state["recipients"] = r.Recipients
	return state, nil
}

func reportScheduleSummary(row map[string]any, r *scheduledDocumentReport) map[string]any {
	zone := stringMapValue(row, "schedule_tz")
	now := time.Now()
	runnable := watchRowRunnableAt(row, now)
	summary := map[string]any{
		"revision": r.Revision, "capture": r.Capture, "cron": stringMapValue(row, "schedule_cron"), "timezone": zone,
		"enabled": runnable, "status": stringMapValue(row, "status"),
		"rolling": r.Rolling, "rule": r.Rule, "recipient_count": len(r.Recipients),
	}
	lifecycle, expiry := stringMapValue(row, "lifecycle"), stringMapValue(row, "lease_expires_at")
	if watchLifecycle(lifecycle) == "ephemeral" {
		summary["expires_at"] = expiry
		if !watchWorkWithinLease(lifecycle, expiry, now) {
			summary["status"] = "expired"
		}
	}
	// Use the same zone database as the scheduler. The lead should never
	// infer a UTC offset from the name of a city.
	if next, ok := watchNextEligibleFire(row); ok && runnable {
		if loc, err := time.LoadLocation(zone); err == nil {
			summary["next_run_local"] = next.In(loc).Format("Monday 2006-01-02 15:04")
		}
	}
	return summary
}

// These tools have no write path. The owner confirms through the same
// version-checked watch mutation as the document sheet.
func (t *documentTools) reportScheduleTool(ctx context.Context, req gjagent.DocumentRequest) (gjagent.DocumentReply, error) {
	s := t.s
	var reply gjagent.DocumentReply
	owner, ok := artifactUserID(ctx)
	if !ok || !s.watchesEnabled() || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		return reply, errDocumentAccess
	}
	v, err := s.loadDocument(ctx, t.ns, gjagent.DocumentRef{ID: req.ID})
	if err != nil || v.Access.Role != docOwner {
		return reply, errDocumentAccess
	}
	ref := v.Document.DocumentRef
	if req.Tool == "report_schedules" {
		captures, err := s.internalStoreRows(ctx, s.storeQuery("document_captures", "id created_at").Where(gql.Eq("document_id", req.ID), gql.Eq("revision", ref.Revision)).OrderBy(gql.Desc("created_at"), gql.Desc("id")).Limit(20))
		if err != nil {
			return reply, errDocumentAccess
		}
		rows, err := s.internalStoreAllRows(ctx, s.storeQuery("watches", "id delivery_json schedule_cron schedule_tz enabled approval status next_fire_at lifecycle lease_expires_at").Where(workOwnerScope(ctx, owner)))
		if err != nil {
			return reply, errDocumentAccess
		}
		schedules := []any{}
		for _, row := range rows {
			if r := watchDocumentReport(row); r != nil && r.ID == ref.ID && (r.DocumentRef == ref || r.edits() && v.checkpoint != nil && r.lineage(v) == v.checkpoint.Routine) && stringMapValue(row, "id") == reportWatchID(owner, r.Capture) {
				schedules = append(schedules, reportScheduleSummary(row, r))
			}
		}
		reply.Value = map[string]any{"title": v.Document.Title, "revision": ref.Revision, "recent_saved_reports": captures, "schedules": schedules}
		return reply, nil
	}
	if req.Action != "pause" && !v.allowsRefresh(true) {
		return reply, errDocumentAccess
	}
	if !s.threadsEnabled() || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert) || !s.documentAllowed(ctx, systemActionInsert) {
		return reply, errDocumentAccess
	}
	if row, e := s.internalWatchStoreRow(ctx, reportWatchID(owner, req.Capture)); e == nil && row != nil && matchesThreadOwner(row, owner, workAccountID(ctx)) {
		if r := watchDocumentReport(row); r != nil && r.ID == ref.ID && r.Capture == req.Capture && r.edits() && v.checkpoint != nil && v.checkpoint.Routine == r.lineage(v) {
			v, err = s.loadDocument(ctx, t.ns, r.DocumentRef)
			if err != nil || v.Access.Role != docOwner {
				return reply, errDocumentAccess
			}
			ref = r.DocumentRef
		}
	}
	if _, err = s.openCapture(ctx, v, req.Capture); err != nil {
		return reply, errDocumentAccess
	}
	state, err := s.reportSchedule(ctx, ref, req.Capture)
	if err != nil {
		return reply, err
	}
	plan := &gjagent.ReportSchedulePlan{DocumentRef: ref, Capture: req.Capture, Action: req.Action, Version: stringMapValue(state, "version")}
	if (req.Action == "create") != (plan.Version == "new") {
		return reply, errScheduleChanged
	}
	switch req.Action {
	case "create", "change":
		if req.Timezone == "" {
			return reply, errors.New("ask for the time zone")
		}
		sch, err := parseWatchSchedule(req.Cron, req.Timezone)
		if err != nil {
			return reply, errors.New("use a valid five-field cron schedule and IANA time zone")
		}
		plan.Cron, plan.Timezone = sch.Cron, sch.Timezone
	case "pause", "resume":
		if boolMapValue(state, "enabled") != (req.Action == "pause") {
			return reply, errors.New("the schedule is already in that state")
		}
		if req.Action == "resume" && stringMapValue(state, "status") == "expired" {
			return reply, errors.New("choose a new end time on the saved report to renew the expired schedule")
		}
		plan.Cron, plan.Timezone = stringMapValue(state, "cron"), stringMapValue(state, "timezone")
	default:
		return reply, errDocumentAccess
	}
	reply.Schedule = plan
	reply.Value = map[string]any{"status": "awaiting_owner_confirmation", "action": plan.Action, "cron": plan.Cron, "timezone": plan.Timezone}
	return reply, nil
}

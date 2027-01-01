package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Only references leave the document store. The reviewed capture supplies
// the control inputs and, for a fixed run, the dates.
type scheduledDocumentReport struct {
	gjagent.DocumentRef
	Expected   string            `json:"expected,omitempty"`
	Recipients []string          `json:"recipients,omitempty"`
	Grants     map[string]string `json:"recipient_grants,omitempty"`
	Capture    string            `json:"capture"`
	Rule       *reportRule       `json:"rule,omitempty"`
	Rolling    string            `json:"rolling,omitempty"`
}

func parseScheduledDocumentReport(raw string) (*scheduledDocumentReport, error) {
	var d struct {
		Kind   string                  `json:"kind"`
		Report scheduledDocumentReport `json:"report"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || d.Report.ID == "" || d.Report.Revision < 1 || d.Report.Capture == "" {
		return nil, errors.New("document delivery requires a saved report with id, revision and capture")
	}
	return &d.Report, nil
}

func (cfg watchDeliveryConfig) threadDelivery() bool {
	return cfg.Kind == "agent" || cfg.Kind == "document"
}

func (cfg watchAgentConfig) deliveryKind() string {
	if cfg.Report != nil {
		return "document"
	}
	return "agent"
}

func (s *graphjinService) canScheduleReport(ctx context.Context) bool {
	return s.documentAllowed(ctx, systemActionInsert) && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert) && !isAgentCaller(ctx) && runOriginFrom(ctx).RunAsID == ""
}

func (s *graphjinService) scheduledDocument(ctx context.Context, report scheduledDocumentReport) (documentView, error) {
	if !s.canScheduleReport(ctx) {
		return documentView{}, errDocumentAccess
	}
	v, err := s.loadDocument(ctx, s.reviewNamespace(ctx), report.DocumentRef)
	if err != nil {
		return documentView{}, errDocumentAccess
	}
	if _, err = s.scheduleHead(ctx, report, v); err != nil {
		return documentView{}, err
	}
	return s.openCapture(ctx, v, report.Capture)
}

func (s *graphjinService) scheduleHead(ctx context.Context, report scheduledDocumentReport, v documentView) (documentView, error) {
	if v.Access.Role != docOwner || v.Head != report.Revision && !report.edits() || !v.allowsRefresh(true) {
		return documentView{}, errDocumentAccess
	}
	if report.Rule != nil && !report.Rule.valid(v.Document) {
		return documentView{}, errDocumentAccess
	}
	if report.Rolling != "" {
		if !completedPeriod(report.Rolling) || v.Document.Period == nil {
			return documentView{}, errDocumentAccess
		}
		if report.Rule != nil {
			b, _ := reportBlock(v.Document, report.Rule.Metric)
			if !datedSource(v.Document, b.Source) {
				return documentView{}, errDocumentAccess
			}
		}
	}
	if report.edits() {
		return s.maintenanceHead(ctx, report, v)
	}
	return v, nil
}

type documentReportRunner struct {
	s      *graphjinService
	def    watchRuntimeDefinition
	event  watchDeliveryEvent
	report scheduledDocumentReport
}

// Check the live schedule as well as the event. A queued delivery can
// outlive an edit, pause, or replacement of its original watch.
func (r documentReportRunner) current(ctx context.Context) (map[string]any, bool) {
	owner, ok := artifactUserID(ctx)
	if !ok || owner != r.event.OwnerID || workAccountID(ctx) != r.event.AccountID || r.event.WatchID != r.def.ID {
		return nil, false
	}
	row, err := r.s.internalWatchStoreRow(ctx, r.def.ID)
	evidence := mapFromAny(parseJSONValue(r.event.EvidenceJSON))
	schedule := mapFromAny(evidence["schedule"])
	expiry := stringMapValue(evidence, "lease_expires_at")
	leaseMatches := expiry == "" && watchLifecycle(stringMapValue(row, "lifecycle")) != "ephemeral" ||
		expiry != "" && watchEventLeaseMatches(row, r.event.EvidenceJSON)
	return row, err == nil && row != nil && watchRowRunnable(row) &&
		leaseMatches &&
		matchesThreadOwner(row, r.event.OwnerID, r.event.AccountID) &&
		stringMapValue(row, "schedule_cron") != "" &&
		stringMapValue(row, "schedule_cron") == stringMapValue(schedule, "cron") &&
		stringMapValue(row, "schedule_tz") == stringMapValue(schedule, "timezone") &&
		jsonMapString(row, "delivery_json") == r.event.DeliveryJSON &&
		core.SourceAccessStillCurrent(ctx)
}

func (r documentReportRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	var empty gjagent.Response
	row, ok := r.current(ctx)
	if !ok {
		return empty, errDocumentAccess
	}
	if watchLifecycle(stringMapValue(row, "lifecycle")) == "ephemeral" {
		end, _ := parseWatchTime(stringMapValue(row, "lease_expires_at"))
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end)
		defer cancel()
	}
	v, err := r.s.scheduledDocument(ctx, r.report)
	if err != nil {
		if pauseErr := r.s.pauseWatchForReview(ctx, row, watchReviewPending); pauseErr != nil {
			return empty, pauseErr
		}
		return gjagent.Response{Status: gjagent.StatusBlocked, Answer: "This schedule is paused. Check access and schedule a saved report from the current revision."}, nil
	}
	// A replica can take over after the report committed but before the
	// thread checkpoint. The same event always points to the same capture.
	baseline, id := r.captureIDs()
	if saved, err := r.s.openCapture(ctx, v, id); err == nil {
		return r.updateReceipt(ctx, reportReceipt(r.report.DocumentRef, id), saved), r.deliverCopies(ctx, v)
	} else if !errors.Is(err, errDocumentAccess) {
		return empty, err
	}
	ns := r.s.reviewNamespace(ctx)
	defer r.s.documentRooms.activity(documentRoomKey{workAccountID(ctx), ns, r.report.ID}, "Running scheduled report")()
	template := v
	base := template
	var draft gjagent.WorkDocument
	if r.report.edits() && template.Head != r.report.Revision {
		base, err = r.s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: r.report.ID, Revision: template.Head})
		if err != nil || base.Head != template.Head || base.Access.Role != docOwner || base.Access.version != template.Access.version {
			return empty, errDocumentConflict
		}
	}
	var live documentView
	if r.report.Rolling != "" {
		schedule := mapFromAny(mapFromAny(parseJSONValue(r.event.EvidenceJSON))["schedule"])
		due, e := time.Parse(time.RFC3339Nano, stringMapValue(schedule, "scheduled_for"))
		if e != nil || req.Operating == nil || !due.Equal(req.Operating.AsOf) || req.Operating.Reporting.Zone != stringMapValue(schedule, "timezone") {
			return empty, errDocumentRead
		}
		v, live, err = r.s.rollingReport(ctx, ns, v, req.Operating, r.report.Rolling, baseline)
	} else {
		live, err = r.s.executeDocument(ctx, ns, v.Document, documentCommand{Action: "capture", Period: v.Snapshot.Period, Inputs: v.Snapshot.Inputs}, v.Access.Grant)
	}
	if err != nil {
		return empty, errDocumentRead
	}
	var usage any
	if rule := r.report.Rule; rule != nil {
		if _, ok := r.current(ctx); !ok {
			return empty, errDocumentAccess
		}
		if rule.Investigate {
			access, head, err := r.s.documentAccessFor(ctx, ns, v.Document.ID)
			if err != nil || head != v.Head || access.Role != docOwner || !r.s.checkDocumentEvidence(ctx, live.Document, live.evidence) {
				return empty, errDocumentAccess
			}
		}
		live.Snapshot.Review = rule.check(v, live)
		if rule.Investigate && live.Snapshot.Review.Outcome == "matched" {
			last, e := r.s.matchingCheckpoint(ctx, v, live)
			if e != nil {
				return empty, errDocumentRead
			}
			if r.report.edits() {
				if last.Capture == "" {
					live.Snapshot.Review.NoteStatus = "failed"
					draft, usage = r.draftUpdates(ctx, base, v, live)
				}
			} else if last.Capture != "" && last.Snapshot.Review.Finding != "" {
				live.Snapshot.Review.Finding = last.Snapshot.Review.Finding
				if rule.Live {
					live.Snapshot.Review.Binding = r.s.reportFindingBinding(ctx, v)
				}
			} else {
				usage = r.investigate(ctx, v, live, live.Snapshot.Review, id)
			}
		}
	}
	// The document journal commits the capture and checkpoint in one
	// transaction under the run lease. Only the reference enters the journal.
	receipt, err := gjagent.CheckpointContext(ctx, documentCheckpoint, id, true, func(ctx context.Context) (string, error) {
		if _, ok := r.current(ctx); !ok {
			return "", errDocumentAccess
		}
		live.Snapshot.Checkpoint = dataCheckpoint("schedule", live)
		if r.report.edits() {
			return r.saveUpdates(ctx, ns, v, live, base, draft, id)
		}
		saved, err := r.s.commitReport(ctx, ns, v, live, id)
		return saved.Capture, err
	})
	if err != nil {
		return empty, errDocumentRead
	}
	done := reportReceipt(r.report.DocumentRef, receipt)
	if receipt != id {
		done.Evidence = map[string]any{"document_capture": receipt, "unchanged": true}
		done.Answer = "The scheduled report is unchanged. The previous checkpoint still applies."
		return done, nil
	}
	done.Usage = usage
	if r.report.edits() {
		saved, e := r.s.openCapture(ctx, template, receipt)
		if e != nil {
			return empty, e
		}
		done = r.updateReceipt(ctx, done, saved)
	}
	return done, r.deliverCopies(ctx, template)
}

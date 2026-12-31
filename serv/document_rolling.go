package serv

import (
	"context"
	"database/sql"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The immutable link authorizes one specific pair with differing dates.
// Keep the watch, private decision and source capture out of shared reports.
type reportWindow struct {
	Rolling  string                 `json:"rolling"`
	AsOf     time.Time              `json:"as_of"`
	Zone     string                 `json:"zone"`
	Previous gjagent.DocumentPeriod `json:"previous"`
	Baseline string                 `json:"baseline"`
}

func completedPeriod(name string) bool {
	switch name {
	case "yesterday", "last_business_day", "last_week", "last_month", "last_quarter", "last_year", "last_fiscal_quarter", "last_fiscal_year":
		return true
	}
	return false
}

func rollingPeriods(clock *gjagent.OperatingContext, name string) (previous, current gjagent.DocumentPeriod, err error) {
	if clock == nil || clock.AsOf.IsZero() || !completedPeriod(name) || !validZone(clock.Reporting.Zone) {
		return previous, current, errDocumentRead
	}
	// Re-anchor the same calendar at the start of the completed period.
	// This preserves holidays, week starts, DST and variable month lengths.
	c := *clock
	for _, period := range []*gjagent.DocumentPeriod{&current, &previous} {
		bounds, e := c.Period(name, "reporting")
		if e != nil {
			return previous, current, e
		}
		period.From, period.To = bounds["start_date"], bounds["end_date_exclusive"]
		c.AsOf, e = time.Parse(time.RFC3339, bounds["start"])
		if e != nil || !period.ValidReport() {
			return previous, current, errDocumentRead
		}
	}
	if previous.To > current.From {
		return previous, current, errDocumentRead
	}
	return previous, current, nil
}

func datedSource(d gjagent.WorkDocument, source string) bool {
	for _, def := range d.Definitions {
		if def.ID == source {
			_, bindings, err := def.Inspect()
			return err == nil && bindings.Dated()
		}
	}
	return false
}

// History orders by created_at then id. Some stores round both timestamps
// to the same second. Assign the larger of two opaque IDs to the later
// window so the pair stays in order even there. Retries reuse the same seed.
func rollingCaptureIDs(seed string) (baseline, current string) {
	a, b := documentHash("rolling", seed, 0)[:32], documentHash("rolling", seed, 1)[:32]
	return min(a, b), max(a, b)
}

func (s *graphjinService) rollingReport(ctx context.Context, ns string, template documentView, clock *gjagent.OperatingContext, name, baseline string) (documentView, documentView, error) {
	var empty documentView
	previous, current, err := rollingPeriods(clock, name)
	if err != nil {
		return empty, empty, err
	}
	views, err := s.executeReports(ctx, ns, template.Document, documentCommand{Action: "capture", Period: &current, Inputs: template.Snapshot.Inputs}, template.Access.Grant, &previous)
	if err != nil {
		return empty, empty, err
	}
	before, after := views[0], views[1]
	before.Capture = baseline
	before.Access, after.Access = template.Access, template.Access
	before.maintenance, after.maintenance = template.maintenance, template.maintenance
	before.Snapshot.Checkpoint = dataCheckpoint("baseline", before)
	after.Origin = template.Origin
	// An adjacent run usually captured the baseline already. Recheck both
	// windows in the same transaction so late corrections remain visible.
	// Only inspect the newest point, never search or load the full history.
	last, err := s.latestDocumentCapture(ctx, before)
	if err != nil {
		return empty, empty, err
	}
	if last.Capture != "" {
		if w := last.Snapshot.Window; w != nil && w.Rolling == name && w.Zone == clock.Reporting.Zone {
			data := last.Snapshot
			data.Window = nil
			if data.digest(last.Document) == before.Snapshot.Digest {
				before = last
			}
		}
	}
	before.Head = template.Head
	after.Snapshot.Window = &reportWindow{Rolling: name, Zone: clock.Reporting.Zone, AsOf: clock.AsOf.UTC(), Previous: previous, Baseline: before.Capture}
	after.Snapshot.Digest = after.Snapshot.digest(after.Document)
	return before, after, nil
}

// Keep an actively refreshed report in the recent document list, even if
// its definition was last edited years ago. This conditional update locks
// the expected head for the capture transaction without advancing it.
var touchReport = mustStoreDocument(gql.From(docCols).
	Where(docCols.ID.EqParam("v2"), docCols.AccountID.EqParam("v3"), docCols.OwnerID.EqParam("v4"), docCols.ScopeKey.EqParam("v5"), docCols.Revision.EqParam("v6"), docCols.Archived.EqParam("v7")).
	Update(storeBindings(docCols.UpdatedAt)).Returning("affected_rows"))

// Join the journal checkpoint when present. Commit activity and all new
// captures together, including for manual comparisons outside the journal.
func (s *graphjinService) commitReport(ctx context.Context, ns string, before, after documentView, id string) (documentView, error) {
	ref := after.Document.DocumentRef
	expectedHead := max(ref.Revision, before.expectedHead)
	owner, ok := artifactUserID(ctx)
	if !ok || before.Access.Role != docOwner || before.Document.DocumentRef != ref || !s.documentAllowed(ctx, systemActionInsert) {
		return documentView{}, errDocumentAccess
	}
	after.Access = before.Access
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return documentView{}, errDocumentAccess
	}
	var saved documentView
	write := func(tx *sql.Tx) error {
		ctx := withAccessTx(withStoreTx(ctx, tx), db, tx)
		schema := s.conf().Core.EffectiveArtifactsConfig().Schema
		res, err := storeStatement(kind, schema, touchReport).Exec(ctx, tx, time.Now().UTC(), ref.ID, workAccountID(ctx), owner, s.documentScope(ctx, ns), expectedHead, false)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// MySQL can report no change for two saves within the same
			// timestamp precision. Distinguish this from a stale revision.
			a, head, err := s.documentAccessFor(ctx, ns, ref.ID)
			if err != nil || head != expectedHead || a.Role != docOwner {
				return errDocumentAccess
			}
		}
		if point := after.Snapshot.Checkpoint; point != nil && (point.Source == "chat" || point.Source == "schedule") {
			last, e := s.matchingCheckpoint(ctx, before, after)
			if e != nil {
				return e
			}
			if last.Capture != "" {
				saved = last
				return nil
			}
		}
		if after.Snapshot.Window != nil && before.Snapshot.Mode != "frozen" {
			if _, err := s.storeDocumentCapture(ctx, before, before.Capture); err != nil {
				return err
			}
		}
		saved, err = s.storeDocumentCapture(ctx, after, id)
		return err
	}
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		err := write(tx)
		return saved, err
	}
	_, err := storeWithBusyRetry(ctx, kind, func() (struct{}, error) { return struct{}{}, storeTransaction(ctx, db, kind, write) })
	return saved, err
}

func (s *graphjinService) captureRolling(ctx context.Context, ns string, v documentView, c documentCommand) (documentView, error) {
	var empty documentView
	if v.Access.Role != docOwner || c.Revision != v.Head || isAgentCaller(ctx) || !s.documentAllowed(ctx, systemActionInsert) || !completedPeriod(c.Rolling) || v.Document.Period == nil {
		return empty, errDocumentAccess
	}
	template, err := s.openCapture(ctx, v, c.Capture)
	if err != nil {
		return empty, err
	}
	var req gjagent.Request
	if err := s.ensureOperating(ctx, &req); err != nil {
		return empty, err
	}
	baseline, id := rollingCaptureIDs(taskRandomHex())
	before, after, err := s.rollingReport(ctx, ns, template, req.Operating, c.Rolling, baseline)
	if err != nil {
		return empty, errDocumentRead
	}
	return s.commitReport(ctx, ns, before, after, id)
}

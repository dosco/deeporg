package serv

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The request contains references and the proposed schedule rule only.
// Calendar pairs, figures, edit policy and target contents come from storage.
type documentReplayRequest struct {
	Head     int64      `json:"head"`
	Expected string     `json:"expected"`
	Rule     reportRule `json:"rule"`
	Rolling  string     `json:"rolling,omitempty"`
	Timezone string     `json:"timezone"`
	Baseline string     `json:"baseline,omitempty"`
	Captures []string   `json:"captures"`
	Draft    bool       `json:"draft,omitempty"`
}

type documentReplay struct {
	Head   int64         `json:"head"`
	Mode   string        `json:"mode"`
	Points []replayPoint `json:"points"`
}

type replayPoint struct {
	Capture      string                  `json:"capture"`
	Revision     int64                   `json:"revision"`
	Created      string                  `json:"created_at"`
	Label        string                  `json:"label"`
	Baseline     string                  `json:"baseline,omitempty"`
	BeforePeriod *gjagent.DocumentPeriod `json:"before_period,omitempty"`
	Period       *gjagent.DocumentPeriod `json:"period,omitempty"`
	Change       *documentChange         `json:"change,omitempty"`
	Outcome      string                  `json:"outcome"`
	Action       string                  `json:"action"`
	Reason       string                  `json:"reason,omitempty"`
	Changes      []replayChange          `json:"changes,omitempty"`
	More         int                     `json:"more,omitempty"`
}

type replayChange struct {
	Block  string `json:"block"`
	Title  string `json:"title,omitempty"`
	Kind   string `json:"kind"`
	Cell   string `json:"cell,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Revalidate on each side of a potentially slow draft. No schedule, watch
// event, journal entry, approval, document revision or capture is created.
func (s *graphjinService) replayHead(ctx context.Context, template documentView, r scheduledDocumentReport, req *documentReplayRequest) (documentView, error) {
	if !s.watchesEnabled() || !s.threadsEnabled() || !s.canScheduleReport(ctx) || template.Access.Role != docOwner || !r.edits() {
		return documentView{}, errDocumentAccess
	}
	if req.Head != template.Head {
		return documentView{}, errDocumentConflict
	}
	state, err := s.reportSchedule(ctx, r.DocumentRef, r.Capture)
	if err != nil {
		return documentView{}, errDocumentAccess
	}
	if req.Expected != stringMapValue(state, "version") {
		return documentView{}, errDocumentConflict
	}
	return s.scheduleHead(ctx, r, template)
}

// A former revision can supply rows after edits to prose or local formulas.
// Require the exact query definitions, selected metric binding and filters.
// Never reuse a saved formula result as a calculation under today's layout.
func replayCompatible(template, v documentView, metric string) bool {
	a, ok := reportBlock(template.Document, metric)
	b, found := reportBlock(v.Document, metric)
	return ok && found && b.Kind == "metric" && a.Source == b.Source && a.Field == b.Field &&
		slices.Equal(template.Document.Definitions, v.Document.Definitions) &&
		documentHash(template.Snapshot.Inputs) == documentHash(v.Snapshot.Inputs)
}

func (s *graphjinService) replayDocument(ctx context.Context, ns string, v documentView, c documentCommand) (documentReplay, error) {
	var empty documentReplay
	q := c.Replay
	rt := s.runtime()
	// Bound the full multi-point calculation as well as each individual
	// formula. Single-point note drafts use the agent's own model budget.
	if !q.Draft {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	if c.Revision <= 0 || c.Capture == "" || c.Patch != nil || len(c.Definitions) != 0 || c.Digest != "" ||
		len(q.Captures) < 1 || len(q.Captures) > 8 || q.Draft && len(q.Captures) != 1 ||
		!validZone(q.Timezone) || q.Rolling != "" && q.Baseline != "" {
		return empty, errDocumentAccess
	}
	r := scheduledDocumentReport{DocumentRef: c.DocumentRef, Capture: c.Capture, Rule: &q.Rule, Rolling: q.Rolling}
	head, err := s.replayHead(ctx, v, r, q)
	if err != nil {
		return empty, err
	}
	template, err := s.openCapture(ctx, v, c.Capture)
	if err != nil {
		return empty, err
	}
	ids := slices.Clone(q.Captures)
	baseline := q.Baseline
	if q.Rolling == "" {
		if baseline == "" {
			baseline = c.Capture
		}
		ids = append(ids, baseline)
	}
	// Use the store's stable history order even when the client supplied
	// reverse order or timestamps tie. Exact count rejects foreign ids and duplicates.
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_captures", "id revision created_at").
		Where(gql.Eq("document_id", c.ID), gql.In("id", ids)).
		OrderBy(gql.Asc("created_at"), gql.Asc("id")).Limit(len(ids)))
	if err != nil || len(rows) != len(ids) {
		return empty, errDocumentAccess
	}
	versions := map[int64]documentView{c.Revision: v}
	open := func(row map[string]any) (documentView, error) {
		id, rev := stringMapValue(row, "id"), int64MapValue(row, "revision")
		if rev < 1 || rev > v.Head {
			return documentView{}, errDocumentAccess
		}
		if id == c.Capture {
			return template, nil
		}
		src, ok := versions[rev]
		if !ok {
			var e error
			src, e = s.documentRevision(ctx, c.ID, rev)
			if e != nil {
				return documentView{}, errDocumentAccess
			}
			src.Access = v.Access
			versions[rev] = src
		}
		return s.openCapture(ctx, src, id)
	}
	var fixed documentView
	if baseline != "" {
		if stringMapValue(rows[0], "id") != baseline {
			return empty, errReportInputs
		}
		fixed, err = open(rows[0])
		if err != nil {
			return empty, err
		}
		if !replayCompatible(template, fixed, q.Rule.Metric) || documentHash(fixed.Snapshot.Period) != documentHash(template.Snapshot.Period) {
			return empty, errReportInputs
		}
		rows = rows[1:]
	}
	answer := documentReplay{Head: head.Head, Mode: head.maintenance.Edits}
	runner := documentReportRunner{s: s, report: r}
	last := ""
	for _, row := range rows {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		after, e := open(row)
		if e != nil {
			return empty, e
		}
		info := newHistoryPoint(after, stringMapValue(row, "created_at"))
		point := replayPoint{Capture: info.Point, Revision: info.Revision, Created: info.Created, Label: info.Label, Period: info.Period, Action: "skip", Outcome: "incompatible"}
		before := fixed
		switch {
		case !replayCompatible(template, after, q.Rule.Metric):
			point.Reason = "source_or_filters"
		case q.Rolling == "":
			if documentHash(after.Snapshot.Period) != documentHash(template.Snapshot.Period) {
				point.Reason = "dates"
			}
			// Fixed rules must never inherit a historical rolling exception.
			after.Snapshot.Window = nil
		default:
			w := after.Snapshot.Window
			if w == nil || w.Rolling != q.Rolling || w.Zone != q.Timezone {
				point.Reason = "window"
				break
			}
			before, e = s.openCapture(ctx, after, w.Baseline)
			if e != nil {
				return empty, e
			}
			if before.Snapshot.Period == nil || *before.Snapshot.Period != w.Previous || !comparableReports(before, after) {
				return empty, errReportInputs
			}
		}
		if point.Reason == "" {
			// Apply the proposed rule to the same template for every sample.
			// Past approvals, private findings and hypothetical edits never
			// carry over to the next simulation.
			before.Document, after.Document = template.Document, template.Document
			point.Baseline, point.BeforePeriod = before.Capture, before.Snapshot.Period
			after.Snapshot.Review = q.Rule.check(before, after)
			review := after.Snapshot.Review
			point.Change, point.Outcome = &review.Change, review.Outcome
			// With constant definitions, inputs and rule, both windows' dates
			// and frozen rows determine all results. Ignore generated wording.
			key := ""
			if head.maintenance.Checkpoints == "on_change" && len(rows) > 1 {
				if q.Rolling != "" {
					key = documentHash(before.Snapshot.Period, before.Snapshot.Results, after.Snapshot.Period, after.Snapshot.Results)
				} else {
					// A fixed baseline and dates are common to the whole sample.
					key = documentHash(after.Snapshot.Results)
				}
			}
			if key != "" && key == last {
				point.Action = "reuse"
			} else if review.Outcome == "matched" {
				plan := runner.planUpdates(ctx, head, before, after, q.Draft)
				point.preview(ctx, head, after, plan)
				if point.Action == "skip" && point.Reason != "unchanged" {
					key = ""
				}
			}
			last = key
		}
		answer.Points = append(answer.Points, point)
	}
	fresh, err := s.loadDocument(ctx, ns, c.DocumentRef)
	if err != nil || rt != s.runtime() || fresh.Access.version != v.Access.version || !core.SourceAccessStillCurrent(ctx) {
		return empty, errDocumentAccess
	}
	if _, err = s.replayHead(ctx, fresh, r, q); err != nil {
		return empty, err
	}
	return answer, nil
}

func (p *replayPoint) preview(ctx context.Context, head, after documentView, plan reportUpdatePlan) {
	if plan.status == "failed" {
		p.Reason = plan.reason
		return
	}
	if plan.status == "unchanged" {
		p.Reason = "unchanged"
		return
	}
	var changes []replayChange
	// Always show every selected note and changed input. Bound formula
	// fan-out separately so one large sheet cannot hide the next target.
	for _, b := range plan.notes {
		item := replayChange{Block: b.ID, Title: b.Title, Kind: "note", Before: b.Text}
		for _, n := range plan.draft.Blocks {
			if n.ID == b.ID {
				item.After = n.Text
				break
			}
		}
		changes = append(changes, item)
	}
	const maxFormulas = 32
	var formulas []replayChange
	for _, b := range head.Document.Blocks {
		next, ok := plan.sheets[b.ID]
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		prev := after.Snapshot.Sheets[b.ID]
		if p.Revision != head.Document.Revision || prev.Values == nil {
			// Re-evaluate the current formulas only when the approved layout
			// differs from the one whose results we already verified.
			var err error
			prev, err = b.Sheet.Calculate(after.Snapshot.Results[b.Source].Rows)
			if err != nil {
				p.Reason = "calculation"
				return
			}
		}
		for _, addr := range slices.Sorted(maps.Keys(next.Values)) {
			old, current := prev.Values[addr], next.Values[addr]
			if old == current && prev.Errors[addr] == "" {
				continue
			}
			item := replayChange{Block: b.ID, Title: b.Title, Cell: addr, Kind: "input", After: replayValue(current)}
			if old != nil {
				item.Before = replayValue(old)
			}
			if code := prev.Errors[addr]; code != "" {
				item.Before = code
			}
			if f, ok := b.Sheet.Cells[addr].(string); ok && strings.HasPrefix(f, "=") {
				if len(formulas) == maxFormulas {
					p.More++
					continue
				}
				item.Kind = "formula"
				formulas = append(formulas, item)
			} else {
				changes = append(changes, item)
			}
		}
	}
	p.Changes = append(changes, formulas...)
	p.Action = head.maintenance.Edits
}

func replayValue(v any) string {
	if text, ok := v.(string); ok {
		return text
	}
	return jsonText(v)
}

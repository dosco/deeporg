package serv

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type historyPoint struct {
	Type     string                  `json:"type"`
	Point    string                  `json:"point"`
	Revision int64                   `json:"revision"`
	Created  string                  `json:"created_at"`
	Kind     string                  `json:"kind"`
	Source   string                  `json:"source,omitempty"`
	Label    string                  `json:"label"`
	Blocks   []string                `json:"blocks,omitempty"`
	Period   *gjagent.DocumentPeriod `json:"period,omitempty"`
}

func newHistoryPoint(v documentView, created string) historyPoint {
	p := historyPoint{Type: "revision", Revision: v.Document.Revision, Created: created, Point: fmt.Sprintf("r%d", v.Document.Revision), Kind: "definition", Label: "Saved revision"}
	info := v.checkpoint
	if v.Capture != "" {
		p.Type = "report"
		p.Point, p.Period, p.Kind, p.Label = v.Capture, v.Snapshot.Period, "data", "Saved report"
		info = v.Snapshot.Checkpoint
	}
	if info != nil {
		p.Kind, p.Label, p.Source, p.Blocks = info.Kind, info.Label, info.Source, info.Blocks
	}
	return p
}

// Labels are stored with protected content. Resolve only a small window of
// points and authorize the underlying revision before returning any label.
func (s *graphjinService) documentTimeline(ctx context.Context, ns string, head documentView, before int64, anchor string, prefetchMetrics bool) (map[string]any, error) {
	const size = 5
	if head.Access.Role != docOwner || before > head.Head || before < 0 {
		return nil, errDocumentAccess
	}
	id := head.Document.ID
	out := map[string]any{"head": head.Head}
	points := []historyPoint{}
	versions := map[int64]documentView{head.Document.Revision: head}
	get := func(rev int64) (documentView, error) {
		if v, ok := versions[rev]; ok {
			return v, nil
		}
		if rev < 1 || rev > head.Head {
			return documentView{}, errDocumentAccess
		}
		v, err := s.documentRevision(ctx, id, rev)
		if err != nil {
			return documentView{}, err
		}
		v.Access = head.Access
		versions[rev] = v
		return v, nil
	}
	if anchor == "" {
		n := head.Head
		if before > 0 {
			n = before - 1
		}
		for i := 0; i < size && n > 0; i++ {
			v, err := get(n)
			if err != nil {
				return nil, err
			}
			points = append(points, newHistoryPoint(v, v.Origin.CreatedAt))
			n--
		}
		if n > 0 {
			out["next_revision"] = fmt.Sprintf("r%d", n+1)
		}
	}
	if before == 0 {
		rows, older, _, err := s.documentHistoryLimit(ctx, id, anchor, "", size)
		if err != nil {
			return nil, err
		}
		var newer documentView
		for i, row := range rows {
			v, e := get(int64MapValue(row, "revision"))
			if e != nil {
				return nil, e
			}
			capture, e := s.openCapture(ctx, v, stringMapValue(row, "id"))
			if e != nil {
				return nil, e
			}
			points = append(points, newHistoryPoint(capture, stringMapValue(row, "created_at")))
			// The head pair is already in memory. Supply verified deltas for
			// common "what changed since last time?" turns without a second read.
			if prefetchMetrics && i == 0 {
				newer = capture
			}
			if prefetchMetrics && i == 1 && compatibleHistory(capture, newer) {
				var metrics []documentChange
				for _, b := range newer.Document.Blocks {
					if b.Kind != "metric" {
						continue
					}
					c := historyChange(b, capture.Snapshot, newer.Snapshot)
					if !c.Partial && !c.Errors {
						metrics = append(metrics, c)
					}
					if len(metrics) == 8 {
						break
					}
				}
				if len(metrics) > 0 {
					out["latest_comparison"] = map[string]any{"from": capture.Capture, "to": newer.Capture, "before_period": capture.Snapshot.Period, "after_period": newer.Snapshot.Period, "metrics": metrics}
				}
				newer = documentView{}
			}
		}
		if older {
			out["next_capture"] = stringMapValue(rows[len(rows)-1], "id")
		}
	}
	a, n, e := s.documentAccessFor(ctx, ns, id)
	if e != nil || a.Role != docOwner || n != head.Head {
		return nil, errDocumentConflict
	}
	out["points"] = points
	return out, nil
}

func historyRevision(p string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(p, "r"), 10, 64)
	if err != nil || n < 1 || fmt.Sprintf("r%d", n) != p {
		return 0, errDocumentAccess
	}
	return n, nil
}
func (t *documentTools) historyView(ctx context.Context, id, p string) (documentView, error) {
	var empty documentView
	var rev int64
	var err error
	if strings.HasPrefix(p, "r") {
		rev, err = historyRevision(p)
		if err != nil {
			return empty, err
		}
	} else {
		rows, e := t.s.internalStoreRows(ctx, t.s.storeQuery("document_captures", "revision").Where(gql.Eq("document_id", id), gql.Eq("id", p)).Limit(1))
		if e != nil || len(rows) != 1 {
			return empty, errDocumentAccess
		}
		rev = int64MapValue(rows[0], "revision")
	}
	v, e := t.s.loadDocument(ctx, t.ns, gjagent.DocumentRef{ID: id, Revision: rev})
	if e != nil || v.Access.Role != docOwner {
		return empty, errDocumentAccess
	}
	if strings.HasPrefix(p, "r") {
		return v, nil
	}
	return t.s.openCapture(ctx, v, p)
}

func (t *documentTools) documentHistoryTool(ctx context.Context, req gjagent.DocumentRequest) (gjagent.DocumentReply, error) {
	var empty gjagent.DocumentReply
	if req.ID == "recent" {
		last, e := t.previousDocument(ctx)
		if e != nil {
			return empty, e
		}
		req.ID = last.ID
	}
	head, err := t.s.loadDocument(ctx, t.ns, gjagent.DocumentRef{ID: req.ID})
	if err != nil || head.Access.Role != docOwner {
		return empty, errDocumentAccess
	}
	reply := gjagent.DocumentReply{Ref: &head.Document.DocumentRef}
	if req.Tool == "document_history" {
		var n int64
		anchor := req.Before
		if strings.HasPrefix(anchor, "r") {
			n, err = historyRevision(anchor)
			if err != nil {
				return empty, err
			}
			anchor = ""
		}
		page, err := t.s.documentTimeline(ctx, t.ns, head, n, anchor, true)
		if err != nil {
			return empty, err
		}
		page["id"], page["title"] = req.ID, head.Document.Title
		page["comparison"] = "Use latest_comparison when its from and to match the requested points. For other pairs call compare_document with this id and the two point strings. Each type is newest first."
		reply.Value = page
		return reply, nil
	}
	if req.FromPoint == req.ToPoint || strings.HasPrefix(req.FromPoint, "r") != strings.HasPrefix(req.ToPoint, "r") {
		return empty, errors.New("Choose two distinct revisions or two saved report ids.")
	}
	a, err := t.historyView(ctx, req.ID, req.FromPoint)
	if err != nil {
		return empty, err
	}
	b, err := t.historyView(ctx, req.ID, req.ToPoint)
	if err != nil {
		return empty, err
	}
	diff := map[string]any{"from": req.FromPoint, "to": req.ToPoint, "before_title": a.Document.Title, "after_title": b.Document.Title}
	if a.Capture == "" {
		changes := definitionCheckpoint(a.Document, b.Document, "")
		diff["changed_blocks"], diff["before_period"], diff["after_period"] = changes.Blocks, a.Document.Period, b.Document.Period
		diff["policy_changed"] = documentHash(a.maintenance) != documentHash(b.maintenance)
		diff["sources_changed"] = documentHash(a.Document.Definitions) != documentHash(b.Document.Definitions)
		diff["before"], diff["after"] = revisionOutline(a.Document), revisionOutline(b.Document)
	} else {
		// Different windows are allowed explicitly, never different filters,
		// query bindings, or layout/formula changes passed off as data changes.
		if !compatibleHistory(a, b) {
			return empty, errors.New("These reports have different sources, filters or data blocks. Compare their revisions instead.")
		}
		var changes []documentChange
		for _, block := range b.Document.Blocks {
			if comparableBlock(block) {
				changes = append(changes, historyChange(block, a.Snapshot, b.Snapshot))
			}
		}
		diff["changes"], diff["before_period"], diff["after_period"] = changes, a.Snapshot.Period, b.Snapshot.Period
		diff["before_time"], diff["after_time"] = a.Snapshot.Finished, b.Snapshot.Finished
	}
	reply.Value = diff
	return reply, nil
}

// The lead needs the recorded result key and field even when an author
// omitted the metric title. A generic block id alone cannot identify a count.
func historyChange(block gjagent.DocumentBlock, before, after documentSnapshot) documentChange {
	c := compareBlock(block, before, after)
	if block.Kind == "metric" && block.Title == "" {
		c.Title = after.Results[block.Source].Root + "." + block.Field
	}
	return c
}

func compatibleHistory(a, b documentView) bool {
	return a.Document.ID == b.Document.ID && documentHash(a.Document.Definitions, a.Snapshot.Inputs) == documentHash(b.Document.Definitions, b.Snapshot.Inputs) && comparableLayout(a.Document) == comparableLayout(b.Document)
}
func comparableLayout(d gjagent.WorkDocument) string {
	var data []gjagent.DocumentBlock
	for _, b := range d.Blocks {
		if b.Kind != "markdown" {
			data = append(data, b)
		}
	}
	return documentHash(data)
}
func revisionOutline(d gjagent.WorkDocument) []gjagent.DocumentBlock {
	var out []gjagent.DocumentBlock
	for _, b := range d.Blocks {
		text := []rune(b.Text)
		if len(text) > 320 {
			b.Text = string(text[:320]) + "…"
		}
		out = append(out, gjagent.DocumentBlock{ID: b.ID, Title: b.Title, Kind: b.Kind, Text: b.Text})
	}
	return out
}

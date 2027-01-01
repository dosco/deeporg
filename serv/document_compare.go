package serv

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Comparisons describe the data actually rendered by each block. A row
// replacement is one removal and one addition. There is no implied row key.
type documentChange struct {
	Block     string   `json:"block"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Changed   bool     `json:"changed"`
	Partial   bool     `json:"partial,omitempty"`
	Before    string   `json:"before,omitempty"`
	After     string   `json:"after,omitempty"`
	Delta     string   `json:"delta,omitempty"`
	Percent   string   `json:"percent,omitempty"`
	Added     int      `json:"added,omitempty"`
	Removed   int      `json:"removed,omitempty"`
	CellCount int      `json:"cell_count,omitempty"`
	Cells     []string `json:"cells,omitempty"`
	Errors    bool     `json:"errors,omitempty"`
}

// Do decimal arithmetic before the browser or the model can round the
// operands. Bound both the literal and its exponent before using big.Rat.
func reportNumber(value string) (*big.Rat, int) {
	if len(value) == 0 || len(value) > 128 || !json.Valid([]byte(value)) {
		return nil, 0
	}
	mantissa, exp, scientific := strings.Cut(strings.ToLower(value), "e")
	n := 0
	if scientific {
		var err error
		n, err = strconv.Atoi(exp)
		if err != nil || n < -128 || n > 128 {
			return nil, 0
		}
	}
	_, fraction, _ := strings.Cut(mantissa, ".")
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return nil, 0
	}
	return r, max(0, len(fraction)-n)
}

func reportMetric(result documentResult, field string) string {
	if len(result.Rows) != 1 {
		return ""
	}
	v := string(result.Rows[0][field])
	if len(v) > 256 {
		return ""
	}
	if strings.HasPrefix(v, `"`) {
		var s string
		if json.Unmarshal([]byte(v), &s) == nil {
			if n, _ := reportNumber(s); n != nil {
				return s
			}
		}
	}
	return v
}

func metricChange(c *documentChange, before, after string) {
	c.Before, c.After = before, after
	c.Changed = before != after
	x, a := reportNumber(before)
	y, b := reportNumber(after)
	if x == nil || y == nil {
		c.Errors = true
		return
	}
	c.Changed = x.Cmp(y) != 0
	delta := y.Sub(y, x)
	c.Delta = delta.FloatString(max(a, b))
	if x.Sign() == 0 || c.Partial {
		return
	}
	// Subtract exactly before converting to sheet numbers. Otherwise two
	// large and nearly identical totals could produce a spurious zero.
	base, _ := x.Float64()
	diff, _ := delta.Float64()
	result, err := (gjagent.DocumentSheet{Cells: map[string]any{
		"A1": base, "B1": diff, "C1": "=B1/ABS(A1)*100",
	}}).Calculate(nil)
	if value, ok := result.Values["C1"].(float64); err == nil && ok && (value != 0 || !c.Changed) {
		c.Percent = strconv.FormatFloat(value, 'g', 12, 64)
	}
}

func compareBlock(block gjagent.DocumentBlock, before, after documentSnapshot) documentChange {
	c := documentChange{Block: block.ID, Kind: block.Kind, Title: block.Title}
	if c.Title == "" {
		c.Title = block.ID
	}
	left, right := before.Results[block.Source], after.Results[block.Source]
	c.Partial = left.AtLimit || right.AtLimit
	switch block.Kind {
	case "metric":
		metricChange(&c, reportMetric(left, block.Field), reportMetric(right, block.Field))
	case "table", "chart":
		fields := block.Fields
		if block.Kind == "chart" {
			fields = []string{block.X, block.Y}
		}
		counts := map[string]int{}
		for i, rows := range [][]map[string]json.RawMessage{left.Rows, right.Rows} {
			for _, row := range rows {
				values := make([]json.RawMessage, len(fields))
				for j, key := range fields {
					values[j] = row[key]
				}
				counts[documentHash(values)] += 2*i - 1
			}
		}
		for _, n := range counts {
			c.Added += max(0, n)
			c.Removed += max(0, -n)
		}
		c.Changed = c.Added+c.Removed > 0
	case "spreadsheet":
		a, b := before.Sheets[block.ID], after.Sheets[block.ID]
		c.Errors = len(a.Errors)+len(b.Errors) > 0 || a.Values == nil || b.Values == nil
		keys := map[string]bool{}
		for _, s := range []gjagent.SheetResult{a, b} {
			for key := range s.Values {
				keys[key] = true
			}
			for key := range s.Errors {
				keys[key] = true
			}
		}
		for key := range keys {
			x, xok := a.Values[key]
			y, yok := b.Values[key]
			if xok != yok || jsonText(x) != jsonText(y) || a.Errors[key] != b.Errors[key] {
				c.Cells = append(c.Cells, key)
			}
		}
		slices.Sort(c.Cells)
		c.CellCount = len(c.Cells)
		c.Changed = c.CellCount > 0
		c.Cells = c.Cells[:min(10, c.CellCount)]
	}
	return c
}

func comparableBlock(b gjagent.DocumentBlock) bool {
	switch b.Kind {
	case "metric", "chart", "table", "spreadsheet":
		return true
	}
	return false
}

func (s *graphjinService) compareDocument(ctx context.Context, ns string, v documentView, c documentCommand) (documentView, error) {
	var empty documentView
	if v.Access.Role != docOwner || c.Revision <= 0 || c.Capture == "" {
		return empty, errDocumentAccess
	}
	var before, after documentView
	var err error
	if c.Compare == nil {
		before, err = s.openCapture(ctx, v, c.Capture)
		if err != nil {
			return empty, err
		}
		after, err = s.executeDocument(ctx, ns, v.Document, documentCommand{Action: "compare", Period: before.Snapshot.Period, Inputs: before.Snapshot.Inputs}, v.Access.Grant)
		after.Access, after.Head, after.Origin = v.Access, v.Head, v.Origin
	} else {
		before, after, err = s.reportPair(ctx, ns, v, c.Capture, *c.Compare)
	}
	if err != nil {
		return empty, err
	}
	s.observeDocument(ctx, before, true)
	if c.Compare != nil {
		s.observeDocument(ctx, after, true)
	}
	if v.Document.ID != after.Document.ID {
		return after, nil
	}
	for _, b := range v.Document.Blocks {
		if after.Snapshot.Window != nil && after.Snapshot.Window.Baseline == before.Capture && !datedSource(v.Document, b.Source) {
			continue
		}
		if comparableBlock(b) {
			after.Changes = append(after.Changes, compareBlock(b, before.Snapshot, after.Snapshot))
		}
	}
	return after, nil
}

var errReportInputs = errors.New("Choose reports with the same dates and filters.")

func comparableReports(before, after documentView) bool {
	a, b := before.Snapshot, after.Snapshot
	if before.Document.DocumentRef != after.Document.DocumentRef {
		return false
	}
	if w := b.Window; w != nil && before.Capture != "" && w.Baseline == before.Capture && a.Period != nil && *a.Period == w.Previous {
		// The server pinned both windows during this exact execution.
		a.Period = b.Period
	}
	if len(a.Inputs) == 0 {
		a.Inputs = nil
	}
	if len(b.Inputs) == 0 {
		b.Inputs = nil
	}
	return documentHash(a.Period, a.Inputs) == documentHash(b.Period, b.Inputs)
}

// Only private owner captures may become comparison evidence. Never accept
// the browser's rendered numbers or substitute a new live query on replay.
func (s *graphjinService) reportPair(ctx context.Context, ns string, v documentView, capture string, ref gjagent.DocumentReportRef) (documentView, documentView, error) {
	var empty documentView
	if v.Access.Role != docOwner || capture == "" || ref.ID == "" || ref.Revision <= 0 || ref.Capture == "" || ref.Capture == capture {
		return empty, empty, errDocumentAccess
	}
	before, err := s.openCapture(ctx, v, capture)
	if err != nil {
		return empty, empty, err
	}
	other := v
	if ref.ID != v.Document.ID {
		other, err = s.loadDocument(ctx, ns, ref.DocumentRef)
		if err != nil || other.Access.Role != docOwner {
			return empty, empty, errDocumentAccess
		}
	} else if ref.DocumentRef != v.Document.DocumentRef || ref.BaselineBlock != "" || ref.Block != "" {
		return empty, empty, errDocumentAccess
	}
	after, err := s.openCapture(ctx, other, ref.Capture)
	if err != nil {
		return empty, empty, err
	}
	if ref.ID == v.Document.ID {
		if !comparableReports(before, after) {
			return empty, empty, errReportInputs
		}
	} else {
		// Only explicit metric pairs may cross documents. Never infer units
		// or equivalent definitions from two similar titles.
		a, ok := reportBlock(before.Document, ref.BaselineBlock)
		b, ok2 := reportBlock(after.Document, ref.Block)
		if !ok || !ok2 || a.Kind != "metric" || b.Kind != "metric" {
			return empty, empty, errDocumentAccess
		}
		c := documentChange{Block: a.ID, Kind: a.Kind, Title: before.Document.Title + " · " + a.Title + " → " + after.Document.Title + " · " + b.Title}
		metricChange(&c, reportMetric(before.Snapshot.Results[a.Source], a.Field), reportMetric(after.Snapshot.Results[b.Source], b.Field))
		after.Changes = []documentChange{c}
	}
	return before, after, nil
}

func reportBlock(d gjagent.WorkDocument, id string) (gjagent.DocumentBlock, bool) {
	for _, b := range d.Blocks {
		if b.ID == id && comparableBlock(b) {
			return b, true
		}
	}
	return gjagent.DocumentBlock{}, false
}

func reportEvidence(v documentView, b gjagent.DocumentBlock, change documentChange) map[string]any {
	snap := v.Snapshot
	info := map[string]any{"document": v.Document.Title, "revision": v.Document.Revision, "title": b.Title, "captured": snap.Finished, "period": snap.Period}
	if w := snap.Window; w != nil {
		info["rolling"], info["zone"], info["as_of"] = w.Rolling, w.Zone, w.AsOf
	}
	if b.Source != "" {
		for _, def := range v.Document.Definitions {
			if def.ID == b.Source {
				root, bindings, _ := def.Inspect()
				info["source"] = root.Name
				filters := map[string]any{}
				for k := range bindings {
					if val, ok := snap.Inputs[k]; ok {
						filters[k] = val
					}
				}
				info["filters"] = filters
			}
		}
	}
	switch b.Kind {
	case "metric":
		info["field"] = b.Field
		info["value"] = reportMetric(snap.Results[b.Source], b.Field)
	case "spreadsheet":
		cells := map[string]any{}
		for _, key := range change.Cells {
			cells[key] = snap.Sheets[b.ID].Values[key]
		}
		info["changed_cells"] = cells
		info["partial"] = change.CellCount > len(cells)
	default:
		fields := b.Fields
		if b.Kind == "chart" {
			fields = []string{b.X, b.Y}
		}
		result := snap.Results[b.Source]
		sample := []map[string]json.RawMessage{}
		for _, row := range result.Rows[:min(10, len(result.Rows))] {
			values := map[string]json.RawMessage{}
			for _, key := range fields {
				values[key] = row[key]
			}
			if len(jsonText(values)) > 4096 {
				break
			}
			sample = append(sample, values)
		}
		info["rows"], info["partial"] = sample, result.AtLimit || len(sample) < len(result.Rows)
	}
	return info
}

func (s *graphjinService) attachReportPair(ctx context.Context, req *gjagent.Request, v documentView, p *documentChatRequest, b gjagent.DocumentBlock) error {
	before, after, err := s.reportPair(ctx, req.Namespace, v, p.Capture, *p.Compare)
	if err != nil {
		return errDocumentAccess
	}
	other := b
	cross := before.Document.ID != after.Document.ID
	var change documentChange
	if cross {
		other, _ = reportBlock(after.Document, p.Compare.Block)
		change = after.Changes[0]
	} else {
		if after.Snapshot.Window != nil && after.Snapshot.Window.Baseline == before.Capture && !datedSource(before.Document, b.Source) {
			return errDocumentAccess
		}
		change = compareBlock(b, before.Snapshot, after.Snapshot)
	}
	data := map[string]any{"change": change, "baseline": reportEvidence(before, b, change), "comparison": reportEvidence(after, other, change), "different_documents": cross}
	if len(jsonText(data)) > 48<<10 {
		return errDocumentRead
	}
	req.DocumentSelection = &p.DocumentSelection
	req.Context = map[string]any{"document_selection": data}
	return nil
}

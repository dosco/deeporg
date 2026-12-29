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
	c.Delta = y.Sub(y, x).FloatString(max(a, b))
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
	before, err := s.openCapture(ctx, v, c.Capture)
	if err != nil {
		return empty, err
	}
	var after documentView
	if c.Compare == nil {
		after, err = s.executeDocument(ctx, ns, v.Document, documentCommand{Action: "compare", Period: before.Snapshot.Period, Inputs: before.Snapshot.Inputs}, v.Access.Grant)
		after.Access, after.Head, after.Origin = v.Access, v.Head, v.Origin
	} else {
		if c.Compare.DocumentRef != v.Document.DocumentRef || c.Compare.Capture == "" || c.Compare.Capture == c.Capture {
			return empty, errDocumentAccess
		}
		after, err = s.openCapture(ctx, v, c.Compare.Capture)
	}
	if err != nil {
		return empty, err
	}
	if !sameReportInputs(before.Snapshot, after.Snapshot) {
		return empty, errReportInputs
	}
	for _, b := range v.Document.Blocks {
		if comparableBlock(b) {
			after.Changes = append(after.Changes, compareBlock(b, before.Snapshot, after.Snapshot))
		}
	}
	return after, nil
}

var errReportInputs = errors.New("Choose reports with the same dates and filters.")

func sameReportInputs(a, b documentSnapshot) bool {
	if len(a.Inputs) == 0 {
		a.Inputs = nil
	}
	if len(b.Inputs) == 0 {
		b.Inputs = nil
	}
	return documentHash(a.Period, a.Inputs) == documentHash(b.Period, b.Inputs)
}

package serv

import (
	"maps"
	"math/big"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// The watch stores only coordinates and which verified number to use.
// No prompts, model-supplied addresses, or literal cell values are persisted.
type reportUpdate struct {
	Block string `json:"block"`
	Cell  string `json:"cell,omitempty"`
	Value string `json:"value,omitempty"`
}

func (r scheduledDocumentReport) targets() []reportUpdate {
	if r.Rule == nil {
		return nil
	}
	if r.Rule.Maintain != "" {
		return []reportUpdate{{Block: r.Rule.Maintain}}
	}
	return r.Rule.Updates
}

func (r scheduledDocumentReport) edits() bool {
	return r.Rule != nil && (r.Rule.Maintain != "" || len(r.Rule.Updates) > 0)
}

func (r scheduledDocumentReport) lineage(v documentView) string {
	// Retain existing single-note lineage across upgrades.
	if !r.edits() {
		return ""
	}
	var scope any = r.Rule.Maintain
	if len(r.Rule.Updates) > 0 {
		scope = r.Rule.Updates
	}
	return documentHash("routine", r.DocumentRef, r.Capture, scope, v.Access.version, v.maintenance)
}

func (r scheduledDocumentReport) validTargets(d gjagent.WorkDocument, policy *gjagent.DocumentMaintenance) bool {
	if !r.edits() || !r.Rule.Investigate || r.Rule.Live || len(r.Recipients) != 0 || policy == nil ||
		r.Rule.Maintain != "" && len(r.Rule.Updates) != 0 || len(r.Rule.Updates) > 32 {
		return false
	}
	seen := map[[2]string]bool{}
	added := map[string]int{}
	notes := 0
	for _, u := range r.targets() {
		key := [2]string{u.Block, u.Cell}
		if seen[key] || u.Block == r.Rule.Decision || slices.Contains(policy.Protected, u.Block) {
			return false
		}
		seen[key] = true
		b, _, err := (gjagent.DocumentSelection{DocumentRef: d.DocumentRef, Block: u.Block, Cell: u.Cell}).Resolve(d)
		if err != nil {
			return false
		}
		if u.Cell == "" {
			notes++
			if notes > 8 || b.Kind != "markdown" || u.Value != "" {
				return false
			}
			continue
		}
		if b.Kind != "spreadsheet" || !slices.Contains([]string{"before", "after", "delta", "rate"}, u.Value) {
			return false
		}
		if value, exists := b.Sheet.Cells[u.Cell]; exists {
			if _, ok := value.(float64); !ok {
				return false
			}
		} else {
			added[u.Block]++
			if len(b.Sheet.Cells)+added[u.Block] > 512 {
				return false
			}
		}
	}
	return true
}

// Reconstruct the candidate from precisely the fields the owner authorized.
// Compare the complete stored representation, including order, formats,
// formulas, source bindings and metadata. Never mutate either caller's sheet.
func (r scheduledDocumentReport) withinTargets(base, next gjagent.WorkDocument, evidence *documentChange) bool {
	if !r.edits() || len(base.Blocks) != len(next.Blocks) {
		return false
	}
	base.Revision = next.Revision
	base.Blocks = slices.Clone(base.Blocks)
	cloned := map[string]bool{}
	for _, u := range r.targets() {
		i := slices.IndexFunc(base.Blocks, func(b gjagent.DocumentBlock) bool { return b.ID == u.Block })
		if i < 0 || next.Blocks[i].ID != u.Block {
			return false
		}
		b, n := &base.Blocks[i], next.Blocks[i]
		if u.Cell == "" {
			if b.Kind != "markdown" || strings.TrimSpace(n.Text) == "" {
				return false
			}
			b.Text = n.Text
			continue
		}
		if b.Sheet == nil || n.Sheet == nil {
			return false
		}
		value, exists := n.Sheet.Cells[u.Cell]
		if evidence != nil {
			want, ok := scheduledValue(*evidence, u.Value)
			if !ok || value != want {
				return false
			}
		}
		if !exists {
			if _, previous := b.Sheet.Cells[u.Cell]; previous {
				return false
			}
			continue
		}
		if _, ok := value.(float64); !ok {
			return false
		}
		if !cloned[u.Block] {
			sheet := *b.Sheet
			sheet.Cells = maps.Clone(sheet.Cells)
			b.Sheet = &sheet
			cloned[u.Block] = true
		}
		b.Sheet.Cells[u.Cell] = value
	}
	return documentHash(base) == documentHash(next)
}

// A rate is a sheet fraction. Derive it from the exact decimal delta and
// baseline rather than round-tripping the display percentage.
func scheduledValue(c documentChange, field string) (float64, bool) {
	if c.Errors || c.Partial || c.Delta == "" {
		return 0, false
	}
	var n *big.Rat
	switch field {
	case "before":
		n, _ = reportNumber(c.Before)
	case "after":
		n, _ = reportNumber(c.After)
	case "delta", "rate":
		n, _ = reportNumber(c.Delta)
		if field == "rate" {
			base, _ := reportNumber(c.Before)
			if n == nil || base == nil || base.Sign() == 0 {
				return 0, false
			}
			n.Quo(n, base.Abs(base))
		}
	}
	if n == nil {
		return 0, false
	}
	v, _ := n.Float64()
	return v, v >= -9007199254740991 && v <= 9007199254740991 && (v != 0 || n.Sign() == 0)
}

// Build one sparse edit per sheet. An undefined rate, invalid formula result
// or missing note fails the batch. The report itself can still be retained.
func (r scheduledDocumentReport) cellEdits(c documentChange) ([]gjagent.DocumentSheetEdit, bool) {
	var edits []gjagent.DocumentSheetEdit
	byID := map[string]map[string]any{}
	for _, u := range r.targets() {
		if u.Cell == "" {
			continue
		}
		v, ok := scheduledValue(c, u.Value)
		if !ok {
			return nil, false
		}
		if byID[u.Block] == nil {
			byID[u.Block] = map[string]any{}
			edits = append(edits, gjagent.DocumentSheetEdit{ID: u.Block, Cells: byID[u.Block]})
		}
		byID[u.Block][u.Cell] = v
	}
	return edits, true
}

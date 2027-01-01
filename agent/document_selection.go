package agent

import (
	"errors"
	"reflect"
	"strings"
)

// DocumentReportRef names a frozen result. The caller must still be
// authorized to read the document revision and capture.
type DocumentReportRef struct {
	BaselineBlock string `json:"baseline_block,omitempty"`
	Block         string `json:"block,omitempty"`
	DocumentRef
	Capture string `json:"capture"`
}

// DocumentSelection identifies a saved location. Text offsets are half-open
// Unicode code point indices in the newline-normalized Markdown source. The
// service binds a selection to the active membership and document grant.
type DocumentSelection struct {
	Capture string             `json:"capture,omitempty"`
	Compare *DocumentReportRef `json:"compare,omitempty"`
	DocumentRef
	Period  *DocumentPeriod `json:"period,omitempty"`
	Inputs  map[string]any  `json:"inputs,omitempty"`
	Whole   bool            `json:"whole,omitempty"`
	Block   string          `json:"block,omitempty"`
	Cell    string          `json:"cell,omitempty"`
	Start   int             `json:"start,omitempty"`
	End     int             `json:"end,omitempty"`
	Edit    bool            `json:"edit,omitempty"`
	Binding string          `json:"binding,omitempty"`
}

func (p DocumentSelection) Resolve(d WorkDocument) (DocumentBlock, string, error) {
	if !p.Whole && p.DocumentRef == d.DocumentRef && p.ID != "" && p.Revision > 0 {
		for _, b := range d.Blocks {
			if b.ID != p.Block {
				continue
			}
			switch {
			case p.Cell != "":
				if p.Start == 0 && p.End == 0 && b.Sheet != nil && sheetAddress.MatchString(p.Cell) {
					return b, "", nil
				}
			case p.Start == 0 && p.End == 0:
				return b, "", nil
			case b.Kind == "markdown" && p.Start >= 0 && p.End > p.Start:
				text := []rune(normalizeNote(b.Text))
				if p.End <= len(text) {
					return b, string(text[p.Start:p.End]), nil
				}
			}
		}
	}
	return DocumentBlock{}, "", errors.New("invalid document selection")
}

func normalizeNote(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// Scope enforcement is independent of either author's prompt. A text edit
// may change the selected occurrence only, even if the phrase repeats.
func (p DocumentSelection) scopePatch(b DocumentBlock, patch DocumentPatch) error {
	if !patch.targetsOnly(p.Block) {
		return errors.New("only edit the selected block")
	}
	if p.Cell != "" {
		if len(patch.Sheets) == 1 {
			e := patch.Sheets[0]
			_, cell := e.Cells[p.Cell]
			_, format := e.Formats[p.Cell]
			if (cell || format) && (len(e.Cells) == 0 || cell && len(e.Cells) == 1) && (len(e.Formats) == 0 || format && len(e.Formats) == 1) {
				return nil
			}
		}
		return errors.New("use a sheets edit for only the selected cell and its format")
	}
	if p.End == 0 {
		return nil
	}
	if len(patch.Put) == 1 {
		next := patch.Put[0]
		if b.Title == next.Title && next.Kind == b.Kind {
			prefix, suffix := noteByteIndex(b.Text, p.Start), noteByteIndex(b.Text, p.End)
			patch.Put[0].Text = b.Text[:prefix] + next.Text + b.Text[suffix:]
			return nil
		}
	}
	return errors.New("put the selected Markdown block with its original id and title and just the replacement text")
}

func noteByteIndex(s string, n int) int {
	for i, r := range s {
		if r == '\n' && i > 0 && s[i-1] == '\r' {
			continue
		}
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

// ApplySectionDraft checks a completed (possibly journaled) one-block draft
// against the original selection. Reconstruct the allowed change from the
// saved block so a replay cannot widen a highlight or change a sibling cell.
func (p DocumentSelection) ApplySectionDraft(d, draft WorkDocument) (WorkDocument, error) {
	b, _, err := p.Resolve(d)
	invalid := errors.New("invalid section draft")
	if err != nil || !p.Edit || draft.ID != d.ID || draft.Revision != d.Revision+1 ||
		len(draft.Blocks) != 1 || len(draft.Definitions) != 0 || draft.Period != nil || b.Source != "" {
		return WorkDocument{}, invalid
	}
	next := draft.Blocks[0]
	switch {
	case b.Kind == "markdown":
		if p.End != 0 {
			prefix, suffix := b.Text[:noteByteIndex(b.Text, p.Start)], b.Text[noteByteIndex(b.Text, p.End):]
			if len(next.Text) < len(prefix)+len(suffix) || !strings.HasPrefix(next.Text, prefix) || !strings.HasSuffix(next.Text, suffix) {
				return WorkDocument{}, invalid
			}
		} else {
			b.Title = next.Title
		}
		b.Text = next.Text
	case b.Records != nil:
		// Restrict the writer to existing cells. The table's people and
		// files are references, and require the ordinary picker controls.
		rows, ok := mergeRecords(b.Records, next.Records, b.Records)
		if !ok {
			return WorkDocument{}, invalid
		}
		for i, row := range b.Records.Rows {
			for _, col := range b.Records.Columns {
				if col.Type != "person" && col.Type != "files" {
					continue
				}
				before, had := row.Cells[col.ID]
				after, has := rows.Rows[i].Cells[col.ID]
				if had != has || !reflect.DeepEqual(before, after) {
					return WorkDocument{}, invalid
				}
			}
		}
		b.Title, b.Records = next.Title, rows
	case b.Sheet != nil && next.Sheet != nil && len(next.Sheet.Ranges) == 0:
		if p.Cell != "" {
			format := next.Sheet.Formats[p.Cell]
			if format == "" {
				format = "general"
			}
			b.Sheet = b.Sheet.edited(DocumentSheetEdit{
				Cells:   map[string]any{p.Cell: next.Sheet.Cells[p.Cell]},
				Formats: map[string]string{p.Cell: format},
			})
		} else {
			b.Title, b.Sheet = next.Title, next.Sheet
		}
	default:
		return WorkDocument{}, invalid
	}
	if b.Sheet != nil && len(b.Sheet.Formats) == 0 && len(next.Sheet.Formats) == 0 {
		b.Sheet.Formats = next.Sheet.Formats
	}
	if !reflect.DeepEqual(b, next) {
		return WorkDocument{}, invalid
	}
	return d.Apply(DocumentPatch{Put: []DocumentBlock{b}}, nil)
}

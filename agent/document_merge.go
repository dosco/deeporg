package agent

import (
	"errors"
	"maps"
	"reflect"
	"slices"
)

// RebaseDocument reapplies the delta of a validated revision on a newer
// revision. Notes and sheets can merge disjoint text spans and cells.
// A source and its consumers share a dependency boundary. Only one side
// may change the block order or membership. Always validate the merged graph.
func RebaseDocument(base, draft, head WorkDocument) (WorkDocument, error) {
	conflict := errors.New("document edits overlap")
	var empty WorkDocument
	if base.ID == "" || head.ID != base.ID || draft.ID != base.ID || draft.Revision != base.Revision+1 || head.Revision <= base.Revision {
		return empty, conflict
	}
	index := func(d WorkDocument) (map[string]DocumentBlock, []string) {
		blocks := map[string]DocumentBlock{}
		var ids []string
		for _, b := range d.Blocks {
			blocks[b.ID] = b
			ids = append(ids, b.ID)
		}
		return blocks, ids
	}
	old, order := index(base)
	want, next := index(draft)
	current, latest := index(head)
	var p DocumentPatch
	if draft.Title != base.Title {
		if head.Title != base.Title {
			return empty, conflict
		}
		p.Title = draft.Title
	}
	if !reflect.DeepEqual(draft.Period, base.Period) {
		if !reflect.DeepEqual(head.Period, base.Period) {
			return empty, conflict
		}
		p.Period = draft.Period
	}
	if !slices.Equal(order, next) {
		if !slices.Equal(order, latest) {
			return empty, conflict
		}
		p.Order = next
	}
	var touched []DocumentBlock
	mergedIDs := map[string]bool{}
	for _, b := range base.Blocks {
		if _, ok := want[b.ID]; !ok {
			p.Remove = append(p.Remove, b.ID)
			touched = append(touched, b)
		}
	}
	for _, b := range draft.Blocks {
		if before := old[b.ID]; !reflect.DeepEqual(before, b) {
			after := b
			if !reflect.DeepEqual(before, current[b.ID]) {
				var ok bool
				after, ok = mergeDocumentBlock(before, b, current[b.ID])
				if !ok {
					return empty, conflict
				}
				mergedIDs[b.ID] = true
			}
			p.Put = append(p.Put, after)
			if before.ID != "" {
				touched = append(touched, before)
			}
			touched = append(touched, b)
		}
	}
	// Check both graphs. A new consumer, a removed control or a rebind
	// can invalidate a draft even if its own target hasn't changed.
	for _, d := range []WorkDocument{base, draft, head} {
		for _, b := range documentDependencies(d, touched) {
			if !mergedIDs[b.ID] && !reflect.DeepEqual(old[b.ID], current[b.ID]) {
				return empty, conflict
			}
			if b.Source != "" && !reflect.DeepEqual(base.Period, head.Period) {
				return empty, conflict
			}
		}
	}
	if !reflect.DeepEqual(draft.Period, base.Period) {
		for _, set := range [][]DocumentBlock{base.Blocks, head.Blocks} {
			for _, b := range set {
				if b.Source != "" && !reflect.DeepEqual(old[b.ID], current[b.ID]) {
					return empty, conflict
				}
			}
		}
	}
	merged, err := head.Apply(p, draft.Definitions)
	if err != nil {
		return empty, conflict
	}
	return merged, nil
}

// One typing burst is one replacement. Use code points so neither end can
// split a surrogate pair. Multiple changes in a single burst conservatively
// claim the span between them. The earlier commit wins insertion order.
type noteSpan struct {
	start, end int
	insert     []rune
}

func changedSpan(original, next []rune) noteSpan {
	i, a, b := 0, len(original), len(next)
	for i < a && i < b && original[i] == next[i] {
		i++
	}
	for a > i && b > i && original[a-1] == next[b-1] {
		a--
		b--
	}
	return noteSpan{i, a, next[i:b]}
}

func mergeNote(base, draft, committed string) (string, bool) {
	if base == draft {
		return committed, true
	}
	if base == committed {
		return draft, true
	}
	if draft == committed {
		return "", false
	}
	original, head := []rune(base), []rune(committed)
	local, peer := changedSpan(original, []rune(draft)), changedSpan(original, head)
	if peer.end <= local.start {
		delta := len(head) - len(original)
		local.start += delta
		local.end += delta
	} else if local.end > peer.start {
		return "", false
	}
	return string(head[:local.start]) + string(local.insert) + string(head[local.end:]), true
}

// The title and the body are independent. A format and the value at its
// address belong together. Never combine a rebind with a simultaneous edit.
func mergeDocumentBlock(base, draft, head DocumentBlock) (DocumentBlock, bool) {
	var empty DocumentBlock
	if base.ID == "" || head.ID == "" || draft.Kind != base.Kind || head.Kind != base.Kind {
		return empty, false
	}
	out := head
	if draft.Title != base.Title {
		if head.Title != base.Title {
			return empty, false
		}
		out.Title = draft.Title
	}
	base.Title, draft.Title, head.Title = "", "", ""
	switch base.Kind {
	case "markdown":
		text, ok := mergeNote(base.Text, draft.Text, head.Text)
		if !ok {
			return empty, false
		}
		out.Text = text
		base.Text, draft.Text, head.Text = "", "", ""
	case "records":
		table, ok := mergeRecords(base.Records, draft.Records, head.Records)
		if !ok {
			return empty, false
		}
		out.Records = table
		base.Records, draft.Records, head.Records = nil, nil, nil
	case "spreadsheet":
		a, b, c := base.Sheet, draft.Sheet, head.Sheet
		if a == nil || b == nil || c == nil || !maps.Equal(a.Ranges, b.Ranges) || !maps.Equal(a.Ranges, c.Ranges) {
			return empty, false
		}
		edit := DocumentSheetEdit{Cells: map[string]any{}, Formats: map[string]string{}}
		for key := range a.Cells {
			if _, ok := b.Cells[key]; !ok {
				edit.Cells[key] = nil
			}
		}
		for key, v := range b.Cells {
			if !reflect.DeepEqual(a.Cells[key], v) {
				edit.Cells[key] = v
			}
		}
		for key := range a.Formats {
			if _, ok := b.Formats[key]; !ok {
				edit.Formats[key] = "general"
			}
		}
		for key, v := range b.Formats {
			if a.Formats[key] != v {
				edit.Formats[key] = v
			}
		}
		changed := func(k string) bool { return !reflect.DeepEqual(a.Cells[k], c.Cells[k]) || a.Formats[k] != c.Formats[k] }
		for k := range edit.Cells {
			if changed(k) {
				return empty, false
			}
		}
		for k := range edit.Formats {
			if changed(k) {
				return empty, false
			}
		}
		out.Sheet = c.edited(edit)
		base.Sheet, draft.Sheet, head.Sheet = nil, nil, nil
	default:
		return empty, false
	}
	return out, reflect.DeepEqual(base, draft) && reflect.DeepEqual(base, head)
}

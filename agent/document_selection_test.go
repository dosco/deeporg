package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Selection edits deliberately omit the target name from the instruction.
// The same words and spreadsheet coordinates occur in other locations.
func conversationCases() []documentCase {
	forms := formCases()
	base := forms[4].goal.Document
	type cells = map[string]any
	type formats = map[string]string
	note := DocumentBlock{ID: "morning", Title: "Morning handoff", Kind: "markdown", Text: "📦 Hold orders.\nVerify labels. Hold orders.\nSign off."}
	second := note
	second.ID, second.Title = "evening", "Evening handoff"
	plan := DocumentBlock{ID: "shift", Title: "Shift plan", Kind: "spreadsheet", Sheet: &DocumentSheet{Cells: cells{"A1": "Hours", "B1": 8.0, "A2": "Staff", "B2": 6.0, "A3": "Capacity", "B3": "=B1*B2", "A4": "Reserve", "B4": "=B3*0.1"}, Formats: formats{"B4": "number"}}}
	backup := plan
	backup.ID, backup.Title = "backup", "Backup plan"
	base.Blocks = append(base.Blocks, note, plan, second, backup)
	chart, table, queue, route := base.Blocks[8], base.Blocks[9], base.Blocks[10], base.Blocks[11]
	create := func(name, title, task string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "conversation", goal: DocumentGoal{Instruction: task, Available: base.Definitions, FormTargets: forms[4].goal.FormTargets}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	edit := func(name, task string, patch DocumentPatch) documentCase {
		return documentCase{name: name, group: "conversation", goal: DocumentGoal{Instruction: task, Document: base, FormTargets: forms[4].goal.FormTargets}, want: patch}
	}
	focus := func(c documentCase, id, cell string, start, end int) documentCase {
		c.goal.Selected = id
		c.goal.Selection = &DocumentSelection{DocumentRef: base.DocumentRef, Block: id, Cell: cell, Start: start, End: end, Edit: true}
		return c
	}
	text := func(name string, b DocumentBlock, old, replacement, task string) documentCase {
		i := strings.LastIndex(b.Text, old)
		start := utf8.RuneCountInString(b.Text[:i])
		b.Text = b.Text[:i] + replacement + b.Text[i+len(old):]
		return focus(edit(name, task, DocumentPatch{Put: []DocumentBlock{b}}), b.ID, "", start, start+utf8.RuneCountInString(old))
	}
	cell := func(name, id, key, task string, v any, f formats) documentCase {
		return focus(edit(name, task, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: id, Cells: cells{key: v}, Formats: f}}}), id, key, 0, 0)
	}
	const grid = `a spreadsheet "Shift plan" with A1 Hours, B1 8, A2 Staff, B2 6, A3 Capacity, B3 =B1*B2, A4 Reserve, B4 =B3*0.1 and only B4 formatted as number`
	const views = `a line chart "Daily sales" showing sales amount by day followed by a "Daily sales details" table with day then sales amount using the same read`
	const stream = `a live automatically updating table "Open queue" with order id, status, priority in that order scrolling 25 rows at a time`
	const action = `a "Route order" form updating orders by id with integer id labelled Order, status dropdown labelled State (open, held, closed starting at held) and optional text labelled Notes. Button Route.`
	const handoff = `a Markdown note titled "Morning handoff" saying exactly "`
	prose := handoff + note.Text + `"`
	bar := chart
	bar.Mark = "bar"
	reversed := table
	reversed.Fields = []string{"sum_amount", "day"}
	paused := queue
	paused.PageSize, paused.Subscribe = 50, false
	return []documentCase{
		create("chat-create-review", "Shift review", `Create "Shift review" in this order. Start with `+prose+", then "+grid+", then "+views+".", note, plan, chart, table),
		create("chat-create-operations", "Order routing", `Create "Order routing" with four blocks in order. First `+grid+", then "+stream+", then "+prose+", finally "+action, plan, queue, note, route),
		create("chat-create-console", "Dispatch console", `Create "Dispatch console" in order with `+views+", then "+grid+", then "+stream+", ending with "+action, chart, table, plan, queue, route),
		text("chat-repeated", note, "Hold orders.", "Call dispatch.", `Replace this occurrence with "Call dispatch."`),
		text("chat-multiline", second, "Verify labels. Hold orders.\nSign off.", "Check seals.\nNotify the dock.", "Replace the selection with two lines. First line exactly \"Check seals.\" and second line exactly \"Notify the dock.\""),
		text("chat-unicode", note, "📦", "🚚", `Swap this symbol for 🚚 without adding spaces.`),
		cell("chat-cell-formula", "backup", "B4", `Make this 25% of capacity using =B3*0.25. Keep the existing format.`, "=B3*0.25", nil),
		cell("chat-cell-format", "shift", "B3", `Use =(B1-1)*B2 to allow for a break and format the result as an integer.`, "=(B1-1)*B2", formats{"B3": "integer"}),
		cell("chat-cell-input", "backup", "B2", "Change this assumption to 11 and keep every formula untouched.", 11.0, nil),
		focus(edit("chat-block-form", forms[4].goal.Instruction, forms[4].want), "route", "", 0, 0),
		focus(edit("chat-block-subscription", "Stop automatic updates here and change scrolling to 50 rows at a time. Preserve all columns.", DocumentPatch{Put: []DocumentBlock{paused}}), "queue", "", 0, 0),
		edit("chat-paired-assumptions", "Change staff in Shift plan to 12 and hours in Backup plan to 7. Keep every other value and formula.", DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "shift", Cells: cells{"B2": 12.0}}, {ID: "backup", Cells: cells{"B1": 7.0}}}}),
		edit("chat-paired-views", "Switch Daily sales to bars. Put sales amount first in Daily sales details and stop automatic updates on Open queue while doubling the page size. Preserve all labels.", DocumentPatch{Put: []DocumentBlock{bar, reversed, paused}}),
		edit("chat-forms-and-chart", "Add Priority (integer 1 to 5 starting at 3) then Rush (checkbox initially off) before Notes in Route order. Switch Daily sales to bars. Leave the rest as is.", DocumentPatch{Put: []DocumentBlock{forms[4].want.Put[0], bar}}),
		edit("chat-retire", "Remove Backup plan and Evening handoff. Rename Shift plan to Staffing and the document to Day shift. Preserve the rest.", DocumentPatch{Title: "Day shift", Remove: []string{"backup", "evening"}, Rename: map[string]string{"shift": "Staffing"}}),
		edit("chat-budget", "In Backup plan set B1 to 9 and B4 to =B3*0.2. Rename Morning handoff to Start here. Keep all formatting.", DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "backup", Cells: cells{"B1": 9.0, "B4": "=B3*0.2"}}}, Rename: map[string]string{"morning": "Start here"}}),
	}
}

func TestDocumentSelectionScope(t *testing.T) {
	for _, c := range conversationCases() {
		p := c.goal.Selection
		if p == nil {
			continue
		}
		b, _, err := p.Resolve(c.goal.Document)
		if err != nil || p.End == 0 && p.scopePatch(b, c.want) != nil {
			t.Fatal(c.name, err)
		}
		bad := *p
		bad.Revision++
		if _, _, err = bad.Resolve(c.goal.Document); err == nil {
			t.Fatal("wrong revision")
		}
		if p.End != 0 {
			part := b
			part.Text = "Inserted."
			patch := DocumentPatch{Put: []DocumentBlock{part}}
			chars := []rune(b.Text)
			if err := p.scopePatch(b, patch); err != nil || patch.Put[0].Text != string(chars[:p.Start])+"Inserted."+string(chars[p.End:]) {
				t.Fatal("outside text selection")
			}
			patch.Put[0].Title = "other"
			if p.scopePatch(b, patch) == nil {
				t.Fatal("changed title")
			}
		}
		if p.Cell != "" {
			if p.scopePatch(b, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: b.ID, Cells: map[string]any{p.Cell: 4.0, "C1": 1.0}}}}) == nil {
				t.Fatal("outside cell")
			}
		}
	}
}

func TestDocumentSelectionFormulaDependencies(t *testing.T) {
	sheet := DocumentSheet{Cells: map[string]any{"A1": 2.0, "A2": 3.0, "A3": 4.0, "A4": `=SUM($A$1:A3)+LEN("Z9")`, "Z9": "table stakes"}}
	r, err := sheet.CalculateWithReferences(nil, "A4")
	if err != nil || strings.Join(r.References, ",") != "A1,A2,A3" || r.Values["A4"] != 11.0 {
		t.Fatal(r, err)
	}
	normal, err := sheet.Calculate(nil)
	if err != nil || len(normal.References) != 0 || normal.Values["A4"] != 11.0 {
		t.Fatal(normal, err)
	}
}

func TestDocumentSelectionRecordDraft(t *testing.T) {
	before := recordBlock("Fix", "New")
	before.Records.Columns = append(before.Records.Columns, RecordColumn{ID: "owner", Name: "Owner", Type: "person"})
	base := WorkDocument{DocumentRef: DocumentRef{ID: "doc", Revision: 1}, Title: "Desk", Blocks: []DocumentBlock{before}}
	p := DocumentSelection{DocumentRef: base.DocumentRef, Block: before.ID, Edit: true}
	changed := recordBlock("Fix", "Done")
	changed.Records.Columns = before.Records.Columns
	draft, err := base.Apply(DocumentPatch{Put: []DocumentBlock{changed}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	after, err := p.ApplySectionDraft(base, draft)
	if err != nil || after.Blocks[0].Records.Rows[0].Cells["state"].Tags[0] != "Done" {
		t.Fatal("ordinary cell", err)
	}
	table := draft.Blocks[0].Records
	table.Rows[0].Cells["owner"] = RecordCell{Member: "711", Text: "User"}
	if _, err = p.ApplySectionDraft(base, draft); err == nil {
		t.Fatal("changed a person reference")
	}
	delete(table.Rows[0].Cells, "owner")
	table.Views = table.Views[:1]
	if _, err = p.ApplySectionDraft(base, draft); err == nil {
		t.Fatal("removed a view")
	}
}

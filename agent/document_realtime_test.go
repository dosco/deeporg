package agent

import (
	"slices"
	"testing"
)

func realtimeCases() []documentCase {
	forms := formCases()
	dispatch := forms[2]
	queue, route := dispatch.want.Put[0], dispatch.want.Put[1]
	sales := salesDocFixture()
	chart, table := sales.Blocks[8], sales.Blocks[9]
	type cells = map[string]any
	plan := DocumentBlock{ID: "capacity", Kind: "spreadsheet", Title: "Capacity", Sheet: &DocumentSheet{Cells: cells{"A1": "Staff", "B1": 6.0, "A2": "Hours", "B2": 8.0, "A3": "Total", "B3": "=B1*B2"}}}
	note := func(text string) DocumentBlock {
		return DocumentBlock{ID: "handoff", Kind: "markdown", Title: "Dispatch brief", Text: text}
	}
	const original = "Check rush orders. Call the carrier. Log delays."
	const peerSuffix = " Confirm receipt."
	brief := note(original)
	qa := DocumentBlock{ID: "quality", Kind: "markdown", Title: "Quality", Text: "Inspect labels. Count cartons."}
	create := func(name, title, goal string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "realtime", goal: DocumentGoal{Available: slices.Concat(sales.Definitions, dispatch.goal.Available), FormTargets: dispatch.goal.FormTargets, Instruction: goal}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	base := forms[4].goal.Document
	base.Blocks = append(base.Blocks, brief, plan, qa)
	// Each edit races a peer typing in the same paragraph or changing a
	// different input to the same formula. A second trial forces a collision.
	edit := func(name, goal string, p DocumentPatch) documentCase {
		peer := DocumentPatch{Put: []DocumentBlock{note(original + peerSuffix)}, Sheets: []DocumentSheetEdit{{ID: "capacity", Cells: cells{"B2": 7.0}}}}
		merged := p
		merged.Put = slices.Clone(p.Put)
		for i, b := range merged.Put {
			if b.ID == brief.ID {
				merged.Put[i].Text += peerSuffix
			}
		}
		return documentCase{name: name, group: "realtime", goal: DocumentGoal{Document: base, FormTargets: dispatch.goal.FormTargets, Instruction: goal}, want: p, peer: &peer, concurrent: &merged}
	}
	const paragraph = `a Markdown note titled "Dispatch brief" saying exactly "Check rush orders. Call the carrier. Log delays."`
	const grid = `a spreadsheet titled "Capacity" with A1 Staff, B1 6, A2 Hours, B2 8, A3 Total and B3 =B1*B2, with no formatting`
	const orders = `an automatically updating table titled "Open queue" showing order id, status, priority in that order and scrolling 25 rows at a time`
	const action = `a "Route order" form updating orders by id, with integer id labelled Order, status dropdown labelled State (open, held, closed starting at held) and optional text labelled Notes. Button Route.`
	const check = `a Markdown note titled "Quality" saying exactly "Inspect labels. Count cartons."`
	selected := edit("live-selected", `Replace only "Call the carrier." with "Call dispatch at noon." Keep the rest of this note exactly as written.`, DocumentPatch{Put: []DocumentBlock{note("Check rush orders. Call dispatch at noon. Log delays.")}})
	selected.goal.Selected = brief.ID
	staffing := func(n float64) []DocumentSheetEdit { return []DocumentSheetEdit{{ID: plan.ID, Cells: cells{"B1": n}}} }
	quality := qa
	quality.Text = "Inspect seals. Count cartons."
	bar := chart
	bar.Mark = "bar"
	return []documentCase{
		create("live-desk", "Dispatch desk", `Create "Dispatch desk" with four blocks in order. First `+paragraph+", then "+grid+", then "+orders+", then "+action, brief, plan, queue, route),
		create("live-coverage", "Coverage review", `Create "Coverage review" with five blocks in order. Start with `+grid+", then "+paragraph+`, then a line chart "Daily sales" of sales amount by day, then a table "Daily sales details" showing day and sales amount in order from the same read. End with `+check+".", plan, brief, chart, table, qa),
		create("live-checks", "Dispatch checks", `Create "Dispatch checks" in this order. First `+check+", next "+orders+", then "+paragraph+", last "+action, qa, queue, brief, route),
		create("live-review", "Evening review", `Create "Evening review" with exactly these four blocks. Start with `+paragraph+`, then a bar chart titled "Daily sales" of sales amount by day, then `+grid+", finally "+check+".", brief, bar, plan, qa),
		selected,
		edit("live-shift", `In Dispatch brief replace "rush" with "international". Set Capacity B1 to 9. Keep everything else exactly as it is.`, DocumentPatch{Put: []DocumentBlock{note("Check international orders. Call the carrier. Log delays.")}, Sheets: staffing(9)}),
		edit("live-checklist", `In Dispatch brief change only "Check rush orders." to "Check held orders first." In Quality replace "labels" with "seals". Leave every other word and block untouched.`, DocumentPatch{Put: []DocumentBlock{note("Check held orders first. Call the carrier. Log delays."), quality}}),
		edit("live-staffing", `Set Capacity B1 to 12, add A4 Reserve and B4 =B3*0.1, format B4 as number. Retitle Quality to "Packing control". Leave all other content intact.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: plan.ID, Cells: cells{"B1": 12.0, "A4": "Reserve", "B4": "=B3*0.1"}, Formats: map[string]string{"B4": "number"}}}, Rename: map[string]string{"quality": "Packing control"}}),
		edit("live-chart", `In Dispatch brief replace only "Call the carrier." with "Notify the dock." Switch Daily sales from a line to bars and rename Daily sales details to "Sales ledger". Preserve all other content.`, DocumentPatch{Put: []DocumentBlock{note("Check rush orders. Notify the dock. Log delays."), bar}, Rename: map[string]string{"salesTable": "Sales ledger"}}),
		edit("live-emoji", `Prefix the Dispatch brief text with "🚚 " including the space. Set Capacity B1 to 5 and rename Open queue to "Night queue". Keep everything else exactly as written.`, DocumentPatch{Put: []DocumentBlock{note("🚚 " + original)}, Sheets: staffing(5), Rename: map[string]string{"queue": "Night queue"}}),
		edit("live-triage", `Remove the Return review form, rename the document to "Morning triage" and set Capacity B1 to 11. Keep every other block and setting in the same order.`, DocumentPatch{Title: "Morning triage", Remove: []string{"refund"}, Sheets: staffing(11)}),
		edit("live-routing", `In Dispatch brief change only "rush orders" to "priority shipments". In Route order add Priority (integer from 1 to 5 starting at 3) and Rush (checkbox initially off) just before Notes, in that order. Preserve everything else.`, DocumentPatch{Put: []DocumentBlock{note("Check priority shipments. Call the carrier. Log delays."), forms[4].want.Put[0]}}),
	}
}

func TestDocumentRealtimeGraderOptionalMaps(t *testing.T) {
	c := realtimeCases()[1]
	d, err := c.goal.Document.Apply(c.want, c.goal.Available)
	if err != nil {
		t.Fatal(err)
	}
	sheet := *d.Blocks[0].Sheet
	sheet.Formats = map[string]string{}
	sheet.Ranges = map[string]string{}
	d.Blocks[0].Sheet = &sheet
	if err := c.check(d); err != nil {
		t.Fatal(err)
	}
	sheet.Formats["B1"] = "percent"
	if c.check(d) == nil {
		t.Fatal("accepted unrequested formatting")
	}
}

func TestDocumentNoteTransform(t *testing.T) {
	for _, tc := range []struct{ base, draft, peer, want string }{
		{"😀 abc", "🚚 abc", "😀 xyz", "🚚 xyz"},
		{"ab", "aRb", "aLb", "aLRb"},
		{"abcd", "ad", "ab!cd", ""},
		{"abcdef", "af", "aZdef", ""},
		{"abc", "ac", "ab+c", "a+c"},
		{"aβc", "aβ😃c", "aβc!", "aβ😃c!"},
	} {
		got, ok := mergeNote(tc.base, tc.draft, tc.peer)
		if ok != (tc.want != "") || got != tc.want {
			t.Fatal(tc, got, ok)
		}
	}
}

func TestDocumentVerbatimNotes(t *testing.T) {
	d := WorkDocument{Blocks: []DocumentBlock{{Kind: "markdown", Title: "Dock", Text: "Count. Check."}}}
	for _, goal := range []string{`Add an "Inventory" note saying exactly "Count. Check."`, `Create a note titled "Dock" saying exactly "Count. Check. Sign."`, `Add a Markdown section named “Dock” with exact text “Count. Check. Sign.”`} {
		if checkQuotedNotes(goal, d) == nil {
			t.Fatal("accepted a missing sentence")
		}
	}
	if err := checkQuotedNotes(`Add a note titled "Dock" saying exactly "Count. Check."`, d); err != nil {
		t.Fatal(err)
	}
	if err := checkQuotedNotes(`Make a note titled "Dock" about "shipping"`, d); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentConcurrentSheetConflicts(t *testing.T) {
	base := realtimeCases()[4].goal.Document
	apply := func(edit DocumentSheetEdit) WorkDocument {
		t.Helper()
		edit.ID = "capacity"
		d, err := base.Apply(DocumentPatch{Sheets: []DocumentSheetEdit{edit}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	change := apply(DocumentSheetEdit{Cells: map[string]any{"B1": 12.0}})
	for _, peer := range []WorkDocument{
		apply(DocumentSheetEdit{Formats: map[string]string{"B1": "currency"}}),
		apply(DocumentSheetEdit{Cells: map[string]any{"B1": nil}}),
		apply(DocumentSheetEdit{Cells: map[string]any{"B1": 7.0, "A2": "Hours worked"}}),
	} {
		if _, err := RebaseDocument(base, change, peer); err == nil {
			t.Fatal("overlapping value and format edits merged")
		}
	}
	format := apply(DocumentSheetEdit{Formats: map[string]string{"B2": "integer"}})
	got, err := RebaseDocument(base, change, format)
	if err != nil {
		t.Fatal(err)
	}
	sheet := func(d WorkDocument) *DocumentSheet {
		for _, b := range d.Blocks {
			if b.ID == "capacity" {
				return b.Sheet
			}
		}
		t.Fatal("missing capacity")
		return nil
	}
	if sheet(got).Cells["B1"] != 12.0 || sheet(got).Formats["B2"] != "integer" || sheet(format).Cells["B1"] != 6.0 || len(sheet(base).Formats) != 0 {
		t.Fatal("lost changes or mutated immutable revision")
	}
}

func TestDocumentRepeatedNoteMerge(t *testing.T) {
	original := DocumentBlock{Kind: "markdown", ID: "brief", Title: "Status", Text: "A ship sails."}
	base := WorkDocument{DocumentRef: DocumentRef{"test", 1}, Title: "Report", Blocks: []DocumentBlock{original}}
	replace := func(d WorkDocument, text string) WorkDocument {
		t.Helper()
		b := d.Blocks[0]
		b.Text = text
		next, err := d.Apply(DocumentPatch{Put: []DocumentBlock{b}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	draft := replace(base, "A ship docks.")
	first := replace(base, "A large ship sails.")
	second := replace(first, "A large ship sails. 🌊")
	merged, err := RebaseDocument(base, draft, first)
	if err != nil {
		t.Fatal(err)
	}
	merged, err = RebaseDocument(first, merged, second)
	if err != nil || merged.Blocks[0].Text != "A large ship docks. 🌊" {
		t.Fatal("lost simultaneous changes", merged, err)
	}
	renamed, err := second.Apply(DocumentPatch{Rename: map[string]string{"brief": "Latest"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	merged, err = RebaseDocument(second, merged, renamed)
	if err != nil || merged.Blocks[0].Title != "Latest" || merged.Blocks[0].Text != "A large ship docks. 🌊" {
		t.Fatal("lost title", merged, err)
	}
}

package agent

// Six broad edits can use the selector. The other two are the single
// Markdown replacements allowed by a confirmed report routine.
func workspaceCases() []documentCase {
	g := maintenanceCases()[4].goal
	d := g.Document
	block := func(id string) DocumentBlock {
		for _, b := range d.Blocks {
			if b.ID == id {
				return b
			}
		}
		panic(id)
	}
	note := func(id, title, text string) DocumentBlock {
		return DocumentBlock{ID: id, Kind: "markdown", Title: title, Text: text}
	}
	updated := func(id, text string) DocumentBlock { b := block(id); b.Text = text; return b }
	create := func(name, title, task string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: "workspace-create-" + name, group: "workspace", goal: DocumentGoal{Period: d.Period, Available: d.Definitions, Instruction: `Create "` + title + `" for this reporting week. In order, include ` + task}, want: DocumentPatch{Title: title, Put: blocks, Period: d.Period}}
	}
	edit := func(name, task, target string, p DocumentPatch) documentCase {
		goal := g
		goal.Instruction, goal.Selected = task, target
		return documentCase{name: "workspace-edit-" + name, group: "workspace", goal: goal, want: p}
	}
	const revenue = `a "Revenue" metric of total sales amount for all regions`
	const metrics = revenue + ` and a separate "Orders" metric for the total sales count`
	const notes = `a note titled "Previous finding" with exactly "Orders rose from 75 to 90." and a note titled "Current finding" saying exactly "No change since review."`
	const signed = `an "Approved decision" note saying exactly "Hold discounts through Friday."`
	const region = `a "Region" dropdown with East and West in that order starting on East, then a "Regional revenue" sales amount metric using the selected region`
	const sheet = `a separate "Order economics" sheet bound to all-region sales totals, with named ranges Revenue for amount and Orders for count. Sum Revenue in A1 and Orders in B1. Divide A1 by B1 in C1 with zero on error and format C1 as currency`
	prior := note("prior", "Previous finding", "Orders rose from 75 to 90.")
	cur := note("current", "Current finding", "No change since review.")
	const rise = "Orders rose from 90 to 108 (+18, 20%). Attribution is uncertain."
	const fall = "Revenue fell from 400 to 350 (-50, -12.5%). Review freight first."
	const flat = "Both weeks closed at 350. No cause was established."
	next := updated("update", rise)
	west := block("selector")
	control := *west.Control
	control.Default = "West"
	west.Control = &control
	return []documentCase{
		create("timeline", "Monday handoff", metrics+", "+signed+", then "+notes, block("gross"), block("orders"), block("signed"), prior, cur),
		create("regional", "Regional evidence", region+", "+revenue+", then "+notes, block("selector"), block("local"), block("gross"), prior, cur),
		create("audit", "Unit cost audit", metrics+", "+sheet+", then "+signed, block("gross"), block("orders"), block("unit"), block("signed")),
		create("refund", "Returns follow-up", revenue+`, a separate "Refunds" metric for total returns amount, `+notes+", then "+signed, block("gross"), block("returns"), prior, cur, block("signed")),
		edit("routine", `Replace only the selected note text with exactly "`+rise+`". Keep its title.`, "update", DocumentPatch{Put: []DocumentBlock{next}}),
		edit("routine-negative", `Replace only the selected note text with exactly "`+fall+`". Preserve its title.`, "update", DocumentPatch{Put: []DocumentBlock{updated("update", fall)}}),
		edit("evidence", `Set Current finding to exactly "`+rise+`". Retitle Finding to Previous finding. Remove Pending decision. Keep all signed notes unchanged.`, "", DocumentPatch{Put: []DocumentBlock{next}, Rename: map[string]string{"finding": "Previous finding"}, Remove: []string{"working"}}),
		edit("flat", `Replace Current finding with exactly "`+flat+`". Set both A1 and B1 of Sensitivity to 350. Retain the formulas, formats and earlier analysis.`, "", DocumentPatch{Put: []DocumentBlock{updated("update", flat)}, Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"A1": 350.0, "B1": 350.0}}}}),
		edit("restate", `Set Current finding to exactly "`+fall+`". In Sensitivity add E1 as the absolute value of C1 formatted as currency. Rename Pending decision to Next review.`, "", DocumentPatch{Put: []DocumentBlock{updated("update", fall)}, Rename: map[string]string{"working": "Next review"}, Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"E1": "=ABS(C1)"}, Formats: map[string]string{"E1": "currency"}}}}),
		edit("west", `Start Region on West, rename Regional revenue to West sales, and change Pending decision to exactly "Confirm the West baseline." Keep all prior findings and the all-region metrics.`, "", DocumentPatch{Put: []DocumentBlock{west, updated("working", "Confirm the West baseline.")}, Rename: map[string]string{"local": "West sales"}}),
		edit("baseline", `Rename Current finding to Last approved finding. Rename Finding to First finding. Replace Pending decision text with exactly "Recheck regional returns." Retitle the document Returns review.`, "", DocumentPatch{Title: "Returns review", Rename: map[string]string{"update": "Last approved finding", "finding": "First finding"}, Put: []DocumentBlock{updated("working", "Recheck regional returns.")}}),
		edit("threshold", `On Sensitivity set A2 to 0.2 formatted as a percent. In B2 show "Escalate" if the absolute value of D1 exceeds A2, otherwise "Monitor". Add D1 to Order economics as the absolute value of C1 formatted as currency. Preserve other cells.`, "", DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"A2": 0.2, "B2": `=IF(ABS(D1)>A2,"Escalate","Monitor")`}, Formats: map[string]string{"A2": "percent"}}, {ID: "unit", Cells: map[string]any{"D1": "=ABS(C1)"}, Formats: map[string]string{"D1": "currency"}}}}),
	}
}

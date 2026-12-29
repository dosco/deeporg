package agent

import "testing"

// These are regular authoring turns to prepare and revise a recurring report.
// The service separately checks the narrower scope of scheduled writes.
func batchCases() []documentCase {
	g := maintenanceCases()[4].goal
	d := g.Document
	ledger := DocumentBlock{ID: "ledger", Title: "Variance log", Kind: "spreadsheet", Sheet: &DocumentSheet{
		Cells: map[string]any{"A1": -50.0, "B1": -0.125, "C1": "=ABS(A1)", "D1": `=IF(B1<0,"Down","Flat or up")`}, Formats: map[string]string{"B1": "percent"},
	}}
	d.Blocks = append(d.Blocks, ledger)
	get := func(id string) DocumentBlock {
		for _, b := range d.Blocks {
			if b.ID == id {
				return b
			}
		}
		panic(id)
	}
	note := func(id, text string) DocumentBlock { b := get(id); b.Text = text; return b }
	now := note("update", "Awaiting figures.")
	next := note("working", "Review the change.")
	const notes = `a note titled "Current finding" saying exactly "Awaiting figures." and a note titled "Pending decision" saying exactly "Review the change."`
	const change = `a local "Sensitivity" sheet with A1 set to 400, B1 to 350, C1 showing B1 minus A1 and D1 showing C1 divided by the absolute value of A1 with zero on error. Format D1 as percent`
	const log = `a local "Variance log" sheet with -50 in A1 and -0.125 in B1 formatted as percent. In C1 show the absolute value of A1. In D1 show "Down" when B1 is negative and "Flat or up" otherwise`
	const total = `an "Orders" metric showing the overall sales count`
	create := func(name, title, goal string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: "batch-create-" + name, group: "batch", goal: DocumentGoal{Period: d.Period, Available: d.Definitions, Instruction: `Create "` + title + `" for this reporting week. Include in order ` + goal + "."}, want: DocumentPatch{Title: title, Period: d.Period, Put: blocks}}
	}
	edit := func(name, goal string, p DocumentPatch) documentCase {
		return documentCase{name: "batch-" + name, group: "batch", goal: DocumentGoal{Document: d, Maintenance: g.Maintenance, Instruction: goal + " Preserve all other content including formulas, formats and signed decisions."}, want: p}
	}
	inputs := func(id string, a, b float64) DocumentSheetEdit {
		return DocumentSheetEdit{ID: id, Cells: map[string]any{"A1": a, "B1": b}}
	}
	both := func(a, b, delta, rate float64) []DocumentSheetEdit {
		return []DocumentSheetEdit{inputs("impact", a, b), inputs("ledger", delta, rate)}
	}
	wording := func(a, b string) []DocumentBlock { return []DocumentBlock{note("update", a), note("working", b)} }
	return []documentCase{
		create("weekly", "Weekly movements", total+", "+change+", then "+notes, get("orders"), get("impact"), now, next),
		create("log", "Change register", total+", "+log+", then "+notes, get("orders"), ledger, now, next),
		create("setup", "Dispatch desk", total+", "+notes+", then "+change+" and "+log, get("orders"), now, next, get("impact"), ledger),
		edit("rebound", `On Sensitivity set A1 to 80 and B1 to 100. On Variance log put 20 in A1 and 25% in B1. Set Current finding to exactly "Demand recovered." and Pending decision to exactly "Review capacity."`, DocumentPatch{Sheets: both(80, 100, 20, 0.25), Put: wording("Demand recovered.", "Review capacity.")}),
		edit("drop", `Use 120 and 90 for A1 and B1 on Sensitivity. Put -30 and -0.25 in A1 and B1 on Variance log. Set Current finding to exactly "Orders declined." and Pending decision to exactly "Check cancellations."`, DocumentPatch{Sheets: both(120, 90, -30, -0.25), Put: wording("Orders declined.", "Check cancellations.")}),
		edit("zero", `The baseline was revised to zero. Set A1 to 0 and B1 to 70 on Sensitivity only. Set Current finding to exactly "No percentage is available." and Pending decision to exactly "Verify the baseline."`, DocumentPatch{Sheets: []DocumentSheetEdit{inputs("impact", 0, 70)}, Put: wording("No percentage is available.", "Verify the baseline.")}),
		edit("flat", `Set Sensitivity A1 and B1 to 250 each, and Variance log A1 and B1 to zero each. Set Current finding to exactly "Totals held steady."`, DocumentPatch{Sheets: both(250, 250, 0, 0), Put: []DocumentBlock{note("update", "Totals held steady.")}}),
		edit("negative-base", `Correct Sensitivity A1 to -40 and B1 to -30. Update Variance log A1 to 10 and B1 to 0.25. Do not change the notes.`, DocumentPatch{Sheets: both(-40, -30, 10, 0.25)}),
		edit("cent", `Set Sensitivity A1 to 10.25 and B1 to 10.26. Set Variance log A1 to 0.01, leaving B1 alone. Change Pending decision to exactly "Reconcile rounding."`, DocumentPatch{Sheets: []DocumentSheetEdit{inputs("impact", 10.25, 10.26), {ID: "ledger", Cells: map[string]any{"A1": 0.01}}}, Put: []DocumentBlock{note("working", "Reconcile rounding.")}}),
		edit("archive", `Change Finding to exactly "Prior totals were revised." and Current finding to exactly "Comparison corrected." and Pending decision to exactly "Confirm the adjustment." Set Sensitivity B1 to 410.`, DocumentPatch{Put: append(wording("Comparison corrected.", "Confirm the adjustment."), note("finding", "Prior totals were revised.")), Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"B1": 410.0}}}}),
		edit("precision", `Set Variance log A1 to -7.5 and B1 to -2.5%. Set Current finding to exactly "Small decline." and Pending decision to exactly "Verify data completeness."`, DocumentPatch{Sheets: []DocumentSheetEdit{inputs("ledger", -7.5, -0.025)}, Put: wording("Small decline.", "Verify data completeness.")}),
		edit("limits", `In Variance log set A2 to 0.15 formatted as a percent. Set B2 to show "Review" if the absolute value of B1 exceeds A2, otherwise "Hold". Set Sensitivity A1 and B1 to 720 and 612 respectively. Set Pending decision to exactly "Wait for review."`, DocumentPatch{Sheets: []DocumentSheetEdit{inputs("impact", 720, 612), {ID: "ledger", Cells: map[string]any{"A2": 0.15, "B2": `=IF(ABS(B1)>A2,"Review","Hold")`}, Formats: map[string]string{"A2": "percent"}}}, Put: []DocumentBlock{note("working", "Wait for review.")}}),
	}
}

func TestDocumentBatchFormulaLiterals(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{`=IF(A1>0,"Up","No change)`, `=IF(A1>0,"Up","No change")`},
		{`=IF(A1>0,"Up","No change")`, `=IF(A1>0,"Up","No change")`},
		{`=IF(A1>0,"Up","Other)`, `=IF(A1>0,"Up","Other)`},
		{`=IF(A1>0,"Up,"No change")`, `=IF(A1>0,"Up,"No change")`},
		{`Text,"No change)`, `Text,"No change)`},
	} {
		p := DocumentPatch{Put: []DocumentBlock{{Sheet: &DocumentSheet{Cells: map[string]any{"A1": tt.in}}}}, Sheets: []DocumentSheetEdit{{Cells: map[string]any{"A2": tt.in}}}}
		p.closeFormulaLiterals(`Use "Up" or "No change"`)
		if p.Put[0].Sheet.Cells["A1"] != tt.want || p.Sheets[0].Cells["A2"] != tt.want {
			t.Errorf("unexpected change to %q", tt.in)
		}
	}
}

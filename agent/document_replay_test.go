package agent

import "testing"

// Author the sheets and working notes used to inspect historical scenarios.
// The service, never the author, chooses the actual checkpoint evidence.
func replayCases() []documentCase {
	g := maintenanceCases()[4].goal
	d := g.Document
	type cells = map[string]any
	type formats = map[string]string
	gate := DocumentBlock{ID: "gate", Kind: "spreadsheet", Title: "Review threshold", Sheet: &DocumentSheet{
		Cells:   cells{"A1": 100.0, "B1": 90.0, "C1": 0.1, "D1": "=IFERROR((B1-A1)/ABS(A1),0)", "E1": `=IF(D1<-C1,"Review","Hold")`},
		Formats: formats{"C1": "percent", "D1": "percent"},
	}}
	audit := DocumentBlock{ID: "audit", Kind: "spreadsheet", Title: "Correction check", Sheet: &DocumentSheet{
		Cells: cells{"A1": 90.0, "B1": 84.0, "C1": "=B1-A1", "D1": "=ABS(C1)", "E1": "=ROUND(D1,2)"},
	}}
	d.Blocks = append(d.Blocks, gate, audit)
	block := func(id string) DocumentBlock {
		for _, b := range d.Blocks {
			if b.ID == id {
				return b
			}
		}
		panic(id)
	}
	note := func(id, text string) DocumentBlock { b := block(id); b.Text = text; return b }
	create := func(name, title, goal string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: "replay-create-" + name, group: "replay", goal: DocumentGoal{Available: d.Definitions, Period: d.Period, Instruction: `Build "` + title + `" for the selected week. Include in order ` + goal + "."}, want: DocumentPatch{Title: title, Period: d.Period, Put: blocks}}
	}
	edit := func(name, goal string, sheets []DocumentSheetEdit, notes ...DocumentBlock) documentCase {
		return documentCase{name: "replay-" + name, group: "replay", goal: DocumentGoal{Document: d, Maintenance: g.Maintenance, Instruction: goal + " Preserve everything else, including signed decisions and existing formats."}, want: DocumentPatch{Sheets: sheets, Put: notes}}
	}
	pair := func(id string, a, b float64) DocumentSheetEdit {
		return DocumentSheetEdit{ID: id, Cells: cells{"A1": a, "B1": b}}
	}
	both := func(a, b, c float64) []DocumentSheetEdit {
		return []DocumentSheetEdit{pair("gate", a, c), pair("audit", b, c)}
	}
	const orders = `an "Orders" metric for the overall sales count`
	const threshold = `a local spreadsheet titled "Review threshold" with A1 at 100, B1 at 90 and C1 at 10%. In D1 calculate the difference (B1 minus A1) divided by the absolute value of A1, using zero on error. Format C1 and D1 as percentages. In E1 show "Review" if D1 is strictly below negative C1 and "Hold" otherwise`
	const correction = `a local spreadsheet titled "Correction check" with 90 in A1 and 84 in B1. Use C1 for B1 minus A1, D1 for the absolute value of C1 and E1 for D1 rounded to two decimal places`
	const pending = `a note titled "Pending decision" saying exactly "Awaiting approval."`
	return []documentCase{
		create("trigger", "Threshold review", orders+", "+threshold+", then "+pending, block("orders"), gate, block("working")),
		create("revision", "Restatement review", orders+", "+correction+`, then a note titled "Current finding" saying exactly "Check the revised figures." and `+pending, block("orders"), audit, note("update", "Check the revised figures."), block("working")),
		create("audit", "Weekly replay", orders+", "+threshold+", "+correction+", then "+pending, block("orders"), gate, audit, block("working")),
		edit("strict", `Set Review threshold A1 to 500 and B1 to 450. In Correction check set A1 to 451 and B1 to 450. Set Current finding to exactly "At the threshold." and Pending decision to exactly "No escalation."`, both(500, 451, 450), note("update", "At the threshold."), note("working", "No escalation.")),
		edit("restatement", `Use 500 and 449.99 in Review threshold A1 and B1. Change Correction check A1 to 450 and B1 to 449.99. Set Current finding to exactly "The correction crosses the limit." and Pending decision to exactly "Review the restatement."`, both(500, 450, 449.99), note("update", "The correction crosses the limit."), note("working", "Review the restatement.")),
		edit("recovery", `In Review threshold set A1 to -50 and B1 to -40. In Correction check set A1 to -45 and B1 to -40. Set Current finding to exactly "The shortfall narrowed."`, both(-50, -45, -40), note("update", "The shortfall narrowed.")),
		edit("no-base", `Set A1 and B1 on Review threshold to 0 and 30 respectively. Set Pending decision to exactly "Confirm the baseline." and Current finding to exactly "A relative comparison is unavailable." Leave Correction check alone.`, []DocumentSheetEdit{pair("gate", 0, 30)}, note("working", "Confirm the baseline."), note("update", "A relative comparison is unavailable.")),
		edit("reversal", `Correct Review threshold A1 to 240 and B1 to 230. Set Correction check A1 to 210 and B1 to 230. In Finding write exactly "Initial decline." and in Current finding write exactly "The correction cleared the alert."`, both(240, 210, 230), note("finding", "Initial decline."), note("update", "The correction cleared the alert.")),
		edit("symmetric", `For Review threshold change C1 to 12.5% and replace E1 with a formula showing "Review" if the absolute value of D1 exceeds C1, or "Hold" otherwise. In Pending decision write exactly "Check both directions."`, []DocumentSheetEdit{{ID: "gate", Cells: cells{"C1": 0.125, "E1": `=IF(ABS(D1)>C1,"Review","Hold")`}}}, note("working", "Check both directions.")),
		edit("fees", `In Correction check add A2 as 0.025 formatted as percent. B2 is the product of D1 and A2 rounded to two decimal places and formatted as currency. On Review threshold set C1 to 7.5%. Set Pending decision to exactly "Reconcile the fee."`, []DocumentSheetEdit{{ID: "audit", Cells: cells{"A2": 0.025, "B2": "=ROUND(D1*A2,2)"}, Formats: formats{"A2": "percent", "B2": "currency"}}, {ID: "gate", Cells: cells{"C1": 0.075}}}, note("working", "Reconcile the fee.")),
		edit("rerun", `Set Review threshold A1 and B1 to 180 and 150, respectively. Set Correction check A1 and B1 both to 150. In Sensitivity set only B1 to 150. Change Current finding to exactly "No further correction."`, append(both(180, 150, 150), DocumentSheetEdit{ID: "impact", Cells: cells{"B1": 150.0}}), note("update", "No further correction.")),
		edit("audit-trail", `On Correction check change only B1 to 88. Set the Pending decision text to exactly "Ask for a second review." Keep its title. In Finding write exactly "Initial figures." and in Current finding write exactly "Revised figures."`, []DocumentSheetEdit{{ID: "audit", Cells: cells{"B1": 88.0}}}, note("working", "Ask for a second review."), note("finding", "Initial figures."), note("update", "Revised figures.")),
	}
}

func TestDocumentReplayGrading(t *testing.T) {
	for _, c := range replayCases() {
		d, err := c.goal.Document.Apply(c.want, c.goal.Available)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if err = c.checkCalculatedSheets(t.Context(), d); err != nil {
			t.Fatal(c.name, err)
		}
		if c.name == "replay-create-trigger" {
			// The same initial display can conceal a hard-coded decision.
			sheet := d.Blocks[1].Sheet.edited(DocumentSheetEdit{})
			d.Blocks[1].Sheet = sheet
			sheet.Cells["E1"] = `=IF(1>2,"Review","Hold")`
			if c.checkCalculatedSheets(t.Context(), d) == nil {
				t.Fatal("accepted constant result")
			}
		}
	}
}

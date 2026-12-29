package agent

import (
	"slices"
	"testing"
)

// The service owns policy, dates and the actual decision. The author builds
// the reusable report and maintains its working sections between reviews.
func maintenanceCases() []documentCase {
	d := rollingCases()[4].goal.Document
	note := func(id, title, text string) DocumentBlock {
		return DocumentBlock{ID: id, Kind: "markdown", Title: title, Text: text}
	}
	approved := note("signed", "Approved decision", "Hold discounts through Friday.")
	pending := note("working", "Pending decision", "Awaiting approval.")
	finding := note("update", "Current finding", "Freight increased. The cause is unknown.")
	baseline := note("scope", "Scope", "Use completed reporting periods only.")
	d.Blocks = append(d.Blocks, approved, pending, finding, baseline)
	get := func(id string) DocumentBlock {
		for _, b := range d.Blocks {
			if b.ID == id {
				return b
			}
		}
		panic(id)
	}
	policy := &DocumentMaintenance{Purpose: "Compare weekly sales while preserving the approved decision and original forecast.", Edits: "review", Refresh: "scheduled", Checkpoints: "on_change", Protected: []string{"signed", "decision", "plan", "gross", "scope"}}
	create := func(name, title, goal string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: "maintenance-create-" + name, group: "maintenance", goal: DocumentGoal{Period: d.Period, Available: d.Definitions, Instruction: `Create "` + title + `" for the selected week. Include in order ` + goal}, want: DocumentPatch{Title: title, Period: d.Period, Put: blocks}}
	}
	edit := func(name, goal string, p DocumentPatch) documentCase {
		return documentCase{name: "maintenance-" + name, group: "maintenance", goal: DocumentGoal{Document: d, Maintenance: policy, Instruction: goal}, want: p}
	}
	const revenue = `a "Revenue" metric for the total sales amount across all regions`
	const regional = `a Region dropdown with East then West, initially East, followed by the "Regional revenue" sales amount metric using that selection`
	const record = `a note titled "Approved decision" saying exactly "Hold discounts through Friday." and another titled "Pending decision" saying exactly "Awaiting approval."`
	const scope = `a "Scope" note with exactly "Use completed reporting periods only."`
	const scenario = `a separate "Sensitivity" spreadsheet with 400 in A1 and 350 in B1. C1 is B1 minus A1 and D1 divides C1 by the absolute value of A1 with zero on error. Format D1 as percent.`
	changed := pending
	changed.Text = "Review the freight estimate first."
	qualified := finding
	qualified.Text = "Freight rose again. Attribution remains uncertain."
	west := get("selector")
	c := *west.Control
	c.Default = "West"
	west.Control = &c
	reg := get("local")
	reg.Title = "West comparison"
	unit := get("unit")
	unit.Source = "region"
	unit.Title = "Regional economics"
	return []documentCase{
		create("decisions", "Weekly decisions", scope+", "+revenue+", "+record+".", baseline, get("gross"), approved, pending),
		create("filters", "Regional handover", revenue+", "+regional+", "+record+".", get("gross"), get("selector"), get("local"), approved, pending),
		create("forecast", "Forecast review", scope+", "+revenue+", then "+scenario, baseline, get("gross"), get("impact")),
		create("variance", "Change review", revenue+`, a second "Orders" metric for all-region sales count, `+record+", then "+scenario, get("gross"), get("orders"), approved, pending, get("impact")),
		edit("decision", `In Pending decision write exactly "Review the freight estimate first." Rename Finding to Earlier finding. Keep Approved decision and Current finding intact.`, DocumentPatch{Put: []DocumentBlock{changed}, Rename: map[string]string{"finding": "Earlier finding"}}),
		edit("handoff", `Change Current finding to exactly "Freight rose again. Attribution remains uncertain." Change Pending decision to exactly "Review the freight estimate first." Preserve the earlier finding and all approved notes.`, DocumentPatch{Put: []DocumentBlock{qualified, changed}}),
		edit("reconcile", `Remove the Pending decision and rename Current finding to Latest evidence. Rename Orders to All orders. Keep the prior findings and decision history.`, DocumentPatch{Remove: []string{"working"}, Rename: map[string]string{"update": "Latest evidence", "orders": "All orders"}}),
		edit("rules", `On Sensitivity set A2 to 0.15 formatted as a percent. B2 should display "Review" if D1 is below negative A2, otherwise "Hold". Rename Pending decision to Review queue.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"A2": 0.15, "B2": `=IF(D1<-A2,"Review","Hold")`}, Formats: map[string]string{"A2": "percent"}}}, Rename: map[string]string{"working": "Review queue"}}),
		edit("region", `Default the Region dropdown to West. Rename Regional revenue to West comparison and make Order economics follow that same region, retitling it Regional economics. Keep range names, cell formulas and formatting intact.`, DocumentPatch{Put: []DocumentBlock{west, reg, unit}}),
		edit("correction", `Change B1 in Sensitivity to 375. Add E1 as the absolute value of D1, in percent. Set Current finding to exactly "Freight rose again. Attribution remains uncertain." Leave all prior evidence intact.`, DocumentPatch{Put: []DocumentBlock{qualified}, Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"B1": 375.0, "E1": "=ABS(D1)"}, Formats: map[string]string{"E1": "percent"}}}}),
		edit("archive", `Retitle the document Archived analysis. Remove Sensitivity, Current finding and Pending decision. Rename Finding to Archive finding. Keep the approved decision, the original forecast decision and the order economics sheet.`, DocumentPatch{Title: "Archived analysis", Remove: []string{"impact", "update", "working"}, Rename: map[string]string{"finding": "Archive finding"}}),
		edit("cross-sheet", `Set A1 and B1 of Sensitivity to 500 and 455. In Order economics add D1 as C1 rounded to the nearest integer, formatted as currency. Rename Pending decision to Unresolved. Preserve the approved decision and existing formulas.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "impact", Cells: map[string]any{"A1": 500.0, "B1": 455.0}}, {ID: "unit", Cells: map[string]any{"D1": "=ROUND(C1,0)"}, Formats: map[string]string{"D1": "currency"}}}, Rename: map[string]string{"working": "Unresolved"}}),
	}
}

func TestDocumentProtectedEdits(t *testing.T) {
	g := maintenanceCases()[4].goal
	p := *g.Maintenance
	d := g.Document
	if p.Validate(d) != nil {
		t.Fatal(p)
	}
	p.Protected = append(slices.Clone(p.Protected), "local")
	for _, patch := range []DocumentPatch{
		{Rename: map[string]string{"signed": "Replaced"}},
		{Remove: []string{"signed"}},
		{Rename: map[string]string{"selector": "New region"}},
		{Period: &DocumentPeriod{From: "2026-01-01", To: "2026-01-08"}},
	} {
		next, err := d.Apply(patch, nil)
		if err != nil || p.CheckEdit(d, next) == nil {
			t.Fatal(patch, err)
		}
	}
}

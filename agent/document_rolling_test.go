package agent

// The owner selects the calendar and any watch outside authoring. The author
// works with dated sources, reusable formulas, decisions and review notes.
func rollingCases() []documentCase {
	period := &DocumentPeriod{From: "2026-05-25", To: "2026-06-01"}
	sources := []DocumentDefinition{
		{"totals", `query Totals($from:String!,$to:String!){sales(where:{day:{gte:$from,lt:$to}}){sum_amount count_id}}`},
		{"daily", `query Daily($from:String!,$to:String!){sales(where:{day:{gte:$from,lt:$to}},order_by:{day:asc},limit:100){day sum_amount count_id}}`},
		{"refunds", `query Refunds($from:String!,$to:String!){returns(where:{day:{gte:$from,lt:$to}}){sum_amount count_id}}`},
		{"region", `query Region($from:String!,$to:String!,$filter_region:String!){sales(where:{day:{gte:$from,lt:$to},region:{eq:$filter_region}}){sum_amount count_id}}`},
	}
	revenue := DocumentBlock{Kind: "metric", ID: "gross", Title: "Revenue", Source: "totals", Field: "sum_amount"}
	count := DocumentBlock{Kind: "metric", ID: "orders", Title: "Orders", Source: "totals", Field: "count_id"}
	refund := DocumentBlock{Kind: "metric", ID: "returns", Title: "Refunds", Source: "refunds", Field: "sum_amount"}
	regional := revenue
	regional.ID, regional.Title, regional.Source = "local", "Regional revenue", "region"
	filter := DocumentBlock{Kind: "control", ID: "selector", Title: "Region", Control: &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West"}, Default: "East"}}
	chart, table := salesDocFixture().Blocks[8], salesDocFixture().Blocks[9]
	table.Fields = []string{"day", "sum_amount", "count_id"}
	decision := DocumentBlock{Kind: "markdown", ID: "decision", Title: "Decision", Text: "Review discounts only after checking the prior period."}
	finding := DocumentBlock{Kind: "markdown", ID: "finding", Title: "Finding", Text: "Revenue fell. The cause is unknown."}
	planned := decision
	planned.ID, planned.Title, planned.Text = "plan", "Forecast decision", "Keep the forecast unchanged."
	type cells = map[string]any
	type labels = map[string]string
	sheet := DocumentBlock{Kind: "spreadsheet", ID: "unit", Title: "Order economics", Source: "totals", Sheet: &DocumentSheet{
		Ranges: labels{"Revenue": "sum_amount", "Orders": "count_id"}, Cells: cells{"A1": "=SUM(Revenue)", "B1": "=SUM(Orders)", "C1": "=IFERROR(A1/B1,0)"}, Formats: labels{"C1": "currency"},
	}}
	scenario := DocumentBlock{Kind: "spreadsheet", ID: "impact", Title: "Sensitivity", Sheet: &DocumentSheet{
		Cells: cells{"A1": 400.0, "B1": 350.0, "C1": "=B1-A1", "D1": "=IFERROR(C1/ABS(A1),0)"}, Formats: labels{"D1": "percent"},
	}}
	base := docEvalFixture()
	base.Period = period
	base.Definitions = sources
	base.Blocks = append(base.Blocks, revenue, count, chart, table, refund, filter, regional, sheet, scenario, decision, planned, finding)
	create := func(id, title, instruction string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: "rolling-" + id, group: "rolling", goal: DocumentGoal{Period: period, Instruction: instruction, Available: sources}, want: DocumentPatch{Title: title, Period: period, Put: blocks}}
	}
	edit := func(id, instruction string, patch DocumentPatch) documentCase {
		return documentCase{name: "rolling-" + id, group: "rolling", goal: DocumentGoal{Document: base, Instruction: instruction}, want: patch}
	}
	const totals = `two all-region sales metrics "Revenue" for the amount and "Orders" for the count`
	const detail = `a sales line chart "Daily sales" of amount by day and a table "Daily sales details" showing day, sales amount and count in that order`
	const regionalViews = `a dropdown "Region" offering East then West, initially East, and a sales amount metric "Regional revenue" filtered by it`
	const note = `a note titled "Decision" with exactly "Review discounts only after checking the prior period."`
	const unit = `a spreadsheet "Order economics" tied to the overall sales totals, naming the amount and count columns Revenue and Orders. In A1 and B1 sum those respective columns. C1 divides A1 by B1 with zero on error, formatted as currency. Leave everything else blank.`
	west := filter
	west.Control = &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West"}, Default: "West"}
	revised := finding
	revised.Text = "The dates changed. Recheck the baseline."
	updated := decision
	updated.Text = "Wait for a second full week."
	bars := chart
	bars.Mark, bars.Y, bars.Title = "bar", "count_id", "Daily orders"
	reversed := table
	reversed.Fields = []string{"day", "count_id", "sum_amount"}
	localSheet := sheet
	localSheet.Title, localSheet.Source = "Regional order economics", "region"
	return []documentCase{
		create("create-review", "Monday review", `Build "Monday review" for the selected week. In order include `+totals+`, a metric "Refunds" for the total returned amount, `+detail+` and `+note, revenue, count, refund, chart, table, decision),
		create("create-regions", "Region check", `Make "Region check" for the reporting period. In order include `+regionalViews+`, then `+totals+` and `+note, filter, regional, revenue, count, decision),
		create("create-unit", "Order review", `Build "Order review" for the reporting period. In order include `+totals+", then "+unit, revenue, count, sheet),
		create("create-scenario", "Weekly sensitivity", `Create "Weekly sensitivity" with `+totals+`, then a separate spreadsheet "Sensitivity". Enter the prior value 400 in A1 and the current value 350 in B1. Calculate the signed difference in C1 and in D1 divide C1 by the absolute prior value, returning zero on error. Only format D1 as a percentage. Leave other cells empty.`, revenue, count, scenario),
		edit("revisit", `Change the Decision text to exactly "Wait for a second full week." Rename Finding to Prior finding. Leave Forecast decision alone.`, DocumentPatch{Put: []DocumentBlock{updated}, Rename: labels{"finding": "Prior finding"}}),
		edit("audit", `In Finding write exactly "The dates changed. Recheck the baseline." Remove the Sensitivity sheet and rename Decision to Original decision. Preserve the forecast note.`, DocumentPatch{Put: []DocumentBlock{revised}, Remove: []string{"impact"}, Rename: labels{"decision": "Original decision"}}),
		edit("volume", `Turn Daily sales into a bar chart of sales counts by day titled Daily orders. In Daily sales details keep day first but move count ahead of amount. Keep the two sales metrics as they are.`, DocumentPatch{Put: []DocumentBlock{bars, reversed}}),
		edit("regional", `Default Region to West. Make Order economics follow that same dropdown, retitle it Regional order economics, and keep its range names and formulas unchanged. Leave overall Revenue and Orders alone.`, DocumentPatch{Put: []DocumentBlock{west, localSheet}}),
		edit("negative", `In Sensitivity replace the prior and current inputs with -500 and -425 respectively. Add E1 with a formula returning the absolute value of D1 and format E1 as a percentage. Preserve D1 and the other sheet.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "impact", Cells: cells{"A1": -500.0, "B1": -425.0, "E1": "=ABS(D1)"}, Formats: labels{"E1": "percent"}}}}),
		edit("threshold", `On Sensitivity put a 10% threshold in A2 formatted as a percentage. In B2 use a formula to return "Review" if D1 is strictly below negative A2, otherwise "Hold". Rename Finding to Last finding. Keep Decision unchanged.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "impact", Cells: cells{"A2": 0.1, "B2": `=IF(D1< -A2,"Review","Hold")`}, Formats: labels{"A2": "percent"}}}, Rename: labels{"finding": "Last finding"}}),
		edit("paired-edits", `In Order economics add a currency-formatted D1 that rounds C1 to whole dollars. In Sensitivity change B1 to 325 and format C1 as currency. Preserve every existing formula on both sheets.`, DocumentPatch{Sheets: []DocumentSheetEdit{{ID: "unit", Cells: cells{"D1": "=ROUND(C1,0)"}, Formats: labels{"D1": "currency"}}, {ID: "impact", Cells: cells{"B1": 325.0}, Formats: labels{"C1": "currency"}}}}),
		edit("archive", `Remove the Region dropdown, Regional revenue and Forecast decision. Rename Decision to Reviewed decision and rename the document to Closed week. Preserve the evidence and both spreadsheets.`, DocumentPatch{Remove: []string{"selector", "local", "plan"}, Rename: labels{"decision": "Reviewed decision"}, Title: "Closed week"}),
	}
}

package agent

// The analyst supplies the finding. The author must preserve its uncertainty,
// provenance and distinction from the agreed decision and subsequent outcome.
func investigationCases() []documentCase {
	goal := salesDocFixture()
	goal.Definitions = append(goal.Definitions, DocumentDefinition{"refunds", "query { returns(order_by:{day:asc},limit:31){day sum_amount} }"}, DocumentDefinition{"total", "query { sales { sum_amount count_id } }"})
	sales, detail := goal.Blocks[8], goal.Blocks[9]
	refunds := sales
	refunds.ID, refunds.Source, refunds.Title = "refundTrend", "refunds", "Daily refunds"
	orders := DocumentBlock{ID: "orders", Kind: "metric", Title: "Orders", Source: "total", Field: "count_id"}
	revenue := DocumentBlock{ID: "revenue", Kind: "metric", Title: "Revenue", Source: "total", Field: "sum_amount"}
	note := func(id, title, text string) DocumentBlock {
		return DocumentBlock{ID: id, Kind: "markdown", Title: title, Text: text}
	}
	finding := note("finding", "Finding", "Revenue fell. The cause is still unknown.")
	decision := note("decision", "Decision", "Hold discounts until the next review.")
	outcome := note("outcome", "Outcome", "Awaiting the next report.")
	budget := note("budget", "Budget finding", "The forecast uses different dates. Check the reporting window.")
	goal.Blocks = append(goal.Blocks, refunds, revenue, orders, finding, budget, decision, outcome)
	create := func(name, title, instruction string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "investigation", goal: DocumentGoal{Instruction: instruction, Available: goal.Definitions}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	edit := func(name, instruction string, patch DocumentPatch) documentCase {
		return documentCase{name: name, group: "investigation", goal: DocumentGoal{Instruction: instruction, Document: goal}, want: patch}
	}
	const salesViews = `a line chart "Daily sales" by day of sales amount and a table "Daily sales details" showing day then sales amount from the same source`
	const metrics = `two sales metrics, "Revenue" for the total amount then "Orders" for the count`
	const risk = `a note "Finding" saying exactly "Revenue fell. The cause is still unknown."`
	const follow = `a note "Decision" saying exactly "Hold discounts until the next review." and a note "Outcome" saying exactly "Awaiting the next report."`
	const returns = `a line chart "Daily refunds" of returned amount by day`
	closed := outcome
	closed.Text = "Orders recovered. Attribution is uncertain."
	reviewed := decision
	reviewed.Text = "Keep discounts on hold. Recheck after Friday."
	qualified := finding
	qualified.Text = "Refunds rose. Check order timing before drawing conclusions."
	changed := refunds
	changed.Mark = "bar"
	reverse := detail
	reverse.Fields = []string{"sum_amount", "day"}
	return []documentCase{
		create("review-create-findings", "Weekly review", `Create "Weekly review" with these blocks in order. Start with `+metrics+", then "+risk+", then "+salesViews+".", revenue, orders, finding, sales, detail),
		create("review-create-followup", "Follow-up", `Create "Follow-up" in this order. Include `+salesViews+", then "+returns+", then "+follow, sales, detail, refunds, decision, outcome),
		create("review-create-investigation", "Revenue investigation", `Create "Revenue investigation" in order with `+risk+", then "+metrics+", then "+returns+", then "+follow, finding, revenue, orders, refunds, decision, outcome),
		edit("review-qualify", `Replace the text of Finding with exactly "Refunds rose. Check order timing before drawing conclusions." Switch Daily refunds to bars. Keep Budget finding and the sales chart as they are.`, DocumentPatch{Put: []DocumentBlock{qualified, changed}}),
		edit("review-outcome", `In Outcome write exactly "Orders recovered. Attribution is uncertain." Rename Decision to Original decision. Do not alter its text.`, DocumentPatch{Put: []DocumentBlock{closed}, Rename: map[string]string{"decision": "Original decision"}}),
		edit("review-revisit", `Set Decision to exactly "Keep discounts on hold. Recheck after Friday." Rename Budget finding to Window mismatch. Keep the other findings.`, DocumentPatch{Put: []DocumentBlock{reviewed}, Rename: map[string]string{"budget": "Window mismatch"}}),
		edit("review-reorder-columns", `In Daily sales details put sales amount before day. Remove Daily refunds and rename Revenue to Gross sales. Keep the findings and decisions.`, DocumentPatch{Put: []DocumentBlock{reverse}, Remove: []string{"refundTrend"}, Rename: map[string]string{"revenue": "Gross sales"}}),
		edit("review-archive", `Remove Budget finding, Decision and Outcome. Rename Finding to Unverified finding and the whole document to Sales evidence. Keep all other content unchanged.`, DocumentPatch{Remove: []string{"budget", "decision", "outcome"}, Rename: map[string]string{"finding": "Unverified finding"}, Title: "Sales evidence"}),
	}
}

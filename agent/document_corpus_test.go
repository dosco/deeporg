package agent

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// Each case starts from an independent revision. The oracle is a complete
// expected operation, including every field and the relative order of all
// untouched blocks. New block IDs and unspecified new titles are free.
type documentCase struct {
	name, group string
	goal        DocumentGoal
	want        DocumentPatch
	peer        *DocumentPatch
	concurrent  *DocumentPatch // Expected edit relative to the peer revision.
}

func documentCases() []documentCase {
	sales := salesDocFixture()
	daily := sales.Definitions[0]
	total := DocumentDefinition{"total", "query { sales { sum_amount count_id } }"}
	byRegion := DocumentDefinition{"regions", "query { sales(order_by:{region:asc},limit:20){region sum_amount count_id} }"}
	returns := DocumentDefinition{"refunds", "query { returns(order_by:{day:asc},limit:31){day sum_amount} }"}
	balance := DocumentDefinition{"stock", "query { inventory { sum_units } }"}
	available := []DocumentDefinition{daily, returns, byRegion, balance, total}
	line := sales.Blocks[8]
	table := sales.Blocks[9]
	bar := line
	bar.Mark = "bar"
	reversed := table
	reversed.Fields = []string{"sum_amount", "day"}
	regionChart := DocumentBlock{ID: "regionalChart", Kind: "chart", Mark: "bar", Title: "Regional revenue", Source: "regions", X: "region", Y: "sum_amount"}
	regionTable := DocumentBlock{ID: "regionalTable", Kind: "table", Title: "Regional detail", Source: "regions", Fields: []string{"region", "count_id", "sum_amount"}}
	metric := DocumentBlock{ID: "revenue", Kind: "metric", Source: "total", Title: "Revenue", Field: "sum_amount"}
	count := DocumentBlock{ID: "orders", Kind: "metric", Source: "total", Title: "Orders", Field: "count_id"}
	refundChart := line
	refundChart.ID, refundChart.Source, refundChart.Title = "refundChart", "refunds", "Daily refunds"
	refundTable := table
	refundTable.ID, refundTable.Source, refundTable.Title = "refundTable", "refunds", "Refund details"
	createLine, createTable := line, table
	createLine.Title, createTable.Title = "", ""
	rebindLine, rebindTable := regionChart, regionTable
	rebindLine.ID, rebindTable.ID = line.ID, table.ID
	long := salesDocFixture()
	for i, title := range []string{"Payroll", "Open positions", "Training", "Inventory", "Receivables", "Order size", "Site visits", "Complaints", "Backlog", "Supply risks", "Renewals", "Partner pipeline"} {
		long.Blocks = append(long.Blocks, DocumentBlock{Kind: "markdown", ID: fmt.Sprintf("note%d", i), Title: title, Text: fmt.Sprintf("Review %s each Monday. Keep the owner informed.", title)})
	}
	updated := long.Blocks[len(long.Blocks)-1]
	updated.Text = "Review Partner pipeline each Friday. Keep the owner informed."
	revised := sales.Blocks[2]
	revised.Text = "The regional review is complete."
	// Mirror the service's opaque IDs so names cannot reveal the correct sources.
	opaque := slices.Clone(available)
	ids := []string{"q13b76b41efa24f01", "q11bb9e202b668533", "q903cb6860e42be1a", "q43e8823a6c799e53", "q739d3a750dbca10b"}
	for i := range opaque {
		opaque[i].ID = ids[i]
	}
	board := []DocumentBlock{metric, count, line, table, refundChart, refundTable, regionChart, regionTable}
	for i, k := range []int{4, 4, 0, 0, 1, 1, 2, 2} {
		board[i].Source = ids[k]
	}
	filtered := []DocumentDefinition{
		{"q70f99b31f7380103", `query Trend($filter_region:String!){sales(where:{region:{eq:$filter_region}},order_by:{day:asc},limit:31){day sum_amount}}`},
		{"q405908716457515a", `query Total($filter_region:String!){sales(where:{region:{eq:$filter_region}}){sum_amount count_id}}`},
	}
	defaults := map[string]map[string]any{filtered[0].ID: {"filter_region": "East"}, filtered[1].ID: {"filter_region": "East"}}
	qualified := DocumentDefinition{"q802744bba0f416a2", `query Orders($filter_units:Int!,$filter_paid:Boolean!){sales(where:{units:{gte:$filter_units},paid:{eq:$filter_paid}}){count_id}}`}
	customer := DocumentDefinition{"qda5e9a92bcf727a3", `query Client($filter_customer:String!,$filter_amount:Float!){sales(where:{customer:{eq:$filter_customer},amount:{gte:$filter_amount}}){sum_amount count_id}}`}
	region := DocumentBlock{ID: "area", Kind: "control", Title: "Region", Control: &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West"}, Default: "East"}}
	west, north := region, region
	west.Control = &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West"}, Default: "West"}
	north.Control = &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West", "North"}, Default: "North"}
	units := DocumentBlock{ID: "qty", Kind: "control", Title: "Minimum units", Control: &DocumentControl{Type: "integer", Variable: "filter_units", Default: float64(12)}}
	paid := DocumentBlock{ID: "paid", Kind: "control", Title: "Paid", Control: &DocumentControl{Type: "checkbox", Variable: "filter_paid", Default: false}}
	qualifiedCount := count
	qualifiedCount.Source = qualified.ID
	filteredLine, filteredTable, filteredMetric, filteredBar, filteredReverse := line, table, metric, bar, reversed
	filteredLine.Source, filteredTable.Source, filteredMetric.Source = filtered[0].ID, filtered[0].ID, filtered[1].ID
	filteredBar.Source, filteredReverse.Source = filtered[0].ID, filtered[0].ID
	interactive := docEvalFixture()
	interactive.Blocks = append(interactive.Blocks, region, filteredMetric, filteredLine, filteredTable)
	interactive.Definitions = []DocumentDefinition{filtered[1], filtered[0]}
	return append([]documentCase{
		{
			name: "rename", group: "basic",
			goal: DocumentGoal{
				Document:    docEvalFixture(),
				Instruction: "Rename the regional outlook section to Territory forecast. Preserve its contents.",
			},
			want: DocumentPatch{Rename: map[string]string{"b2": "Territory forecast"}},
		},
		{
			name: "selected", group: "basic",
			goal: DocumentGoal{
				Document:    docEvalFixture(),
				Instruction: "Retitle the selected block as Shipping delays.", Selected: "b4",
			},
			want: DocumentPatch{Rename: map[string]string{"b4": "Shipping delays"}},
		},
		{
			name: "semantic", group: "basic",
			goal: DocumentGoal{
				Document:    docEvalFixture(),
				Instruction: "Rename the section about customers cancelling recurring plans to Retention. Keep the text.",
			},
			want: DocumentPatch{Rename: map[string]string{"b3": "Retention"}},
		},
		{
			name: "simple-create", group: "basic",
			goal: DocumentGoal{
				Available:   []DocumentDefinition{daily},
				Instruction: "Create a document titled Sales with a line chart followed by a table showing sales by day. Use the same source for both, with day first in the table.",
			},
			want: DocumentPatch{Title: "Sales", Put: []DocumentBlock{createLine, createTable}},
		},
		{
			name: "chart", group: "basic",
			goal: DocumentGoal{
				Document:    sales,
				Instruction: "Switch the daily sales chart to bars. Keep the title and the table unchanged.",
			},
			want: DocumentPatch{Put: []DocumentBlock{bar}},
		},
		{
			name: "table", group: "basic",
			goal: DocumentGoal{
				Document:    sales,
				Instruction: "Put the sales amount before the date in the daily sales table. Preserve all other details.",
			},
			want: DocumentPatch{Put: []DocumentBlock{reversed}},
		},
		{
			name: "regional-report", group: "create",
			goal: DocumentGoal{
				Available: available,
				Instruction: `Create "Regional sales". ` +
					`Show exactly four blocks in order. ` +
					`Start with two sales metrics, "Revenue" for total amount and "Orders" for order count. ` +
					`Follow with a bar chart "Regional revenue" of amount by region, then a table "Regional detail" of region, order count and amount in that order. ` +
					`Use the same breakdown for both views.`,
			},
			want: DocumentPatch{Title: "Regional sales", Put: []DocumentBlock{metric, count, regionChart, regionTable}},
		},
		{
			name: "similar-sources", group: "create",
			goal: DocumentGoal{
				Available: available,
				Instruction: `Create "Sales and returns" with four blocks. ` +
					`First a line chart "Daily sales" of sales amount by day and its table "Daily sales details". ` +
					`Then a line chart "Daily refunds" of returned amount by day and its table "Refund details". ` +
					`Both tables show day then amount. ` +
					`Each chart shares data with its own table.`,
			},
			want: DocumentPatch{Title: "Sales and returns", Put: []DocumentBlock{line, table, refundChart, refundTable}},
		},
		{
			name: "mixed-review", group: "create",
			goal: DocumentGoal{
				Available: available,
				Instruction: `Create "Store review" in this order. ` +
					`Begin with a note containing exactly "Figures are before refunds." Then a total sales amount metric named "Revenue", a sales line chart "Daily sales" by day and a table "Daily sales details" with day then sales amount. ` +
					`End with an inventory metric "Units available" for total units. ` +
					`No other blocks.`,
			},
			want: DocumentPatch{Title: "Store review", Put: []DocumentBlock{{ID: "note", Kind: "markdown", Text: "Figures are before refunds."}, metric, line, table, {ID: "units", Kind: "metric", Source: "stock", Field: "sum_units", Title: "Units available"}}},
		},
		{
			name: "board-pack", group: "create",
			goal: DocumentGoal{
				Available: opaque,
				Instruction: `Create a document called "Board pack" with exactly eight blocks. ` +
					`First two metrics "Revenue" and "Orders" for the total sales amount and sales order count. ` +
					`Then three chart and table pairs. ` +
					`Each table follows its chart. ` +
					`Use line charts for "Daily sales" and "Daily refunds", both showing amount by day from sales and returns respectively. ` +
					`Title their tables "Daily sales details" and "Refund details" and show day then amount. ` +
					`End with a bar chart "Regional revenue" of sales amount by region and its table "Regional detail" showing region, order count and amount in that order. ` +
					`Reuse the same data within each pair.`,
			},
			want: DocumentPatch{Title: "Board pack", Put: board},
		},
		{
			name: "insert-and-reorder", group: "edit",
			goal: DocumentGoal{
				Document: sales, Available: opaque,
				Instruction: `Rename this document to "Sales meeting". ` +
					`Begin with a new "Orders" metric for the total number of sales orders followed by a new "Revenue" metric for total sales amount. ` +
					`Move the existing sales chart and its table immediately after the metrics in that order. ` +
					`Drop Delivery risks, rename Warehouse coverage to "Warehouse reach", and keep the remaining notes in their original order with their contents unchanged. ` +
					`Keep the chart and table intact.`,
			},
			want: DocumentPatch{Title: "Sales meeting", Put: []DocumentBlock{board[1], board[0]}, Rename: map[string]string{"b1": "Warehouse reach"}, Remove: []string{"b4"}, Order: []string{"orders", "revenue", "salesChart", "salesTable", "b0", "b1", "b2", "b3", "b5", "b6", "b7"}},
		},
		{
			name: "rebind", group: "edit",
			goal: DocumentGoal{
				Document: sales, Available: []DocumentDefinition{returns, byRegion, total},
				Instruction: `Change both daily sales views in place to use the regional sales breakdown. ` +
					`Make the chart a bar chart of revenue by region titled "Regional revenue" and the table "Regional detail" with region, order count and amount in that order. ` +
					`Keep all other blocks untouched.`,
			},
			want: DocumentPatch{Put: []DocumentBlock{rebindLine, rebindTable}},
		},
		{
			name: "move-and-remove", group: "edit",
			goal: DocumentGoal{
				Document: sales,
				Instruction: `Rename the document to "Operating review". ` +
					`Move the daily sales table to the very top and its chart immediately after it. ` +
					`Remove Marketing costs. ` +
					`Preserve all other content and relative order.`,
			},
			want: DocumentPatch{Title: "Operating review", Remove: []string{"b6"}, Order: []string{"salesTable", "salesChart", "b0", "b1", "b2", "b3", "b4", "b5", "b7"}},
		},
		{
			name: "combine-edits", group: "edit",
			goal: DocumentGoal{
				Document: sales,
				Instruction: `Keep titles and order. ` +
					`Switch the sales chart to bars, show amount before day in its table, and replace the Regional outlook body with exactly "The regional review is complete." Leave everything else untouched.`,
			},
			want: DocumentPatch{Put: []DocumentBlock{bar, reversed, revised}},
		},
		{
			name: "extend", group: "edit",
			goal: DocumentGoal{
				Document: sales, Available: []DocumentDefinition{returns, byRegion, total},
				Instruction: `Append two blocks, a line chart "Daily refunds" showing returned amount by day, then a table "Refund details" with day and returned amount in that order. ` +
					`Rename the existing sales chart to "Gross sales". ` +
					`Preserve everything else.`,
			},
			want: DocumentPatch{Rename: map[string]string{line.ID: "Gross sales"}, Put: []DocumentBlock{refundChart, refundTable}},
		},
		{
			name: "long-edit", group: "edit",
			goal: DocumentGoal{
				Document: long,
				Instruction: `Change only Monday to Friday in the Partner pipeline note. ` +
					`Also rename Sales pipeline to "Direct pipeline" and switch the daily sales chart to bars. ` +
					`Keep all other content and order exactly as they are.`,
			},
			want: DocumentPatch{Rename: map[string]string{"b0": "Direct pipeline"}, Put: []DocumentBlock{updated, bar}},
		},
		{
			name: "shared-region", group: "controls",
			goal: DocumentGoal{Available: filtered, Defaults: defaults, Instruction: `Create "Regional pulse". Start with a "Region" dropdown offering East then West, initially East. Show a "Revenue" metric for total sales amount, a "Daily sales" line chart of sales amount by day, then "Daily sales details" with day and sales amount in that order. All three views follow the dropdown. Use exactly four blocks.`},
			want: DocumentPatch{Title: "Regional pulse", Put: []DocumentBlock{region, filteredMetric, filteredLine, filteredTable}},
		},
		{
			name: "mixed-types", group: "controls",
			goal: DocumentGoal{Available: []DocumentDefinition{qualified, total}, Instruction: `Create "Qualified orders" with three blocks. Start with a whole-number input "Minimum units" initially 12, then a checkbox "Paid" initially unchecked. Finish with an "Orders" metric counting sales orders matching both filters.`},
			want: DocumentPatch{Title: "Qualified orders", Put: []DocumentBlock{units, paid, qualifiedCount}},
		},
		{
			name: "independent-totals", group: "controls",
			goal: DocumentGoal{Available: []DocumentDefinition{total, customer}, Instruction: `Create "Customer review" in this order. A free text filter "Customer" starting at Acme, a decimal number input "Minimum amount" starting at 12.5, a "Matching revenue" metric summing sales amounts for the matching customer and threshold, and a "Revenue" metric showing total sales amount across all customers regardless of filters. No other blocks.`},
			want: DocumentPatch{Title: "Customer review", Put: []DocumentBlock{
				{ID: "name", Kind: "control", Title: "Customer", Control: &DocumentControl{Type: "text", Variable: "filter_customer", Default: "Acme"}},
				{ID: "min", Kind: "control", Title: "Minimum amount", Control: &DocumentControl{Type: "number", Variable: "filter_amount", Default: 12.5}},
				{ID: "match", Kind: "metric", Title: "Matching revenue", Source: customer.ID, Field: "sum_amount"}, metric}},
		},
		{
			name: "switch-region", group: "controls",
			goal: DocumentGoal{Document: interactive, Selected: region.ID, Instruction: `Make West the initial choice for this dropdown without changing its label, choices or their order.`},
			want: DocumentPatch{Put: []DocumentBlock{west}},
		},
		{
			name: "control-and-views", group: "controls",
			goal: DocumentGoal{Document: interactive, Instruction: `Add North at the end of the Region choices and make it the default. Change Daily sales to bars and put the amount first in Daily sales details. Keep everything else, including titles, as it is.`},
			want: DocumentPatch{Put: []DocumentBlock{north, filteredBar, filteredReverse}},
		},
		{
			name: "unfilter-pair", group: "controls",
			goal: DocumentGoal{Document: interactive, Available: []DocumentDefinition{daily, total}, Instruction: `Make the existing daily sales chart and table show all regions regardless of the Region filter. Keep the Revenue metric responding to the dropdown. Keep every block in place with the same title and formatting.`},
			want: DocumentPatch{Put: []DocumentBlock{line, table}},
		},
		{
			name: "remove-filter", group: "controls",
			goal: DocumentGoal{Document: interactive, Available: []DocumentDefinition{daily, total}, Instruction: `Remove the Region dropdown and make the Revenue metric, sales chart and sales table show all regions. Preserve each view in place including its title and leave all notes unchanged.`},
			want: DocumentPatch{Remove: []string{region.ID}, Put: []DocumentBlock{metric, line, table}},
		},
		{
			name: "bind-existing", group: "controls",
			goal: DocumentGoal{Document: sales, Available: filtered, Defaults: defaults, Instruction: `Append a "Region" dropdown with East and West in that order, starting on East. Make both existing daily sales views respond to it in place. Preserve their titles, axes and fields. Change nothing else.`},
			want: DocumentPatch{Put: []DocumentBlock{region, filteredLine, filteredTable}},
		},
	}, slices.Concat(spreadsheetCases(), formCases(), collaborationCases(), realtimeCases(), conversationCases(), investigationCases(), rollingCases(), maintenanceCases(), workspaceCases(), batchCases(), replayCases())...)
}

// Compare all bindings and content. Only new IDs are interchangeable.
// The compiler prunes unreferenced definitions on each revision.
func (c documentCase) check(got WorkDocument) error {
	if err := c.goal.Maintenance.CheckEdit(c.goal.Document, got); err != nil {
		return err
	}
	want, err := c.goal.Document.Apply(c.want, c.goal.Available)
	if err != nil {
		return fmt.Errorf("invalid oracle: %w", err)
	}
	if got.DocumentRef != want.DocumentRef || got.Title != want.Title || !reflect.DeepEqual(got.Period, want.Period) {
		return fmt.Errorf("wrong document, title, revision or period")
	}
	if len(got.Blocks) != len(want.Blocks) {
		return fmt.Errorf("got %d blocks, want %d", len(got.Blocks), len(want.Blocks))
	}
	if !slices.Equal(got.Definitions, want.Definitions) {
		return fmt.Errorf("source mismatch")
	}
	existing := func(id string) bool {
		return slices.ContainsFunc(c.goal.Document.Blocks, func(old DocumentBlock) bool { return old.ID == id })
	}
	for i, b := range want.Blocks {
		actual := got.Blocks[i]
		if !existing(b.ID) && !existing(actual.ID) {
			actual.ID = b.ID
			if b.Title == "" {
				actual.Title = ""
			}
		}
		// Compare the saved representation. Empty optional maps and slices
		// disappear on persistence, even if the model explicitly emitted them.
		if gotBlock, wantBlock := stringify(actual), stringify(b); gotBlock != wantBlock {
			return fmt.Errorf("block %d differs: got %s, want %s", i, gotBlock, wantBlock)
		}
	}
	if c.peer != nil {
		return c.checkConcurrent(got)
	}
	return nil
}

func TestDocumentCorpus(t *testing.T) {
	for _, c := range documentCases() {
		t.Run(c.name, func(t *testing.T) {
			d, err := c.goal.Document.Apply(c.want, c.goal.Available)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.check(d); err != nil {
				t.Fatal(err)
			}
			d.Blocks[0].Text += "unexpected modification"
			if c.check(d) == nil {
				t.Fatal("accepted changed content")
			}
		})
	}
}

// A structurally valid patch can still answer a different question. Exercise
// the grader with wrong bindings and valid but incorrect edits.
func TestDocumentCaseGrading(t *testing.T) {
	for _, c := range documentCases() {
		switch c.name {
		case "board-pack", "rebind", "move-and-remove", "insert-and-reorder":
		default:
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			d, err := c.goal.Document.Apply(c.want, c.goal.Available)
			if err != nil {
				t.Fatal(err)
			}
			switch c.name {
			case "board-pack":
				// Generated IDs are free, but swapping returned and sold amounts is wrong.
				for i := range d.Blocks {
					d.Blocks[i].ID = fmt.Sprintf("fresh%d", i)
				}
				if err := c.check(d); err != nil {
					t.Fatal(err)
				}
				d.Blocks[2].Source, d.Blocks[4].Source = d.Blocks[4].Source, d.Blocks[2].Source
			case "rebind":
				d.Blocks[8].ID = "unrelated"
			case "move-and-remove":
				d.Blocks[0], d.Blocks[1] = d.Blocks[1], d.Blocks[0]
			case "insert-and-reorder":
				d.Blocks[0].Field = "sum_amount"
			}
			if c.check(d) == nil {
				t.Fatal("accepted wrong result")
			}
		})
	}
}

package agent

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
)

func spreadsheetCases() []documentCase {
	type cells = map[string]any
	type labels = map[string]string
	sheet := func(id, title string, c cells, formats labels) DocumentBlock {
		return DocumentBlock{Kind: "spreadsheet", ID: id, Title: title, Sheet: &DocumentSheet{Cells: c, Formats: formats}}
	}
	regional := DocumentDefinition{"q81ccdd70591bc14a", `query { sales(order_by:{region:asc},limit:20){region sum_amount count_id} }`}
	byDay := salesDocFixture().Definitions[0]
	returns := DocumentDefinition{"qbd9216df97bf936b", `query { returns(order_by:{day:asc},limit:31){day sum_amount} }`}
	filtered := DocumentDefinition{"q67ec574adad8342a", `query Trend($filter_region:String!){sales(where:{region:{eq:$filter_region}},order_by:{day:asc},limit:31){day sum_amount}}`}
	local := sheet("budget", "Launch budget", cells{
		"A1": "Units", "B1": 120.0, "A2": "Price", "B2": 25.0, "A3": "Cost", "B3": 14.0, "A4": "Gross profit", "B4": "=B1*(B2-B3)", "A5": "Margin", "B5": "=IFERROR(B4/(B1*B2),0)",
	}, labels{"B4": "currency", "B5": "percent"})
	forecast := sheet("forecast", "Sales plan", cells{
		"A1": "Growth", "B1": 0.12, "A2": "Actual", "B2": "=SUM(Sales)", "A3": "Plan", "B3": "=ROUND(B2*(1+B1),2)",
	}, labels{"B1": "percent", "B2": "currency", "B3": "currency"})
	forecast.Source, forecast.Sheet.Ranges = byDay.ID, labels{"Sales": "sum_amount"}
	region := sheet("regions", "Regional target", cells{
		"A1": "East", "A2": "=SUMIF(Regions,A1,Revenue)", "A3": "=SUMIF(Regions,A1,Orders)", "A4": "=IFERROR(A2/A3,0)",
	}, labels{"A4": "currency"})
	region.Source, region.Sheet.Ranges = regional.ID, labels{"Regions": "region", "Revenue": "sum_amount", "Orders": "count_id"}
	scenarios := sheet("scenarios", "Scenario ladder", cells{
		"A1": 800.0, "B1": 0.05, "C1": 0.1, "D1": 0.2, "B2": "=$A$1*(1+B1)", "C2": "=$A$1*(1+C1)", "D2": "=$A$1*(1+D1)", "A3": "=AVERAGE(B2:D2)", "A4": "=MAX(B2:D2)-MIN(B2:D2)",
	}, labels{"B1": "percent", "C1": "percent", "D1": "percent"})
	base := salesDocFixture()
	base.Blocks = append(base.Blocks, local, forecast, region, scenarios)
	base.Definitions = append(base.Definitions, regional)
	create := func(name, title, instruction string, defs []DocumentDefinition, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "sheets", goal: DocumentGoal{Available: defs, Instruction: instruction}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	edit := func(name, instruction string, edits []DocumentSheetEdit) documentCase {
		return documentCase{name: name, group: "sheets", goal: DocumentGoal{Document: base, Instruction: instruction}, want: DocumentPatch{Sheets: edits}}
	}
	selected := edit("selected-margin", "Change unit cost to 15.75. Add Break-even as the label in A6 and in B6 calculate the number of units needed to cover fixed costs of 400 at the current unit profit, rounding up to whole units. Use integer formatting on B6. Preserve the rest.", []DocumentSheetEdit{{ID: "budget", Cells: cells{"B3": 15.75, "A6": "Break-even", "B6": "=ROUNDUP(400/(B2-B3),0)"}, Formats: labels{"B6": "integer"}}})
	selected.goal.Selected = local.ID
	filter := DocumentBlock{ID: "filter", Kind: "control", Title: "Region", Control: &DocumentControl{Type: "select", Variable: "filter_region", Options: []string{"East", "West"}, Default: "East"}}
	filterPlan := forecast
	filterPlan.Source = filtered.ID
	filterTable := base.Blocks[9]
	filterTable.Source = filtered.ID
	bind := edit("bind-forecast", "Append a Region dropdown, East then West, starting on East. Make Sales plan and Daily sales details follow it. Keep Daily sales chart unfiltered and preserve all formulas, formats and other content.", nil)
	bind.goal.Available = []DocumentDefinition{filtered}
	bind.goal.Defaults = map[string]map[string]any{filtered.ID: {"filter_region": "East"}}
	bind.want.Put = []DocumentBlock{filter, filterPlan, filterTable}
	shift := edit("switch-forecast-source", "Retitle Sales plan to Returns plan. Change just its underlying feed to daily returns instead of daily sales. Keep the existing range name, formulas and all formatting. Do not change the chart or table.", nil)
	shift.goal.Available = []DocumentDefinition{returns}
	updated := forecast
	updated.Source, updated.Title = returns.ID, "Returns plan"
	shift.want.Put = []DocumentBlock{updated}
	return []documentCase{
		create("launch-economics", "Launch", "Create Launch with one local spreadsheet titled Launch budget. In A1 through A5 label the rows Units, Price, Cost, Gross profit, Margin. In column B use 120 units, price 25, cost 14. Calculate gross profit and profit as a fraction of revenue from those cells, returning zero for division errors. Only format B4 as currency and B5 as percent.", nil, local),
		create("forecast-and-chart", "Outlook", "Create Outlook with a Daily sales line chart of sales amount by day followed by a spreadsheet titled \"Sales plan\" sharing the daily sales. Name the live amount column Sales. A1:A3 labels are Growth, Actual, Plan. B1 starts at 12%, B2 totals Sales, B3 applies B1 growth to B2 rounded to two decimals. Format B1 as percent and B2:B3 as currency. Nothing else.", []DocumentDefinition{byDay, returns}, base.Blocks[8], forecast),
		create("regional-unit-economics", "Territories", "Create Territories with just one spreadsheet titled \"Regional target\". Name the live region, sales amount and order count columns Regions, Revenue and Orders respectively. A1 starts at East. A2 and A3 calculate the total revenue and order count for the region in A1. A4 divides A2 by A3, returning zero if it fails. Only format A4 as currency. No labels or other cells.", []DocumentDefinition{byDay, regional}, region),
		create("sensitivity", "Options", "Create Options with a single local spreadsheet Scenario ladder. Put the base of 800 in A1 and growth assumptions 5%, 10%, 20% across B1:D1 formatted as percentages. In B2:D2 compute the base grown by each assumption. Put the mean of those three projections in A3 and the difference between the highest and lowest in A4. No labels or other formatting.", nil, scenarios),
		selected,
		edit("scenario-delta", "In Scenario ladder change the central growth rate to 15%. Add the label Upside in A5 and in B5 calculate the highest projection minus the mean in A3. Show B5 as currency and keep everything else.", []DocumentSheetEdit{{ID: "scenarios", Cells: cells{"C1": 0.15, "A5": "Upside", "B5": "=MAX(B2:D2)-A3"}, Formats: labels{"B5": "currency"}}}),
		edit("two-sheet-update", "Change Sales plan growth to 8% and add a downside case labelled Downside in A4. Compute B4 as actual less that growth rate, rounded to cents, and format B4 as currency. Also change the target region in Regional target to West. Preserve all other cells and blocks.", []DocumentSheetEdit{{ID: "forecast", Cells: cells{"B1": 0.08, "A4": "Downside", "B4": "=ROUND(B2*(1-B1),2)"}, Formats: labels{"B4": "currency"}}, {ID: "regions", Cells: cells{"A1": "West"}}}),
		edit("clear-and-format", "In Launch budget clear the entire Margin row including its formatting. Change Price to 27.5, and format both Price and Cost inputs as currency. Leave the other cells and documents alone.", []DocumentSheetEdit{{ID: "budget", Cells: cells{"A5": nil, "B5": nil, "B2": 27.5}, Formats: labels{"B5": "general", "B2": "currency", "B3": "currency"}}}),
		edit("conditional-budget", "In Launch budget, add a checkbox value TRUE in B6 and the label Include freight in A6. Add Freight per unit in A7 and 2.5 in B7. Change the existing gross profit formula to subtract freight per unit from unit profit only if B6 is true. Keep the Margin formula and all formatting unchanged. Do not add a separate control.", []DocumentSheetEdit{{ID: "budget", Cells: cells{"A6": "Include freight", "B6": true, "A7": "Freight per unit", "B7": 2.5, "B4": "=B1*(B2-B3-IF(B6,B7,0))"}}}),
		edit("region-share", "In Regional target add a calculation in A5 dividing the current region revenue in A2 by total revenue from the live range, with zero on error. Display A5 as a percentage. Set the region to West. Nothing else changes.", []DocumentSheetEdit{{ID: "regions", Cells: cells{"A1": "West", "A5": "=IFERROR(A2/SUM(Revenue),0)"}, Formats: labels{"A5": "percent"}}}),
		bind, shift,
	}
}

type sheetPair struct {
	Actual   *DocumentSheet `json:"actual"`
	Expected *DocumentSheet `json:"expected"`
}

// Changed formulas can have different equivalent spellings. Existing
// formulas, formatting, ranges, cell types and all other content stay exact.
func (c documentCase) checkCalculatedSheets(ctx context.Context, got WorkDocument) error {
	want, err := c.goal.Document.Apply(c.want, c.goal.Available)
	if err != nil || len(want.Blocks) != len(got.Blocks) {
		return c.check(got)
	}
	var pairs []sheetPair
	got.Blocks = append([]DocumentBlock(nil), got.Blocks...)
	for i, b := range want.Blocks {
		actual := got.Blocks[i].Sheet
		if b.Sheet == nil || actual == nil {
			continue
		}
		var old *DocumentSheet
		for _, prev := range c.goal.Document.Blocks {
			if prev.ID == b.ID {
				old = prev.Sheet
			}
		}
		normalized := *actual
		normalized.Cells = maps.Clone(actual.Cells)
		for addr, x := range b.Sheet.Cells {
			formula, _ := x.(string)
			other, _ := actual.Cells[addr].(string)
			if strings.HasPrefix(formula, "=") && strings.HasPrefix(other, "=") && (old == nil || old.Cells[addr] != x) {
				normalized.Cells[addr] = formula
			}
		}
		got.Blocks[i].Sheet = &normalized
		if !reflect.DeepEqual(old, b.Sheet) || old == nil || b.Source != "" {
			pairs = append(pairs, sheetPair{actual, b.Sheet})
		}
	}
	if err := c.check(got); err != nil {
		return err
	}
	return compareSheets(ctx, pairs)
}

func compareSheets(ctx context.Context, pairs []sheetPair) error {
	if len(pairs) == 0 {
		return fmt.Errorf("missing spreadsheet comparison")
	}
	rows := []map[string]any{
		{"region": "East", "day": "2026-01-01", "sum_amount": 125.75, "count_id": 4},
		{"region": "West", "day": "2026-01-02", "sum_amount": 320, "count_id": 6},
		{"region": "North", "day": "2026-01-03", "sum_amount": 10.2, "count_id": 3},
	}
	changed := []map[string]any{
		{"region": "West", "day": "2026-01-02", "sum_amount": 42.37, "count_id": 6},
		{"region": "East", "day": "2026-01-01", "sum_amount": 255.34, "count_id": 1},
	}
	for _, p := range pairs {
		probe := func(data []map[string]any, change map[string]any) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			got, err := p.Actual.edited(DocumentSheetEdit{Cells: change}).Calculate(data)
			if err != nil {
				return err
			}
			want, err := p.Expected.edited(DocumentSheetEdit{Cells: change}).Calculate(data)
			if err != nil {
				return err
			}
			if len(got.Errors) > 0 || len(want.Errors) > 0 {
				return fmt.Errorf("cell error %v, expected %v", got.Errors, want.Errors)
			}
			for addr, w := range want.Values {
				g := got.Values[addr]
				if g == w {
					continue
				}
				a, ok := g.(float64)
				b, isNumber := w.(float64)
				if !ok || !isNumber || math.Abs(a-b) > 1e-9*math.Max(1, math.Abs(b)) {
					return fmt.Errorf("cell %s got %v, want %v after %v", addr, g, w, change)
				}
			}
			return nil
		}
		if err := probe(rows, nil); err != nil {
			return err
		}
		if err := probe(changed, nil); err != nil {
			return err
		}
		// Empty reads and zero inputs distinguish a protected division
		// from an unguarded ratio that happens to work on both datasets.
		if len(p.Expected.Ranges) > 0 {
			if err := probe(nil, nil); err != nil {
				return fmt.Errorf("empty source: %w", err)
			}
		}
		for addr, x := range p.Expected.Cells {
			var value any
			switch v := x.(type) {
			case float64:
				value = v*0.63 + 0.037
				if err := probe(rows, map[string]any{addr: 0.0}); err != nil {
					return err
				}
			case bool:
				value = !v
			case string:
				if v == "East" || v == "West" {
					value = "North"
				}
			}
			if value != nil {
				if err := probe(rows, map[string]any{addr: value}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

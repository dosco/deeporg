package agent

import (
	"context"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/dosco/graphjin/core/v4"
)

// The columns ride on the execution result for display hints but are never
// serialized, so the model's view of a tool result does not change.
func TestDisplayColumnsNeverReachTheModel(t *testing.T) {
	out := executeResult{
		Data:    map[string]any{"accounts": []any{map[string]any{"id": 1}}},
		Columns: []core.ResultColumn{{Path: "accounts.id", Root: "accounts", Name: "id", Role: "key"}},
	}
	if view := dumpAXValue(normalizeValue(out)); strings.Contains(view, "role") || strings.Contains(view, "columns") {
		t.Fatalf("the model would see display columns: %s", view)
	}
	if got := executionColumns(out); len(got) != 1 {
		t.Fatalf("columns lost: %v", got)
	}
}

func TestDisplayKindFollowsTheColumnRoles(t *testing.T) {
	col := func(name, role string) DisplayColumn { return DisplayColumn{Name: name, Role: role} }
	for _, test := range []struct {
		name    string
		columns []DisplayColumn
		rows    int
		want    string
	}{
		{"one total", []DisplayColumn{col("count_id", "measure"), col("sum_mrr_cents", "measure")}, 1, "value"},
		{"label against a measure", []DisplayColumn{col("id", "key"), col("name", "text"), col("mrr_cents", "measure")}, 3, "bar"},
		{"measure over time", []DisplayColumn{col("day", "time"), col("count_id", "measure")}, 7, "line"},
		{"name and status", []DisplayColumn{col("name", "text"), col("status", "text"), col("mrr_cents", "measure")}, 3, "bar"},
		{"too many bars", []DisplayColumn{col("name", "text"), col("mrr_cents", "measure")}, 40, "table"},
	} {
		hint := DisplayHint{Columns: test.columns, RowCount: test.rows}
		for i := 0; i < test.rows; i++ {
			hint.Rows = append(hint.Rows, map[string]any{"name": i, "status": "active"})
		}
		if got, _ := hint.displayKind(); got != test.want {
			t.Errorf("%s: kind = %s, want %s", test.name, got, test.want)
		}
	}
}

func TestDisplayHintsCarryTheRowsTheyDescribe(t *testing.T) {
	columns := []core.ResultColumn{
		{Path: "accounts.name", Root: "accounts", Name: "name", Type: "text", Role: "text"},
		{Path: "accounts.mrr_cents", Root: "accounts", Name: "mrr_cents", Type: "integer", Role: "measure"},
		{Path: "accounts.plan.name", Root: "accounts", Name: "name", Type: "text", Role: "text"},
	}
	data := map[string]any{"accounts": []any{map[string]any{"name": "Meridian", "mrr_cents": 480000}, map[string]any{"name": "Solvex", "mrr_cents": 610000}}}
	hints := buildDisplayHints(columns, data)
	if len(hints) != 1 || hints[0].Root != "accounts" || hints[0].RowCount != 2 || len(hints[0].Rows) != 2 {
		t.Fatalf("hints = %+v", hints)
	}
	if names := []string{hints[0].Columns[0].Name, hints[0].Columns[2].Name}; names[0] != "name" || names[1] != "plan.name" {
		t.Fatalf("column names = %v, want paths inside a row", names)
	}
}

func TestLeadCarriesItsQuestionsDisplay(t *testing.T) {
	question := "How many open tickets are there?"
	client := &scriptedLeadClient{responses: []ax.Value{
		leadToolCall("c1", question),
		leadReply(StatusAnswered, "There are 2 open tickets."),
	}}
	hint := DisplayHint{Root: "tickets", Kind: "value", Columns: []DisplayColumn{{Name: "count_id", Role: "measure"}}, Rows: []any{map[string]any{"count_id": 2}}, RowCount: 1}
	lead := newTestLead(t, Config{}, client, func(context.Context, DelegateRequest) (Response, error) {
		resp := leadTestAnswers[question]
		resp.Display = []DisplayHint{hint}
		return resp, nil
	})
	resp, err := lead.Run(context.Background(), Request{Instruction: "open tickets?"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Display) != 1 || resp.Display[0].Question != question || resp.Display[0].Kind != "value" {
		t.Fatalf("display = %+v", resp.Display)
	}
}

// SQLite keeps dates in TEXT columns; the values, not the declared type,
// make them a time.
func TestDisplayHintsReadDatesStoredAsText(t *testing.T) {
	columns := []core.ResultColumn{
		{Path: "invoices.due_at", Root: "invoices", Name: "due_at", Type: "text", Role: "text"},
		{Path: "invoices.amount_cents", Root: "invoices", Name: "amount_cents", Type: "integer", Role: "measure"},
		{Path: "invoices.status", Root: "invoices", Name: "status", Type: "text", Role: "text"},
	}
	data := map[string]any{"invoices": []any{
		map[string]any{"due_at": "2026-11-04", "amount_cents": 30000, "status": "paid"},
		map[string]any{"due_at": "2026-11-03T09:30:00Z", "amount_cents": 140000, "status": "paid"},
		map[string]any{"due_at": nil, "amount_cents": 1, "status": "paid"},
	}}
	hints := buildDisplayHints(columns, data)
	if len(hints) != 1 || hints[0].Columns[0].Role != "time" || hints[0].Columns[2].Role != "text" {
		t.Fatalf("columns = %+v", hints[0].Columns)
	}
	if hints[0].Kind != "table" {
		t.Fatalf("a time, a measure and a label is a table, got %s", hints[0].Kind)
	}
	if hints := buildDisplayHints(columns[:2], data); hints[0].Kind != "line" {
		t.Fatalf("dates against a measure = %s, want line", hints[0].Kind)
	}
	data["invoices"] = append(data["invoices"].([]any), map[string]any{"due_at": "soon", "amount_cents": 2})
	if hints := buildDisplayHints(columns[:2], data); hints[0].Columns[0].Role != "text" {
		t.Fatalf("one non-date value keeps the column text: %+v", hints[0].Columns)
	}
}

func TestBarLabelRequiresAnUnambiguousCategory(t *testing.T) {
	name := DisplayColumn{Name: "account.name", Role: "text"}
	city := DisplayColumn{Name: "city", Role: "text"}
	state := DisplayColumn{Name: "state", Role: "text"}
	ref := DisplayColumn{Name: "owner_id", Role: "reference"}
	rows := []any{
		map[string]any{"account": map[string]any{"name": "A"}, "city": "Portland", "state": "OR", "owner_id": 1},
		map[string]any{"account": map[string]any{"name": "B"}, "city": "Seattle", "state": "WA", "owner_id": 2},
	}
	for _, tc := range []struct {
		columns []DisplayColumn
		want    string
	}{
		{[]DisplayColumn{city, state, name, ref}, "account.name"},
		{[]DisplayColumn{ref, city}, "city"},
		{[]DisplayColumn{city, state}, ""},
		{[]DisplayColumn{ref}, "owner_id"},
	} {
		if got := barLabel(tc.columns, rows); got != tc.want {
			t.Errorf("%v: label = %q, want %q", tc.columns, got, tc.want)
		}
	}
	for _, invalid := range []any{nil, "  ", " Portland ", []any{"Seattle"}, map[string]any{"id": 1}} {
		rows[1].(map[string]any)["city"] = invalid
		if got := barLabel([]DisplayColumn{city}, rows); got != "" {
			t.Errorf("used %v as a category", invalid)
		}
	}
}

func TestDisplayPreservesExtraColumnsAndRankedTables(t *testing.T) {
	cols := []core.ResultColumn{
		{Root: "accounts", Path: "accounts.plan", Role: "text"},
		{Root: "accounts", Path: "accounts.mrr_cents", Role: "measure"},
		{Root: "accounts", Path: "accounts.name", Role: "text"},
	}
	a := map[string]any{"plan": "premium", "mrr_cents": 12400, "name": "A"}
	b := map[string]any{"plan": "premium", "mrr_cents": 10000, "name": "B"}
	hint := buildDisplayHints(cols, map[string]any{"accounts": []any{a, b}})[0]
	if hint.Kind != "bar" || hint.Label != "name" || len(hint.Columns) != 3 || rowValue(hint.Rows[0], "mrr_cents") != 12400 {
		t.Fatalf("unexpected display: %+v", hint)
	}
	ranked := RankedDisplay(cols, "accounts", []map[string]any{a, b})[0]
	if ranked.Kind != "table" || ranked.Label != "" {
		t.Fatalf("ranked display: %+v", ranked)
	}
}

func TestDisplaySchemaUnitsSurviveAliases(t *testing.T) {
	for _, tc := range []struct{ source, alias, aggregate, want string }{
		{"mrr_cents", "monthly_amount", "", "cents"},
		{"total_eur_cents", "total", "sum", "eur_cents"},
		{"amount_pence", "average", "avg", "pence"},
		{"amount_cents", "count_amount_cents", "count", "number"},
		{"units", "amount_cents", "", "number"},
		{"seats", "sold", "", ""},
		{"cases_all", "cases", "", ""},
		{"price_chf_cents", "offer", "min", "chf_cents"},
		{"weight_grams", "weight", "sum", ""},
		{"fee_minor_units", "service_charge", "avg", "minor_units"},
	} {
		col := core.ResultColumn{Root: "rows", Path: "rows." + tc.alias, SourceName: tc.source, Name: tc.alias, Role: "measure", Aggregate: tc.aggregate}
		hint := buildDisplayHints([]core.ResultColumn{col}, map[string]any{"rows": []any{map[string]any{tc.alias: 321}}})[0]
		if got := hint.Columns[0]; got.Unit != tc.want || got.Name != tc.alias {
			t.Errorf("%+v: got %+v", tc, got)
		}
	}
}

func TestCurrencyIsContextOnlyWhenConsistent(t *testing.T) {
	code := displayUnit(core.ResultColumn{SourceName: "currency_code", Name: "denomination", Role: "text"})
	if code != "currency_code" {
		t.Fatalf("aliased currency: %q", code)
	}
	h := DisplayHint{RowCount: 2, Columns: []DisplayColumn{{Name: "name", Role: "text"}, {Name: "currency_code", Role: "text"}, {Name: "amount_cents", Role: "measure"}}}
	h.Rows = []any{map[string]any{"name": "A", "currency_code": "EUR"}, map[string]any{"name": "B", "currency_code": "EUR"}}
	if kind, label := h.displayKind(); kind != "bar" || label != "name" {
		t.Fatalf("kind %s, label %s", kind, label)
	}
	h.Columns[0].Role = "time"
	if kind, _ := h.displayKind(); kind != "line" {
		t.Fatalf("kind %s", kind)
	}
	h.Rows[1].(map[string]any)["currency_code"] = "GBP"
	if kind, _ := h.displayKind(); kind != "table" {
		t.Fatalf("mixed currency chart: %s", kind)
	}
}

func TestDisplayCurrencyOnlyFillsUnspecifiedUnits(t *testing.T) {
	hints := []DisplayHint{
		{Columns: []DisplayColumn{{Unit: "cents"}, {Unit: "minor_units"}, {Unit: "major_units"}, {Unit: "eur_cents"}, {Unit: "pence"}, {Unit: "number"}, {Name: "weight"}}},
		{Columns: []DisplayColumn{{Name: "price", Unit: "minor_units"}, {Name: "denomination", Unit: "currency_code"}}},
	}
	applyDisplayCurrency(hints, "")
	applyDisplayCurrency(hints, "not-a-code")
	if hints[0].Columns[0].Unit != "cents" {
		t.Fatal("unexpected default currency")
	}
	applyDisplayCurrency(hints, "cad")
	for i, want := range []string{"cad_cents", "cad_minor_units", "cad_major_units", "eur_cents", "pence", "number", ""} {
		if got := hints[0].Columns[i].Unit; got != want {
			t.Errorf("column %d: got %s, want %s", i, got, want)
		}
	}
	if hints[1].Columns[0].Unit != "minor_units" {
		t.Fatal("overrode the returned currency")
	}
}

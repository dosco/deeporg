package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentSheetPatches(t *testing.T) {
	c := spreadsheetCases()[4]
	old := c.goal.Document
	before, _ := json.Marshal(old)
	if !c.want.targetsOnly("budget") || c.want.targetsOnly("forecast") {
		t.Fatal("selected scope")
	}
	d, err := old.Apply(c.want, nil)
	if err != nil || d.Blocks[10].Sheet.Cells["B3"] != 15.75 || d.Blocks[10].Sheet.Formats["B6"] != "integer" {
		t.Fatal(d, err)
	}
	after, _ := json.Marshal(old)
	if string(before) != string(after) {
		t.Fatal("revision mutated")
	}
	if strings.Contains(stringify(documentCandidates(old.Blocks)), "ROUND") {
		t.Fatal("selector received formulas")
	}
	for _, e := range []DocumentPatch{
		{Sheets: []DocumentSheetEdit{{ID: "missing", Cells: map[string]any{"A1": true}}}},
		{Sheets: []DocumentSheetEdit{{ID: "salesChart", Cells: map[string]any{"A1": true}}}},
		{Sheets: c.want.Sheets, Rename: map[string]string{"budget": "test"}},
		{Sheets: c.want.Sheets, Remove: []string{"budget"}},
		{Sheets: c.want.Sheets, Put: []DocumentBlock{old.Blocks[10]}},
	} {
		if _, err = old.Apply(e, nil); err == nil {
			t.Fatal("accepted conflicting edit", e)
		}
	}
	for _, x := range []string{"=1+TODAY()", "=WEBSERVICE(A1)", "=Sheet2!A1", "=SUM(A:A)", "=SUM(A1:Z101)", "=SUM(B1:AA9)", "=RAND()", "=INDIRECT(A1)", "=SEQUENCE(10000)", "=HYPERLINK(A1,B1)", "="} {
		if _, err := (DocumentSheet{Cells: map[string]any{"D1": x}}).Calculate(nil); err == nil {
			t.Error("accepted", x)
		}
	}
	for _, x := range []string{`=IF(A1,"yes!","no")`, "=SUM(A1:B100)", "=ROUND($B$2*(1+$C1),2)", "=DATE(2026,5,30)", "=LOG10(100)"} {
		if _, err := (DocumentSheet{Cells: map[string]any{"D1": x}}).Calculate(nil); err != nil {
			t.Error("rejected", x, err)
		}
	}
	for _, edit := range []DocumentSheetEdit{
		{Cells: map[string]any{"AA1": nil}}, {Cells: map[string]any{"A1": []int{5}}}, {Cells: map[string]any{"B2": "=NOW()"}}, {Formats: map[string]string{"D3": "unknown"}},
	} {
		edit.ID = "budget"
		if _, err := old.Apply(DocumentPatch{Sheets: []DocumentSheetEdit{edit}}, nil); err == nil {
			t.Error("accepted", edit)
		}
	}
	for _, ranges := range []map[string]string{nil, {"A1": "day"}, {"Sales": "missing"}, {"Sales": "day", "sales": "sum_amount"}} {
		b := old.Blocks[11]
		sheet := *b.Sheet
		sheet.Ranges = ranges
		b.Sheet = &sheet
		if _, err := old.Apply(DocumentPatch{Put: []DocumentBlock{b}}, nil); err == nil {
			t.Error("accepted", ranges)
		}
	}
	if got := documentDependencies(old, old.Blocks[11:12]); !reflect.DeepEqual(got, []DocumentBlock{old.Blocks[8], old.Blocks[9], old.Blocks[11]}) {
		t.Fatal("missing shared views", got)
	}
}

func TestDocumentSheetGrading(t *testing.T) {
	for _, c := range spreadsheetCases() {
		d, err := c.goal.Document.Apply(c.want, c.goal.Available)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.checkCalculatedSheets(t.Context(), d); err != nil {
			t.Fatal(c.name, err)
		}
		if c.name == "launch-economics" || c.name == "regional-unit-economics" {
			sheet := d.Blocks[0].Sheet.edited(DocumentSheetEdit{})
			d.Blocks[0].Sheet = sheet
			if c.name == "launch-economics" {
				sheet.Cells["B5"] = "=B4/(B1*B2)"
			} else {
				sheet.Cells["A4"] = "=A2/A3"
			}
			if err := c.checkCalculatedSheets(t.Context(), d); err == nil {
				t.Fatal(c.name, "unguarded division accepted")
			}
		}
		if c.name != "forecast-and-chart" {
			continue
		}
		sheet := d.Blocks[1].Sheet.edited(DocumentSheetEdit{})
		d.Blocks[1].Sheet = sheet
		sheet.Cells["B3"] = "=ROUND((1+B1)*B2,2)"
		if err := c.checkCalculatedSheets(t.Context(), d); err != nil {
			t.Fatal("equivalent formula rejected", err)
		}
		sheet.Cells["B3"] = "=ROUND(1.12*B2,2)"
		if err := c.checkCalculatedSheets(t.Context(), d); err == nil {
			t.Fatal("hardcoded assumption accepted")
		}
	}
}

func TestDocumentFormulaValues(t *testing.T) {
	sheet := DocumentSheet{Cells: map[string]any{
		"A1": 3.0, "A2": 5.0, "A3": "=SUM(A1:A2)", "A4": "=ROUND(-1.005,2)", "A5": "=IF(FALSE,1/0,A3)",
		"B1": "=DATE(2026,5,31)", "B2": "=MONTH(B1)", "B3": "=IFERROR(B4,9)", "B4": "=1/0",
		"C1": `=SUMIF(Labels,"open",Volumes)`, "C2": `=COUNTIF(Volumes,">1")`, "C3": "=COUNTA(A1:A6)", "C4": "=SUMPRODUCT(Volumes,Volumes)",
	}, Ranges: map[string]string{"Labels": "status", "Volumes": "count_id"}}
	r, err := sheet.Calculate([]map[string]any{{"status": "closed", "count_id": 1}, {"status": "open", "count_id": 2}})
	if err != nil || len(r.Errors) != 1 || r.Errors["B4"] != "#DIV/0!" {
		t.Fatal(r, err)
	}
	for addr, v := range map[string]any{"A3": 8.0, "A4": -1.01, "A5": 8.0, "B2": 5.0, "B3": 9.0, "C1": 2.0, "C2": 1.0, "C3": 5.0, "C4": 5.0} {
		if r.Values[addr] != v {
			t.Error(addr, r.Values[addr], v)
		}
	}
	sheet.Cells = map[string]any{"B1": "=SUM(A1:Z100)"}
	if _, err := sheet.Calculate(nil); err == nil {
		t.Error("range cycle")
	}
	sheet.Cells = map[string]any{"B1": "=IF(FALSE,B1,0)"}
	if _, err := sheet.Calculate(nil); err == nil {
		t.Error("hidden cycle")
	}
	sheet.Cells = map[string]any{"B1": "=SUM(" + strings.Repeat("A2:Z100,", 43) + "A2:Z100)"}
	if _, err := sheet.Calculate(nil); err == nil {
		t.Error("oversized work")
	}
}

func TestDocumentFormulaLimits(t *testing.T) {
	sheet := DocumentSheet{Cells: map[string]any{"A1": "=SUM(Volumes)"}, Ranges: map[string]string{"Volumes": "amount"}}
	if _, err := sheet.Calculate([]map[string]any{{"amount": strings.Repeat("x", 4097)}}); err == nil {
		t.Fatal("oversized range value accepted")
	}
	// Put dependencies first, so a traversal using cached values alone
	// would miss the maximum depth.
	sheet = DocumentSheet{Cells: map[string]any{"A1": "=1"}}
	for i := 2; i <= 64; i++ {
		sheet.Cells[fmt.Sprintf("A%d", i)] = fmt.Sprintf("=A%d+1", i-1)
	}
	if got, err := sheet.Calculate(nil); err != nil || got.Values["A64"] != 64.0 {
		t.Fatal(got, err)
	}
	sheet.Cells["A65"] = "=A64+1"
	if _, err := sheet.Calculate(nil); err == nil {
		t.Fatal("too many dependent cells accepted")
	}
}

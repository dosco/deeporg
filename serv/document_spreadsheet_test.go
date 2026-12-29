package serv

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestDocumentForecast(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES(1,'open','2026-05-03'),(2,'closed','2026-05-01'),(3,'open','2026-05-03')"); err != nil {
		t.Fatal(err)
	}
	run := func(cmd documentCommand) documentView {
		t.Helper()
		v, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatal(cmd.Action, err)
		}
		return v.(documentView)
	}
	raw, err := os.ReadFile("testdata/documents/order-forecast.json")
	if err != nil {
		t.Fatal(err)
	}
	var cmd documentCommand
	if err = json.Unmarshal(raw, &cmd); err != nil {
		t.Fatal(err)
	}
	created := run(cmd)
	check := func(v documentView, open, plan, total float64) {
		t.Helper()
		result := v.Snapshot.Sheets["forecast"]
		if len(result.Errors) != 0 || result.Values["B3"] != open || result.Values["B4"] != plan || result.Values["B5"] != total || len(v.Snapshot.Results) != 1 {
			t.Fatal(v.Snapshot)
		}
	}
	check(created, 2, 3, 3)
	if len(created.evidence) != 1 {
		t.Fatal("sheet and table did not share a single read")
	}
	receipt, _ := json.Marshal(documentSaveReceipt(created.Document, gjagent.DocumentRequest{Tool: "create_document"}))
	if strings.Contains(string(receipt), "SUMIF") || strings.Contains(string(receipt), "open") {
		t.Fatal("local cells leaked to lead", string(receipt))
	}
	ref := created.Document.DocumentRef
	frozen := run(documentCommand{Action: "capture", DocumentRef: ref, Digest: created.Snapshot.Digest})
	edit := documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Sheets: []gjagent.DocumentSheetEdit{{ID: "forecast", Cells: map[string]any{"B2": 1.0}}}}}
	revised := run(edit)
	check(revised, 2, 4, 3)
	if revised.Head != 2 || revised.Document.Blocks[0].Sheet.Cells["B1"] != "open" {
		t.Fatal(revised.Document)
	}
	if _, err = s.documentCommand(ctx, "", edit); !errors.Is(err, errDocumentConflict) {
		t.Fatal("stale edit accepted", err)
	}
	// Sorting changes as a new status arrives. Formulas still refer to the chosen category.
	if _, err = db.Exec("INSERT INTO orders(id,status,updated_at) VALUES(4,'approved','2026-05-04'),(5,'open','2026-05-04')"); err != nil {
		t.Fatal(err)
	}
	check(run(documentCommand{Action: "live", DocumentRef: revised.Document.DocumentRef}), 3, 6, 5)
	historical := documentCommand{Action: "frozen", DocumentRef: ref, Capture: frozen.Capture}
	check(run(historical), 2, 3, 3)
	if _, err = s.documentCommand(f.scoped(t, f.reader), "", historical); !errors.Is(err, errDocumentAccess) {
		t.Fatal("disclosed spreadsheet", err)
	}
	edit.DocumentRef = revised.Document.DocumentRef
	for _, formula := range []string{"=B4+B2", "=WEBSERVICE(B1)", "=SUM(Unknown)"} {
		edit.Patch.Sheets[0].Cells["B2"] = formula
		if _, err = s.documentCommand(ctx, "", edit); err == nil {
			t.Fatal("accepted", formula)
		}
	}
	check(run(documentCommand{Action: "live", DocumentRef: revised.Document.DocumentRef}), 3, 6, 5)
}

func TestDocumentLocalSheet(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	var c documentCommand
	if err := json.Unmarshal([]byte(`{"action":"create","patch":{"title":"Local","put":[{"id":"plan","kind":"spreadsheet","title":"Forecast","sheet":{"cells":{"A1":0.2,"A2":50,"A3":"=ROUND((1+A1)*A2,2)"}}}]}}`), &c); err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.documentCommand(ctx, "", c)
	if err != nil {
		t.Fatal(err)
	}
	v := out.(documentView)
	if len(v.evidence) != 0 || len(v.Snapshot.Results) != 0 || v.Snapshot.Sheets["plan"].Values["A3"] != 60.0 {
		t.Fatal(v)
	}
	v.Snapshot.Sheets["plan"].Values["A3"] = 100.0
	if v.Snapshot.digest(v.Document) == v.Snapshot.Digest {
		t.Fatal("calculated values missing from digest")
	}
}

func TestDocumentSheetReceipt(t *testing.T) {
	before := gjagent.WorkDocument{Blocks: []gjagent.DocumentBlock{{ID: "budget", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"A1": "private", "B1": 0.25, "B2": "=SUM(Sales)", "C1": 1001.0}}}}}
	after := gjagent.WorkDocument{Blocks: []gjagent.DocumentBlock{{ID: "budget", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"A1": "sensitive", "B1": 0.5, "B2": "=SUM(Sales)", "C1": 1001.0}, Formats: map[string]string{"B1": "percent"}}}}}
	b, _ := json.Marshal(documentSheetChanges(before, after))
	s := string(b)
	if strings.Contains(s, "private") || strings.Contains(s, "sensitive") || strings.Contains(s, "1001") || strings.Contains(s, "SUM") || !strings.Contains(s, "0.5") || !strings.Contains(s, "percent") {
		t.Fatal(s)
	}
	before.Blocks[0].Sheet.Formats = map[string]string{"D1": "currency"}
	after.Blocks[0].Sheet.Formats["C1"] = "integer"
	b, _ = json.Marshal(documentSheetChanges(before, after))
	s = string(b)
	if strings.Contains(s, "1001") || !strings.Contains(s, `"D1":"general"`) || !strings.Contains(s, `"C1":"integer"`) || !strings.Contains(s, `"changed_cells":4`) {
		t.Fatal(s)
	}
}

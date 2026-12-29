package serv

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func scheduledBatchFixture(t *testing.T, f *shareFixture, ctx context.Context, mode string) (documentView, scheduledDocumentReport) {
	t.Helper()
	v := maintenanceFixture(t, f, ctx, mode, "scheduled")
	patch := gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{
		{ID: "follow", Kind: "markdown", Title: "Next check", Text: "Pending."},
		{ID: "signed", Kind: "markdown", Title: "Signed", Text: "Keep the original forecast."},
		{ID: "orders", Kind: "spreadsheet", Title: "Order log", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"A1": 99.0, "B1": 99.0, "C1": "=B1-A1", "D1": "Orders", "E1": true}, Formats: map[string]string{"B1": "integer"}}},
		{ID: "variance", Kind: "spreadsheet", Title: "Variance", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"B1": "=ABS(A1)", "C1": 0.15}, Formats: map[string]string{"C1": "percent"}}},
	}}
	if _, e := f.svc.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: v.Document.DocumentRef, Patch: &patch}); e != nil {
		t.Fatal(e)
	}
	v, err := f.svc.loadDocument(ctx, "", gjagent.DocumentRef{ID: v.Document.ID})
	if err != nil {
		t.Fatal(err)
	}
	pin := captureOrders(t, f.svc, ctx, v.Document.DocumentRef)
	r := scheduledDocumentReport{DocumentRef: v.Document.DocumentRef, Capture: pin.Capture, Rule: &reportRule{Metric: "metric", Operator: "changed", Decision: "signed", Investigate: true,
		Updates: []reportUpdate{{Block: "intro"}, {Block: "follow"}, {"orders", "A1", "before"}, {"orders", "B1", "after"}, {"variance", "A1", "delta"}}}}
	return v, r
}

func assertBatchRevision(t *testing.T, v documentView, r scheduledDocumentReport, i int, resp gjagent.Response) {
	t.Helper()
	mixed := r.targets()[0].Cell == ""
	if !mixed && gjagent.SummarizeUsage(resp.Usage).TotalTokens != 0 {
		t.Fatal("cell-only schedule invoked a model")
	}
	for _, b := range v.Document.Blocks {
		switch b.ID {
		case "intro", "follow":
			if mixed && (!strings.Contains(b.Text, fmt.Sprintf("0 → %d (+%d)", i, i)) || !slices.Contains(v.checkpoint.Blocks, b.ID)) {
				t.Fatal("missing verified note", b)
			}
			if !mixed && slices.Contains(v.checkpoint.Blocks, b.ID) {
				t.Fatal("unexpected note", b)
			}
		case "signed":
			if b.Text != "Keep the original forecast." {
				t.Fatal("decision changed")
			}
		case "orders", "variance":
			if !slices.Contains(v.checkpoint.Blocks, b.ID) {
				t.Fatal("missing checkpoint block", b)
			}
			values, e := b.Sheet.Calculate(nil)
			if e != nil || len(values.Errors) > 0 {
				t.Fatal(e, values)
			}
			if b.ID == "orders" && (values.Values["A1"] != 0.0 || values.Values["B1"] != float64(i) || values.Values["C1"] != float64(i) || b.Sheet.Cells["C1"] != "=B1-A1" || b.Sheet.Formats["B1"] != "integer") {
				t.Fatal(b.Sheet)
			}
			if b.ID == "variance" && (values.Values["A1"] != float64(i) || values.Values["B1"] != float64(i) || b.Sheet.Cells["C1"] != 0.15) {
				t.Fatal(b.Sheet)
			}
		}
	}
}

func TestScheduledDocumentBatch(t *testing.T) {
	for _, mode := range []string{"direct", "review"} {
		for _, cellsOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cellsOnly=%v", mode, cellsOnly), func(t *testing.T) {
				f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
				_, r := scheduledBatchFixture(t, f, ctx, mode)
				if cellsOnly {
					r.Rule.Updates = r.Rule.Updates[2:]
				}
				workspaceRun(t, ctx, f.svc, r, mode, false)
			})
		}
	}
}

func TestScheduledDocumentBatchScope(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	v, r := scheduledBatchFixture(t, f, ctx, "direct")
	if _, err := f.svc.scheduledDocument(ctx, r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []reportUpdate{
		{Block: "signed"}, {Block: "intro"}, {Block: "orders"}, {Block: "missing"}, {Block: "metric"},
		{"orders", "B1", "delta"}, {"orders", "C1", "after"}, {"orders", "D1", "after"}, {"orders", "E1", "after"},
		{"intro", "A1", "after"}, {"orders", "A101", "after"}, {"orders", "Z5", "formula"}, {"orders", "a1", "after"}, {"orders", "A0", "after"},
	} {
		invalid := r
		rule := *r.Rule
		rule.Updates = append(slices.Clone(r.Rule.Updates), bad)
		invalid.Rule = &rule
		if _, err := f.svc.scheduledDocument(ctx, invalid); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	p := *v.maintenance
	p.Protected = []string{"orders"}
	if r.validTargets(v.Document, &p) {
		t.Fatal("protected sheet")
	}
	p.Protected = []string{"follow"}
	if r.validTargets(v.Document, &p) {
		t.Fatal("protected note")
	}
	var change documentChange
	metricChange(&change, "-40", "-30")
	if rate, ok := scheduledValue(change, "rate"); !ok || rate != 0.25 {
		t.Fatal(rate)
	}
	edits, ok := r.cellEdits(change)
	if !ok {
		t.Fatal("missing values")
	}
	d, err := v.Document.Apply(gjagent.DocumentPatch{Sheets: edits}, nil)
	if err != nil || !r.withinTargets(v.Document, d, &change) {
		t.Fatal(err)
	}
	sheet, _ := reportBlock(d, "orders")
	sheet.Sheet.Cells["B1"] = 99.0
	if r.withinTargets(v.Document, d, &change) {
		t.Fatal("invented value")
	}
	sheet.Sheet.Cells["B1"] = -30.0
	sheet.Sheet.Cells["C1"] = "=0"
	if r.withinTargets(v.Document, d, nil) {
		t.Fatal("formula override")
	}
	sheet.Sheet.Cells["C1"] = "=B1-A1"
	sheet.Sheet.Formats["B1"] = "percent"
	if r.withinTargets(v.Document, d, nil) {
		t.Fatal("format override")
	}
	original, _ := reportBlock(v.Document, "orders")
	if original.Sheet.Cells["B1"] != 99.0 || original.Sheet.Formats["B1"] != "integer" {
		t.Fatal("mutated template")
	}
	r.Rule.Updates = append(r.Rule.Updates, reportUpdate{"variance", "C1", "rate"})
	zero := documentChange{}
	metricChange(&zero, "0", "1")
	after := v
	after.Snapshot.Review = &reportReview{Change: zero, Rule: *r.Rule}
	runner := documentReportRunner{s: f.svc, report: r}
	if d, u := runner.draftUpdates(ctx, v, v, after); d.ID != "" || u != nil {
		t.Fatal("partial update on undefined rate")
	}
}

func TestLiveDocumentBatch(t *testing.T) {
	liveMaintenanceMatrix(t, func(t *testing.T, f *shareFixture, ctx context.Context) {
		_, r := scheduledBatchFixture(t, f, ctx, "review")
		workspaceRun(t, ctx, f.svc, r, "review", true)
	})
}

func liveMaintenanceMatrix(t *testing.T, run func(*testing.T, *shareFixture, context.Context)) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("run scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		for _, jev := range []bool{false, true} {
			if jev && (os.Getenv("GJ_DOCUMENT_JEV") == "off" || os.Getenv("TYPESAFE_API_KEY") == "") {
				continue
			}
			t.Run(fmt.Sprintf("%s/jev=%t", author, jev), func(t *testing.T) {
				t.Parallel()
				f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
				cfg := f.svc.conf().Agent
				cfg.DocumentAuthor, cfg.Provider, cfg.Model, cfg.APIKeyEnv, cfg.TimeoutSeconds = author, "openai", os.Getenv("GJ_DOCUMENT_MODEL"), "OPENAI_API_KEY", 120
				cfg.Selection = gjagent.SelectionConfig{Documents: jev, Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}
				f.svc.conf().Agent = cfg
				run(t, f, ctx)
			})
		}
	}
}

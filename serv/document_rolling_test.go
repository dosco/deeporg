package serv

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestDocumentRollingCalendar(t *testing.T) {
	for _, tc := range []struct{ mode, at, a, b, c, d string }{
		{"last_week", "2026-03-09T06:59:59Z", "2026-02-16", "2026-02-23", "2026-02-23", "2026-03-02"},
		{"last_week", "2026-03-09T07:00:00Z", "2026-02-23", "2026-03-02", "2026-03-02", "2026-03-09"},
		{"yesterday", "2026-03-09T07:00:00Z", "2026-03-07", "2026-03-08", "2026-03-08", "2026-03-09"},
		{"last_business_day", "2026-03-09T07:00:00Z", "2026-03-04", "2026-03-05", "2026-03-05", "2026-03-06"},
		{"last_month", "2024-03-28T07:00:00Z", "2024-01-01", "2024-02-01", "2024-02-01", "2024-03-01"},
		{"last_quarter", "2026-02-20T07:00:00Z", "2025-07-01", "2025-10-01", "2025-10-01", "2026-01-01"},
		{"last_fiscal_quarter", "2026-02-20T07:00:00Z", "2025-08-01", "2025-11-01", "2025-11-01", "2026-02-01"},
		{"last_fiscal_year", "2026-02-20T07:00:00Z", "2024-02-01", "2025-02-01", "2025-02-01", "2026-02-01"},
		{"last_year", "2026-02-20T07:00:00Z", "2024-01-01", "2025-01-01", "2025-01-01", "2026-01-01"},
	} {
		at, _ := time.Parse(time.RFC3339, tc.at)
		clock := gjagent.DefaultOperatingContext(at)
		clock.Reporting.Zone = "America/Los_Angeles"
		clock.Reporting.FiscalStart = time.February
		clock.Reporting.Holidays = []string{"2026-03-06"}
		a, b, err := rollingPeriods(clock, tc.mode)
		if err != nil || a.From != tc.a || a.To != tc.b || b.From != tc.c || b.To != tc.d || !clock.AsOf.Equal(at) {
			t.Errorf("%s: %+v %+v %v", tc.mode, a, b, err)
		}
	}
	for _, mode := range []string{"today", "next_week", "this_month", "", "last_30_days"} {
		if _, _, err := rollingPeriods(gjagent.DefaultOperatingContext(time.Now()), mode); err == nil {
			t.Error(mode)
		}
	}
}

func TestDocumentRollingPercent(t *testing.T) {
	doc := gjagent.WorkDocument{Blocks: orderDocument().Patch.Put}
	metric := func(n string) documentView {
		return documentView{Document: doc, Snapshot: documentSnapshot{Results: map[string]documentResult{"total": {Rows: []map[string]json.RawMessage{{"count_id": json.RawMessage(n)}}}}}}
	}
	for _, tc := range []struct{ a, b, op, threshold, percent, outcome string }{
		{"100", "90", "decrease_pct", "10", "-10", "clear"},
		{"0.10", "0.0899999999999999999", "decrease_pct", "10", "-10", "matched"},
		{"-200", "-175", "increase_pct", "10", "12.5", "matched"},
		{"-200", "-225", "increase_pct", "10", "-12.5", "clear"},
		{"3", "4", "increase_pct", "33.333333333333333333", "33.3333333333", "matched"},
		{"0", "20", "increase_pct", "1", "", "unavailable"},
		{"0", "0", "decrease_pct", "1", "", "unavailable"},
		{"null", "20", "increase_pct", "10", "", "unavailable"},
		{"25", "null", "decrease_pct", "10", "", "unavailable"},
	} {
		rule := reportRule{Metric: "metric", Operator: tc.op, Threshold: tc.threshold}
		review := rule.check(metric(tc.a), metric(tc.b))
		if !rule.valid(doc) || review.Change.Percent != tc.percent || review.Outcome != tc.outcome {
			t.Errorf("%+v: %+v", tc, review)
		}
	}
	if (reportRule{Metric: "metric", Operator: "decrease_pct", Threshold: "-1"}).valid(doc) {
		t.Error("negative percentage")
	}
}

func TestDocumentRollingReplay(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.agentNow = func() time.Time { return time.Date(2026, 7, 6, 15, 0, 0, 0, time.UTC) }
	db := s.dbs()["app"]
	db.SetMaxOpenConns(1)
	template := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := template.Document.DocumentRef
	if _, err := db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'a','2026-01-01'),(2,'a','2026-04-01'),(3,'b','2026-06-30'),(4,'a','2026-07-01')`); err != nil {
		t.Fatal(err)
	}
	cmd := documentCommand{Action: "rolling", Rolling: "last_quarter", DocumentRef: ref, Capture: template.Capture}
	if _, err := s.documentCommand(withAgentCaller(ctx), "", cmd); err == nil {
		t.Fatal("agent saved reports")
	}
	if _, err := s.documentCommand(f.scoped(t, f.reader), "", cmd); err == nil {
		t.Fatal("non-owner saved reports")
	}
	raw, err := s.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	after := raw.(documentView)
	w := after.Snapshot.Window
	if w == nil || w.Previous.From != "2026-01-01" || after.Snapshot.Period.From != "2026-04-01" || after.Snapshot.Mode != "frozen" {
		t.Fatal(w, after.Snapshot)
	}
	history, err := s.documentCommand(ctx, "", documentCommand{Action: "history", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	rows := history.(map[string]any)["captures"].([]map[string]any)
	if w.Baseline >= after.Capture || len(rows) != 3 || stringMapValue(rows[0], "id") != after.Capture || stringMapValue(rows[1], "id") != w.Baseline {
		t.Fatalf("want current window, baseline, then template in history, got %v", rows)
	}
	if _, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref, Period: after.Snapshot.Period}); err == nil {
		t.Fatal("custom period exceeded limit")
	}
	if _, err := db.Exec(`DELETE FROM orders`); err != nil {
		t.Fatal(err)
	}
	pair := documentCommand{Action: "compare", DocumentRef: ref, Capture: w.Baseline, Compare: &gjagent.DocumentReportRef{DocumentRef: ref, Capture: after.Capture}}
	result, err := s.documentCommand(ctx, "", pair)
	if err != nil || result.(documentView).Changes[0].Percent != "100" {
		t.Fatal(err, result)
	}
	pair.Capture = template.Capture
	if _, err := s.documentCommand(ctx, "", pair); !errors.Is(err, errReportInputs) {
		t.Fatal("accepted arbitrary date mismatch", err)
	}
	// Rechecking the same authorized quarter for chat uses the original
	// capture's bounds. A client cannot pass through different controls.
	current, err := s.documentCommand(ctx, "", documentCommand{Action: "compare", DocumentRef: ref, Capture: after.Capture})
	if err != nil {
		t.Fatal(err)
	}
	save := documentCommand{Action: "capture", DocumentRef: ref, Capture: after.Capture, Digest: current.(documentView).Snapshot.Digest}
	captured, err := s.documentCommand(ctx, "", save)
	if err != nil || *captured.(documentView).Snapshot.Period != *after.Snapshot.Period {
		t.Fatal("long period comparison", err)
	}
	save.Period = template.Snapshot.Period
	if _, err := s.documentCommand(ctx, "", save); err == nil {
		t.Fatal("accepted a client override")
	}
	// Make the second insert fail. The new baseline must roll back.
	before, next, err := s.rollingReport(ctx, "", template, gjagent.DefaultOperatingContext(s.agentNow()), "last_month", taskRandomHex())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.commitReport(ctx, "", before, next, after.Capture); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := s.openCapture(ctx, template, before.Capture); !errors.Is(err, errDocumentAccess) {
		t.Fatal("partial write", err)
	}
	docShare(t, f, ref, docReport, after.Capture)
	shared, err := s.documentCommand(f.scoped(t, f.reader), "", documentCommand{Action: "frozen", DocumentRef: ref, Capture: after.Capture})
	if err != nil || shared.(documentView).Snapshot.Window != nil || strings.Contains(jsonText(shared), w.Baseline) {
		t.Fatal("pair metadata leaked", err)
	}
}

func TestLiveDocumentRolling(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.setMetadataDB("")
	s.agentNow = func() time.Time { return time.Date(2026, 6, 8, 15, 0, 0, 0, time.UTC) }
	template := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'held','2026-05-25'),(2,'held','2026-05-26'),(3,'open','2026-05-30'),(4,'open','2026-05-31'),(5,'open','2026-06-01'),(6,'open','2026-06-03'),(7,'open','2026-06-07'),(8,'open','2026-06-08')`); err != nil {
		t.Fatal(err)
	}
	ref := template.Document.DocumentRef
	raw, err := s.documentCommand(ctx, "", documentCommand{Action: "rolling", Rolling: "last_week", DocumentRef: ref, Capture: template.Capture})
	if err != nil {
		t.Fatal(err)
	}
	after := raw.(documentView)
	before, err := s.openCapture(ctx, template, after.Snapshot.Window.Baseline)
	if err != nil {
		t.Fatal(err)
	}
	s.conf().Agent = gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120}
	review := reportRule{Metric: "metric", Operator: "decrease_pct", Threshold: "10", Investigate: true}.check(before, after)
	r := documentReportRunner{s: s}
	r.investigate(ctx, before, after, review, after.Capture)
	t.Log(review.Finding)
	for _, pattern := range []string{`\b4\b`, `\b3\b`, `(?i)25(\.0+)?\s*(%|percent)`, `(?i)declin|fell|decreas|down|drop|fewer`} {
		if review.Outcome != "matched" || !regexp.MustCompile(pattern).MatchString(review.Finding) {
			t.Fatalf("expected a 25 percent decline from 4 to 3: %s", pattern)
		}
	}
}

func TestDocumentTimeTravel(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	first := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := first.Document.DocumentRef
	inspect := documentCommand{Action: "revision", DocumentRef: ref}
	docShare(t, f, ref, docEditor, "")
	reader := f.scoped(t, f.reader)
	if _, err := s.documentCommand(reader, "", inspect); !errors.Is(err, errDocumentAccess) {
		t.Fatal("editor history", err)
	}
	edited, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "After", Remove: []string{"metric", "detail"}}})
	if err != nil {
		t.Fatal(err)
	}
	second := edited.(documentView)
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'current','2026-05-02')`); err != nil {
		t.Fatal(err)
	}
	state, err := s.documentCommand(ctx, "", inspect)
	if err != nil {
		t.Fatal(err)
	}
	frame := state.(documentView)
	if frame.Snapshot.Mode != "revision" || frame.Snapshot.ExecutionID != "" || frame.Snapshot.Results != nil || frame.Document.Title != first.Document.Title || frame.Head != 2 {
		t.Fatal("expected only the historical definition", frame)
	}
	restore := documentCommand{Action: "restore", DocumentRef: second.Document.DocumentRef, RestoreRevision: 1}
	if _, err := s.documentCommand(reader, "", restore); !errors.Is(err, errDocumentAccess) {
		t.Fatal("editor restored", err)
	}
	if _, err := s.documentCommand(withAgentCaller(ctx), "", restore); !errors.Is(err, errDocumentAccess) {
		t.Fatal("agent restored", err)
	}
	raw, err := s.documentCommand(ctx, "", restore)
	if err != nil {
		t.Fatal(err)
	}
	current := raw.(documentView)
	if current.Document.Revision != 3 || current.Document.Title != "Orders" || len(current.Document.Blocks) != 4 || current.Snapshot.Mode != "live" || reportMetric(current.Snapshot.Results["total"], "count_id") != "1" {
		t.Fatal(current)
	}
	if _, err := s.documentCommand(ctx, "", restore); !errors.Is(err, errDocumentConflict) {
		t.Fatal("restored over concurrent change", err)
	}
	saved, err := s.documentCommand(ctx, "", documentCommand{Action: "frozen", DocumentRef: ref, Capture: first.Capture})
	if err != nil || reportMetric(saved.(documentView).Snapshot.Results["total"], "count_id") != "0" {
		t.Fatal("rewrote history", err)
	}
	inspect.Revision = 2
	state, err = s.documentCommand(ctx, "", inspect)
	if err != nil || state.(documentView).Document.Title != "After" {
		t.Fatal("lost intervening revision", err)
	}
}

func TestDocumentRollingInputs(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.agentNow = func() time.Time { return time.Date(2026, 6, 8, 16, 0, 0, 0, time.UTC) }
	run := func(cmd documentCommand) documentView {
		t.Helper()
		v, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd.Action, err)
		}
		return v.(documentView)
	}
	create := filteredOrders()
	create.Patch.Period = orderDocument().Patch.Period
	create.Definitions[0].Query = `query Count($from:String!, $to:String!, $filter_status:String!, $filter_min:Int!){orders(where:{updated_at:{gte:$from,lt:$to},status:{eq:$filter_status},id:{gte:$filter_min}}){count_id}}`
	create.Patch.Put = append(create.Patch.Put, gjagent.DocumentBlock{Kind: "spreadsheet", ID: "calc", Title: "Demand", Source: "match", Sheet: &gjagent.DocumentSheet{
		Ranges: map[string]string{"Orders": "count_id"}, Cells: map[string]any{"A1": "=SUM(Orders)", "B1": "=A1*2"},
	}})
	ref := run(create).Document.DocumentRef
	template := run(documentCommand{Action: "live", DocumentRef: ref, Inputs: map[string]any{"filter_status": "closed"}})
	saved, err := s.captureDocument(ctx, template, template.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	report := scheduledDocumentReport{DocumentRef: ref, Capture: saved.Capture, Rolling: "last_week", Rule: &reportRule{Metric: "total", Operator: "changed"}}
	if _, err := s.scheduledDocument(ctx, report); err == nil {
		t.Fatal("allowed a rolling rule on an undated total")
	}
	report.Rule.Metric = "matching"
	if _, err := s.scheduledDocument(ctx, report); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'closed','2026-05-25'),(2,'closed','2026-06-01'),(3,'closed','2026-06-07'),(4,'open','2026-06-06')`); err != nil {
		t.Fatal(err)
	}
	after := run(documentCommand{Action: "rolling", DocumentRef: ref, Capture: saved.Capture, Rolling: "last_week"})
	w := after.Snapshot.Window
	pair := documentCommand{Action: "compare", DocumentRef: ref, Capture: w.Baseline, Compare: &gjagent.DocumentReportRef{DocumentRef: ref, Capture: after.Capture}}
	diff := run(pair)
	if diff.Snapshot.Inputs["filter_status"] != "closed" || diff.Snapshot.Sheets["calc"].Values["B1"] != 4.0 || len(diff.Changes) != 2 || diff.Changes[0].Percent != "100" || diff.Changes[1].CellCount != 2 {
		t.Fatal(diff.Changes, diff.Snapshot)
	}
	p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Capture: w.Baseline, Block: "matching", Compare: pair.Compare}}
	p.Binding = s.documentChatBinding(ctx, "", p.DocumentSelection, "")
	req := gjagent.Request{}
	if err := s.attachDocumentChat(ctx, &req, &p); err != nil || !strings.Contains(jsonText(req.Context), `"percent":"100"`) || !strings.Contains(jsonText(req.Context), "2026-05-25") {
		t.Fatal("missing frozen evidence", req.Context, err)
	}
	p.Block = "total"
	p.Binding = s.documentChatBinding(ctx, "", p.DocumentSelection, "")
	if err := s.attachDocumentChat(ctx, &req, &p); err == nil {
		t.Fatal("attached undated comparison")
	}
}

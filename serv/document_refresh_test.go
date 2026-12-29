package serv

import (
	"context"
	"fmt"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestDocumentRefresh(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	db := s.dbs()["app"]
	db.SetMaxOpenConns(1)
	template := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := template.Document.DocumentRef
	insert := func(id int, date string) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES (?, 'open',?)", id, date); err != nil {
			t.Fatal(err)
		}
	}
	// A second, more recently authored document should not permanently
	// push an active weekly report out of the lead's recent list.
	other := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	if _, err := db.Exec(`UPDATE "_graphjin_documents" SET updated_at='2000-01-01' WHERE id=?`, ref.ID); err != nil {
		t.Fatal(err)
	}
	insert(1, "2026-06-01")
	insert(2, "2026-06-08")
	tools := documentTools{s: s, clock: gjagent.DefaultOperatingContext(time.Date(2026, 6, 8, 15, 0, 0, 0, time.UTC))}
	call := func(ctx context.Context, run, period string) (gjagent.DocumentReply, error) {
		ctx = withRunThread(withAgentCaller(ctx), f.tid, run)
		return tools.DocumentTool(ctx, gjagent.DocumentRequest{Tool: "refresh_document", DocumentRef: ref, Rolling: period})
	}
	refresh := func(run, period string) documentView {
		t.Helper()
		r, err := call(ctx, run, period)
		if err != nil || r.Ref == nil || *r.Ref != ref || r.Stats.AuthorCalls != 0 || r.Capture == "" {
			t.Fatal(r, err)
		}
		v, err := s.openCapture(ctx, template, r.Capture)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	advance := func() { tools.clock.AsOf = tools.clock.AsOf.AddDate(0, 0, 7) }
	first := refresh("one", "last_week")
	advance()
	if retry := refresh("one", "last_week"); retry.Capture != first.Capture || retry.Snapshot.Digest != first.Snapshot.Digest {
		t.Fatal("retry crossed a calendar boundary")
	}
	second := refresh("two", "last_week")
	if second.Snapshot.Window.Baseline != first.Capture || second.Snapshot.Period.From != "2026-06-08" {
		t.Fatal("did not reuse identical baseline", second.Snapshot.Window)
	}
	// Late corrections must flow into the next comparison while the actual
	// report as seen in week two stays immutable.
	insert(3, "2026-06-11")
	advance()
	third := refresh("three", "last_week")
	base, err := s.openCapture(ctx, template, third.Snapshot.Window.Baseline)
	if err != nil || base.Capture == second.Capture || string(base.Snapshot.Results["total"].Rows[0]["count_id"]) != "2" {
		t.Fatal("missed correction", err)
	}
	old, err := s.openCapture(ctx, template, second.Capture)
	if err != nil || string(old.Snapshot.Results["total"].Rows[0]["count_id"]) != "1" {
		t.Fatal("old report changed", err)
	}
	if fixed := refresh("four", "saved"); fixed.Snapshot.Window != nil || *fixed.Snapshot.Period != *template.Snapshot.Period {
		t.Fatal(fixed.Snapshot)
	}
	history, err := s.documentCommand(ctx, "", documentCommand{Action: "history", DocumentRef: ref})
	if err != nil || len(history.(map[string]any)["captures"].([]map[string]any)) != 7 {
		t.Fatal(history, err)
	}
	if docs, err := s.listDocuments(ctx, ""); err != nil || len(docs) != 2 || docs[0].DocumentRef != ref || docs[1].ID != other.Document.ID {
		t.Fatal(docs, err)
	}
	if _, err := call(ctx, "bad", "this_week"); err == nil {
		t.Fatal("unsupported period saved")
	}
	docShare(t, f, ref, docEditor, "")
	if _, err := call(f.scoped(t, f.reader), "reader", "saved"); err == nil {
		t.Fatal("editor captured owner's document")
	}
	if _, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Changed"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.commitReport(ctx, "", template, second, taskRandomHex()); err == nil {
		t.Fatal("stale prepared capture committed")
	}
	if _, err := call(ctx, "stale", "last_week"); err == nil {
		t.Fatal("refreshed a stale revision")
	}
}

func TestDocumentHistoryPages(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	template := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := template.Document.DocumentRef
	other := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	const n = 10000
	seedReportHistory(t, s, ref, n)
	page := func(before, after string) ([]map[string]any, bool, bool) {
		t.Helper()
		res, err := s.documentCommand(ctx, "", documentCommand{Action: "history", DocumentRef: ref, BeforeCapture: before, AfterCapture: after})
		if err != nil {
			t.Fatal(err)
		}
		m := res.(map[string]any)
		return m["captures"].([]map[string]any), m["has_older"].(bool), m["has_newer"].(bool)
	}
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	var cursor string
	for next := n + 1; next > 0; {
		rows, older, newer := page(cursor, "")
		if len(rows) != min(next, documentHistorySize) || newer != (cursor != "") || older != (next > documentHistorySize) {
			t.Fatalf("at %d got %d rows, older %v newer %v", next, len(rows), older, newer)
		}
		for _, row := range rows {
			want := id(next)
			if next == n+1 {
				want = template.Capture
			}
			cursor = stringMapValue(row, "id")
			if cursor != want || len(row) != 3 {
				t.Fatalf("want %s, got %v", want, row)
			}
			next--
		}
	}
	rows, older, newer := page("", id(1))
	if !older || !newer || len(rows) != documentHistorySize || rows[0]["id"] != id(101) || rows[99]["id"] != id(2) {
		t.Fatal(len(rows), older, newer)
	}
	rows, older, newer = page("", id(n))
	if !older || newer || len(rows) != 1 || rows[0]["id"] != template.Capture {
		t.Fatal(rows, older, newer)
	}
	for _, cmd := range []documentCommand{
		{Action: "history", DocumentRef: ref, BeforeCapture: other.Capture},
		{Action: "history", DocumentRef: ref, BeforeCapture: id(1), AfterCapture: id(2)},
		{Action: "live", DocumentRef: ref, BeforeCapture: id(1)},
	} {
		if _, err := s.documentCommand(ctx, "", cmd); err == nil {
			t.Fatal("invalid history cursor", cmd)
		}
	}
}

func seedReportHistory(t testing.TB, s *graphjinService, ref gjagent.DocumentRef, n int) {
	t.Helper()
	// Generate a long SQLite timeline with tied timestamps across page
	// boundaries. Metadata reads must never decode these placeholder bodies.
	if _, err := s.dbs()["app"].Exec(`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<?)
		INSERT INTO "_graphjin_document_captures"(id,document_id,revision,snapshot,created_at)
		SELECT printf('%032x',i),?,1,'unused',datetime('2000-01-01','+' || (i/7) || ' seconds') FROM seq`, n, ref.ID); err != nil {
		t.Fatal(err)
	}
}

// Compare the same work near the beginning of a short and a long history.
// Keep the business data, permissions and report identical for each size.
func BenchmarkDocumentHistory(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			f := newShareFixture(b)
			s, ctx := f.svc, f.scoped(b, f.manager)
			result, err := s.documentCommand(ctx, "", orderDocument())
			if err != nil {
				b.Fatal(err)
			}
			template := result.(documentView)
			ref := template.Document.DocumentRef
			seedReportHistory(b, s, ref, n)
			if _, err := s.captureDocument(ctx, template, template.Snapshot.Digest); err != nil {
				b.Fatal(err)
			}
			b.Run("seek", func(b *testing.B) {
				anchor := fmt.Sprintf("%032x", 101)
				b.ReportAllocs()
				for b.Loop() {
					rows, _, _, err := s.documentHistoryPage(ctx, ref.ID, anchor, "")
					if err != nil || len(rows) != 100 {
						b.Fatal(err, len(rows))
					}
				}
			})
			b.Run("refresh", func(b *testing.B) {
				clock := gjagent.DefaultOperatingContext(time.Date(2026, 6, 8, 15, 0, 0, 0, time.UTC))
				tools := documentTools{s: s, clock: clock}
				req := gjagent.DocumentRequest{Tool: "refresh_document", DocumentRef: ref, Rolling: "last_week"}
				b.ReportAllocs()
				for b.Loop() {
					clock.AsOf = clock.AsOf.AddDate(0, 0, 7)
					_, err := tools.DocumentTool(withRunThread(ctx, f.tid, taskRandomHex()), req)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

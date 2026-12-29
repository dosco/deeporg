package serv

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func captureOrders(t *testing.T, s *graphjinService, ctx context.Context, ref gjagent.DocumentRef) documentView {
	t.Helper()
	cmd := documentCommand{Action: "live", DocumentRef: ref}
	if ref.ID == "" {
		cmd = orderDocument()
	}
	result, err := s.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	v := result.(documentView)
	v, err = s.captureDocument(ctx, v, v.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDocumentCompare(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	a := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := a.Document.DocumentRef
	add := func(id int) {
		if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (?,'held','2026-05-10')`, id); err != nil {
			t.Fatal(err)
		}
	}
	add(1)
	b := captureOrders(t, s, ctx, ref)
	add(2)
	cmd := documentCommand{Action: "compare", DocumentRef: ref, Capture: a.Capture}
	check := func(delta string) {
		t.Helper()
		result, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatal(err)
		}
		v := result.(documentView)
		if len(v.Changes) != 3 || v.Changes[0].Delta != delta || v.Changes[0].Before != "0" || v.Changes[1].Added != 1 || v.Changes[2].Added != 1 || !v.Changes[1].Changed {
			t.Fatal(v.Changes)
		}
	}
	check("2")
	cmd.Compare = &gjagent.DocumentReportRef{DocumentRef: ref, Capture: b.Capture}
	check("1")
	if _, err := s.documentCommand(f.scoped(t, f.reader), "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal(err)
	}
	cmd.Compare.Capture = a.Capture
	if _, err := s.documentCommand(ctx, "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal(err)
	}
	alt, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref, Period: &gjagent.DocumentPeriod{From: "2026-05-11", To: "2026-06-01"}})
	if err != nil {
		t.Fatal(err)
	}
	v := alt.(documentView)
	other, err := s.captureDocument(ctx, v, v.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Compare.Capture = other.Capture
	if _, err := s.documentCommand(ctx, "", cmd); !errors.Is(err, errReportInputs) {
		t.Fatal(err)
	}
}

func TestDocumentChangeEvidence(t *testing.T) {
	var c documentChange
	metricChange(&c, "9007199254740993.001", "9007199254740993.010")
	if c.Delta != "0.009" || !c.Changed {
		t.Fatal(c)
	}
	for _, bad := range []string{"null", "1e999999999", "no-data", "1/2", ""} {
		c = documentChange{}
		metricChange(&c, bad, "0")
		if !c.Errors || c.Delta != "" {
			t.Fatal(c)
		}
	}
	snap := func(rows ...string) documentSnapshot {
		result := documentResult{AtLimit: true}
		for _, v := range rows {
			result.Rows = append(result.Rows, map[string]json.RawMessage{"x": json.RawMessage(v)})
		}
		return documentSnapshot{Results: map[string]documentResult{"rows": result}}
	}
	table := gjagent.DocumentBlock{ID: "grid", Kind: "table", Source: "rows", Fields: []string{"x"}}
	a, b := snap("1", "2", "2"), snap("2", "1", "2")
	if c := compareBlock(table, a, b); c.Changed || !c.Partial {
		t.Fatal(c)
	}
	if c := compareBlock(table, a, snap("1", "2", "1")); !c.Changed || c.Added != 1 || c.Removed != 1 {
		t.Fatal(c)
	}
	a.Sheets = map[string]gjagent.SheetResult{"plan": {Values: map[string]any{"A1": 1, "A2": 2}}}
	b.Sheets = map[string]gjagent.SheetResult{"plan": {Values: map[string]any{"A1": 1, "B1": 3}, Errors: map[string]string{"C1": "formula error"}}}
	if c := compareBlock(gjagent.DocumentBlock{ID: "plan", Kind: "spreadsheet"}, a, b); !c.Errors || c.CellCount != 3 || c.Cells[0] != "A2" {
		t.Fatal(c)
	}
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func filteredOrders() documentCommand {
	return documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Order explorer", Put: []gjagent.DocumentBlock{
		{ID: "state", Kind: "control", Title: "Status", Control: &gjagent.DocumentControl{Type: "select", Variable: "filter_status", Default: "open", Options: []string{"open", "closed", "unknown", "other"}}},
		{ID: "low", Kind: "control", Title: "From order", Control: &gjagent.DocumentControl{Type: "integer", Variable: "filter_min", Default: float64(1)}},
		{ID: "matching", Kind: "metric", Source: "match", Field: "count_id"},
		{ID: "chart", Kind: "chart", Source: "days", X: "updated_at", Y: "count_id", Mark: "line"},
		{ID: "table", Kind: "table", Source: "days", Fields: []string{"updated_at", "count_id"}},
		{ID: "total", Kind: "metric", Source: "all", Field: "count_id"},
	}}, Definitions: []gjagent.DocumentDefinition{
		{ID: "match", Query: `query Count($filter_status:String!, $filter_min:Int!){orders(where:{status:{eq:$filter_status},id:{gte:$filter_min}}){count_id}}`},
		{ID: "days", Query: `query Days($filter_status:String!){orders(where:{status:{eq:$filter_status}},order_by:{updated_at:asc},limit:31){updated_at count_id}}`},
		{ID: "all", Query: `query All{orders{count_id}}`},
	}}
}

func TestDocumentReactiveReads(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	insert := func(id int, status string) {
		t.Helper()
		if _, err := s.dbs()["app"].ExecContext(ctx, "INSERT INTO orders(id,status,updated_at) VALUES(?,?,'2026-05-03')", id, status); err != nil {
			t.Fatal(err)
		}
	}
	insert(1, "open")
	insert(2, "open")
	insert(3, "closed")
	run := func(cmd documentCommand) documentView {
		t.Helper()
		v, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd.Action, err)
		}
		return v.(documentView)
	}
	create := filteredOrders()
	create.Patch.Put = append(create.Patch.Put, gjagent.DocumentBlock{
		ID: "demand", Kind: "spreadsheet", Title: "Demand", Source: "days",
		Sheet: &gjagent.DocumentSheet{Ranges: map[string]string{"Volumes": "count_id"},
			Cells: map[string]any{"A1": "=SUM(Volumes)", "A2": "=A1*2"}},
	})
	ref := run(create).Document.DocumentRef
	cmd := documentCommand{DocumentRef: ref, Action: "live"}
	check := func(v documentView, match, days, total string, cached ...string) {
		t.Helper()
		snap := v.Snapshot
		if len(snap.Results) != 3 || len(v.evidence) != 3 || len(snap.CachedAt) != len(cached) {
			t.Fatalf("expected three reads and cached %v, got %+v", cached, snap)
		}
		for _, id := range cached {
			if snap.CachedAt[id].IsZero() {
				t.Fatal("missing cache timestamp", id)
			}
		}
		if fmt.Sprint(snap.Sheets["demand"].Values["A1"]) != days {
			t.Fatal("spreadsheet did not follow the chart and table", snap.Sheets)
		}
		for id, want := range map[string]string{"match": match, "days": days, "all": total} {
			rows := snap.Results[id].Rows
			if len(rows) != 1 || string(rows[0]["count_id"]) != want {
				t.Fatal(id, want, rows)
			}
		}
	}
	v := run(cmd)
	check(v, "2", "2", "3")
	cmd.Action = "change"
	cmd.Inputs = map[string]any{"filter_min": float64(2)}
	check(run(cmd), "1", "2", "3", "days", "all")
	cmd.Inputs = map[string]any{"filter_status": "closed"}
	closed := run(cmd)
	check(closed, "1", "1", "3", "all")
	// Equal results under different inputs still require separate review.
	cmd.Inputs = map[string]any{"filter_status": "unknown"}
	noRows := run(cmd)
	if noRows.Snapshot.Sheets["demand"].Values["A2"] != 0.0 {
		t.Fatal("empty filter left stale projection", noRows.Snapshot.Sheets)
	}
	cmd.Inputs = map[string]any{"filter_status": "other"}
	if noRows.Snapshot.Digest == run(cmd).Snapshot.Digest {
		t.Fatal("inputs missing from digest")
	}
	cmd.Inputs = nil
	again := run(cmd)
	check(again, "2", "2", "3", "match", "days", "all")
	if again.Snapshot.Digest != v.Snapshot.Digest {
		t.Fatal("cache metadata changed digest")
	}
	capture := documentCommand{Action: "capture", DocumentRef: ref, Inputs: closed.Snapshot.Inputs, Digest: closed.Snapshot.Digest}
	frozen := run(capture)
	check(frozen, "1", "1", "3")
	insert(4, "closed")
	cmd.Inputs = capture.Inputs
	check(run(cmd), "1", "1", "3", "match", "days", "all")
	if _, err := s.documentCommand(ctx, "", capture); !errors.Is(err, errDocumentConflict) {
		t.Fatal("captured stale rows", err)
	}
	report := run(documentCommand{Action: "frozen", DocumentRef: ref, Capture: frozen.Capture})
	if report.Snapshot.Sheets["demand"].Values["A2"] != 2.0 {
		t.Fatal("frozen spreadsheet recalculated", report.Snapshot.Sheets)
	}
	if report.Snapshot.Mode != "frozen" || !maps.Equal(report.Snapshot.Inputs, capture.Inputs) || string(report.Snapshot.Results["match"].Rows[0]["count_id"]) != "1" {
		t.Fatal(report)
	}
	cmd.Action = "live"
	check(run(cmd), "2", "2", "4")
	cmd.Action = "change"
	cmd.Inputs = nil
	check(run(cmd), "2", "2", "4", "all")
	for _, bad := range []map[string]any{{"filter_status": "absent"}, {"filter_min": "2"}, {"account_id": "99"}} {
		cmd.Inputs = bad
		if _, err := s.documentCommand(ctx, "", cmd); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	cmd.Inputs = nil
	if _, err := s.documentCommand(f.scoped(t, f.reader), "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal("shared private rows", err)
	}
	if _, err := s.documentCommand(ctx, "other", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal("cross namespace", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.documentCommand(canceled, "", cmd); err == nil {
		t.Fatal("cancellation ignored")
	}
	next := run(documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Revised"}})
	cmd.DocumentRef = next.Document.DocumentRef
	check(run(cmd), "2", "2", "4")
	pol, err := s.workspaceDirectory.currentPolicy(ctx, f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(pol.Assignments, f.owner.owner())
	if _, err = s.workspaceDirectory.savePolicy(ctx, f.owner.ID, 0, pol); err != nil {
		t.Fatal(err)
	}
	for _, denied := range []context.Context{ctx, f.scoped(t, f.manager)} {
		if _, err = s.documentCommand(denied, "", cmd); !errors.Is(err, errDocumentAccess) {
			t.Fatal("policy change disclosed cached data", err)
		}
	}
}

func TestDocumentCacheBounds(t *testing.T) {
	var c documentCache
	rt := &runtimeSnapshot{}
	now := time.Now()
	pending := map[string]documentCachedRead{"k": {Result: documentResult{Root: "orders"}, RawBytes: 8}}
	c.put(rt, "scope", now, false, pending)
	for _, check := range []struct {
		rt    *runtimeSnapshot
		scope string
		age   time.Duration
		hit   bool
	}{
		{rt, "scope", time.Second, true}, {rt, "other", 0, false}, {&runtimeSnapshot{}, "scope", 0, false}, {rt, "scope", documentCacheTTL, false},
	} {
		_, _, ok := c.get(check.rt, check.scope, "k", now.Add(check.age))
		if ok != check.hit {
			t.Fatal(check)
		}
	}
	for i := range 100 {
		c.put(rt, fmt.Sprint(i), now, false, pending)
	}
	if len(c.entries) != documentCacheEntries {
		t.Fatal(len(c.entries))
	}
	pending["k"] = documentCachedRead{Result: documentResult{Root: strings.Repeat("a", 1<<20)}}
	for i := range 10 {
		c.put(rt, fmt.Sprint(i), now, false, pending)
	}
	var size int
	for _, e := range c.entries {
		size += len(e.body)
	}
	if size > documentCacheBytes {
		t.Fatal(size)
	}
}

func TestDocumentControlReadRecording(t *testing.T) {
	q := filteredOrders().Definitions[0].Query
	var reads documentReads
	data := map[string]any{"data": map[string]any{"orders": []any{"private"}}}
	for _, vars := range []string{`{"filter_min":"2","filter_status":"open"}`, `{"filter_min":1}`} {
		reads.record(map[string]any{"query": q, "variables": vars}, data)
	}
	if len(reads.snapshot()) != 0 {
		t.Fatal("invalid worker inputs")
	}
	reads.record(map[string]any{"query": q, "variables": `{"filter_min":2,"filter_status":"open","extra":"private"}`}, data)
	entries := reads.snapshot()
	raw, _ := json.Marshal(entries)
	if len(entries) != 1 || strings.Contains(string(raw), "private") || !maps.Equal(entries[0].Defaults, map[string]any{"filter_status": "open", "filter_min": float64(2)}) {
		t.Fatal(string(raw))
	}
}

func TestDocumentLiteralDefaults(t *testing.T) {
	q := `query ($filter_status:String!="open"){orders(where:{status:{eq:$filter_status}}){count_id}}`
	for _, explicit := range []bool{false, true} {
		var reads documentReads
		args := map[string]any{"query": q}
		want := "open"
		if explicit {
			want = "closed"
			args["variables"] = map[string]any{"filter_status": want}
		}
		reads.record(args, map[string]any{"data": map[string]any{"orders": []any{map[string]any{"count_id": 1}}}})
		if got := reads.snapshot(); len(got) != 1 || got[0].Defaults["filter_status"] != want {
			t.Fatal(got)
		}
	}
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	if _, err := f.svc.dbs()["app"].ExecContext(ctx, "INSERT INTO orders(id,status,updated_at) VALUES(42,'closed','2026-05-03')"); err != nil {
		t.Fatal(err)
	}
	c := filteredOrders()
	c.Definitions = []gjagent.DocumentDefinition{{ID: "match", Query: q}}
	c.Patch.Put = []gjagent.DocumentBlock{c.Patch.Put[0], c.Patch.Put[2]}
	raw, err := f.svc.documentCommand(ctx, "", c)
	if err != nil {
		t.Fatal(err)
	}
	view := raw.(documentView)
	changed, err := f.svc.documentCommand(ctx, "", documentCommand{Action: "change", DocumentRef: view.Document.DocumentRef, Inputs: map[string]any{"filter_status": "closed"}})
	if err != nil || string(view.Snapshot.Results["match"].Rows[0]["count_id"]) != "0" || string(changed.(documentView).Snapshot.Results["match"].Rows[0]["count_id"]) != "1" {
		t.Fatal(err, changed)
	}
}

func TestDocumentUnorderedRetry(t *testing.T) {
	var reads documentReads
	data := map[string]any{"data": map[string]any{"orders": []any{map[string]any{"status": "closed", "count_id": 1}, map[string]any{"status": "open", "count_id": 2}}}}
	reads.record(map[string]any{"query": `query {orders{status count_id}}`}, data)
	if len(reads.snapshot()) != 0 {
		t.Fatal("offered unordered rows to the author")
	}
	q := `query {orders(order_by:{status:asc}){status count_id}}`
	reads.record(map[string]any{"query": q}, data)
	if got := reads.snapshot(); len(got) != 1 || got[0].Definition.Query != q {
		t.Fatal(got)
	}
}

func TestDocumentTypedFilterResults(t *testing.T) {
	db, s := newSQLiteWatchServiceWithOptions(t, 10, func(c *Config) { c.Core.Threads = core.ThreadsConfig{Enabled: true} })
	if _, err := db.Exec(`CREATE TABLE sales(id INTEGER PRIMARY KEY,customer TEXT,amount REAL,paid BOOLEAN);
	INSERT INTO sales VALUES(1,'Acme',0.25,false),(2,'Acme',2.50,false),(3,'Acme',8.75,true),(4,'East',0.50,true)`); err != nil {
		t.Fatal(err)
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	f := newShareFixtureWithService(t, s)
	ctx := f.scoped(t, f.manager)
	c := documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Sales", Put: []gjagent.DocumentBlock{
		{ID: "name", Kind: "control", Title: "Customer", Control: &gjagent.DocumentControl{Type: "text", Variable: "filter_customer", Default: "Acme"}},
		{ID: "min", Kind: "control", Title: "Minimum", Control: &gjagent.DocumentControl{Type: "number", Variable: "filter_min", Default: 0.25}},
		{ID: "paid", Kind: "control", Title: "Paid", Control: &gjagent.DocumentControl{Type: "checkbox", Variable: "filter_paid", Default: false}},
		{ID: "orders", Kind: "metric", Source: "sales", Field: "count_id"},
	}}, Definitions: []gjagent.DocumentDefinition{{ID: "sales", Query: `query Sales($filter_customer:String!,$filter_min:Float!,$filter_paid:Boolean!){sales(where:{customer:{eq:$filter_customer},amount:{gte:$filter_min},paid:{eq:$filter_paid}}){count_id}}`}}}
	for _, tc := range []struct {
		values map[string]any
		count  string
	}{
		{nil, "2"}, {map[string]any{"filter_min": 0.75}, "1"},
		{map[string]any{"filter_paid": true, "filter_min": 8.75}, "1"},
		{map[string]any{"filter_customer": "East", "filter_paid": true}, "1"},
		{map[string]any{"filter_customer": "East", "filter_paid": false}, "0"},
		{map[string]any{"filter_customer": "Acme \"quoted\""}, "0"},
	} {
		c.Inputs = tc.values
		out, err := s.documentCommand(ctx, "", c)
		if err != nil {
			t.Fatal(err)
		}
		v := out.(documentView)
		if count := string(v.Snapshot.Results["sales"].Rows[0]["count_id"]); count != tc.count {
			t.Fatalf("inputs=%v got %s expected %s", tc.values, count, tc.count)
		}
		c = documentCommand{Action: "change", DocumentRef: v.Document.DocumentRef}
	}
}

func TestDocumentSaveReceipt(t *testing.T) {
	c := filteredOrders()
	c.Patch.Put = append(c.Patch.Put, gjagent.DocumentBlock{ID: "memo", Kind: "markdown", Text: "private notes"})
	d, err := (gjagent.WorkDocument{}).Apply(*c.Patch, c.Definitions)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []gjagent.DocumentRequest{{Tool: "create_document"}, {Tool: "edit_document", Selected: "low"}, {Tool: "edit_document", Selected: "memo"}} {
		r := documentSaveReceipt(d, req)
		if r["visibility"] != "private" {
			t.Fatal("missing private document visibility")
		}
		b, _ := json.Marshal(r)
		raw := string(b)
		if strings.Contains(raw, "private notes") || strings.Contains(raw, "query Count") || strings.Contains(raw, "closed") != (req.Tool == "create_document") {
			t.Fatal(raw)
		}
		if req.Tool == "create_document" && !strings.Contains(raw, `"state":["matching","chart","table"]`) {
			t.Fatal(raw)
		}
		if req.Selected == "low" && !strings.Contains(raw, `"low":["matching"]`) {
			t.Fatal(raw)
		}
		if req.Selected == "memo" && strings.Contains(raw, "filtered_views") {
			t.Fatal(raw)
		}
	}
	if d.Blocks[0].Control == nil || d.Blocks[6].Text == "" {
		t.Fatal("receipt mutated revision")
	}
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func replayFixture(t *testing.T, f *shareFixture, ctx context.Context, mode string) documentCommand {
	t.Helper()
	_, r := scheduledBatchFixture(t, f, ctx, mode)
	s := f.svc
	db := s.dbs()["app"]
	add := func(id int) {
		if _, err := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES(?,'open','2026-05-10')", id); err != nil {
			t.Fatal(err)
		}
	}
	add(1)
	a := captureOrders(t, s, ctx, r.DocumentRef)
	add(2)
	add(3)
	b := captureOrders(t, s, ctx, r.DocumentRef)
	same := captureOrders(t, s, ctx, r.DocumentRef)
	// No replay may observe these later edits to the business source.
	if _, err := db.Exec("DELETE FROM orders"); err != nil {
		t.Fatal(err)
	}
	r.Rule.Operator, r.Rule.Threshold = "above", "1"
	return documentCommand{Action: "replay", DocumentRef: r.DocumentRef, Capture: r.Capture, Replay: &documentReplayRequest{
		Head: r.Revision, Expected: "new", Timezone: "UTC", Rule: *r.Rule, Captures: []string{same.Capture, b.Capture, a.Capture},
	}}
}

func replayRead(t *testing.T, ctx context.Context, s *graphjinService, c documentCommand) documentReplay {
	t.Helper()
	raw, err := s.documentCommand(ctx, "", c)
	if err != nil {
		t.Fatal(err)
	}
	return raw.(documentReplay)
}

func replayState(t *testing.T, ctx context.Context, s *graphjinService) string {
	t.Helper()
	var state []any
	for _, table := range []string{"documents", "document_revisions", "document_captures", "watches", "approvals", "threads"} {
		cols := "id"
		if table == "documents" {
			cols = "id revision updated_at"
		}
		if table == "approvals" {
			cols = "id status"
		}
		rows, err := s.internalStoreRows(ctx, s.storeQuery(table, cols).OrderBy(gql.Asc("id")).Limit(100))
		if err != nil {
			t.Fatal(err)
		}
		state = append(state, rows)
	}
	return documentHash(state)
}

func checkReplay(t *testing.T, ctx context.Context, s *graphjinService, c documentCommand, mode string, draft bool) {
	t.Helper()
	q := c.Replay
	state := replayState(t, ctx, s)
	run := replayRead(t, ctx, s, c)
	if run.Head != c.Revision || run.Mode != mode || len(run.Points) != 3 {
		t.Fatal(run)
	}
	a, b, last := run.Points[0], run.Points[1], run.Points[2]
	if a.Capture != q.Captures[2] || a.Outcome != "clear" || a.Action != "skip" || len(a.Changes) != 0 ||
		b.Outcome != "matched" || b.Action != mode || b.Baseline != c.Capture || b.Change.Before != "0" || b.Change.After != "3" || b.Change.Delta != "3" ||
		last.Action != "reuse" || len(last.Changes) != 0 {
		t.Fatal(jsonText(run))
	}
	if draft {
		q.Captures = []string{b.Capture}
		q.Draft = true
		start := time.Now()
		b = replayRead(t, ctx, s, c).Points[0]
		t.Logf("draft took %v, action=%s", time.Since(start), b.Action)
	}
	if len(b.Changes) != 7 || b.Action != mode {
		t.Fatal(jsonText(b))
	}
	want := map[string]string{"orders!A1": "99:0", "orders!B1": "99:3", "orders!C1": "0:3", "variance!A1": ":3", "variance!B1": "0:3"}
	for i, item := range b.Changes {
		if i < 2 {
			if item.Kind != "note" || item.Block != q.Rule.Updates[i].Block || item.Before == "" || (!draft && item.After != "") ||
				(draft && (!strings.HasSuffix(item.After, "\n\n0 → 3 (+3) · 2026-05-01 to 2026-06-01 (end dates exclusive)") || strings.TrimSpace(strings.Split(item.After, "\n\n")[0]) == "")) {
				t.Fatal(item)
			}
			continue
		}
		key := item.Block + "!" + item.Cell
		formula := key == "orders!C1" || key == "variance!B1"
		if (item.Kind == "formula") != formula || item.Before+":"+item.After != want[key] {
			t.Fatal(key, item, want)
		}
		delete(want, key)
	}
	if len(want) != 0 || replayState(t, ctx, s) != state {
		t.Fatal("incomplete replay or changed state", want)
	}
}

func TestDocumentReplay(t *testing.T) {
	for _, mode := range []string{"direct", "review"} {
		t.Run(mode, func(t *testing.T) {
			f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
			c := replayFixture(t, f, ctx, mode)
			f.svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { t.Fatal("automatic model call"); return nil, nil }
			checkReplay(t, ctx, f.svc, c, mode, false)
			q := c.Replay
			q.Baseline = q.Captures[2]
			q.Captures = q.Captures[:2]
			q.Rule.Operator, q.Rule.Threshold = "increase_pct", "200"
			q.Rule.Updates = append(q.Rule.Updates[2:], reportUpdate{"variance", "C1", "rate"})
			if p := replayRead(t, ctx, f.svc, c).Points[0]; p.Outcome != "clear" || p.Change.Percent != "200" {
				t.Fatal(p)
			}
			q.Rule.Threshold = "199.999"
			p := replayRead(t, ctx, f.svc, c).Points[0]
			if p.Action != mode || !slices.ContainsFunc(p.Changes, func(x replayChange) bool { return x.Block == "variance" && x.Cell == "C1" && x.After == "2" }) {
				t.Fatal(p)
			}
			q.Baseline = ""
			if p := replayRead(t, ctx, f.svc, c).Points[0]; p.Outcome != "unavailable" || p.Action != "skip" {
				t.Fatal(p)
			}
			q.Rule.Operator, q.Rule.Threshold = "changed", ""
			if p := replayRead(t, ctx, f.svc, c).Points[0]; p.Reason != "invalid_value" || len(p.Changes) > 0 {
				t.Fatal(p)
			}
		})
	}
}

func TestLiveDocumentReplay(t *testing.T) {
	liveMaintenanceMatrix(t, func(t *testing.T, f *shareFixture, ctx context.Context) {
		c := replayFixture(t, f, ctx, "review")
		checkReplay(t, ctx, f.svc, c, "review", true)
	})
}

func TestDocumentReplayHTTP(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	c := replayFixture(t, f, ctx, "review")
	hs := &HttpService{}
	hs.Store(f.svc)
	route := hs.AgentDocuments(nil, nil)
	body := jsonText(c)
	rec := shareRequest(route, f.manager, routeAgentDocuments, body)
	var out documentReplay
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Points) != 3 || strings.Contains(rec.Body.String(), "Keep the original forecast") {
		t.Fatal(rec.Code, rec.Body)
	}
	req := httptest.NewRequest("POST", routeAgentDocuments, strings.NewReader(body)).WithContext(f.manager)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://other.invalid")
	w := httptest.NewRecorder()
	route.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	if bad := shareRequest(route, f.manager, routeAgentDocuments, strings.Replace(body, `"captures":`, `"after":999,"captures":`, 1)); bad.Code != 400 {
		t.Fatal(bad.Code)
	}
}

func TestDocumentReplayAuthorization(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	c := replayFixture(t, f, ctx, "review")
	deny := func(ctx context.Context, cmd documentCommand) {
		t.Helper()
		if _, err := s.documentCommand(ctx, "", cmd); err == nil {
			t.Fatal("accepted", cmd.Replay)
		}
	}
	deny(withAgentCaller(ctx), c)
	deny(f.scoped(t, f.reader), c)
	other := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	id := c.Replay.Captures[0]
	for _, ids := range [][]string{nil, {other.Capture}, {c.Capture}, {id, id}, {"missing"}, make([]string, 9)} {
		copy := *c.Replay
		copy.Captures = ids
		bad := c
		bad.Replay = &copy
		deny(ctx, bad)
	}
	for _, change := range []func(*documentReplayRequest){
		func(q *documentReplayRequest) { q.Draft = true },
		func(q *documentReplayRequest) { q.Head++ },
		func(q *documentReplayRequest) { q.Expected = "old" },
		func(q *documentReplayRequest) { q.Rule.Live = true },
		func(q *documentReplayRequest) { q.Rule.Updates = []reportUpdate{{Block: "signed"}} },
		func(q *documentReplayRequest) { q.Rule.Updates = []reportUpdate{{"orders", "C1", "after"}} },
		func(q *documentReplayRequest) { q.Rule.Updates = nil },
		func(q *documentReplayRequest) { q.Baseline = other.Capture },
	} {
		copy := *c.Replay
		change(&copy)
		bad := c
		bad.Replay = &copy
		deny(ctx, bad)
	}
	bad := c
	bad.Action = "edit"
	bad.Patch = &gjagent.DocumentPatch{Title: "Forbidden"}
	deny(ctx, bad)
	docShare(t, f, c.DocumentRef, docEditor, "")
	deny(ctx, c)
	deny(f.scoped(t, f.reader), c)
}

func TestDocumentReplayGrant(t *testing.T) {
	f, _ := formFixture(t, gjagent.WriteApprovalRequired)
	s, ctx := f.svc, f.scoped(t, f.reader)
	c := replayFixture(t, f, ctx, "direct")
	replayRead(t, ctx, s, c)
	d := s.workspaceDirectory
	other, err := d.create(ctx, f.target, "Separate account")
	if err != nil {
		t.Fatal(err)
	}
	deny := func(ctx context.Context) {
		t.Helper()
		if _, e := s.documentCommand(ctx, "", c); !errors.Is(e, errDocumentAccess) {
			t.Fatal("replayed another grant", e)
		}
	}
	deny(f.scoped(t, context.WithValue(f.reader, workspaceRequestedKey{}, other)))
	for _, role := range []string{"", "member"} {
		if _, err = d.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
		deny(ctx)
	}
	deny(f.scoped(t, f.reader))
}

func TestDocumentReplayRolling(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	s.agentNow = func() time.Time { return time.Date(2026, 7, 6, 15, 0, 0, 0, time.UTC) }
	c := replayFixture(t, f, ctx, "review")
	db := s.dbs()["app"]
	save := func() documentView {
		out, err := s.documentCommand(ctx, "", documentCommand{Action: "rolling", Rolling: "last_quarter", DocumentRef: c.DocumentRef, Capture: c.Capture})
		if err != nil {
			t.Fatal(err)
		}
		return out.(documentView)
	}
	if _, err := db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'a','2026-01-01'),(2,'a','2026-04-01'),(3,'b','2026-06-30')`); err != nil {
		t.Fatal(err)
	}
	first := save()
	if _, err := db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (4,'a','2026-03-01')`); err != nil {
		t.Fatal(err)
	}
	corrected := save()
	q := c.Replay
	q.Rolling, q.Timezone = "last_quarter", first.Snapshot.Window.Zone
	q.Captures = []string{corrected.Capture, first.Capture, first.Snapshot.Window.Baseline}
	run := replayRead(t, ctx, s, c)
	a, b := run.Points[1], run.Points[2]
	if run.Points[0].Reason != "window" || a.Baseline != first.Snapshot.Window.Baseline || a.BeforePeriod.From != "2026-01-01" || a.Period.From != "2026-04-01" || a.Change.Delta != "1" || b.Change.Delta != "0" || b.Action != "review" || b.Baseline != corrected.Snapshot.Window.Baseline {
		t.Fatal(jsonText(run))
	}
	q.Timezone = "Pacific/Auckland"
	if q.Timezone == first.Snapshot.Window.Zone {
		q.Timezone = "UTC"
	}
	if p := replayRead(t, ctx, s, c).Points[1]; p.Reason != "window" || p.Change != nil {
		t.Fatal(p)
	}
	q.Timezone, q.Rolling = "UTC", ""
	if p := replayRead(t, ctx, s, c).Points[1]; p.Reason != "dates" || p.Change != nil {
		t.Fatal(p)
	}
}

func TestDocumentReplayOlderRevision(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	c := replayFixture(t, f, ctx, "review")
	s := f.svc
	// New prose and a formula revision must use the current formula over
	// the historical inputs, never the old calculation.
	edit := func(p gjagent.DocumentPatch) {
		v, e := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: c.DocumentRef, Patch: &p})
		if e != nil {
			t.Fatal(e)
		}
		c.DocumentRef = v.(documentView).Document.DocumentRef
		c.Replay.Head = c.Revision
		c.Capture = captureOrders(t, s, ctx, c.DocumentRef).Capture
	}
	c.Replay.Baseline = c.Capture
	edit(gjagent.DocumentPatch{Sheets: []gjagent.DocumentSheetEdit{{ID: "orders", Cells: map[string]any{"C1": "=(B1-A1)*2"}}}})
	p := replayRead(t, ctx, s, c).Points[1]
	if p.Revision != c.Revision-1 || !slices.ContainsFunc(p.Changes, func(x replayChange) bool { return x.Block == "orders" && x.Cell == "C1" && x.After == "6" }) {
		t.Fatal(p)
	}
	v, e := s.loadDocument(ctx, "", c.DocumentRef)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: c.DocumentRef, Patch: &gjagent.DocumentPatch{Title: "Changed"}}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.documentCommand(ctx, "", c); !errors.Is(e, errDocumentConflict) {
		t.Fatal("stale head", e)
	}
	x := v
	x.Document.Definitions = slices.Clone(v.Document.Definitions)
	x.Document.Definitions[0].Query += " "
	if replayCompatible(v, x, "metric") {
		t.Fatal("changed query")
	}
	x = v
	x.Snapshot.Inputs = map[string]any{"filter_region": "East"}
	if replayCompatible(v, x, "metric") {
		t.Fatal("changed filters")
	}
}

func TestDocumentReplayDraft(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
		c := replayFixture(t, f, ctx, "review")
		s := f.svc
		patch := jsonText(gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{{ID: "intro", Kind: "markdown", Text: "Orders increased."}, {ID: "follow", Kind: "markdown", Title: "Next check", Text: "Check dispatch."}}})
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`const draft=await edit_document({instruction:inputs.instruction});console.log(draft)`),
			ax.Object("results", ax.Array(ax.Object("content", patch, "function_calls", ax.Array()))),
			leadCode(`respond("Prepared a draft")`), leadAnswers("Draft prepared.")}}
		var shared bool
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) {
			if revoked && !shared {
				shared = true
				docShare(t, f, c.DocumentRef, docEditor, "")
			}
			return model, nil
		}
		if revoked {
			c.Replay.Draft = true
			c.Replay.Captures = c.Replay.Captures[1:2]
			if _, err := s.documentCommand(ctx, "", c); !shared || !errors.Is(err, errDocumentAccess) {
				t.Fatal("audience change", err)
			}
		} else {
			checkReplay(t, ctx, s, c, "review", true)
		}
	}
}

func TestDocumentReplayCalculationLimits(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	c := replayFixture(t, f, ctx, "direct")
	s := f.svc
	c.Replay.Baseline = c.Capture
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { t.Fatal("unexpected model spend"); return nil, nil }
	replace := func(cells map[string]any) {
		v, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: c.DocumentRef, Patch: &gjagent.DocumentPatch{
			Sheets: []gjagent.DocumentSheetEdit{{ID: "orders", Cells: cells}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		c.DocumentRef = v.(documentView).Document.DocumentRef
		c.Replay.Head = c.Revision
		c.Capture = captureOrders(t, s, ctx, c.DocumentRef).Capture
	}
	// Targeting A1 with zero makes the current formula fail. Reject both
	// copies and avoid calling the author even for an explicit draft.
	replace(map[string]any{"C1": "=B1/A1"})
	for _, point := range replayRead(t, ctx, s, c).Points[1:] {
		if point.Action != "skip" || point.Reason != "calculation" || len(point.Changes) > 0 {
			t.Fatal(point)
		}
	}
	c.Replay.Captures = c.Replay.Captures[1:2]
	c.Replay.Draft = true
	if p := replayRead(t, ctx, s, c).Points[0]; p.Reason != "calculation" {
		t.Fatal(p)
	}
	c.Replay.Draft = false
	cells := map[string]any{"C1": "=B1-A1"}
	for i := 2; i <= 41; i++ {
		cells[fmt.Sprintf("C%d", i)] = "=B1*2"
	}
	replace(cells)
	p := replayRead(t, ctx, s, c).Points[0]
	if p.More != 10 || len(p.Changes) != 37 || p.Changes[4].Block != "variance" || p.Changes[4].Kind != "input" {
		t.Fatal("lost inputs or uncapped formulas", p.More, len(p.Changes))
	}
}

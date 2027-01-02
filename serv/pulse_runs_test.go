package serv

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestPulseCountsNeverDisplaceThreadEvidence(t *testing.T) {
	rec := newRunAudit(t.Context(), "", auditInputs{})
	rec.audit.Config = strings.Repeat("x", maxRunAuditBytes-len(jsonText(rec.audit))-16)
	rec.audit.Delegations = &gjagent.DelegationCounts{Total: 2, Errors: 1}
	raw := rec.snapshot()
	if raw == "" || len(raw) > maxRunAuditBytes || strings.Contains(raw, "delegations") || !strings.Contains(raw, rec.audit.Config) {
		t.Fatal("optional counters displaced the original audit")
	}
}

func TestPulseSettledRunActivity(t *testing.T) {
	s := newSQLiteThreadService(t)
	ctx := threadUserCtx("alice")
	th, err := s.createThread(ctx, threadSpec{Title: "private title"})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(th, "id")
	turn := func(req gjagent.Request, resp gjagent.Response) string {
		t.Helper()
		run, err := s.prepareThreadRun(ctx, tid, &req)
		if err != nil {
			t.Fatal(err)
		}
		runner := &scriptedAgentRunner{resp: resp, emit: []gjagent.ActionEvent{
			{Source: "new-worker", Tool: "new-capability", Status: "running", Delegate: 1},
			{Source: "new-worker", Tool: "new-capability", Status: gjagent.StatusError, Delegate: 1},
			{Source: "new-worker", Tool: "new-capability", Status: gjagent.StatusAnswered, Delegate: 1},
		}}
		if _, err = run.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil); err != nil {
			t.Fatal(err)
		}
		return run.runID
	}
	read := func(c context.Context, now time.Time) []pulseRecord {
		t.Helper()
		owner, _ := artifactUserID(c)
		out := s.explorePulse(c, "", owner, "runs", "", "", false, now)
		if out.Partial || out.Explore == nil || out.Explore.From == nil || out.Explore.Zone == "" {
			t.Fatalf("missing results %+v", out)
		}
		for _, field := range []string{"private", "new-capability", "new-worker", "execution_audit", "delegations_raw", "evidence", "query", "prompt"} {
			if strings.Contains(jsonText(out), field) {
				t.Fatalf("leaked %s: %s", field, jsonText(out))
			}
		}
		return out.Explore.Records
	}
	reply := gjagent.Response{Status: gjagent.StatusAnswered, Answer: "private reply",
		Data: map[string]any{"delegations": []any{
			map[string]any{"status": gjagent.StatusAnswered, "question": "private request"},
			map[string]any{"status": gjagent.StatusError, "error": "private failure"},
		}},
		Evidence: map[string]any{"delegations": []any{
			map[string]any{"delegate": 1}, map[string]any{"delegate": 2},
		}}}
	id := turn(gjagent.Request{Instruction: "How many batches were roasted last week and how many failed inspection?"}, reply)
	// A stale terminal update and a second read must not duplicate the run,
	// or replace a useful answer with a worker's intermediate error.
	if err = s.finishRun(ctx, id, runStatusFailed, "private", gjagent.Response{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rows := read(ctx, time.Now())
		if len(rows) != 1 || rows[0].State != "answered" || rows[0].At == nil || rows[0].ThreadID != tid || rows[0].MessageSeq != "2" ||
			rows[0].Delegations == nil || *rows[0].Delegations != (gjagent.DelegationCounts{Total: 2, Errors: 1}) {
			t.Fatalf("activity %s", jsonText(rows))
		}
	}
	raw, err := s.internalStoreRows(ctx, s.storeQuery("runs", "execution_audit").Where(gql.Eq("id", id)))
	if err != nil || len(raw) != 1 {
		t.Fatal(err)
	}
	if a := s.threadAuditView(ctx, raw[0]); a == nil || a.Delegations != nil {
		t.Fatal("summary escaped into public thread audit")
	}
	if len(read(threadUserCtx("bob"), time.Now())) != 0 || len(read(ctx, time.Now().AddDate(0, 0, 8))) != 0 {
		t.Fatal("crossed owner or calendar")
	}
	if slices.Contains(pulseSections(s.pulseSources(ctx, "other")), "runs") {
		t.Fatal("no per-namespace proof")
	}
	if got := s.personalPulse(ctx, "", "alice", "", "", false, time.Now()); got.Explore != nil || got.Lead != nil || !slices.Contains(got.Sections, "runs") {
		t.Fatal(got)
	}
	checkCounts := func(c context.Context, completed int64) {
		t.Helper()
		owner, _ := artifactUserID(c)
		out := s.explorePulse(c, "", owner, "activity", "", "", false, time.Now())
		if out.Partial || out.Explore == nil || out.Explore.Activity == nil || len(out.Explore.Activity.Completed) != pulseDays || out.Explore.Activity.Completed[pulseDays-1] != completed || strings.Contains(jsonText(out), "private") {
			t.Fatal(jsonText(out))
		}
	}
	checkCounts(ctx, 1)
	checkCounts(threadUserCtx("bob"), 0)
	s.conf().Core.Threads.DisableExecutionAudit = true
	checkCounts(ctx, 1)
	if rows := read(ctx, time.Now()); len(rows) != 1 || rows[0].State != "answered" || rows[0].Delegations != nil {
		t.Fatal("disabled audit", rows)
	}
	s.conf().Core.Threads.DisableExecutionAudit = false
	if _, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Where(gql.Eq("id", id)).Update(map[string]any{"label_scope": "revoked"})); err != nil {
		t.Fatal(err)
	}
	if len(read(ctx, time.Now())) != 0 {
		t.Fatal("revoked label")
	}
	checkCounts(ctx, 0)
}

func TestPulseRunWindowAndParentAccess(t *testing.T) {
	s := newSQLiteThreadService(t)
	ctx := threadUserCtx("alice")
	now := time.Date(2027, 1, 6, 14, 50, 1, 120000000, time.UTC)
	create := func(spec threadSpec) map[string]any {
		t.Helper()
		th, err := s.createThread(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		row, err := s.threadStoreRow(ctx, stringMapValue(th, "id"))
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	th := create(threadSpec{})
	hidden := create(threadSpec{Channel: threadChannelNotification, ChannelRef: "gone"})
	add := func(parent map[string]any, id, status string, at time.Time) {
		t.Helper()
		if err := s.insertRun(ctx, parent, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Where(gql.Eq("id", id)).Update(map[string]any{
			"status": status, "finished_at": at.UTC().Format(time.RFC3339Nano), "error": "private failure"})); err != nil {
			t.Fatal(err)
		}
	}
	add(hidden, "unavailable", runStatusDone, now)
	add(th, "running", runStatusRunning, now)
	add(th, "earlier", runStatusFailed, now.Add(-20*time.Millisecond))
	add(th, "boundary", runStatusCancelled, now)
	add(th, "future", runStatusDone, now.Add(time.Nanosecond))
	add(th, "old", runStatusDone, now.AddDate(0, 0, -8))
	read := func() pulseSnapshot { return s.explorePulse(ctx, "", "alice", "runs", "", "", false, now) }
	out := read()
	if out.Partial || out.Explore == nil || len(out.Explore.Records) != 2 || strings.Contains(jsonText(out), "private") {
		t.Fatal(jsonText(out))
	}
	states := map[string]bool{}
	for _, row := range out.Explore.Records {
		states[row.State] = true
	}
	if !states["cancelled"] || !states["failed"] {
		t.Fatal(states)
	}
	for i := range 51 {
		add(th, fmt.Sprintf("later%d", i), runStatusDone, now.Add(-time.Minute))
	}
	if out = read(); !out.Partial || out.Explore == nil || len(out.Explore.Records) > 50 {
		t.Fatal("unbounded run read")
	}
	add(th, "last-week", runStatusDone, now.AddDate(0, 0, -6))
	chart := func() pulseSnapshot { return s.explorePulse(ctx, "", "alice", "activity", "", "", false, now) }
	out = chart()
	if out.Partial || out.Explore == nil || out.Explore.Activity == nil || !slices.Equal(out.Explore.Activity.Failed, []int64{0, 0, 0, 0, 0, 0, 1}) || !slices.Equal(out.Explore.Activity.Completed, []int64{1, 0, 0, 0, 0, 0, 51}) || strings.Contains(jsonText(out), "private") {
		t.Fatal(jsonText(out))
	}
	day := s.explorePulse(ctx, "", "alice", "runs", "", "2026-12-31", false, now)
	if day.Partial || day.Explore == nil || len(day.Explore.Records) != 1 || day.Explore.Records[0].ID != reviewKey("last-week") {
		t.Fatal(jsonText(day))
	}
	for i := 51; i < pulseScanLimit; i++ {
		add(th, fmt.Sprintf("later%d", i), runStatusDone, now.Add(-time.Minute))
	}
	if out = chart(); !out.Partial || out.Explore == nil || out.Explore.Activity == nil || out.Explore.Activity.Completed != nil || out.Explore.Activity.Failed != nil {
		t.Fatal(jsonText(out))
	}
}

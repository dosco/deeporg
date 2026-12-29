package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func TestDocumentWorkspaceHistory(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := maintenanceFixture(t, f, ctx, "direct", "chat")
	tools := documentTools{s: s}
	req := gjagent.DocumentRequest{Tool: "checkpoint_document", DocumentRef: v.Document.DocumentRef, Label: "Before dispatch", Rolling: "saved"}
	call := func(run string) gjagent.DocumentReply {
		t.Helper()
		out, err := tools.DocumentTool(withRunThread(withAgentCaller(ctx), f.tid, run), req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	a := call("a")
	if a.Capture == "" || call("a").Capture != a.Capture || call("b").Capture == a.Capture {
		t.Fatal("checkpoint replay or explicit duplicate")
	}
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status,updated_at) VALUES(1,'open','2026-05-01')"); err != nil {
		t.Fatal(err)
	}
	req.Label = "Ready"
	b := call("c")
	req.Tool = "document_history"
	page := call("recent").Value.(map[string]any)
	pair := mapFromAny(page["latest_comparison"])
	if pair["to"] != b.Capture || pair["metrics"].([]documentChange)[0].Delta != "1" {
		t.Fatal("missing frozen metric change", pair)
	}
	req.Tool = "checkpoint_document"
	for i := 0; i < 5; i++ {
		call(fmt.Sprint(i))
	}
	req.Tool = "document_history"
	points := call("list").Value.(map[string]any)
	if len(points["points"].([]historyPoint)) != 7 || !strings.Contains(jsonText(points), "Ready") {
		t.Fatal(points)
	}
	req.Before = stringMapValue(points, "next_capture")
	if req.Before == "" || !strings.Contains(jsonText(call("older").Value), "Before dispatch") {
		t.Fatal(points)
	}
	req.Tool = "compare_document"
	req.FromPoint, req.ToPoint = a.Capture, b.Capture
	changes := call("compare").Value.(map[string]any)["changes"].([]documentChange)
	if changes[0].Delta != "1" || changes[0].Before != "0" || changes[0].After != "1" {
		t.Fatal(changes)
	}
	req.FromPoint, req.ToPoint = "r1", "r2"
	if !call("revisions").Value.(map[string]any)["policy_changed"].(bool) {
		t.Fatal("missing policy change")
	}
	req.FromPoint, req.ToPoint = a.Capture, captureOrders(t, s, ctx, gjagent.DocumentRef{}).Capture
	if _, err := tools.DocumentTool(ctx, req); err == nil {
		t.Fatal("compared unrelated history")
	}
	docShare(t, f, v.Document.DocumentRef, docEditor, "")
	other := f.scoped(t, f.reader)
	req.Tool = "document_history"
	if _, err := tools.DocumentTool(other, req); err == nil {
		t.Fatal("private history exposed")
	}
	if _, err := s.documentCommand(other, "", documentCommand{Action: "timeline", DocumentRef: v.Document.DocumentRef}); err == nil {
		t.Fatal("private timeline exposed")
	}
	key := documentRoomKey{workAccountID(ctx), "", req.ID}
	end := s.documentRooms.activity(key, "Editing document")
	if s.documentRooms.snapshot(key, "", v, time.Now()).Agent == "" {
		t.Fatal("activity missing")
	}
	end()
	if s.documentRooms.snapshot(key, "", v, time.Now()).Agent != "" {
		t.Fatal("stale activity")
	}
}

func workspaceRun(t *testing.T, ctx context.Context, s *graphjinService, report scheduledDocumentReport, mode string, live bool) {
	t.Helper()
	db := s.dbs()["app"]
	db.SetMaxOpenConns(1)
	input, _ := json.Marshal(map[string]any{"input": map[string]any{"name": "Report " + report.Capture, "schedule": map[string]any{"cron": "0 9 * * *", "timezone": "America/Vancouver"}, "delivery_json": map[string]any{"kind": "document", "report": report}}})
	result, err := s.gj().GraphQL(ctx, `mutation Schedule($input: gj_watchInput!) {gj_watch(insert: $input) { id routine_thread_id }}`, input, nil)
	if err != nil {
		t.Fatal("create schedule", err)
	}
	row := mapFromAny(mapFromAny(parseJSONValue(string(result.Data)))["gj_watch"])
	id := stringMapValue(row, "id")

	due := time.Now().UTC().Truncate(time.Minute)
	tick := func(i int) gjagent.Response {
		t.Helper()
		if !live {
			text := []string{"", "Order volume rose.", "Demand increased again.", "More orders arrived.", "Orders rose once again."}[i]
			patch := jsonText(gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{{ID: "intro", Kind: "markdown", Text: text}}})
			model := &leadModelClient{responses: []ax.Value{
				leadCode(`const draft=await edit_document({instruction:inputs.instruction});console.log(draft)`),
				ax.Object("results", ax.Array(ax.Object("content", patch, "function_calls", ax.Array()))),
				leadCode(`respond("Prepared a draft")`), leadAnswers("Draft prepared.")}}
			s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		}
		if i != 3 {
			if _, e := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES(?,'open','2026-05-10')", i+20); e != nil {
				t.Fatal(e)
			}
		}
		at := due.Add(time.Duration(i) * time.Minute)
		setWatchNextFire(t, db, id, at)
		if sweep, e := s.sweepWatchSchedules(t.Context(), at.Add(time.Second)); e != nil || sweep.Fired != 1 {
			t.Fatal(sweep, e)
		}
		eventID, _ := watchScheduleEventID(id, at)
		event, e := s.internalWatchEventStoreRow(ctx, eventID)
		if e != nil || event == nil {
			t.Fatal(e)
		}
		s.dispatch = &taskDispatch{background: &taskqueue.Queue{}}
		defer func() { s.dispatch = nil }()
		if e = s.processWatchDeliveryRow(t.Context(), event); e != nil {
			t.Fatal("delivery", e)
		}
		msgs, e := s.threadMessages(ctx, stringMapValue(row, "routine_thread_id"))
		var resp gjagent.Response
		if e != nil || len(msgs) == 0 || json.Unmarshal([]byte(jsonMapString(msgs[len(msgs)-1], "response")), &resp) != nil {
			t.Fatal("missing receipt", e, len(msgs))
		}
		t.Log(i, resp.Status, resp.Answer, gjagent.SummarizeUsage(resp.Usage))
		return resp
	}
	for i := 1; i <= 2; i++ {
		resp := tick(i)
		if mode == "review" {
			if resp.Approval == nil || resp.Status != gjagent.StatusNeedsApproval {
				t.Fatal("missing approval", resp.Errors)
			}
			v, e := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: report.ID})
			if e != nil || v.Head != report.Revision+int64(i)-1 {
				t.Fatal("early write", e)
			}
			if _, e = s.decideApproval(ctx, resp.Approval.ID, "approve", resp.Approval.Hash); e != nil {
				t.Fatal("approve", e)
			}
		}
		v, e := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: report.ID})
		if e != nil || v.Head != report.Revision+int64(i) || v.checkpoint.Routine == "" || v.checkpoint.Evidence != stringMapValue(mapFromAny(resp.Evidence), "document_capture") || !strings.Contains(v.Document.Blocks[0].Text, fmt.Sprintf("→ %d", i)) {
			t.Fatal("unexpected head", v.Head, e, v.checkpoint, v.Document.Blocks[0].Text)
		}
		if _, e = s.scheduledDocument(ctx, report); e != nil {
			t.Fatal("schedule lost its own successor", e)
		}
		state, e := s.documentCommand(ctx, "", documentCommand{Action: "history", DocumentRef: report.DocumentRef, Capture: report.Capture})
		if e != nil || !boolMapValue(mapFromAny(state), "can_schedule") {
			t.Fatal("cannot manage original schedule", e)
		}
		if live {
			break
		}
	}
	if !live {
		same := tick(3)
		if !boolMapValue(mapFromAny(same.Evidence), "unchanged") || same.Approval != nil || gjagent.SummarizeUsage(same.Usage).TotalTokens != 0 {
			t.Fatal("repeated unchanged work", same)
		}
		if mode == "review" {
			pending := tick(4).Approval
			if pending == nil {
				t.Fatal("missing later proposal")
			}
			if _, e := s.documentCommand(ctx, "", documentCommand{Action: "proposal", DocumentRef: gjagent.DocumentRef{ID: report.ID, Revision: report.Revision + 2}, ApprovalID: pending.ID}); e != nil {
				t.Fatal("preview latest proposal", e)
			}
			watch, e := s.internalWatchStoreRow(ctx, id)
			if e != nil {
				t.Fatal(e)
			}
			if e = s.pauseWatchForReview(ctx, watch, watchReviewPending); e != nil {
				t.Fatal(e)
			}
			if _, e = s.decideApproval(ctx, pending.ID, "approve", pending.Hash); e == nil {
				t.Fatal("paused routine advanced document")
			}
		}
	}
	v, e := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: report.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: v.Document.DocumentRef, Patch: &gjagent.DocumentPatch{Title: "Human revision"}}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.scheduledDocument(ctx, report); e == nil {
		t.Fatal("unrelated revision accepted")
	}
}
func TestScheduledDocumentWorkspace(t *testing.T) {
	for _, mode := range []string{"direct", "review"} {
		t.Run(mode, func(t *testing.T) {
			f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
			s := f.svc
			v := maintenanceFixture(t, f, ctx, mode, "scheduled")
			pin := captureOrders(t, s, ctx, v.Document.DocumentRef)
			report := scheduledDocumentReport{DocumentRef: v.Document.DocumentRef, Capture: pin.Capture, Rule: &reportRule{Metric: "metric", Operator: "changed", Investigate: true, Maintain: "intro"}}
			for _, bad := range []reportRule{
				{Metric: "metric", Operator: "changed", Investigate: true, Live: true, Maintain: "intro"},
				{Metric: "metric", Operator: "changed", Maintain: "intro"},
				{Metric: "metric", Operator: "changed", Investigate: true, Maintain: "metric"},
				{Metric: "metric", Operator: "changed", Investigate: true, Maintain: "intro", Decision: "intro"},
			} {
				unsafe := report
				unsafe.Rule = &bad
				if _, e := s.scheduledDocument(ctx, unsafe); e == nil {
					t.Fatal("accepted invalid note target", bad)
				}
			}
			unsafe := report
			unsafe.Recipients = []string{f.member.owner()}
			if _, e := s.scheduledDocument(ctx, unsafe); e == nil {
				t.Fatal("scheduled private analysis for recipients")
			}
			workspaceRun(t, ctx, s, report, mode, false)
		})
	}
}

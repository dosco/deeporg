package serv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func TestScheduledDocumentReport(t *testing.T) {
	for _, test := range []string{"fresh", "journal", "edited", "revoked", "paused", "rescheduled", "resumed", "reenrolled"} {
		t.Run(test, func(t *testing.T) {
			f := newShareFixture(t)
			s := f.svc
			ctx := f.scoped(t, f.reader)
			db := s.dbs()["app"]
			if test == "journal" {
				// The installation and the report may share a single SQLite connection.
				db.SetMaxOpenConns(1)
			}
			out, err := s.documentCommand(ctx, "", orderDocument())
			if err != nil {
				t.Fatal(err)
			}
			v := out.(documentView)
			ref := v.Document.DocumentRef
			pin, err := s.captureDocument(ctx, v, v.Snapshot.Digest)
			if err != nil {
				t.Fatal(err)
			}
			report := scheduledDocumentReport{ref, pin.Capture}
			cron := "0 9 * * *"
			create := func(ctx context.Context) (map[string]any, error) {
				vars, err := json.Marshal(map[string]any{"input": map[string]any{
					"name": "monthly_orders", "schedule": map[string]any{"cron": cron, "timezone": "America/Vancouver"},
					"delivery_json": map[string]any{"kind": "document", "report": report},
				}})
				if err != nil {
					t.Fatal(err)
				}
				res, err := s.gj().GraphQL(ctx, `mutation Schedule($input: gj_watchInput!) {
					gj_watch(insert: $input) { id schedule next_fire_at routine_thread_id }
				}`, vars, nil)
				if err != nil {
					return nil, err
				}
				return mapFromAny(mapFromAny(parseJSONValue(string(res.Data)))["gj_watch"]), nil
			}
			if _, err := create(f.scoped(t, f.manager)); err == nil {
				t.Fatal("another member scheduled a private report")
			}
			if _, err := create(withAgentCaller(ctx)); err == nil {
				t.Fatal("agent scheduled a document write")
			}
			row, err := create(ctx)
			if err != nil {
				t.Fatal(err)
			}
			id := stringMapValue(row, "id")
			toggle := func(enabled bool) error {
				vars, _ := json.Marshal(map[string]any{"id": id, "enabled": enabled})
				_, err := s.gj().GraphQL(ctx, `mutation Toggle($id: String!, $enabled: Boolean!) {
					gj_watch(where: {id: {eq: $id}}, update: {enabled: $enabled}) { id enabled status }
				}`, vars, nil)
				return err
			}
			if test == "resumed" {
				stored, err := s.internalWatchStoreRow(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.pauseWatchForReview(ctx, stored, watchReviewPending); err != nil {
					t.Fatal(err)
				}
				if err := toggle(true); err != nil {
					t.Fatal(err)
				}
			}
			due := time.Now().UTC().Truncate(time.Minute)
			setWatchNextFire(t, db, id, due)
			if sweep, err := s.sweepWatchSchedules(t.Context(), due.Add(time.Second)); err != nil || sweep.Fired != 1 {
				t.Fatal(sweep, err)
			}
			eventID, _ := watchScheduleEventID(id, due)
			event, err := s.internalWatchEventStoreRow(ctx, eventID)
			if err != nil || event == nil {
				t.Fatal(err)
			}
			d := s.workspaceDirectory
			switch test {
			case "edited":
				_, err = s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "New orders"}})
			case "revoked":
				p, e := d.currentPolicy(ctx, f.owner.ID)
				if e != nil {
					t.Fatal(e)
				}
				delete(p.Assignments, f.member.owner())
				_, err = d.savePolicy(ctx, f.owner.ID, 0, p)
			case "reenrolled":
				for _, role := range []string{"", "member"} {
					if _, e := d.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); e != nil {
						t.Fatal(e)
					}
				}
			case "paused":
				err = toggle(false)
			case "rescheduled":
				cron = "0 11 * * *"
				updated, err := create(ctx)
				if err != nil || stringMapValue(updated, "id") != id {
					t.Fatal(updated, err)
				}
			case "fresh", "journal", "resumed":
				_, err = db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'private-row','2026-05-10')`)
			}
			if err != nil {
				t.Fatal(err)
			}
			if test == "journal" {
				// Drive the already-claimed job locally, with the durable thread
				// path enabled but no Redis worker or model.
				s.dispatch = &taskDispatch{background: &taskqueue.Queue{}}
				err = s.processWatchDeliveryRow(t.Context(), event)
			} else {
				err = s.processPendingWatchDeliveries(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			count := func() int {
				var n int
				if e := db.QueryRow(`SELECT count(*) FROM "_graphjin_document_captures" WHERE document_id=?`, ref.ID).Scan(&n); e != nil {
					t.Fatal(e)
				}
				return n
			}
			if test == "edited" || test == "revoked" {
				w, e := s.internalWatchStoreRow(t.Context(), id)
				if e != nil || watchRowRunnable(w) {
					t.Fatalf("stale watch still active: %v, %v", w, e)
				}
			}
			if test == "edited" && toggle(true) == nil {
				t.Fatal("resumed a stale report")
			}
			if test != "fresh" && test != "journal" && test != "resumed" {
				if n := count(); n != 1 {
					t.Fatalf("invalidated schedule saved %d reports", n)
				}
				return
			}
			messages, err := s.threadMessages(ctx, stringMapValue(row, "routine_thread_id"))
			if err != nil || len(messages) != 2 || count() != 2 {
				stored, _ := s.internalWatchEventStoreRow(ctx, eventID)
				t.Fatalf("messages %v, event %v, err %v", messages, stored, err)
			}
			raw := jsonMapString(messages[1], "response")
			var resp gjagent.Response
			if json.Unmarshal([]byte(raw), &resp) != nil || resp.Document == nil || *resp.Document != ref || strings.Contains(raw, "private-row") {
				t.Fatalf("thread should contain just a reference: %s", raw)
			}
			capture := stringMapValue(mapFromAny(resp.Evidence), "document_capture")
			frozen := documentCommand{Action: "frozen", DocumentRef: ref, Capture: capture}
			result, err := s.documentCommand(ctx, "", frozen)
			if err != nil || string(result.(documentView).Snapshot.Results["total"].Rows[0]["count_id"]) != "1" {
				t.Fatal(result, err)
			}
			if _, err = s.documentCommand(f.scoped(t, f.manager), "", frozen); err == nil {
				t.Fatal("report leaked")
			}
			// Simulate another replica recovering between capture and acknowledgement.
			retry := documentReportRunner{s, watchRuntimeDefinition{ID: id}, watchDeliveryEventFromRow(event), report}
			if _, err := retry.Run(ctx, gjagent.Request{}); err != nil || count() != 2 {
				t.Fatal("duplicate capture", err)
			}
		})
	}
}

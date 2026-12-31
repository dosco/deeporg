package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func TestScheduledDocumentReport(t *testing.T) {
	for _, test := range []string{"unchanged", "policy", "rolling", "fresh", "journal", "matched", "quiet", "investigate", "live", "unavailable", "edited", "revoked", "paused", "rescheduled", "resumed", "reenrolled"} {
		t.Run(test, func(t *testing.T) {
			f := newShareFixture(t)
			s := f.svc
			ctx := f.scoped(t, f.reader)
			db := s.dbs()["app"]
			if test == "journal" || test == "investigate" || test == "live" {
				// The installation and the report may share a single SQLite connection.
				db.SetMaxOpenConns(1)
			}
			out, err := s.documentCommand(ctx, "", orderDocument())
			if err != nil {
				t.Fatal(err)
			}
			v := out.(documentView)
			if test == "unchanged" || test == "policy" {
				db.SetMaxOpenConns(1)
				p := &gjagent.DocumentMaintenance{Purpose: "Weekly report", Edits: "disabled", Refresh: "scheduled", Checkpoints: "on_change"}
				if _, e := s.documentCommand(ctx, "", documentCommand{Action: "maintenance", DocumentRef: v.Document.DocumentRef, Maintenance: p}); e != nil {
					t.Fatal(e)
				}
				current, e := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: gjagent.DocumentRef{ID: v.Document.ID}})
				if e != nil {
					t.Fatal(e)
				}
				v = current.(documentView)
			}
			ref := v.Document.DocumentRef
			pin, err := s.captureDocument(ctx, v, v.Snapshot.Digest)
			if err != nil {
				t.Fatal(err)
			}
			report := scheduledDocumentReport{DocumentRef: ref, Capture: pin.Capture}
			const finding = "Demand changed. Investigate order timing."
			model := &leadModelClient{responses: []ax.Value{leadCode(`respond("Explain the change", inputs.attached.document_selection)`), leadAnswers(finding)}}
			s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
			if test == "matched" || test == "quiet" || test == "investigate" || test == "live" || test == "unavailable" {
				report.Rule = &reportRule{Metric: "metric", Decision: "intro", Operator: "above", Threshold: "0", Investigate: test != "matched", Live: test == "live"}
				if test == "live" {
					model.responses[0] = leadCode(`respond("Explain the change", inputs.attached.report_comparison)`)
				}
				if test == "unavailable" {
					model.responses = nil
				}
				if test == "quiet" {
					report.Rule.Threshold = "1"
				}
			}
			cron := "0 9 * * *"
			if test == "rolling" {
				cron = "0 9 * * 1"
				db.SetMaxOpenConns(1)
				report.Rolling = "last_week"
				report.Recipients = []string{f.owner.owner()}
				report.Rule = &reportRule{Metric: "metric", Operator: "decrease_pct", Threshold: "10", Decision: "intro"}
			}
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
			if test == "fresh" {
				if _, err := s.documentCommand(ctx, "", documentCommand{Action: "archive", DocumentRef: ref}); !errors.Is(err, errDocumentInUse) {
					t.Fatalf("scheduled document could be archived: %v", err)
				}
			}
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
			if test == "rolling" {
				due = time.Date(2026, 6, 8, 16, 0, 0, 0, time.UTC)
			}
			setWatchNextFire(t, db, id, due)
			// Exercise a delayed delivery. Event retention applies to the time
			// of the sweep, while the windows must follow the intended tick.
			fired := time.Now().UTC()
			if fired.Before(due) {
				fired = due
			}
			if sweep, err := s.sweepWatchSchedules(t.Context(), fired.Add(time.Second)); err != nil || sweep.Fired != 1 {
				t.Fatal(sweep, err)
			}
			eventID, _ := watchScheduleEventID(id, due)
			event, err := s.internalWatchEventStoreRow(ctx, eventID)
			if err != nil || event == nil {
				t.Fatal(err)
			}
			d := s.workspaceDirectory
			switch test {
			case "rolling":
				_, err = db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'held','2026-05-25'),(2,'open','2026-05-31'),(3,'open','2026-06-01'),(4,'open','2026-06-08')`)
			case "policy":
				p := &gjagent.DocumentMaintenance{Purpose: "Weekly report", Edits: "disabled", Refresh: "manual", Checkpoints: "on_change"}
				_, err = s.documentCommand(ctx, "", documentCommand{Action: "maintenance", DocumentRef: ref, Maintenance: p})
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
			case "fresh", "journal", "resumed", "matched", "quiet", "investigate", "live", "unavailable":
				_, err = db.Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'private-row','2026-05-10')`)
			}
			if err != nil {
				t.Fatal(err)
			}
			if test == "journal" || test == "investigate" || test == "live" || test == "rolling" || test == "unchanged" {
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
			if test == "unchanged" {
				messages, e := s.threadMessages(ctx, stringMapValue(row, "routine_thread_id"))
				var resp gjagent.Response
				if e != nil || count() != 1 || len(messages) != 2 || json.Unmarshal([]byte(jsonMapString(messages[1], "response")), &resp) != nil ||
					!s.quietReport(ctx, &report, resp) || stringMapValue(mapFromAny(resp.Evidence), "document_capture") != pin.Capture {
					t.Fatal("unchanged report", e, count(), resp)
				}
				return
			}
			if test == "edited" || test == "revoked" || test == "policy" {
				w, e := s.internalWatchStoreRow(t.Context(), id)
				if e != nil || watchRowRunnable(w) {
					t.Fatalf("stale watch still active: %v, %v", w, e)
				}
			}
			if (test == "edited" || test == "policy") && toggle(true) == nil {
				t.Fatal("resumed a stale report")
			}
			if test != "fresh" && test != "journal" && test != "resumed" && report.Rule == nil {
				if n := count(); n != 1 {
					t.Fatalf("invalidated schedule saved %d reports", n)
				}
				return
			}
			expectedCaptures := 2
			if test == "rolling" {
				expectedCaptures++
			}
			messages, err := s.threadMessages(ctx, stringMapValue(row, "routine_thread_id"))
			if err != nil || len(messages) != 2 || count() != expectedCaptures {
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
			if report.Rule != nil {
				review := result.(documentView).Snapshot.Review
				baseline, delta := pin.Capture, "1"
				if test == "rolling" {
					w := result.(documentView).Snapshot.Window
					if w == nil || w.Zone != "America/Vancouver" || !w.AsOf.Equal(due) || w.Previous.From != "2026-05-25" || w.Baseline == pin.Capture || review == nil || review.Change.Percent != "-50" {
						t.Fatal(w, review)
					}
					baseline, delta = w.Baseline, "-1"
					// The Inbox link opens only the current period. The comparison
					// window and the owner's threshold stay private.
					report = *watchDocumentReport(event)
					viewer := f.scoped(t, f.manager)
					key := documentNoticeKey(eventID, report.Grants[f.owner.owner()])
					n, err := s.notificationForOwner(viewer, notificationID(f.owner.owner(), f.owner.account(), key), f.owner.owner(), f.owner.account())
					if err != nil {
						t.Fatal(err)
					}
					shared, err := s.openScheduledDocument(viewer, n)
					if err != nil || shared.Capture != capture || shared.Snapshot.Window != nil || shared.Snapshot.Review != nil {
						t.Fatal("wrong rolling delivery", shared.Capture, err)
					}
				}
				if review == nil || review.Baseline != baseline || review.Change.Delta != delta || review.Rule.Decision != "intro" {
					t.Fatalf("review %+v", review)
				}
				notes, err := s.listNotifications(ctx, true, 0, "")
				if err != nil || (len(notes) == 0) != (test == "quiet") || strings.Contains(jsonText(notes), finding) || strings.Contains(raw, finding) || strings.Contains(raw, "matched") || strings.Contains(raw, "quiet") {
					t.Fatal(notes, raw, err)
				}
				want := "matched"
				if test == "quiet" {
					want = "clear"
				}
				expectsFinding := test == "investigate" || test == "live"
				if review.Outcome != want || expectsFinding && review.Finding != finding || (expectsFinding || test == "unavailable") != (len(model.requests) > 0) || !expectsFinding && review.Finding != "" {
					t.Fatal(review, len(model.requests))
				}
			}
			if _, err = s.documentCommand(f.scoped(t, f.manager), "", frozen); err == nil {
				t.Fatal("report leaked")
			}
			// Simulate another replica recovering between capture and acknowledgement.
			retry := documentReportRunner{s, watchRuntimeDefinition{ID: id}, watchDeliveryEventFromRow(event), report}
			calls := len(model.requests)
			if replay, err := retry.Run(ctx, gjagent.Request{}); err != nil || count() != expectedCaptures || calls != len(model.requests) || s.quietReport(ctx, &report, replay) != (test == "quiet") {
				t.Fatal("duplicate capture", err)
			}
			if test == "rolling" {
				// Fire the following Monday on the same watch and thread. The
				// last report is still accurate, so only one new snapshot is due.
				s.dispatch = nil
				next := due.AddDate(0, 0, 7)
				setWatchNextFire(t, db, id, next)
				if sweep, err := s.sweepWatchSchedules(t.Context(), fired.AddDate(0, 0, 7).Add(time.Second)); err != nil || sweep.Fired != 1 {
					t.Fatal(sweep, err)
				}
				nextID, _ := watchScheduleEventID(id, next)
				row2, err := s.internalWatchEventStoreRow(ctx, nextID)
				if err != nil || row2 == nil {
					t.Fatal(err)
				}
				s.dispatch = &taskDispatch{background: &taskqueue.Queue{}}
				if err = s.processWatchDeliveryRow(t.Context(), row2); err != nil {
					t.Fatal(err)
				}
				thread, err := s.threadMessages(ctx, stringMapValue(row, "routine_thread_id"))
				var reply gjagent.Response
				if err != nil || len(thread) != 4 || json.Unmarshal([]byte(jsonMapString(thread[3], "response")), &reply) != nil || reply.Document == nil || *reply.Document != ref {
					t.Fatal("lost scheduled document", err, len(thread))
				}
				saved, err := s.openCapture(ctx, pin, stringMapValue(mapFromAny(reply.Evidence), "document_capture"))
				if err != nil || saved.Snapshot.Window == nil || saved.Snapshot.Window.Baseline != capture || saved.Snapshot.Period.From != "2026-06-08" || count() != 4 || len(model.requests) != 0 {
					t.Fatal("did not append one report", err, saved.Snapshot.Window, count(), len(model.requests))
				}
				if docs, err := s.listDocuments(ctx, ""); err != nil || len(docs) != 1 || docs[0].DocumentRef != ref {
					t.Fatal(docs, err)
				}
			}
		})
	}
}

func TestDocumentReviewPrivacy(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	first := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := first.Document.DocumentRef
	v, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	view := v.(documentView)
	for _, bad := range []reportRule{{Metric: "detail", Operator: "changed"}, {Metric: "metric", Operator: "below", Threshold: "NaN"}, {Metric: "metric", Operator: "changed", Threshold: "0"}, {Metric: "metric", Operator: "above", Threshold: "100", Decision: "chart"}, {Metric: "metric", Operator: "missing"}} {
		if bad.valid(view.Document) {
			t.Fatal(bad)
		}
	}
	rule := reportRule{Metric: "metric", Operator: "below", Threshold: "3.000000000000000001", Decision: "intro"}
	view.Snapshot.Review = rule.check(first, view)
	if view.Snapshot.Review.Outcome != "matched" {
		t.Fatal(view.Snapshot.Review)
	}
	view.Snapshot.Review.Finding = "private reasoning"
	next, err := s.captureDocument(ctx, view, view.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	docShare(t, f, ref, docReport, next.Capture)
	read, err := s.documentCommand(f.scoped(t, f.reader), "", documentCommand{Action: "frozen", DocumentRef: ref, Capture: next.Capture})
	if err != nil || read.(documentView).Snapshot.Review != nil || strings.Contains(jsonText(read), first.Capture) {
		t.Fatal(err, "shared private baseline or findings")
	}
}

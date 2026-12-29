package serv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestScheduledDocumentInbox(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx, viewer := f.scoped(t, f.manager), f.scoped(t, f.reader)
	pin := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := pin.Document.DocumentRef
	recipient := f.member.owner()
	// A separate live grant must survive every change to the schedule.
	if _, err := s.manageDocumentShares(ctx, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Recipient: recipient, Mode: docViewer}}); err != nil {
		t.Fatal(err)
	}
	// A quiet alert affects the owner alone. Recipients get the saved
	// result, with neither the private threshold nor its verdict.
	report := scheduledDocumentReport{DocumentRef: ref, Capture: pin.Capture, Rule: &reportRule{Metric: "metric", Operator: "above", Threshold: "100"}}
	save := func(c context.Context, names ...string) (map[string]any, error) {
		report.Recipients = names
		input := map[string]any{"name": "Report " + pin.Capture, "schedule": map[string]any{"cron": "0 9 * * *", "timezone": "UTC"}, "delivery_json": map[string]any{"kind": "document", "report": report}}
		raw, _ := json.Marshal(input)
		return newWatchControlPlane(s).mutateRow(c, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: mapFromAny(parseJSONValue(string(raw)))})
	}
	for _, bad := range [][]string{{recipient, recipient}, {f.owner.owner()}, {"9999999999999"}, {"bad"}} {
		if _, err := save(ctx, bad...); err == nil {
			t.Fatal("accepted recipient", bad)
		}
	}
	if _, err := save(withAgentCaller(ctx), recipient); err == nil {
		t.Fatal("agent granted access")
	}
	row, err := save(ctx, recipient)
	if err != nil {
		t.Fatal(err)
	}
	if projection := watchDocumentReport(row); projection == nil || len(projection.Grants) != 0 || len(projection.Recipients) != 0 {
		t.Fatal("watch projection exposed recipient metadata")
	}
	wid := stringMapValue(row, "id")
	fire := func(at time.Time) (map[string]any, watchDeliveryEvent) {
		t.Helper()
		setWatchNextFire(t, s.dbs()["app"], wid, at)
		if sweep, err := s.sweepWatchSchedules(t.Context(), at.Add(time.Second)); err != nil || sweep.Fired != 1 {
			t.Fatal(sweep, err)
		}
		if err := s.processPendingWatchDeliveries(t.Context()); err != nil {
			t.Fatal(err)
		}
		eid, _ := watchScheduleEventID(wid, at)
		ev, err := s.internalWatchEventStoreRow(ctx, eid)
		if err != nil || stringMapValue(ev, "delivery_status") != "delivered" {
			t.Fatal(ev, err)
		}
		sent := watchDocumentReport(ev)
		if sent == nil || sent.Grants[recipient] == "" {
			t.Fatal("missing grant")
		}
		n, err := s.notificationForOwner(viewer, notificationID(recipient, f.owner.account(), documentNoticeKey(eid, sent.Grants[recipient])), recipient, f.owner.account())
		if err != nil && err != errNotificationNotFound {
			t.Fatal(err)
		}
		return n, watchDeliveryEventFromRow(ev)
	}
	due := time.Now().UTC().Truncate(time.Minute)
	notice, event := fire(due)
	v, err := s.openScheduledDocument(viewer, notice)
	if err != nil || v.Access.Role != docReport || v.Capture == pin.Capture || v.Capture == "" || v.Origin != nil || v.Document.Definitions != nil || v.Snapshot.Review != nil || v.Snapshot.Digest != "" {
		t.Fatal(v, err)
	}
	if _, err := s.openScheduledDocument(withAgentCaller(viewer), notice); err == nil {
		t.Fatal("agent opened an Inbox-only copy")
	}
	if _, err := s.openScheduledDocument(ctx, notice); err == nil {
		t.Fatal("wrong viewer")
	}
	if strings.Contains(jsonText(notice), pin.Capture) || strings.Contains(jsonText(notice), ref.ID) {
		t.Fatal("notice leaked report reference")
	}
	if _, err := s.documentCommand(viewer, "", documentCommand{Action: "frozen", DocumentRef: ref, Capture: v.Capture}); err == nil {
		t.Fatal("Inbox granted general capture access")
	}
	watch, _ := s.internalWatchStoreRow(ctx, wid)
	saved := watchDocumentReport(watch)
	runner := documentReportRunner{s: s, def: watchScheduleDefinition(s, watch), event: event, report: *saved}
	if _, err := runner.Run(ctx, gjagent.Request{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.listNotifications(viewer, false, 100, "")
	count := 0
	for _, n := range list {
		if stringMapValue(n, "kind") == notificationScheduledDocument {
			count++
		}
	}
	if err != nil || count != 1 {
		t.Fatal("duplicate notice", count, err)
	}
	if _, err = save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.openScheduledDocument(viewer, notice); err == nil {
		t.Fatal("recipient removal left report visible")
	}
	report.Grants = saved.Grants
	if _, err = save(ctx, recipient); err != nil {
		t.Fatal(err)
	}
	if _, err = s.openScheduledDocument(viewer, notice); err == nil {
		t.Fatal("re-adding revived old notice")
	}
	if live, err := s.loadDocument(viewer, "", ref); err != nil || live.Access.Role != docViewer {
		t.Fatal("lost unrelated document access", err)
	}
	newer, _ := fire(due.Add(time.Minute))
	if _, err = s.openScheduledDocument(viewer, newer); err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	api := hs.Notifications(nil, nil)
	check := func(c context.Context, want int) {
		t.Helper()
		resp := shareRequest(api, c, routeNotifications+"/"+stringMapValue(newer, "id")+"/routine-report", "")
		if resp.Code != want || strings.Contains(resp.Body.String(), "document_report") != (want == 200) {
			t.Fatal(resp.Code, resp.Body)
		}
	}
	check(f.reader, 200)
	other, err := s.workspaceDirectory.create(t.Context(), f.target, "Different")
	if err != nil {
		t.Fatal(err)
	}
	check(context.WithValue(f.reader, workspaceRequestedKey{}, other), 404)
	d := s.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(p.Assignments, recipient)
	if p, err = d.savePolicy(t.Context(), f.member.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	check(f.reader, 404)
	// Missing access skips just this recipient. Restoring access must not
	// manufacture a delivery that never took place.
	ctx = f.scoped(t, f.manager)
	_, skipped := fire(due.Add(2 * time.Minute))
	p.Assignments[recipient] = "read"
	if _, err = d.savePolicy(t.Context(), f.member.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	check(f.reader, 200)
	list, err = s.listNotifications(f.scoped(t, f.reader), false, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list {
		if stringMapValue(n, "ref_id") == skipped.ID {
			t.Fatal("delivered after access loss")
		}
	}
	for _, role := range []string{"", "member"} {
		if _, err := s.workspaceDirectory.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.openScheduledDocument(f.scoped(t, f.reader), newer); err == nil {
		t.Fatal("re-enrollment revived delivery")
	}
}

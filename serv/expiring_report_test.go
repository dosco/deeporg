package serv

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestExpiringReportScheduleRejectsRecipientOrCondition(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	now := time.Now().UTC()
	// The next run is after the expiry in any minute of the current hour.
	cron := "0 " + strconv.Itoa(now.Add(6*time.Hour).Hour()) + " * * *"
	report := scheduledDocumentReport{DocumentRef: v.Document.DocumentRef, Capture: v.Capture, Expected: "new"}
	save := func(r scheduledDocumentReport) (map[string]any, error) {
		raw := mustMarshalString(map[string]any{
			"name":          "Report " + v.Capture,
			"schedule":      map[string]any{"cron": cron, "timezone": "UTC"},
			"delivery_json": map[string]any{"kind": "document", "report": r},
			"lifecycle":     "ephemeral", "lease_expires_at": now.Add(time.Hour).Format(time.RFC3339),
		})
		return newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{
			Table: watchesRootTable, Operation: "insert", Input: mapFromAny(parseJSONValue(raw)),
		})
	}
	withRecipient := report
	withRecipient.Recipients = []string{f.member.owner()}
	withCondition := report
	withCondition.Rule = &reportRule{Metric: "metric", Operator: "above", Threshold: "100"}
	for _, invalid := range []scheduledDocumentReport{withRecipient, withCondition} {
		if _, err := save(invalid); err == nil || !strings.Contains(err.Error(), "report deadline requires a private report") {
			t.Fatalf("incompatible schedule returned %v", err)
		}
	}
	row, err := save(report)
	if err != nil {
		t.Fatal(err)
	}
	row, err = s.internalWatchStoreRow(ctx, stringMapValue(row, "id"))
	if err != nil || stringMapValue(row, "next_fire_at") == "" {
		t.Fatalf("missing stored next run: %+v, %v", row, err)
	}
	if summary := reportScheduleSummary(row, &report); summary["next_run_local"] != nil || summary["enabled"] != true {
		t.Fatalf("deadline summary: %+v", summary)
	}
}

func TestExpiringReportSchedulePinsItsDeadline(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	owner, _ := artifactUserID(ctx)
	id := reportWatchID(owner, v.Capture)
	expiry := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	save := func(expected, until string, pause bool) error {
		input := map[string]any{
			"name": "Report " + v.Capture, "schedule": map[string]any{"cron": "* * * * *", "timezone": "UTC"},
			"delivery_json": map[string]any{"kind": "document", "report": map[string]any{
				"id": v.Document.ID, "revision": v.Document.Revision, "capture": v.Capture, "expected": expected,
			}},
		}
		if until != "" {
			input["lifecycle"], input["lease_expires_at"] = "ephemeral", until
		}
		if pause {
			input["enabled"], input["status"] = false, "paused"
		}
		raw, err := json.Marshal(map[string]any{"input": input})
		if err != nil {
			return err
		}
		_, err = s.gj().GraphQL(ctx, `mutation ScheduleUntil($input: gj_watchInput!) {
			gj_watch(insert: $input) { id enabled lifecycle lease_expires_at }
		}`, raw, nil)
		return err
	}
	load := func() map[string]any {
		t.Helper()
		row, err := s.internalWatchStoreRow(ctx, id)
		if err != nil || row == nil {
			t.Fatalf("scheduled watch: %+v, %v", row, err)
		}
		return row
	}
	if err := save("new", expiry.Format(time.RFC3339), false); err != nil {
		t.Fatal(err)
	}
	row := load()
	access, err := s.myWorkspaceAccess(ctx, f.owner)
	if err != nil || len(access.Temporary) != 1 || access.Temporary[0].ID != id || !access.Temporary[0].Active {
		t.Fatalf("owner's delegated work: %+v, %v", access, err)
	}
	access, err = s.myWorkspaceAccess(f.scoped(t, f.reader), f.member)
	if err != nil || len(access.Temporary) != 0 {
		t.Fatalf("teammate's access should exclude the owner's work: %+v, %v", access, err)
	}
	if !watchRowRunnableAt(row, expiry.Add(-time.Nanosecond)) || watchRowRunnableAt(row, expiry) {
		t.Fatal("the report must stop exactly at the deadline")
	}
	// Cross the deadline without running the expiration sweeper first.
	if sweep, err := s.sweepWatchSchedules(ctx, expiry); err != nil || sweep.Fired != 0 {
		t.Fatalf("expired work was dispatched: %+v, %v", sweep, err)
	}
	before := reportScheduleVersion(row)
	runner := documentReportRunner{s: s, def: watchScheduleDefinition(s, row), event: watchDeliveryEvent{
		WatchID: id, OwnerID: owner, AccountID: workAccountID(ctx), DeliveryJSON: jsonMapString(row, "delivery_json"),
		EvidenceJSON: mustMarshalString(map[string]any{
			"lease_expires_at": expiry.Format(time.RFC3339), "schedule": map[string]any{"cron": "* * * * *", "timezone": "UTC"},
			"permission_revision": watchPermissionRevision(row),
		}),
	}}
	if _, ok := runner.current(ctx); !ok {
		t.Fatal("the original deadline should match its event")
	}
	extended := expiry.Add(time.Hour).Format(time.RFC3339)
	if err := save(before, extended, false); err != nil {
		t.Fatal(err)
	}
	renewed := load()
	if got := stringMapValue(renewed, "lease_expires_at"); got != extended || reportScheduleVersion(renewed) == before {
		t.Fatalf("extension was not bound to a fresh revision: %s", got)
	}
	if _, ok := runner.current(ctx); ok {
		t.Fatal("renewal reactivated an event with the retired deadline")
	}
	if err := save(before, "", true); err == nil {
		t.Fatal("the old plan was allowed to pause the new revision")
	}
	if err := save(reportScheduleVersion(renewed), "", true); err != nil {
		t.Fatal(err)
	}
	paused := load()
	if watchRowRunnable(paused) || stringMapValue(paused, "lease_expires_at") != extended {
		t.Fatalf("pausing changed the lease: %+v", paused)
	}
}

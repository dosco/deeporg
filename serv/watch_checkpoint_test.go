package serv

import (
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

func TestWatchCheckpointAndArtifactRevisionOnStoreDialect(t *testing.T) {
	server, db := migrationDB(t)
	_, svc := newSQLiteWatchServiceWithDBAndOptions(t, db, "", 20, func(c *Config) {
		c.Core.Sources[0].Type = server.kind
		if server.kind != "sqlite" {
			c.Core.Sources[0].ConnString = server.dsn("store_upgrade", false)
			c.Core.Sources[0].DBName = "store_upgrade"
		}
	})
	if err := svc.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, svc, db)
	ctx := artifactUserCtx("user_1")
	row := insertScheduleWatch(t, svc, ctx, "atomic_tick", map[string]any{"cron": "0 * * * *"})
	id := stringMapValue(row, "id")
	due := time.Now().UTC().Truncate(time.Hour)
	if _, err := svc.internalStoreRows(ctx, svc.storeQuery("watches", "id").Where(gql.Eq("id", id)).
		Update(map[string]any{"next_fire_at": formatWatchFireTime(due)})); err != nil {
		t.Fatal(err)
	}
	fired, err := svc.sweepWatchSchedules(ctx, due.Add(time.Second))
	if err != nil || fired.Fired != 1 {
		t.Fatalf("scheduled change set: %+v %v", fired, err)
	}
	watch, err := svc.internalWatchStoreRow(ctx, id)
	if next, ok := parseWatchTime(stringMapValue(watch, "next_fire_at")); err != nil || !ok || !next.Equal(due.Add(time.Hour)) {
		t.Fatalf("watch checkpoint %+v: %v", watch, err)
	}
	if _, err := svc.saveUserArtifact(ctx, artifactKindSavedQuery, "atomic_catalog", `query atomic_catalog { orders { id } }`, nil); err != nil {
		t.Fatalf("artifact with revision: %v", err)
	}
	if _, err := svc.saveUserArtifact(ctx, artifactKindSavedQuery, "atomic_catalog", `query atomic_catalog { orders { id status } }`, nil); err != nil {
		t.Fatalf("update artifact with revision: %v", err)
	}
	if err := svc.deleteUserArtifact(ctx, artifactKindSavedQuery, "atomic_catalog"); err != nil {
		t.Fatalf("delete artifact with revision: %v", err)
	}
}

func TestWatchCheckpointRecoversInterruptedEnrichment(t *testing.T) {
	_, replicas := newScheduleWatchReplicas(t, 1)
	svc := replicas[0]
	ctx := artifactUserCtx("user_1")
	watch := insertScheduleWatch(t, svc, ctx, "interrupt_enrichment", map[string]any{"cron": "0 * * * *"})
	id := stringMapValue(watch, "id")
	now := time.Now().UTC()
	for eventID, updated := range map[string]time.Time{"active": now, "interrupted": now.Add(-2 * time.Hour)} {
		if err := svc.insertStoreRow(ctx, "watch_events", map[string]any{
			"id": eventID, "watch_id": id, "data_hash": eventID, "account_id": "acct_1", "owner_id": "user_1",
			"delivery_status": "enriching", "created_at": updated.Format(time.RFC3339), "updated_at": updated.Format(time.RFC3339),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.recoverWatchClaims(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := svc.storeWatchEnrichment(ctx, "interrupted", "pending", false, map[string]any{"status": "ok"}); err != nil {
		t.Fatal(err)
	}
	for eventID, want := range map[string]string{"active": "enriching", "interrupted": "flow_failed"} {
		event, err := svc.internalWatchEventStoreRow(ctx, eventID)
		if err != nil || event["delivery_status"] != want {
			t.Fatalf("event %s: %+v %v", eventID, event, err)
		}
	}
}

package serv

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

func TestMetricWatchEditorRevision(t *testing.T) {
	db, replicas := newScheduleWatchReplicas(t, 2)
	setOpenOrders(t, db, 2)
	ctx := artifactUserCtx("editor")
	initial, err := insertMetricWatch(t, replicas[0], ctx, "open_orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(initial, "id")
	revision := stringMapValue(initial, "edit_revision")
	if revision == "" {
		t.Fatal("metric watch creation did not return an edit revision")
	}

	// Advancing the schedule after the form opened must not make it stale.
	if err := replicas[1].updateWatchCursorCheckpoint(ctx, id, `{"cursor":"next"}`); err != nil {
		t.Fatal(err)
	}
	const edit = `mutation MissionUpdateMetricWatch($id: String!, $input: gj_watchInput!) {
		gj_watch(where: { id: { eq: $id } }, update: $input) { id metric edit_revision }
	}`
	type save struct {
		result *core.Result
		err    error
	}
	saves := make(chan save, len(replicas))
	for i, replica := range replicas {
		go func() {
			vars, _ := json.Marshal(map[string]any{
				"id": id,
				"input": map[string]any{
					"name": "open_orders", "edit_revision": revision,
					"metric": map[string]any{"path": "orders.0.count_id", "op": "gt", "threshold": i + 4},
				},
			})
			res, err := replica.gj().GraphQL(ctx, edit, vars, nil)
			saves <- save{res, err}
		}()
	}
	var wins, conflicts int
	var winningRevision string
	var winningThreshold float64
	for range replicas {
		result := <-saves
		if errors.Is(result.err, core.ErrRevisionConflict) {
			if result.result == nil || len(result.result.Errors) != 1 ||
				result.result.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" {
				t.Fatalf("conflict did not return a GraphQL precondition error: %+v", result.result)
			}
			conflicts++
			continue
		}
		if result.err != nil || len(result.result.Errors) != 0 {
			t.Fatalf("save failed: %v, %+v", result.err, result.result)
		}
		var data struct {
			Watch struct {
				Revision string `json:"edit_revision"`
				Metric   struct{ Threshold float64 }
			} `json:"gj_watch"`
		}
		if err := json.Unmarshal(result.result.Data, &data); err != nil {
			t.Fatal(err)
		}
		wins++
		winningRevision, winningThreshold = data.Watch.Revision, data.Watch.Metric.Threshold
	}
	if wins != 1 || conflicts != 1 || winningRevision == "" || winningRevision == revision {
		t.Fatalf("wins=%d conflicts=%d next=%q initial=%q", wins, conflicts, winningRevision, revision)
	}
	stored, err := replicas[1].internalWatchStoreRow(ctx, id)
	if err != nil || metricWatchEditRevision(stored) != winningRevision ||
		mapFromAny(watchMetricProjection(stored))["threshold"] != winningThreshold {
		t.Fatalf("stored watch did not match the winning save: %+v, %v", stored, err)
	}

	_, err = newWatchControlPlane(replicas[1]).mutateRow(artifactUserCtx("other_owner"), core.ManagedMutationRoot{
		Table: watchesRootTable, Operation: "update",
		Where: map[string]any{"id": id}, Input: map[string]any{"edit_revision": winningRevision},
	})
	if !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("another owner could use the token: %v", err)
	}

	// The existing pause path also advances the token.
	_, err = newWatchControlPlane(replicas[1]).mutateRow(ctx, core.ManagedMutationRoot{
		Table: watchesRootTable, Operation: "update",
		Where: map[string]any{"id": id}, Input: map[string]any{"enabled": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err = replicas[0].internalWatchStoreRow(ctx, id)
	if err != nil || metricWatchEditRevision(stored) == winningRevision || boolMapValue(stored, "enabled") {
		t.Fatalf("pause must invalidate the old editor token: %+v, %v", stored, err)
	}
}

func TestMetricWatchRevisionStoreUpgrade(t *testing.T) {
	server := startTestStoreServer(t)
	name := "watch_revisions"
	if server.kind == "sqlite" {
		name = filepath.Join(t.TempDir(), name)
	}
	db := server.create(t, name)
	ctx := t.Context()
	const schema = "_graphjin"
	if server.kind == "postgres" {
		crashExec(t, db, "CREATE SCHEMA _graphjin")
	}
	if err := migrateStore(ctx, db, server.kind, schema, "watches"); err != nil {
		t.Fatal(err)
	}
	cols := storecols.Watches
	insert := testRows(t, insertColumns(cols.Table, cols.ID, cols.Name, cols.OwnerID, cols.AccountID, cols.MetricJSON,
		cols.Description, cols.Query, cols.ConditionJs, cols.LastError))
	metric := `{"path":"orders.0.count_id","op":"gt","threshold":1}`
	if _, err := storeStatement(server.kind, schema, insert).Exec(ctx, db, "original", "orders", "owner", "account", metric, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	crashExec(t, db, "ALTER TABLE "+artifactTableName(server.kind, schema, "watches")+" DROP COLUMN edit_revision")
	for range 2 {
		if err := migrateStore(ctx, db, server.kind, schema, "watches"); err != nil {
			t.Fatal(err)
		}
	}
	read := testRows(t, gql.Rows(cols).Where(gql.Match(cols.ID, "eq", gql.Param("v1"))).
		Select(cols.EditRevision, cols.CreatedAt, cols.UpdatedAt, cols.MetricJSON))
	var revision, created, updated, saved string
	stmt := storeStatement(server.kind, schema, read)
	if err := stmt.Row(ctx, db, "original").Scan(&revision, &created, &updated, &saved); err != nil || revision != "" || saved == "" {
		t.Fatalf("existing watch did not survive the upgrade: %q %q %v", revision, saved, err)
	}
	base := map[string]any{
		"id": "original", "owner_id": "owner", "account_id": "account",
		"created_at": created, "updated_at": updated, "edit_revision": revision, "metric_json": saved,
	}
	change := map[string]any{"edit_revision": "new-token", "updated_at": storeNow(), "metric_json": `{"path":"orders.0.count_id","op":"gt","threshold":5}`}
	if metricWatchEditRevision(base) == "" {
		t.Fatal("upgraded watch has no usable editor token")
	}
	if err := updateMetricWatchAtRevision(ctx, db, server.kind, schema, base, change); err != nil {
		t.Fatal(err)
	}
	change["edit_revision"] = "stale-token"
	if err := updateMetricWatchAtRevision(ctx, db, server.kind, schema, base, change); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("stale update returned %v", err)
	}
	if err := stmt.Row(ctx, db, "original").Scan(&revision, &created, &updated, &saved); err != nil || revision != "new-token" {
		t.Fatalf("stale update overwrote revision %q: %v", revision, err)
	}
}

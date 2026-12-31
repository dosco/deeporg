package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
	for _, col := range []string{"edit_revision", "definition_id", "definition_revision"} {
		crashExec(t, db, "ALTER TABLE "+artifactTableName(server.kind, schema, "watches")+" DROP COLUMN "+col)
	}
	for range 2 {
		if err := migrateStore(ctx, db, server.kind, schema, "watches"); err != nil {
			t.Fatal(err)
		}
	}
	read := testRows(t, gql.Rows(cols).Where(gql.Match(cols.ID, "eq", gql.Param("v1"))).
		Select(cols.EditRevision, cols.CreatedAt, cols.UpdatedAt, cols.MetricJSON, cols.DefinitionID, cols.DefinitionRevision))
	var revision, created, updated, saved, definition, head string
	stmt := storeStatement(server.kind, schema, read)
	if err := stmt.Row(ctx, db, "original").Scan(&revision, &created, &updated, &saved, &definition, &head); err != nil || revision != "" || saved == "" || definition != "" || head != "" {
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
	if err := stmt.Row(ctx, db, "original").Scan(&revision, &created, &updated, &saved, &definition, &head); err != nil || revision != "new-token" {
		t.Fatalf("stale update overwrote revision %q: %v", revision, err)
	}
}

func TestMetricWatchDefinitionHistory(t *testing.T) {
	db, replicas := newScheduleWatchReplicas(t, 2)
	setOpenOrders(t, db, 2)
	ctx := artifactUserCtx("editor")
	s := replicas[0]
	initial, err := insertMetricWatch(t, s, ctx, "history_orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := initial["id"].(string)
	change := func(input map[string]any) (map[string]any, error) {
		return newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "update", Where: map[string]any{"id": id}, Input: input})
	}
	first, err := change(map[string]any{"edit_revision": initial["edit_revision"], "description": "Open orders"})
	if err != nil {
		t.Fatal(err)
	}
	if first["definition_revision"] == initial["definition_revision"] {
		t.Fatal("missing new revision")
	}
	history, err := replicas[1].metricHistory(ctx, id)
	if err != nil || len(history["edits"].([]metricEdit)) != 1 || history["can_undo"] != true {
		t.Fatalf("read history %v %v", history, err)
	}
	if _, err = s.metricHistory(artifactUserCtx("other"), id); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		t.Fatalf("another owner: %v", err)
	}
	hs := &HttpService{}
	hs.Store(s)
	rec := httptest.NewRecorder()
	hs.apiV1Watches(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, routeWatches+"/"+id+"/history", nil).WithContext(ctx))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Open orders") || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("history endpoint %d %s", rec.Code, rec.Body.String())
	}
	stale := map[string]any{"edit_revision": initial["edit_revision"], "merge_from": initial["definition_revision"], "description": "Conflicting title"}
	if _, err = change(stale); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("overlapping edit: %v", err)
	}
	delete(stale, "description")
	stale["metric"] = map[string]any{"path": "orders.0.count_id", "op": "gt", "threshold": 9}
	second, err := change(stale)
	if err != nil || second["description"] != "Open orders" {
		t.Fatalf("disjoint edit: %v %v", second, err)
	}
	if _, err = change(map[string]any{"edit_revision": first["edit_revision"], "merge_from": first["definition_revision"], "query": first["query"]}); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("a stale query cannot be merged with a new metric: %v", err)
	}
	if _, err = change(map[string]any{"edit_revision": first["edit_revision"], "undo_revision": first["definition_revision"]}); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("stale undo: %v", err)
	}
	if err = replicas[1].updateWatchCursorCheckpoint(ctx, id, `{"cursor":"fresh"}`); err != nil {
		t.Fatal(err)
	}
	undo, err := change(map[string]any{"edit_revision": second["edit_revision"], "undo_revision": second["definition_revision"]})
	if err != nil || stringMapValue(undo, "description") != "Open orders" || undo["definition_revision"] == first["definition_revision"] || mustMarshalString(undo["metric"]) != mustMarshalString(initial["metric"]) {
		t.Fatalf("undo: %v %v", undo, err)
	}
	history, err = s.metricHistory(ctx, id)
	if err != nil || len(history["edits"].([]metricEdit)) != 3 {
		t.Fatalf("history after undo: %v %v", history, err)
	}
	paused, err := change(map[string]any{"enabled": false})
	if err != nil || paused["definition_revision"] != undo["definition_revision"] || paused["edit_revision"] == undo["edit_revision"] {
		t.Fatalf("pause changed the journal head: %v %v", paused, err)
	}
	// The projection can fail after Core has journaled the edit.
	crashExec(t, db, `CREATE TRIGGER stop_edit BEFORE UPDATE ON _graphjin_watches BEGIN SELECT RAISE(ABORT, 'stop_edit'); END`)
	if _, err = change(map[string]any{"edit_revision": paused["edit_revision"], "description": "do not save"}); err == nil {
		t.Fatal("suppressed projection committed")
	}
	crashExec(t, db, `DROP TRIGGER stop_edit`)
	if _, err = change(map[string]any{"edit_revision": paused["edit_revision"], "description": "fourth"}); err != nil {
		t.Fatalf("journal escaped rollback: %v", err)
	}
}

// Run the same definition, journal and projection operations against each
// supported installation store with no application schema dependencies.
func checkMetricDefinitionBackend(t *testing.T, s *graphjinService, ctx context.Context) {
	t.Helper()
	const id = "metered_backend"
	if err := s.insertStoreRow(ctx, "watches", map[string]any{
		"id": id, "name": id, "owner_id": "store_owner", "account_id": "acct_1", "description": "old", "query": "example", "condition_js": "", "last_error": "",
		"metric_json": `{"op":"changed","path":"example"}`, "schedule_cron": "*/5 * * * *", "schedule_tz": "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	db, kind, _, _ := s.artifactDB()
	for _, title := range []string{"next", "old"} {
		base, err := s.internalWatchStoreRow(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		patch := map[string]any{"edit_revision": taskRandomHex(), "description": title}
		patch["metric_json"] = jsonMapString(base, "metric_json")
		for _, f := range []string{"schedule_cron", "schedule_tz", "query"} {
			patch[f] = base[f]
		}
		if err = s.saveMetricDefinition(ctx, db, kind, base, patch, title == "old"); err != nil {
			t.Fatalf("journal %s: %v", title, err)
		}
		got, err := s.internalWatchStoreRow(ctx, id)
		if err != nil || got["description"] != title {
			t.Fatalf("projection: %v %v", got, err)
		}
		change, err := s.metricRevision(ctx, got, metricDefinitionRevision(got))
		if err != nil || change.Previous != metricDefinitionRevision(base) {
			t.Fatalf("history: %+v %v", change, err)
		}
	}
	if err := s.insertStoreRow(ctx, "documents", map[string]any{"id": "archivable", "revision": 1, "owner_id": "store_owner", "account_id": workAccountID(ctx)}); err != nil {
		t.Fatal(err)
	}
	q := s.storeQuery("documents", "id").ByID(gql.Bind("archivable")).Require(gql.Eq("owner_id", "store_owner"))
	var v documentView
	v.Document.ID, v.Head, v.Access = "archivable", 1, documentAccess{Role: docOwner, owner: "store_owner"}
	input := map[string]any{"id": "scheduled", "name": "scheduled", "account_id": workAccountID(ctx), "owner_id": "store_owner", "description": "", "query": "", "last_error": "", "condition_js": ""}
	if _, err := s.saveReportSchedule(ctx, nil, input, &v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.internalStoreResult(ctx, q.Require(gql.Eq("schedule_version", "")).Delete()); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("schedule did not invalidate archive: %v", err)
	}
	if _, err := s.internalStoreResult(ctx, q.Delete()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.internalStoreResult(ctx, q.Restore()); err != nil {
		t.Fatal(err)
	}
	if err := s.insertRun(ctx, map[string]any{"id": "usage", "owner_id": "store_owner"}, "token_sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Where(gql.Eq("id", "token_sample")).Update(gql.Values{"tokens_in": 45, "tokens_out": 11})); err != nil {
		t.Fatal(err)
	}
	if row, err := s.runStoreRow(ctx, "token_sample"); err != nil || int64MapValue(row, "total_tokens") != 56 {
		t.Fatalf("computed run total %v, %v", row, err)
	}
}

func TestMetricWatchRevisionREST(t *testing.T) {
	db, replicas := newScheduleWatchReplicas(t, 1)
	setOpenOrders(t, db, 2)
	ctx := artifactUserCtx("editor")
	s := replicas[0]
	initial, err := insertMetricWatch(t, s, ctx, "rest_orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	patch := func(in map[string]any, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, routeWatches+"/"+initial["id"].(string), strings.NewReader(mustMarshalString(in))).WithContext(ctx)
		rec := httptest.NewRecorder()
		hs.apiV1Watches(nil).ServeHTTP(rec, req)
		var out struct{ Data map[string]any }
		if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &out) != nil || (status == http.StatusOK && out.Data["id"] != initial["id"]) {
			t.Fatalf("PATCH %d %s", rec.Code, rec.Body.String())
		}
		return out.Data
	}
	first := patch(map[string]any{"edit_revision": initial["edit_revision"], "description": "REST title"}, http.StatusOK)
	edit := map[string]any{"edit_revision": initial["edit_revision"], "merge_from": initial["definition_revision"], "description": "collision"}
	patch(edit, http.StatusConflict)
	delete(edit, "description")
	edit["schedule"] = map[string]any{"cron": "*/10 * * * *", "timezone": "UTC"}
	merged := patch(edit, http.StatusOK)
	if merged["description"] != "REST title" || merged["definition_revision"] == first["definition_revision"] {
		t.Fatalf("lost edit: %v", merged)
	}
	undone := patch(map[string]any{"edit_revision": merged["edit_revision"], "undo_revision": merged["definition_revision"]}, http.StatusOK)
	if undone["description"] != "REST title" || mustMarshalString(undone["schedule"]) != mustMarshalString(initial["schedule"]) || undone["metric"] == nil {
		t.Fatalf("undo: %v", undone)
	}
}

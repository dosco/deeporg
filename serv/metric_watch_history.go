package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

// Runtime readings, approvals, and pause/resume state are never restored.
// A separate token lets a pause invalidate the editor without adding history.
func metricDefinitionRevision(row map[string]any) string {
	if rev := stringMapValue(row, "definition_revision"); rev != "" {
		return rev
	}
	return metricWatchEditRevision(row)
}

func definitionJSON(raw string) string {
	if raw == "" {
		return ""
	}
	var v any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return raw
	}
	return mustMarshalString(v)
}

func watchDefinitionValues(row map[string]any) map[string]string {
	return map[string]string{
		"description": stringMapValue(row, "description"),
		"query_text":  stringMapValue(row, "query"),
		"variables":   definitionJSON(jsonMapString(row, "variables_json")),
		"metric":      definitionJSON(jsonMapString(row, "metric_json")),
		"schedule":    mustMarshalString(watchScheduleProjection(row)),
		"delivery":    definitionJSON(jsonMapString(row, "delivery_json")),
	}
}

var seedMetricDefinition = func() core.Document {
	c := storecols.MetricDefinitions
	return mustStoreRows(insertColumns(c.Table, c.ID, c.WatchID, c.Revision, c.Description, c.QueryText, c.Variables, c.Metric, c.Schedule, c.Delivery))
}()

func (s *graphjinService) definitionQuery(id string) gql.Query {
	return s.storeTable("metric_definitions").ByID(gql.Bind(id)).Select("revision", storeschema.MetricDefinitionFields)
}

// The initial snapshot is taken lazily on the first edit, including for old
// installations. The runnable projection and the journal commit together.
// A concurrent tick or writer invalidating the snapshot rolls back both.
func (s *graphjinService) saveMetricDefinition(ctx context.Context, db *sql.DB, kind string, base, update map[string]any, undo bool) error {
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	before, after := watchDefinitionValues(base), watchDefinitionValues(update)
	head := metricDefinitionRevision(base)
	update["definition_revision"] = head
	if maps.Equal(before, after) && !undo {
		return updateMetricWatchAtRevision(ctx, db, kind, schema, base, update)
	}
	save := func(ctx context.Context, tx *sql.Tx) error {
		id := stringMapValue(base, "definition_id")
		if id == "" {
			if undo {
				return core.ErrRevisionConflict
			}
			id = taskRandomHex()
			args := []any{id, base["id"], head}
			for _, f := range storeschema.MetricDefinitionFields {
				args = append(args, before[f])
			}
			if _, err := storeStatement(kind, schema, seedMetricDefinition).Exec(ctx, tx, args...); err != nil {
				return err
			}
		}
		q := s.definitionQuery(id)
		if undo {
			q = q.Undo(head)
		} else {
			q = q.IfRevision(gql.Bind(head)).Update(after)
		}
		joined := withStoreTx(ctx, tx)
		raw, err := s.internalStoreResult(joined, q)
		if err != nil {
			return err
		}
		var saved map[string]string
		if err := json.Unmarshal(raw, &saved); err != nil {
			return fmt.Errorf("read metric definition: %w", err)
		}
		next := saved["revision"]
		delete(saved, "revision")
		if next == "" || next == head || !maps.Equal(saved, after) {
			return core.ErrRevisionConflict
		}
		update["definition_id"], update["definition_revision"] = id, next
		return updateMetricWatchAtRevision(joined, db, kind, schema, base, update)
	}
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		return save(ctx, tx)
	}
	_, err := storeWithBusyRetry(ctx, kind, func() (struct{}, error) {
		return struct{}{}, storeTransactionWithOptions(ctx, db, kind, nil, save)
	})
	return err
}

// Merge only a sparse patch. The query, inputs and comparison are one unit.
// Always validate the resulting definition and pin its watch and Core tokens.
func (s *graphjinService) mergeMetricEdit(ctx context.Context, row, input map[string]any) error {
	base := stringInput(input, "merge_from", "")
	id := stringMapValue(row, "definition_id")
	if base == "" || id == "" || base == metricDefinitionRevision(row) || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		return core.ErrRevisionConflict
	}
	patch := map[string]any{}
	for key, val := range input {
		switch key {
		case "edit_revision", "merge_from", "name":
			continue
		case "query":
			key = "query_text"
		case "variables_json":
			key = "variables"
		case "delivery_json":
			key = "delivery"
		case "metric", "description", "schedule":
		default:
			return core.ErrRevisionConflict
		}
		patch[key] = val
	}
	if len(patch) == 0 {
		return core.ErrRevisionConflict
	}
	doc, vars, err := s.definitionQuery(id).Build()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	token, err := s.gj().CheckRowMerge(s.internalStoreContext(ctx), doc.String(), vars, nil, base, raw, []string{"metric", "query_text", "variables"})
	if errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		return core.ErrRevisionConflict
	}
	if err != nil {
		return err
	}
	if token != metricDefinitionRevision(row) {
		return core.ErrRevisionConflict
	}
	return nil
}

func (s *graphjinService) metricRevision(ctx context.Context, row map[string]any, revision string) (core.RowRevision, error) {
	id := stringMapValue(row, "definition_id")
	if id == "" {
		return core.RowRevision{}, core.ErrRevisionConflict
	}
	doc, vars, err := s.definitionQuery(id).Build()
	if err != nil {
		return core.RowRevision{}, err
	}
	return s.gj().ReadRowRevision(s.internalStoreContext(ctx), doc.String(), vars, nil, revision)
}

func (s *graphjinService) metricUndoPatch(ctx context.Context, row map[string]any) (map[string]any, error) {
	change, err := s.metricRevision(ctx, row, metricDefinitionRevision(row))
	if err != nil {
		return nil, err
	}
	var prev map[string]string
	if len(change.Before) == 0 || json.Unmarshal(change.Before, &prev) != nil {
		return nil, core.ErrRevisionConflict
	}
	return map[string]any{"description": prev["description"], "query": prev["query_text"],
		"variables_json": prev["variables"], "schedule": parseJSONValue(prev["schedule"]),
		"metric": prev["metric"], "delivery_json": prev["delivery"]}, nil
}

type metricEdit struct {
	At     *time.Time        `json:"at"`
	Fields []string          `json:"fields"`
	Before map[string]string `json:"before"`
	After  map[string]string `json:"after"`
}

// Only the owner can review earlier definitions. Delivery settings and
// variables can contain private values. Report their names, never their data.
func (s *graphjinService) metricHistory(ctx context.Context, id string) (map[string]any, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || isAgentCaller(ctx) || !s.watchesEnabled() || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		return nil, core.ErrRevisionHistoryUnavailable
	}
	row, err := s.internalWatchStoreRow(core.WithoutDataCache(ctx), id)
	if err != nil {
		return nil, err
	}
	if !matchesThreadOwner(row, owner, workAccountID(ctx)) || metricWatchEditRevision(row) == "" {
		return nil, core.ErrRevisionHistoryUnavailable
	}
	edits := []metricEdit{}
	head := metricDefinitionRevision(row)
	for rev := head; stringMapValue(row, "definition_id") != "" && rev != "" && len(edits) < 10; {
		change, err := s.metricRevision(ctx, row, rev)
		if err != nil {
			return nil, err
		}
		if len(change.Before) == 0 {
			break
		}
		var before, after map[string]string
		if err = json.Unmarshal(change.Before, &before); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(change.After, &after); err != nil {
			return nil, err
		}
		edit := metricEdit{At: change.At, Before: before, After: after}
		for key, v := range before {
			if after[key] != v {
				edit.Fields = append(edit.Fields, key)
			}
			if after[key] == v || key == "delivery" || key == "variables" {
				delete(before, key)
				delete(after, key)
			}
		}
		slices.Sort(edit.Fields)
		edits = append(edits, edit)
		rev = change.Previous
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, core.ErrRevisionHistoryUnavailable
	}
	return map[string]any{"edits": edits, "edit_revision": metricWatchEditRevision(row), "definition_revision": head,
		"can_undo": len(edits) > 0 && !s.conf().artifactSourceReadOnly() && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionUpdate)}, nil
}

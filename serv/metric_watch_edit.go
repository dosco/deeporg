package serv

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

func metricWatchEditRevision(row map[string]any) string {
	if row["metric_json"] == nil {
		return ""
	}
	if revision := stringMapValue(row, "edit_revision"); revision != "" {
		return revision
	}
	// An upgraded watch gets its first stored token on its next edit. The
	// creation time binds this initial token to the original row lifetime.
	return documentHash("metric watch", stringMapValue(row, "id"), stringMapValue(row, "created_at"))
}

func (h watchControlPlane) metricWatchEditBase(ctx context.Context, root core.ManagedMutationRoot, ownerID string, seen any) (map[string]any, error) {
	if isAgentCaller(ctx) {
		return nil, fmt.Errorf("metric watch revision checks require the console editor")
	}
	id := stringWhere(root.Where, "id")
	revision, ok := seen.(string)
	if root.Operation != "update" || len(root.Where) != 1 || id == "" || !ok || revision == "" {
		return nil, fmt.Errorf("metric watch edits require a watch id and edit_revision")
	}
	existing, err := h.service.internalWatchStoreRow(core.WithoutDataCache(ctx), id)
	if err != nil {
		return nil, err
	}
	if !matchesThreadOwner(existing, ownerID, workAccountID(ctx)) || metricWatchEditRevision(existing) == "" {
		return nil, core.ErrRevisionConflict
	}
	if metricWatchEditRevision(existing) != revision {
		if err := h.service.mergeMetricEdit(ctx, existing, root.Input); err != nil {
			return nil, err
		}
	}
	return existing, nil
}

func updateMetricWatchAtRevision(ctx context.Context, db *sql.DB, kind, schema string, base, update map[string]any) error {
	cols := storecols.Watches
	query := gql.Rows(cols).Where(
		gql.Match(cols.ID, "eq", gql.Param("v1")),
		gql.Match(cols.AccountID, "eq", gql.Param("v2")),
		gql.Match(cols.OwnerID, "eq", gql.Param("v3")),
		gql.Match(cols.EditRevision, "eq", gql.Param("v4")),
		gql.Match(cols.CreatedAt, "eq", gql.Param("v5")),
		gql.Match(cols.UpdatedAt, "eq", gql.Param("v6")),
	)
	// Guard the snapshot read during this save as well as the editor's token.
	// Background ticks can update timestamps between the editor opening and
	// saving without making its definition stale.
	args := []any{
		base["id"], base["account_id"], base["owner_id"],
		base["edit_revision"], base["created_at"], base["updated_at"],
	}
	fields := make([]gql.Argument, 0, len(update))
	for _, field := range slices.Sorted(maps.Keys(update)) {
		args = append(args, update[field])
		fields = append(fields, gql.Set(field, gql.Param(fmt.Sprintf("v%d", len(args)))))
	}
	doc, err := query.Update(fields...).Build()
	if err != nil {
		return err
	}
	stmt := storeStatement(kind, schema, doc)
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		return stmt.ExecRevision(ctx, tx, args...)
	}
	return storeAutocommitRevision(ctx, db, kind, stmt, args...)
}

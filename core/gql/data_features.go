package gql

import (
	"context"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Fresh bypasses data cache lookups and fills for the entire query.
func (q Query) Fresh() Query { return q.OperationDirective("fresh") }

// Permissions includes current row permissions in Result.Extensions.
// Use a flat read of one row by ID.
func (q Query) Permissions() Query { return q.OperationDirective("permissions") }

// History includes authorized before and after snapshots in Result.Extensions.
// The normal selection still returns the current row.
func (q Query) History(revision any) Query {
	return q.OperationDirective("history", Arg("revision", Bind(revision)))
}

// Receipt commits a mutation with an authenticated retry key. Check
// Result.Extensions.Receipt.Replay before using the returned data.
func (q Query) Receipt(key any) Query {
	return q.OperationDirective("receipt", Arg("key", Bind(key)))
}

// MergeFrom compares the patch's fields with a recorded base revision.
// Select the revision column and all edited and dependent fields by name.
func (q Query) MergeFrom(base any, groups ...[]string) Query {
	args := []Argument{Arg("base", Bind(base))}
	if len(groups) > 0 {
		args = append(args, Arg("groups", Bind(groups)))
	}
	return q.OperationDirective("merge", args...)
}

// PreviewMutation runs q in a transaction and rolls it back. Use only with
// transactional effects. Pass the returned proof to engine.ApplyReviewedMutation.
// Named parameters are shared; each query retains its own bound literals.
func (q Query) PreviewMutation(ctx context.Context, engine *core.GraphJin, review Query, vars Vars, rc *core.RequestConfig) (core.MutationPreview, error) {
	read, readVars, err := review.Build(vars)
	if err != nil {
		return core.MutationPreview{}, err
	}
	write, writeVars, err := q.Build(vars)
	if err != nil {
		return core.MutationPreview{}, err
	}
	return engine.PreviewMutation(ctx, core.ReviewQuery{Query: read.String(), Variables: readVars}, write.String(), writeVars, rc)
}

// SyncQuery returns changes since the previous checkpoint. Supply the selected
// unique key for each root alias. Pass nil for the first checkpoint.
func (q Query) SyncQuery(ctx context.Context, engine *core.GraphJin, keys map[string]string, previous *core.QuerySyncState, vars Vars, rc *core.RequestConfig) (core.QueryChanges, *core.QuerySyncState, error) {
	doc, raw, err := q.Build(vars)
	if err != nil {
		return core.QueryChanges{Reset: true}, nil, err
	}
	return engine.SyncQuery(ctx, doc.String(), raw, rc, keys, previous)
}

// WatchQueryChanges polls an authorized list query until cancellation or error.
// Keep a checkpoint with its caller's view, and clear that view on reset.
func (q Query) WatchQueryChanges(ctx context.Context, engine *core.GraphJin, keys map[string]string, previous *core.QuerySyncState, interval time.Duration, vars ...Vars) (<-chan core.QueryChangeBatch, error) {
	doc, raw, err := q.Build(vars...)
	if err != nil {
		return nil, err
	}
	return engine.WatchQueryChanges(ctx, doc.String(), raw, keys, previous, interval), nil
}

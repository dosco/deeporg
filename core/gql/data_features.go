package gql

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// ChangeSet groups mutation roots for ordered execution in one source transaction.
func ChangeSet(first Query, rest ...Query) Query {
	return Roots(append([]Query{first}, rest...)...).Atomic()
}

// Atomic requests one transaction for the mutation's roots.
func (q Query) Atomic() Query { return q.OperationDirective("atomic") }

// Fresh bypasses data cache lookups and fills for the entire query.
func (q Query) Fresh() Query { return q.OperationDirective("fresh") }

// Want accepts a desired scalar object or a Param naming the entire object.
// Top-level fields in Values can mix Param with fixed, bound values.
func (q Query) Want(values any) Query {
	var fields Values
	switch v := values.(type) {
	case Values:
		fields = v
	case map[string]any:
		fields = v
	}
	for _, value := range fields {
		if _, ok := value.(Param); ok {
			args := make([]Argument, 0, len(fields))
			for _, key := range slices.Sorted(maps.Keys(fields)) {
				args = append(args, Arg(key, Bind(fields[key])))
			}
			return q.Arg("want", Object(args...))
		}
	}
	// Preserve the exact document and bindings of existing constant goals.
	return q.Arg("want", Bind(values))
}

// Goal asks Core to propose registered actions for the given keyed rows.
func Goal(first Query, rest ...Query) Query {
	return Roots(append([]Query{first}, rest...)...).OperationDirective("goal")
}

// Permissions includes current row permissions in Result.Extensions.
// Use a flat read of one row by ID.
func (q Query) Permissions() Query { return q.OperationDirective("permissions") }

// History includes authorized before and after snapshots in Result.Extensions.
// The normal selection still returns the current row.
func (q Query) History(revision any) Query {
	return q.OperationDirective("history", Arg("revision", Bind(revision)))
}

// HistoryAt returns the latest audit snapshot at or before an RFC3339 instant
// as the query result. A time.Time value is serialized as RFC3339 by Bind.
func (q Query) HistoryAt(instant any) Query {
	return q.OperationDirective("history", Arg("as_of", Bind(instant)))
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

// Live refreshes a keyed list when local writes touch its dependencies and
// periodically reconciles the view with its sources.
func (q Query) Live(ctx context.Context, engine *core.GraphJin, keys map[string]string, previous *core.QuerySyncState, interval time.Duration, vars ...Vars) (<-chan core.QueryChangeBatch, error) {
	doc, raw, err := q.Build(vars...)
	if err != nil {
		return nil, err
	}
	return engine.LiveQuery(ctx, doc.String(), raw, keys, previous, interval)
}

// AsOf selects rows whose configured validity interval contains instant.
func (q Query) AsOf(instant any) Query { return q.Arg("as_of", Bind(instant)) }

// Contract adds the selected row's configured data policies to extensions.
func (q Query) Contract() Query { return q.OperationDirective("contract") }

// Explain returns an authorized operation plan without executing its roots.
func (q Query) Explain(ctx context.Context, engine *core.GraphJin, vars ...Vars) (core.OperationPlan, error) {
	doc, raw, err := q.Build(vars...)
	if err != nil {
		return core.OperationPlan{}, err
	}
	return engine.ExplainDocument(ctx, doc, raw, nil)
}

// Recoverable commits the mutation's roots with individual durable receipts.
// Resubmit the same document and variables to resume. The coordinator and
// every write source need the mutation receipt schema.
func (q Query) Recoverable(coordinator string, key any) Query {
	return q.OperationDirective("recover", Arg("key", Bind(key)), Arg("coordinator", coordinator))
}

// Budget bounds the number of roots and sets a deadline. Pass zero for an
// omitted limit. A deadline may leave a nontransactional write ambiguous.
func (q Query) Budget(maxRoots, timeoutMS int) Query {
	return q.BudgetWithDatabaseCalls(maxRoots, timeoutMS, 0)
}

// BudgetWithDatabaseCalls bounds roots, the deadline and database dispatches.
// Pass zero for each omitted limit.
func (q Query) BudgetWithDatabaseCalls(maxRoots, timeoutMS, maxCalls int) Query {
	var args []Argument
	if maxRoots != 0 {
		args = append(args, Arg("max_roots", maxRoots))
	}
	if timeoutMS != 0 {
		args = append(args, Arg("timeout_ms", timeoutMS))
	}
	if maxCalls != 0 {
		args = append(args, Arg("max_db_calls", maxCalls))
	}
	return q.OperationDirective("budget", args...)
}

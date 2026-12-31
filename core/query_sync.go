package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"weak"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// QueryChanges describes how to update the selected lists. Order is the
// complete current list of keys. When Reset is true, discard the old view
// before applying the changes. Deleted contains keys formerly in the view.
type QueryChanges struct {
	Reset bool                   `json:"reset"`
	Roots map[string]ListChanges `json:"roots,omitempty"`
}

type ListChanges struct {
	Upserted []json.RawMessage `json:"upserted,omitempty"`
	Deleted  []json.RawMessage `json:"deleted,omitempty"`
	Order    []json.RawMessage `json:"order"`
}

// QuerySyncState is an opaque checkpoint holding row digests for a specific
// query, identity and namespace. Keep it with the caller's view. A nil
// checkpoint requests a complete initial view.
type QuerySyncState struct {
	generation weak.Pointer[graphjinEngine]
	binding    string
	roots      map[string]listSyncState
}

type listSyncState struct {
	digests map[string]string
	order   []string
}

// SyncQuery finds additions, edits and removals across a query's selected
// lists. keys maps every root or root alias to the unique scalar field that
// identifies a row in that list. Include the field in the normal selection.
// All reads use the current caller's authorization and bypass cached data.
func (g *GraphJin) SyncQuery(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, keys map[string]string, previous *QuerySyncState) (QueryChanges, *QuerySyncState, error) {
	reset := QueryChanges{Reset: true}
	if len(keys) == 0 {
		return reset, nil, errors.New("query synchronization needs a key for each list root")
	}
	queryHash, err := receiptRequestHash(query, vars)
	if err != nil {
		return reset, nil, err
	}
	scope, err := mutationReviewScope(ctx, rc)
	if err != nil {
		return reset, nil, err
	}
	op, err := graph.FastParseBytes([]byte(query))
	if err != nil || qcode.GetQTypeByName(op.Operation) != qcode.QTQuery {
		return reset, nil, errors.New("query synchronization needs a read operation")
	}
	engine, err := g.getEngine()
	if err != nil {
		return reset, nil, err
	}
	req := engine.newGraphqlReq(rc, qcode.QTQuery, op.Name, []byte(query), vars)
	ctx, span := engine.spanStart(ctx, "GraphJin Query")
	defer span.End()
	res, err := engine.queryWithResult(WithoutDataCache(ctx), req)
	if err != nil {
		return reset, nil, err
	}
	signature, err := json.Marshal([]any{queryHash, req.namespace, scope, res.Role(), keys})
	if err != nil {
		return reset, nil, err
	}
	state := &QuerySyncState{generation: weak.Make(engine), binding: receiptHash(signature), roots: make(map[string]listSyncState, len(keys))}
	changes := QueryChanges{
		Reset: previous == nil || previous.generation != state.generation || previous.binding != state.binding,
		Roots: make(map[string]ListChanges),
	}
	var roots map[string]json.RawMessage
	if err := json.Unmarshal(res.Data, &roots); err != nil {
		return reset, nil, err
	}
	if len(roots) != len(keys) {
		return reset, nil, errors.New("query synchronization needs a key for each returned list")
	}
	for root, key := range keys {
		var rows []json.RawMessage
		if data, ok := roots[root]; !ok || json.Unmarshal(data, &rows) != nil {
			return reset, nil, fmt.Errorf("%s is not a list in the synchronized query", root)
		}
		var old listSyncState
		if !changes.Reset {
			old = previous.roots[root]
		}
		list, next, err := syncList(rows, key, old)
		if err != nil {
			return reset, nil, fmt.Errorf("%s: %w", root, err)
		}
		changes.Roots[root], state.roots[root] = list, next
	}
	if !SourceAccessStillCurrent(ctx) {
		return reset, nil, errUnavailableSourceTable
	}
	return changes, state, nil
}

func syncList(rows []json.RawMessage, key string, old listSyncState) (ListChanges, listSyncState, error) {
	delta := ListChanges{Order: make([]json.RawMessage, 0, len(rows))}
	current := listSyncState{digests: make(map[string]string, len(rows)), order: make([]string, 0, len(rows))}
	for _, raw := range rows {
		var row map[string]any
		reader := json.NewDecoder(bytes.NewReader(raw))
		reader.UseNumber()
		if err := reader.Decode(&row); err != nil {
			return ListChanges{}, listSyncState{}, err
		}
		switch row[key].(type) {
		case string, json.Number, bool:
		default:
			return ListChanges{}, listSyncState{}, fmt.Errorf("expected a non-null scalar key %q", key)
		}
		encoded, _ := json.Marshal(row[key])
		id := string(encoded)
		if _, exists := current.digests[id]; exists {
			return ListChanges{}, listSyncState{}, fmt.Errorf("duplicate key in field %q", key)
		}
		normalized, err := json.Marshal(row)
		if err != nil {
			return ListChanges{}, listSyncState{}, err
		}
		digest := receiptHash(normalized)
		if digest != old.digests[id] {
			delta.Upserted = append(delta.Upserted, raw)
		}
		current.digests[id] = digest
		current.order = append(current.order, id)
		delta.Order = append(delta.Order, encoded)
	}
	for _, key := range old.order {
		if _, present := current.digests[key]; !present {
			delta.Deleted = append(delta.Deleted, json.RawMessage(key))
		}
	}
	return delta, current, nil
}

// QueryChangeBatch is an update from WatchQueryChanges. Call SyncQuery with
// Checkpoint to resume a view after reconnecting. A terminal error requires
// the consumer to discard its old view.
type QueryChangeBatch struct {
	Changes    QueryChanges
	Checkpoint *QuerySyncState
	Err        error
}

// WatchQueryChanges refreshes a GraphQL view immediately and then at the
// supplied interval. Releases resources when the context is canceled.
func (g *GraphJin) WatchQueryChanges(ctx context.Context, query string, vars json.RawMessage, keys map[string]string, checkpoint *QuerySyncState, interval time.Duration) <-chan QueryChangeBatch {
	out := make(chan QueryChangeBatch)
	if interval <= 0 {
		interval = 5 * time.Second
	}
	keyFields := make(map[string]string, len(keys))
	for root, key := range keys {
		keyFields[root] = key
	}
	vars = cloneBytes(vars)
	go func() {
		defer close(out)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			changes, next, err := g.SyncQuery(ctx, query, vars, nil, keyFields, checkpoint)
			if err == nil && !SourceAccessStillCurrent(ctx) {
				changes, next, err = QueryChanges{Reset: true}, nil, errUnavailableSourceTable
			}
			select {
			case out <- QueryChangeBatch{Changes: changes, Checkpoint: next, Err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
			checkpoint = next
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

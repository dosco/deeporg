package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Threads, their messages and their runs are GraphQL roots, so a console or
// any other GUI lists, renames, archives, reads and deletes conversations
// through the graph. Rows are the caller's own (an admin reads every owner's).
// Messages and runs are written only by a turn, which still starts at
// POST /api/v1/agent or the MCP agent tool, so they are read-only here.
//
// These roots are served live from the thread store and never mirrored into
// the system NanoDB: runs renew their lease every few seconds, and a mirror
// would be rebuilt on every renewal.

const (
	threadsRootTable        = "gj_thread"
	threadMessagesRootTable = "gj_thread_message"
	threadRunsRootTable     = "gj_thread_run"
)

type threadControlPlane struct {
	service *graphjinService
}

func newThreadControlPlane(s *graphjinService) threadControlPlane {
	return threadControlPlane{service: s}
}

func (h threadControlPlane) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || !h.service.threadsEnabled() {
		return nil
	}
	return []core.ManagedTable{
		managedTable(threadsRootTable, []core.ManagedColumn{
			cpCol("id", "text", true), cpCol("title", "text", false), cpCol("profile", "text", false),
			cpCol("status", "text", false), cpCol("channel", "text", false), cpCol("active_run_id", "text", false),
			cpCol("unread", "boolean", false), cpCol("is_home", "boolean", false), cpCol("owner_ref", "text", false),
			cpCol("source_available", "boolean", false),
			cpCol("last_message_at", "text", false), cpCol("last_seen_at", "text", false),
			cpCol("created_at", "text", false), cpCol("updated_at", "text", false), cpCol("deleted", "boolean", false),
		}),
		managedTable(threadMessagesRootTable, []core.ManagedColumn{
			cpCol("id", "text", true), cpCol("thread_id", "text", false), cpCol("seq", "integer", false),
			cpCol("role", "text", false), cpCol("speaker_id", "text", false), cpCol("content", "text", false), cpCol("status", "text", false),
			cpCol("run_id", "text", false), cpCol("response", "json", false),
			cpCol("created_at", "text", false),
		}),
		managedTable(threadRunsRootTable, []core.ManagedColumn{
			cpCol("id", "text", true), cpCol("thread_id", "text", false), cpCol("status", "text", false),
			cpCol("tokens_in", "integer", false), cpCol("tokens_out", "integer", false), cpCol("total_tokens", "integer", false), cpCol("llm_calls", "integer", false),
			cpCol("used_skills", "json", false), cpCol("used_memories", "json", false), cpCol("unverified_figures", "json", false),
			cpCol("execution_audit", "json", false),
			cpCol("error", "text", false),
			cpCol("created_at", "text", false), cpCol("updated_at", "text", false), cpCol("finished_at", "text", false),
		}),
	}
}

func (h threadControlPlane) ManagedMutationTables() []string {
	if h.service == nil || !h.service.threadsEnabled() {
		return nil
	}
	return []string{threadsRootTable, threadMessagesRootTable, threadRunsRootTable}
}

func (h threadControlPlane) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
	markResponsePrivate(ctx)
	out := make(map[string]any, len(req.Roots))
	canReadSource := h.service.threadSourceCheck(ctx)
	for _, root := range req.Roots {
		rows, err := h.queryRows(ctx, root, canReadSource)
		if err != nil {
			return nil, err
		}
		out[root.FieldName] = filterRows(rows, root.Fields)
	}
	return json.Marshal(out)
}

func (h threadControlPlane) queryRows(ctx context.Context, root core.ManagedQueryRoot, canReadSource func(map[string]any) bool) ([]map[string]any, error) {
	s := h.service
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, nil
	}
	admin := s.workspaceDirectory == nil && s.identityRoleIsAdmin(ctx)
	accountID := workAccountID(ctx)
	// Scope in the store: the caller's rows, narrowed to one thread when the
	// query names it, so reading a thread never loads every message.
	var filters []gql.Predicate
	if !admin {
		filters = append(filters, workOwnerScope(ctx, ownerID))
	}
	threadID := stringWhere(root.Where, "thread_id")
	var runID string
	var pageCursor any
	var messagePage bool
	var (
		table, fields, order string
		shape                func(map[string]any) map[string]any
	)
	switch root.Table {
	case threadsRootTable:
		table, fields, shape = "threads", threadStoreFields, threadAPIRow
		requestedSource := slices.ContainsFunc(root.Fields, func(f core.ManagedMutationField) bool { return f.Column == "source_available" })
		if requestedSource {
			shape = func(row map[string]any) map[string]any {
				view := threadAPIRow(row)
				view["source_available"] = canReadSource(row)
				return view
			}
		}
		if id := stringWhere(root.Where, "id"); id != "" {
			threadID = id
			filters = append(filters, gql.Eq("id", id))
		}
	case threadMessagesRootTable:
		table, fields, order, shape = "messages", messageStoreFields, "seq", func(row map[string]any) map[string]any { return s.documentMessageRow(ctx, row) }
		if id, cursor := privateMessagePage(root); id != "" {
			threadID, pageCursor, messagePage = id, cursor, true
		}
	case threadRunsRootTable:
		table, fields, shape = "runs", runStoreFields, runGraphRow
		if slices.ContainsFunc(root.Fields, func(f core.ManagedMutationField) bool { return f.Column == "execution_audit" }) {
			// Require both equalities before touching the large private column.
			// The compiler groups a multi-column where under "and".
			threadID = stringFromWhere(root.Where, "thread_id")
			runID = stringFromWhere(root.Where, "id")
			if threadID == "" || runID == "" {
				return nil, fmt.Errorf("execution_audit requires equality on thread_id and id")
			}
			filters = append(filters, gql.Eq("id", runID))
			fields += " execution_audit"
			shape = func(row map[string]any) map[string]any {
				view := runGraphRow(row)
				view["execution_audit"] = s.threadAuditView(ctx, row)
				return view
			}
		}
	default:
		return nil, fmt.Errorf("unsupported GraphJin thread root: %s", root.Table)
	}
	if root.Table != threadsRootTable {
		filters = append(filters, visibleLabelRows(ctx))
	}
	if threadID != "" && root.Table != threadsRootTable {
		filters = append(filters, gql.Eq("thread_id", threadID))
	}
	query := s.storeQuery(table, fields).Where(filters...)
	var rows []map[string]any
	var err error
	if messagePage {
		pageOrder := gql.Desc("seq")
		if root.OrderBy[0].Order == "ASC" {
			pageOrder = gql.Asc("seq")
			query = query.Where(gql.Gt("seq", pageCursor))
		} else if pageCursor != nil {
			query = query.Where(gql.Lt("seq", pageCursor))
		}
		rows, err = s.internalStoreRows(ctx, query.OrderBy(pageOrder).Limit(root.Limit))
	} else if order != "" {
		rows, err = s.internalStoreAllRowsOrdered(ctx, query, order)
	} else {
		rows, err = s.internalStoreAllRows(ctx, query)
	}
	if err != nil {
		return nil, err
	}
	sources := map[string]map[string]any{}
	if root.Table != threadsRootTable && len(rows) != 0 {
		// Scope exact thread reads to one parent. Broader queries only need
		// the parents that carry an access-controlled source.
		if threadID != "" {
			thread, err := s.threadStoreRow(ctx, threadID)
			if err != nil {
				return nil, err
			}
			sources[threadID] = thread
		} else {
			protected, err := s.internalStoreAllRows(ctx, s.storeQuery("threads", threadStoreFields).
				Where(gql.Eq("channel", threadChannelNotification)))
			if err != nil {
				return nil, err
			}
			for _, thread := range protected {
				sources[stringMapValue(thread, "id")] = thread
			}
		}
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !admin && !matchesThreadOwner(row, ownerID, accountID) {
			continue
		}
		if root.Table == threadsRootTable && !s.threadMetadataAllowed(ctx, row, ownerID, accountID) {
			continue
		}
		if parent, ok := sources[stringMapValue(row, "thread_id")]; ok && (parent == nil || !canReadSource(parent)) {
			continue
		}
		out = append(out, shape(row))
	}
	return applyManagedQuery(out, root), nil
}

// Push down the console's exact message window. All rows in this window
// share the same parent and access check. Any other filter or ordering has
// to run before limiting, so leave those queries on the general path.
func privateMessagePage(root core.ManagedQueryRoot) (id string, cursor any) {
	if root.Limit <= 0 || root.Limit > internalStorePageSize || root.Offset != 0 ||
		len(root.OrderBy) != 1 || root.OrderBy[0].Column != "seq" {
		return "", nil
	}
	operator := "lt"
	switch root.OrderBy[0].Order {
	case "ASC":
		operator = "gt"
	case "DESC":
	default:
		return "", nil
	}
	where := root.Where
	if len(where) == 1 && where["and"] != nil {
		items := anySlice(where["and"])
		if len(items) != 2 {
			return "", nil
		}
		first, _ := items[0].(map[string]any)
		second, _ := items[1].(map[string]any)
		if first["seq"] != nil {
			first, second = second, first
		}
		seq, _ := second["seq"].(map[string]any)
		if len(second) != 1 || len(seq) != 1 || seq[operator] == nil {
			return "", nil
		}
		where, cursor = first, seq[operator]
	}
	if operator == "gt" && cursor == nil {
		return "", nil
	}
	match, _ := where["thread_id"].(map[string]any)
	if len(where) != 1 || len(match) != 1 {
		return "", nil
	}
	return stringWhere(where, "thread_id"), cursor
}

func runGraphRow(row map[string]any) map[string]any {
	out := runAPIRow(row)
	out["used_skills"] = parseJSONValue(jsonMapString(row, "used_skills"))
	out["used_memories"] = parseJSONValue(jsonMapString(row, "used_memories"))
	out["unverified_figures"] = parseJSONValue(jsonMapString(row, "unverified_figures"))
	return out
}

func (h threadControlPlane) ExecuteManagedMutation(ctx context.Context, req core.ManagedMutationRequest) (json.RawMessage, error) {
	out := make(map[string]any, len(req.Roots))
	for _, root := range req.Roots {
		row, err := h.mutateRow(ctx, root)
		if err != nil {
			return nil, err
		}
		out[root.FieldName] = filterRow(row, root.Fields)
	}
	return json.Marshal(out)
}

func (h threadControlPlane) mutateRow(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	s := h.service
	switch root.Table {
	case threadsRootTable:
	case threadMessagesRootTable, threadRunsRootTable:
		return nil, fmt.Errorf("%s is written only by agent turns: send the message with POST /api/v1/agent and a thread_id", root.Table)
	default:
		return nil, fmt.Errorf("unsupported GraphJin thread mutation root: %s", root.Table)
	}
	id := stringWhere(root.Where, "id")
	switch root.Operation {
	case "insert":
		for field := range root.Input {
			switch field {
			case "title", "profile":
			default:
				return nil, fmt.Errorf("gj_thread %s is server-managed", field)
			}
		}
		profileID := stringFromAny(root.Input["profile"])
		if profileID != "" {
			if err := s.selectableProfile(ctx, profileID); err != nil {
				return nil, err
			}
		}
		return s.createThread(ctx, threadSpec{Title: stringInput(root.Input, "title", ""), Profile: profileID})
	case "update":
		if id == "" {
			return nil, fmt.Errorf("gj_thread update needs where: { id: { eq: ... } }")
		}
		input := map[string]any{}
		for field, value := range root.Input {
			switch field {
			case "title", "profile", "status":
				input[field] = value
			case "last_seen_at":
				// Marking a thread read sets last_seen_at to now; the client's
				// clock is never trusted for it.
				input["seen"] = true
			default:
				return nil, fmt.Errorf("gj_thread %s is not editable", field)
			}
		}
		return s.updateThread(ctx, id, input)
	case "delete":
		if id == "" {
			return nil, fmt.Errorf("gj_thread delete needs where: { id: { eq: ... } }")
		}
		if err := s.deleteThread(ctx, id); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "deleted": true}, nil
	default:
		return nil, fmt.Errorf("gj_thread supports insert, update and delete mutations")
	}
}

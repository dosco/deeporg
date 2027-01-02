package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// gj_review is a live, permission-filtered view. A native review has no
// duplicate state here: the original feature owns its decision and effects.
type reviewControlPlane struct{ service *graphjinService }

func (h reviewControlPlane) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || !h.service.notificationsEnabled() {
		return nil
	}
	cols := []core.ManagedColumn{cpCol("id", "text", true)}
	for _, name := range []string{"kind", "direction", "title", "status", "version", "thread_id", "created_at", "expires_at",
		"expected_version", "action", "value", "message_id", "question", "target", "route", "reviewer"} {
		cols = append(cols, cpCol(name, "text", false))
	}
	for _, name := range []string{"detail", "actions", "options"} {
		cols = append(cols, cpCol(name, "json", false))
	}
	return []core.ManagedTable{managedTable(reviewsRootTable, cols)}
}

func (h reviewControlPlane) ManagedMutationTables() []string {
	if h.service == nil || !h.service.notificationsEnabled() {
		return nil
	}
	return []string{reviewsRootTable}
}

func (h reviewControlPlane) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
	markResponsePrivate(ctx)
	s := h.service
	if !s.reviewAllowed(ctx, systemActionRead) {
		return nil, errReviewAccess
	}
	ns := s.reviewNamespace(ctx)
	out := map[string]any{}
	for _, root := range req.Roots {
		id := stringFromWhere(root.Where, "id")
		kind := stringFromWhere(root.Where, "kind")
		// Decision history is an explicit Memory view. Never add closed
		// cases to the ordinary Inbox or expose another owner's history.
		if kind == "consensus" || strings.HasPrefix(id, "consensus_") {
			rows, err := s.consensusRows(ctx, ns, id)
			if err != nil {
				return nil, err
			}
			out[root.FieldName] = filterRows(applyManagedQuery(rows, root), root.Fields)
			continue
		}
		if kind == "decision" || kind == "rule" || strings.HasPrefix(id, "rule_") {
			rows, err := s.decisionRows(ctx, ns, kind, id)
			if err != nil {
				return nil, err
			}
			out[root.FieldName] = filterRows(applyManagedQuery(rows, root), root.Fields)
			continue
		}
		rows := []map[string]any{}
		if id == "" || strings.HasPrefix(id, "question_") {
			items, err := s.questionRows(ctx, ns, id, stringFromWhere(root.Where, "thread_id"))
			if err != nil {
				return nil, err
			}
			rows = append(rows, items...)
		}
		if !strings.HasPrefix(id, "question_") && stringFromWhere(root.Where, "kind") != "question" {
			native, err := s.nativeReviews(ctx, ns, id)
			if err != nil {
				return nil, err
			}
			rows = append(rows, native...)
		}
		out[root.FieldName] = filterRows(applyManagedQuery(rows, root), root.Fields)
	}
	return json.Marshal(out)
}

func (h reviewControlPlane) ExecuteManagedMutation(ctx context.Context, req core.ManagedMutationRequest) (json.RawMessage, error) {
	if len(req.Roots) != 1 || req.Roots[0].Operation != "update" {
		return nil, errReviewInput
	}
	root := req.Roots[0]
	cmd, err := decodeReviewCommand(exactWatchReviewID(root.Where), root.Input)
	if err != nil {
		return nil, err
	}
	row, err := h.service.reviewDecision(ctx, h.service.reviewNamespace(ctx), cmd)
	if err != nil {
		if errors.Is(err, errReviewComparison) || errors.Is(err, errReviewAccess) || errors.Is(err, errReviewStale) || errors.Is(err, errReviewInput) {
			return nil, err
		}
		if errors.Is(err, errPublicationChanged) {
			return nil, errReviewStale
		}
		return nil, errors.New("Could not complete this review. Refresh and check the original item")
	}
	return json.Marshal(map[string]any{root.FieldName: filterRow(row, root.Fields)})
}

func watchReviewVersion(projected map[string]any, part string) string {
	hash := stringMapValue(projected, part+"_hash")
	if hash == "" || stringMapValue(projected, part+"_approval") != watchReviewPending {
		return ""
	}
	return reviewKey(hash, stringMapValue(projected, "updated_at"))
}

func (s *graphjinService) nativeReviewAccess(ctx context.Context, root, action string) bool {
	return s.nativeSystemRootAccess(ctx, root, action) && (action == systemActionRead || s.reviewAllowed(ctx, systemActionUpdate))
}

func (s *graphjinService) approvalReviewsAllowed(ctx context.Context) bool {
	return s.approvalsEnabled() && s.nativeReviewAccess(ctx, approvalsRootTable, systemActionRead) &&
		s.nativeReviewAccess(ctx, approvalsRootTable, systemActionUpdate)
}

func (s *graphjinService) approvalReviewQuery(ctx context.Context, ns, fields string) gql.Query {
	owner, _ := artifactUserID(ctx)
	return s.storeQuery("approvals", fields).Where(workOwnerScope(ctx, owner), gql.Eq("namespace", ns),
		gql.Or(
			gql.In("status", []string{approvalStatusPending, approvalStatusApproved}),
			gql.And(gql.In("status", []string{approvalStatusFailed, approvalStatusExpired}),
				gql.Or(gql.Like("id", goalApprovalPrefix+"%"), gql.Like("id", documentApprovalPrefix+"%"))),
		))
}

func (s *graphjinService) approvalReviewActions(ctx context.Context, ns string, row map[string]any, now time.Time) (string, []string) {
	owner, _ := artifactUserID(ctx)
	if !matchesThreadOwner(row, owner, workAccountID(ctx)) || stringMapValue(row, "namespace") != ns ||
		!s.permissionApprovalReadable(ctx, row) {
		return "", nil
	}
	kind := "write"
	if isConfigApproval(row) {
		if !s.callerIsAdmin(ctx) {
			return "", nil
		}
		kind = "configuration"
	}

	if approvalStatus(row, now) == approvalStatusPending {
		return kind, []string{"approve", "reject"}
	}
	if isAgentCaller(ctx) {
		return "", nil
	}
	if approvalCanCheckCommit(row) {
		return kind, []string{"check_commit"}
	}
	if _, ok := repairableGoal(row); ok {
		var actions []string
		if !storedApprovalWatchLease(row).policyGoal() {
			actions = append(actions, "repair")
		}
		if canRetryBlueprint(row) {
			actions = append(actions, "resume")
		}
		return kind, actions
	}
	if after, ok := goalResumeAfter(row); ok {
		if now.Before(after) {
			// Still authorized, but the current attempt holds the lease.
			return kind, nil
		}
		return kind, []string{"resume"}
	}
	return "", nil
}

func (s *graphjinService) approvalReviewDetail(ctx context.Context, row map[string]any, now time.Time) map[string]any {
	a := s.authorizedApproval(ctx, row, now)
	delete(a, "owner_id")
	delete(a, "delegated_by")
	delete(a, "decided_by")
	return a
}

func (s *graphjinService) nativeReviews(ctx context.Context, ns, id string) ([]map[string]any, error) {
	user, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	var items []map[string]any
	add := func(kind, key, version, title string, detail any, actions ...string) {
		if id != "" && id != key {
			return
		}
		items = append(items, map[string]any{"id": key, "kind": kind, "version": version, "title": title, "detail": detail,
			"status": "pending", "direction": "incoming", "actions": actions})
	}
	// Inbox entries are links into the same immutable publication review.
	// Keep the proposal body and evidence behind the console's scoped read.
	if (id == "" || strings.HasPrefix(id, "knowledge_")) && s.canReadCommunity(ctx) && !isAgentCaller(ctx) && s.nativeReviewAccess(ctx, artifactsRootTable, systemActionUpdate) && !s.conf().artifactSourceReadOnly() {
		t, err := activeLabel(ctx)
		if err != nil {
			return nil, err
		}
		b, err := s.definitionBook(ctx, t.key, -1)
		if err != nil {
			return nil, err
		}
		var snap *core.CatalogSnapshot
		for _, key := range sortedDefinitionNames(b.Pending) {
			r := b.Pending[key]
			if r.Author == user || len(r.actions(ctx)) == 0 {
				continue
			}
			if r.Entry.CardID != "" {
				if !s.canReadDefinitions(ctx) {
					continue
				}
				if snap == nil {
					snap = s.metricCatalog(ctx)
				}
			}
			if s.bindDefinition(ctx, snap, &r) != nil {
				continue
			}
			add("knowledge", "knowledge_"+r.Version, r.Version, r.Entry.Name, map[string]any{"card_id": r.Entry.CardID, "access_revision": workspaceScope(ctx).version})
		}
		if !core.SourceAccessStillCurrent(ctx) {
			return nil, errReviewAccess
		}
	}
	if id == "" || strings.HasPrefix(id, "binding_") {
		rows, err := s.workMetricRows(ctx, ns, id)
		if err != nil {
			return nil, err
		}
		items = append(items, rows...)
	}
	if (id == "" || strings.HasPrefix(id, "approval_")) && s.approvalReviewsAllowed(ctx) {
		query := s.approvalReviewQuery(ctx, ns, approvalStoreFields)
		if id != "" {
			query = query.Where(gql.Eq("id", strings.TrimPrefix(id, "approval_")))
		}
		rows, err := s.internalStoreAllRows(ctx, query)
		if err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		for _, r := range rows {
			if kind, actions := s.approvalReviewActions(ctx, ns, r, now); len(actions) != 0 {
				a := s.approvalReviewDetail(ctx, r, now)
				add(kind, "approval_"+stringMapValue(r, "id"), stringMapValue(r, "hash"), approvalSummaryText(r), a, actions...)
			}
		}
	}
	if (id == "" || strings.HasPrefix(id, "metric_")) && s.metricsEnabled(ctx) && s.reviewAllowed(ctx, systemActionUpdate) {
		if publishers := s.metricPublishingTeams(ctx); len(publishers) != 0 {
			suggestions, err := s.metricSuggestions(ctx, ns, metricBook{}, "")
			if err != nil {
				return nil, err
			}
			_, reviews, err := s.metricPublicationViews(ctx, ns, publishers, publishers, suggestions)
			if err != nil {
				return nil, err
			}
			for _, r := range reviews {
				if r.Pending == nil && len(r.Candidates) == 0 {
					continue
				}
				actions := []string{"endorse", "preview_review"}
				if r.Pending != nil {
					actions = []string{"cancel_endorsement"}
					if slices.ContainsFunc(r.Candidates, func(item metricSuggestion) bool { return item.ID == r.Pending.SuggestionID }) {
						actions = append(actions, "publish", "preview_review")
					}
				}
				key := reviewKey(account, ns, r.Team, metricKey(r.Name))
				if r.Name == "Unavailable definition" {
					key = reviewKey(key, r.Version)
				}
				add("metric", "metric_"+key, reviewKey(key, mustMarshalString(r)), r.Name, r, actions...)
			}
		}
	}
	// Watches have no route namespace. Only show them in the default namespace.
	if s.watchesEnabled() && ns == "" && (id == "" || strings.HasPrefix(id, "watch_")) && s.nativeReviewAccess(ctx, "gj_watch", systemActionRead) && s.nativeReviewAccess(ctx, "gj_watch", systemActionUpdate) {
		watches := newWatchControlPlane(s)
		query := s.storeQuery("watches", watchStoreFields).Where(gql.Eq("account_id", account))
		admin := s.workspaceDirectory == nil && s.identityRoleIsAdmin(ctx)
		if !admin {
			query = query.Where(gql.Eq("owner_id", user))
		}
		rows, err := s.internalStoreAllRows(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, raw := range rows {
			if stringMapValue(raw, "account_id") != account || (!admin && stringMapValue(raw, "owner_id") != user) {
				continue
			}
			row := watches.projectWatchRow(ctx, raw, admin)
			for _, part := range []string{"flow", "action"} {
				version := watchReviewVersion(row, part)
				if version == "" {
					continue
				}
				detail := map[string]any{"id": row["id"], "hash": row[part+"_hash"], "part": part, "query": row["query"], "saved_query_name": row["saved_query_name"],
					"variables": jsonFieldValue(row["variables_json"]), "condition": row["condition_js"], "schedule": row["schedule"], "absence": jsonFieldValue(row["absence_json"]),
					"delivery": jsonFieldValue(row["delivery_json"]), "enrichment": jsonFieldValue(row["enrich_json"]), "preview": row["flow_preview_json"]}
				actions := []string{"approve", "reject"}
				if part == "flow" {
					actions = append(actions, "preview")
				}
				add("watch_"+part, "watch_"+part+"_"+stringMapValue(raw, "id"), version, stringMapValue(raw, "name"), detail, actions...)
			}
		}
	}
	return items, nil
}

func (s *graphjinService) nativeReviewDecision(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	if strings.HasPrefix(cmd.ID, "binding_") {
		return s.decideWorkMetric(ctx, ns, cmd)
	}
	if strings.HasPrefix(cmd.ID, "consensus_") {
		return s.decideConsensus(ctx, ns, cmd)
	}
	if strings.HasPrefix(cmd.ID, "rule_") {
		return s.decideRule(ctx, ns, cmd)
	}
	rows, err := s.nativeReviews(ctx, ns, cmd.ID)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, errReviewAccess
	}
	r := rows[0]
	if stringMapValue(r, "version") != cmd.Version || !slices.Contains(r["actions"].([]string), cmd.Action) {
		return nil, errReviewStale
	}
	var result any
	switch r["kind"] {
	case "write", "configuration":
		a := r["detail"].(map[string]any)
		if a["decision_history"] != nil && cmd.Value != "" {
			ctx = context.WithValue(ctx, scenarioReasonKey{}, cmd.Value)
		}
		row, e := s.decideApproval(ctx, stringMapValue(a, "id"), cmd.Action, cmd.Version)
		if e != nil {
			return nil, e
		}
		out := map[string]any{"status": row["status"], "outcome": row["outcome"]}
		if id := stringMapValue(row, "id"); strings.HasPrefix(id, connectorApprovalPrefix) || strings.HasPrefix(id, accessApprovalPrefix) {
			out["error"] = row["error"]
		}
		if cmd.Action == "check_commit" {
			out["result"] = row["result"]
		}
		if isGoalApproval(row) {
			out["error"], out["result"] = row["error"], row["result"]
			if cmd.Action == "repair" {
				out["repair"] = row["repair"]
			}
		}
		result = out
	case "metric":
		review := r["detail"].(metricReview)
		if cmd.Action == "preview_review" || cmd.Action == "endorse" {
			if !slices.ContainsFunc(review.Candidates, func(item metricSuggestion) bool {
				return item.ID == cmd.Target && (review.Pending == nil || review.Pending.SuggestionID == cmd.Target)
			}) {
				return nil, errReviewStale
			}
		}
		if cmd.Action == "publish" || cmd.Action == "cancel_endorsement" {
			if review.Pending == nil || review.Pending.ID != cmd.Target {
				return nil, errReviewStale
			}
		}
		result, err = s.metricPublicationCommand(ctx, ns, metricCommand{Action: cmd.Action, Team: review.Team, Version: review.Version, ID: cmd.Target})
	case "watch_flow", "watch_action":
		d := r["detail"].(map[string]any)
		part := stringMapValue(d, "part")
		decision := map[string]any{"decision": cmd.Action, "expected_" + part + "_hash": d["hash"]}
		if cmd.Action == "preview" && cmd.Value != "" {
			var samples []map[string]any
			if len(cmd.Value) > 12000 || json.Unmarshal([]byte(cmd.Value), &samples) != nil || len(samples) == 0 || len(samples) > 10 {
				return nil, errReviewInput
			}
			decision["samples_json"] = samples
		}
		root := core.ManagedMutationRoot{Table: "gj_watch", Operation: "update",
			Where: map[string]any{"id": map[string]any{"eq": d["id"]}},
			Input: map[string]any{part + "_review_json": decision}}
		_, err = newWatchControlPlane(s).reviewWatchAtVersion(ctx, root, cmd.Version)
	default:
		return nil, errReviewInput
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": cmd.ID, "status": "recorded", "detail": result}, nil
}

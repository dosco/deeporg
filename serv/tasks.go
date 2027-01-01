package serv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	tasksRootTable       = "gj_task"
	taskEntriesRootTable = "gj_task_entry"

	maxTaskGoalBytes      = 2048
	maxTaskOutcomeBytes   = 4096
	maxTaskEntryBodyBytes = 4096
)

var errTaskNotFoundOrClosed = errors.New("task_not_found_or_closed")

const taskStoreFields = `id goal status outcome snapshot_json verify_json verify_status verify_after verify_attempts account_id owner_id owner_role last_entry_at created_at updated_at closed_at`
const taskEntryStoreFields = `id task_id origin body detail_json status trace_id watch_id account_id owner_id created_at updated_at`

type taskControlPlane struct {
	service *graphjinService
}

type taskEntrySpec struct {
	TaskID              string
	Origin              string
	Body                string
	DetailJSON          string
	Status              string
	TraceID             string
	WatchID             string
	VerificationHash    string
	VerificationAttempt int64
}

func newTaskControlPlane(s *graphjinService) taskControlPlane {
	return taskControlPlane{service: s}
}

func (h taskControlPlane) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || !h.service.tasksEnabled() {
		return nil
	}
	return []core.ManagedTable{
		managedTable(tasksRootTable, taskColumns()),
		managedTable(taskEntriesRootTable, taskEntryColumns()),
	}
}

func (h taskControlPlane) ManagedMutationTables() []string {
	if h.service == nil || !h.service.tasksEnabled() {
		return nil
	}
	return []string{tasksRootTable, taskEntriesRootTable}
}

func taskColumns() []core.ManagedColumn {
	return []core.ManagedColumn{
		cpCol("id", "text", true),
		cpCol("goal", "text", false),
		cpCol("status", "text", false),
		cpCol("outcome", "text", false),
		cpCol("snapshot_json", "json", false),
		cpCol("verify_json", "json", false),
		cpCol("verify_status", "text", false),
		cpCol("verify_after", "text", false),
		cpCol("verify_attempts", "integer", false),
		cpCol("account_id", "text", false),
		cpCol("owner_id", "text", false),
		cpCol("owner_role", "text", false),
		cpCol("account_ref", "text", false),
		cpCol("owner_ref", "text", false),
		cpCol("last_entry_at", "text", false),
		cpCol("created_at", "text", false),
		cpCol("updated_at", "text", false),
		cpCol("closed_at", "text", false),
	}
}

func taskEntryColumns() []core.ManagedColumn {
	return []core.ManagedColumn{
		cpCol("id", "text", true),
		cpCol("task_id", "text", false),
		cpCol("origin", "text", false),
		cpCol("body", "text", false),
		cpCol("detail_json", "json", false),
		cpCol("status", "text", false),
		cpCol("trace_id", "text", false),
		cpCol("watch_id", "text", false),
		cpCol("account_id", "text", false),
		cpCol("owner_id", "text", false),
		cpCol("account_ref", "text", false),
		cpCol("owner_ref", "text", false),
		cpCol("created_at", "text", false),
		cpCol("updated_at", "text", false),
	}
}

func (h taskControlPlane) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
	out := make(map[string]any, len(req.Roots))
	for _, root := range req.Roots {
		rows, err := h.queryRows(ctx, root)
		if err != nil {
			return nil, err
		}
		out[root.FieldName] = filterRows(rows, root.Fields)
	}
	return json.Marshal(out)
}

func (h taskControlPlane) queryRows(ctx context.Context, root core.ManagedQueryRoot) ([]map[string]any, error) {
	var (
		rows []map[string]any
		err  error
	)
	switch root.Table {
	case tasksRootTable:
		rows, err = h.taskRowsWithScope(ctx, false)
	case taskEntriesRootTable:
		if rows, ok, err := h.taskEntryPage(ctx, root); ok {
			return rows, err
		}
		rows, err = h.taskEntryRowsWithScope(ctx, false)
	default:
		return nil, fmt.Errorf("unsupported GraphJin task root: %s", root.Table)
	}
	if err != nil {
		return nil, err
	}
	return applyManagedQuery(rows, root), nil
}

func (h taskControlPlane) ExecuteManagedMutation(ctx context.Context, req core.ManagedMutationRequest) (json.RawMessage, error) {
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

func (h taskControlPlane) mutateRow(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	switch root.Table {
	case tasksRootTable:
		switch root.Operation {
		case "insert", "upsert", "update":
			return h.upsertTask(ctx, root)
		case "delete":
			return h.deleteTask(ctx, root)
		default:
			return nil, fmt.Errorf("gj_task supports insert, update, upsert, and delete mutations")
		}
	case taskEntriesRootTable:
		if root.Operation != "insert" {
			return nil, fmt.Errorf("gj_task_entry is immutable and supports insert mutations only")
		}
		return h.insertTaskEntry(ctx, root)
	default:
		return nil, fmt.Errorf("unsupported GraphJin task mutation root: %s", root.Table)
	}
}

func (h taskControlPlane) taskRowsWithScope(ctx context.Context, allOwners bool) ([]map[string]any, error) {
	s := h.service
	if _, _, _, _, ok := s.taskDB(); !ok {
		return nil, nil
	}
	ownerID, hasUser := artifactUserID(ctx)
	admin := s.identityRoleIsAdmin(ctx)
	if !allOwners && !hasUser {
		return nil, nil
	}
	query := s.storeQuery("tasks", taskStoreFields)
	if !allOwners && !admin {
		query = query.Where(workOwnerScope(ctx, ownerID))
	}
	rows, err := s.internalStoreAllRows(ctx, query)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !allOwners && !s.workOwnerAllowed(ctx, row, ownerID) {
			continue
		}
		out = append(out, taskStoreRow(row, admin || allOwners))
	}
	return out, nil
}

// Push the console's exact task-history read into the store. Aggregate,
// cursor and general managed queries keep the existing result shaping.
func (h taskControlPlane) taskEntryPage(ctx context.Context, root core.ManagedQueryRoot) ([]map[string]any, bool, error) {
	if root.Limit <= 0 || root.Offset < 0 || len(root.Where) != 1 || len(root.OrderBy) != 1 ||
		root.OrderBy[0].Column != "created_at" || !strings.EqualFold(root.OrderBy[0].Order, "desc") {
		return nil, false, nil
	}
	predicate, ok := root.Where["task_id"].(map[string]any)
	if !ok || len(predicate) != 1 {
		return nil, false, nil
	}
	id, ok := predicate["eq"].(string)
	if !ok || !strings.HasPrefix(id, "task:") || strings.ToLower(id) != id {
		return nil, false, nil
	}
	s := h.service
	owner, signedIn := artifactUserID(ctx)
	if _, _, _, _, enabled := s.taskDB(); !enabled || !signedIn {
		return nil, true, nil
	}
	admin := s.identityRoleIsAdmin(ctx)
	query := s.storeQuery("task_entries", taskEntryStoreFields).Where(gql.Eq("task_id", id)).
		OrderBy(gql.Desc("created_at"), gql.Asc("id")).Offset(root.Offset).Limit(root.Limit)
	if !admin || s.workspaceDirectory != nil {
		query = query.Where(workOwnerScope(ctx, owner))
	}
	rows, err := s.internalStoreRows(ctx, query)
	if err != nil {
		return nil, true, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if stringMapValue(row, "task_id") == id && s.workOwnerAllowed(ctx, row, owner) {
			out = append(out, taskEntryStoreRow(row, admin))
		}
	}
	return out, true, nil
}

func (h taskControlPlane) taskEntryRowsWithScope(ctx context.Context, allOwners bool) ([]map[string]any, error) {
	s := h.service
	if _, _, _, _, ok := s.taskDB(); !ok {
		return nil, nil
	}
	ownerID, hasUser := artifactUserID(ctx)
	admin := s.identityRoleIsAdmin(ctx)
	if !allOwners && !hasUser {
		return nil, nil
	}
	query := s.storeQuery("task_entries", taskEntryStoreFields)
	if !allOwners && !admin {
		query = query.Where(workOwnerScope(ctx, ownerID))
	}
	rows, err := s.internalStoreAllRows(ctx, query)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !allOwners && !s.workOwnerAllowed(ctx, row, ownerID) {
			continue
		}
		out = append(out, taskEntryStoreRow(row, admin || allOwners))
	}
	return out, nil
}

func (h taskControlPlane) allTaskRowsForProjection(ctx context.Context) ([]map[string]any, error) {
	return h.taskRowsWithScope(ctx, true)
}

func (h taskControlPlane) allTaskEntryRowsForProjection(ctx context.Context) ([]map[string]any, error) {
	rows, err := h.taskEntryRowsWithScope(ctx, true)
	if err != nil {
		return nil, err
	}
	if h.service != nil && h.service.conf() != nil {
		rows = trimTaskEntryProjectionRows(rows, h.service.conf().Core.EffectiveTasksConfig())
	}
	return rows, nil
}

func (h taskControlPlane) upsertTask(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	return h.saveTask(ctx, root, "")
}

// A server-owned assignment can supply a stable insert key within its
// delivery transaction. The public mutation never accepts a caller ID.
func (h taskControlPlane) saveTask(ctx context.Context, root core.ManagedMutationRoot, assignment string) (map[string]any, error) {
	s := h.service
	if _, _, _, _, ok := s.taskDB(); !ok {
		return nil, fmt.Errorf("task store database is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("gj_task write requires user identity")
	}
	admin := s.identityRoleIsAdmin(ctx)
	for _, field := range []string{"id", "verify_status", "verify_after", "verify_attempts", "account_id", "owner_id", "owner_role", "account_ref", "owner_ref", "last_entry_at", "created_at", "updated_at", "closed_at"} {
		if _, exists := root.Input[field]; exists {
			return nil, fmt.Errorf("gj_task %s is server-managed", field)
		}
	}
	id := strings.TrimSpace(stringInput(root.Input, "id", ""))
	if id == "" {
		id = strings.TrimSpace(stringWhere(root.Where, "id"))
	}
	var existing map[string]any
	var err error
	if id != "" {
		existing, err = s.internalTaskStoreRow(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	if existing != nil && !s.workOwnerAllowed(ctx, existing, ownerID) {
		return nil, errTaskNotFoundOrClosed
	}
	if existing == nil && root.Operation == "update" {
		return nil, errTaskNotFoundOrClosed
	}

	goal := strings.TrimSpace(stringInput(root.Input, "goal", ""))
	if goal == "" && existing != nil {
		goal = stringMapValue(existing, "goal")
	}
	if goal == "" {
		return nil, fmt.Errorf("gj_task mutation requires goal")
	}
	if len(goal) > maxTaskGoalBytes {
		return nil, fmt.Errorf("gj_task goal exceeds %d bytes", maxTaskGoalBytes)
	}
	if existing == nil {
		if id == "" {
			id = assignment
			if id == "" {
				id = taskID(ownerID, goal)
			}
		} else {
			return nil, fmt.Errorf("gj_task id is server-managed")
		}
	}

	statusDefault := "open"
	if existing != nil {
		statusDefault = stringMapValue(existing, "status")
	}
	_, statusSupplied := root.Input["status"]
	status, err := normalizeTaskStatus(stringInput(root.Input, "status", statusDefault))
	if err != nil {
		return nil, err
	}
	if statusSupplied && status == "verifying" {
		return nil, fmt.Errorf("gj_task verifying status is server-managed")
	}
	if existing == nil && status != "open" {
		return nil, fmt.Errorf("gj_task must be created open")
	}
	outcome := stringInput(root.Input, "outcome", "")
	if _, supplied := root.Input["outcome"]; !supplied && existing != nil {
		outcome = stringMapValue(existing, "outcome")
	}
	if len(outcome) > maxTaskOutcomeBytes {
		return nil, fmt.Errorf("gj_task outcome exceeds %d bytes", maxTaskOutcomeBytes)
	}
	if status == "open" {
		outcome = ""
	}

	snapshotJSON := ""
	if _, supplied := root.Input["snapshot_json"]; supplied {
		snapshotJSON, err = normalizeTaskJSON(jsonStringInput(root.Input, "snapshot_json"), s.conf().Core.EffectiveTasksConfig().SnapshotMaxBytes, "snapshot_json")
		if err != nil {
			return nil, err
		}
	} else if existing != nil {
		snapshotJSON = jsonMapString(existing, "snapshot_json")
	}
	verifyJSON := ""
	verifySpec := taskVerifySpec{}
	_, verifySupplied := root.Input["verify_json"]
	if verifySupplied {
		verifyJSON, verifySpec, err = s.normalizeTaskVerifyJSON(ctx, jsonStringInput(root.Input, "verify_json"), s.conf().Core.EffectiveTasksConfig().SnapshotMaxBytes)
		if err != nil {
			return nil, err
		}
	} else if existing != nil {
		verifyJSON = jsonMapString(existing, "verify_json")
		if strings.TrimSpace(verifyJSON) != "" {
			verifySpec, err = parseTaskVerifySpec(verifyJSON)
			if err != nil {
				return nil, fmt.Errorf("gj_task stored verify_json is invalid: %w", err)
			}
		}
	}

	previousStatus := ""
	if existing != nil {
		previousStatus = taskStatus(stringMapValue(existing, "status"))
	}
	if existing == nil || (!taskStatusActive(previousStatus) && taskStatusActive(status)) {
		if err := h.enforceTaskLimit(ctx, ownerID, id); err != nil {
			return nil, err
		}
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339Nano)
	accountID := workAccountID(ctx)
	createdAt := now
	lastEntryAt := ""
	closedAt := ""
	verifyStatus := ""
	verifyAfter := ""
	verifyAttempts := int64(0)
	if existing != nil {
		createdAt = stringMapValue(existing, "created_at")
		if createdAt == "" {
			createdAt = now
		}
		lastEntryAt = stringMapValue(existing, "last_entry_at")
		closedAt = stringMapValue(existing, "closed_at")
		accountID = stringMapValue(existing, "account_id")
		verifyStatus = stringMapValue(existing, "verify_status")
		verifyAfter = stringMapValue(existing, "verify_after")
		verifyAttempts = int64MapValue(existing, "verify_attempts")
	}
	verifyChanged := verifySupplied && verifyJSON != jsonMapString(existing, "verify_json")
	if verifyChanged {
		verifyStatus = ""
		verifyAfter = ""
		if previousStatus == "verifying" && !(statusSupplied && status == "closed") {
			status = "open"
			outcome = ""
			closedAt = ""
		}
	}
	if statusSupplied && status == "open" && previousStatus == "verifying" {
		verifyStatus = "cancelled"
		verifyAfter = ""
	}
	closingWithVerification := existing != nil && statusSupplied && status == "closed" && strings.TrimSpace(verifyJSON) != "" &&
		(previousStatus != "closed" || verifyChanged || verifyStatus != "verified")
	var immediateResult *taskVerificationResult
	if closingWithVerification {
		verifyAttempts++
		closedAt = ""
		if verifySpec.RecheckWindow > 0 {
			status = "verifying"
			verifyStatus = "pending"
			verifyAfter = nowTime.Add(verifySpec.RecheckWindow).Format(time.RFC3339Nano)
		} else {
			ownerCtx := s.ownerContext(ctx, stringMapValue(existing, "owner_id"), stringMapValue(existing, "owner_role"), stringMapValue(existing, "account_id"))
			result, runErr := s.runTaskVerification(ownerCtx, verifySpec)
			if runErr != nil {
				return nil, fmt.Errorf("gj_task verification: %w", runErr)
			}
			immediateResult = &result
			verifyAfter = ""
			if result.Passed {
				status = "closed"
				verifyStatus = "verified"
				closedAt = now
			} else {
				status = "open"
				verifyStatus = "failed"
				outcome = ""
				closedAt = ""
			}
		}
	} else if statusSupplied && status == "closed" && strings.TrimSpace(verifyJSON) == "" {
		verifyStatus = ""
		verifyAfter = ""
	}
	if status == "closed" && !closingWithVerification && (existing == nil || previousStatus != "closed") {
		closedAt = now
	}
	if status == "open" {
		outcome = ""
		closedAt = ""
	}
	input := map[string]any{
		"id": id, "goal": goal, "status": status, "outcome": outcome,
		"snapshot_json": nullableJSONString(snapshotJSON), "account_id": accountID,
		"verify_json": nullableJSONString(verifyJSON), "verify_status": verifyStatus,
		"verify_after": nullableJSONString(verifyAfter), "verify_attempts": verifyAttempts,
		"owner_id": ownerID, "owner_role": runtimeRoleClass(ctx), "last_entry_at": nullableJSONString(lastEntryAt),
		"created_at": createdAt, "updated_at": now, "closed_at": nullableJSONString(closedAt),
	}
	var rows []map[string]any
	if existing == nil {
		rows, err = s.internalStoreRows(ctx, s.storeQuery("tasks", taskStoreFields).Insert(input))
	} else {
		update := cloneMap(input)
		for _, field := range []string{"id", "account_id", "owner_id", "owner_role", "created_at"} {
			delete(update, field)
		}
		// Guard the snapshot used to decide the transition, including any
		// verification we ran outside the store transaction.
		target := s.taskWriteTarget(existing, taskStoreFields).
			Require(gql.Eq("updated_at", existing["updated_at"]))
		if immediateResult != nil {
			update["last_entry_at"] = now
			rows, err = h.writeVerifiedTask(ctx, target.Update(update), existing, verifySpec, *immediateResult, verifyAttempts, now)
		} else {
			delete(update, "last_entry_at")
			rows, err = s.internalStoreRows(ctx, target.Update(update))
		}
		if errors.Is(err, core.ErrMatchCount) {
			return nil, fmt.Errorf("gj_task changed during update, reload and retry: %w", err)
		}
	}
	if err != nil {
		return nil, err
	}
	if immediateResult != nil {
		if err := h.pruneTaskEntries(ctx, id); err != nil {
			return nil, err
		}
	}
	if assignment != "" {
		// The caller publishes the revision after commit.
		return taskStoreRow(input, admin), nil
	}
	if err := s.bumpArtifactRevision(ctx, "tasks"); err != nil {
		return nil, err
	}
	s.markTaskChanged("task mutation")
	if len(rows) != 0 {
		return taskStoreRow(rows[0], admin), nil
	}
	return taskStoreRow(input, admin), nil
}

func (s *graphjinService) taskWriteTarget(task map[string]any, fields string) gql.Query {
	return s.storeQuery("tasks", fields).Where(gql.Eq("id", task["id"])).
		Require(gql.Eq("account_id", task["account_id"]), gql.Eq("owner_id", task["owner_id"]),
			gql.Eq("status", task["status"]), gql.Eq("verify_status", task["verify_status"]),
			gql.Eq("verify_attempts", int64MapValue(task, "verify_attempts")))
}

func (h taskControlPlane) deleteTask(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	s := h.service
	if _, _, _, _, ok := s.taskDB(); !ok {
		return nil, fmt.Errorf("task store database is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("gj_task delete requires user identity")
	}
	id := strings.TrimSpace(stringInput(root.Input, "id", ""))
	if id == "" {
		id = strings.TrimSpace(stringWhere(root.Where, "id"))
	}
	if id == "" {
		return nil, fmt.Errorf("gj_task delete requires id")
	}
	existing, err := s.internalTaskStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.workOwnerAllowed(ctx, existing, ownerID) {
		return map[string]any{"id": id, "deleted": true}, nil
	}
	entries := s.storeQuery("task_entries", "id").Where(gql.Eq("task_id", id)).Delete()
	remove := s.taskWriteTarget(existing, "id").Delete()
	batch := gql.ChangeSet(entries, remove)
	unlink := s.watchesEnabled()
	if unlink {
		watches := s.storeQuery("watches", "id").Where(gql.Eq("task_id", id)).
			Update(gql.Values{"task_id": "", "updated_at": storeNow()})
		// internalStoreRows returns the first root. Only signal watches if
		// the batch actually unlinked one.
		batch = gql.ChangeSet(watches, entries, remove)
	}
	rows, err := s.internalStoreRows(ctx, batch)
	if err != nil {
		return nil, err
	}
	if unlink && len(rows) != 0 {
		if err := s.bumpArtifactRevision(ctx, "watches"); err != nil {
			return nil, err
		}
		s.markWatchChanged("task delete unlinked watches")
		s.publishWatchRunnerChanged(ctx)
	}
	if err := s.bumpArtifactRevision(ctx, "tasks"); err != nil {
		return nil, err
	}
	s.markTaskChanged("task delete")
	return map[string]any{"id": id, "deleted": true}, nil
}

func (h taskControlPlane) insertTaskEntry(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	for _, field := range []string{"id", "origin", "status", "trace_id", "watch_id", "account_id", "owner_id", "account_ref", "owner_ref", "created_at", "updated_at"} {
		if _, exists := root.Input[field]; exists {
			return nil, fmt.Errorf("gj_task_entry %s is server-managed", field)
		}
	}
	entry, _, err := h.appendTaskEntry(ctx, taskEntrySpec{
		TaskID:     strings.TrimSpace(stringInput(root.Input, "task_id", "")),
		Origin:     "caller",
		Body:       strings.TrimSpace(stringInput(root.Input, "body", "")),
		DetailJSON: jsonStringInput(root.Input, "detail_json"),
	})
	return entry, err
}

func (h taskControlPlane) appendTaskEntry(ctx context.Context, spec taskEntrySpec) (map[string]any, bool, error) {
	s := h.service
	if _, _, _, _, ok := s.taskDB(); !ok {
		return nil, false, fmt.Errorf("task store database is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, false, fmt.Errorf("gj_task_entry write requires user identity")
	}
	spec.TaskID = strings.TrimSpace(spec.TaskID)
	if spec.TaskID == "" {
		return nil, false, fmt.Errorf("gj_task_entry insert requires task_id")
	}
	task, err := s.internalTaskStoreRow(ctx, spec.TaskID)
	admin := s.identityRoleIsAdmin(ctx)
	if err != nil {
		return nil, false, err
	}
	if task == nil || !taskStatusActive(stringMapValue(task, "status")) || !s.workOwnerAllowed(ctx, task, ownerID) {
		return nil, false, errTaskNotFoundOrClosed
	}
	spec.Origin = strings.ToLower(strings.TrimSpace(spec.Origin))
	switch spec.Origin {
	case "caller", "agent_run", "watch_created", "verification", "review":
	default:
		return nil, false, fmt.Errorf("gj_task_entry origin is invalid")
	}
	if spec.Origin == "caller" && strings.TrimSpace(spec.Body) == "" {
		return nil, false, fmt.Errorf("gj_task_entry insert requires body")
	}
	if len(spec.Body) > maxTaskEntryBodyBytes {
		return nil, false, fmt.Errorf("gj_task_entry body exceeds %d bytes", maxTaskEntryBodyBytes)
	}
	detailJSON, err := normalizeTaskJSON(spec.DetailJSON, s.conf().Core.EffectiveTasksConfig().SnapshotMaxBytes, "detail_json")
	if err != nil {
		return nil, false, err
	}
	id := taskEntryID(spec.TaskID, spec.Origin, spec.TraceID, spec.WatchID, spec.VerificationHash, spec.VerificationAttempt)
	if existing, err := s.internalTaskEntryStoreRow(ctx, id); err != nil {
		return nil, false, err
	} else if existing != nil {
		return taskEntryStoreRow(existing, admin), false, nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	input := map[string]any{
		"id": id, "task_id": spec.TaskID, "origin": spec.Origin, "body": spec.Body,
		"detail_json": nullableJSONString(detailJSON), "status": strings.TrimSpace(spec.Status),
		"trace_id": strings.TrimSpace(spec.TraceID), "watch_id": strings.TrimSpace(spec.WatchID),
		"account_id": stringMapValue(task, "account_id"), "owner_id": stringMapValue(task, "owner_id"),
		"created_at": now, "updated_at": now,
	}
	insert := s.storeQuery("task_entries", taskEntryStoreFields).Insert(input)
	guard := []gql.Predicate{gql.Eq("account_id", input["account_id"]), gql.Eq("owner_id", input["owner_id"]),
		gql.In("status", []string{"open", "verifying"})}
	touch := s.storeQuery("tasks", "id").Where(gql.Eq("id", spec.TaskID))
	timestamps := map[string]any{"last_entry_at": now, "updated_at": now}
	if tx, _ := ctx.Value(internalStoreTxKey{}).(*sql.Tx); tx != nil {
		// The caller owns this transaction and publishes its revision after
		// commit. Check the guarded touch before inserting the entry.
		updated, err := s.internalStoreRows(ctx, touch.Where(guard...).Update(timestamps))
		if err != nil {
			return nil, false, err
		}
		if len(updated) != 1 {
			return nil, false, errTaskNotFoundOrClosed
		}
		if _, err := s.internalStoreRows(ctx, insert); err != nil {
			return nil, false, err
		}
		if err := h.pruneTaskEntries(ctx, spec.TaskID); err != nil {
			return nil, false, err
		}
		return taskEntryStoreRow(input, admin), true, nil
	}
	rows, err := s.internalStoreRows(ctx, gql.ChangeSet(insert, touch.Require(guard...).Update(timestamps)))
	if err != nil {
		// Deterministic server-written entry IDs make cross-replica duplicate
		// attempts benign. Re-read before surfacing the insert race.
		if existing, readErr := s.internalTaskEntryStoreRow(ctx, id); readErr == nil && existing != nil {
			return taskEntryStoreRow(existing, admin), false, nil
		}
		if errors.Is(err, core.ErrMatchCount) {
			return nil, false, errTaskNotFoundOrClosed
		}
		return nil, false, err
	}
	if err := h.pruneTaskEntries(ctx, spec.TaskID); err != nil {
		return nil, false, err
	}
	if err := s.bumpArtifactRevision(ctx, "tasks"); err != nil {
		return nil, false, err
	}
	s.markTaskChanged("task entry append")
	if len(rows) != 0 {
		return taskEntryStoreRow(rows[0], admin), true, nil
	}
	return taskEntryStoreRow(input, admin), true, nil
}

func (h taskControlPlane) pruneTaskEntries(ctx context.Context, taskID string) error {
	rows, err := h.service.internalStoreAllRows(ctx, h.service.storeQuery("task_entries", taskEntryStoreFields).
		Where(gql.Eq("task_id", taskID)))
	if err != nil || len(rows) == 0 {
		return err
	}
	cfg := h.service.conf().Core.EffectiveTasksConfig()
	sort.SliceStable(rows, func(i, j int) bool {
		return stringMapValue(rows[i], "created_at") > stringMapValue(rows[j], "created_at")
	})
	cutoff := time.Time{}
	if cfg.EntryRetentionHours > 0 {
		cutoff = time.Now().UTC().Add(-time.Duration(cfg.EntryRetentionHours) * time.Hour)
	}
	for index, row := range rows {
		remove := cfg.MaxEntriesPerTask > 0 && index >= cfg.MaxEntriesPerTask
		if !cutoff.IsZero() {
			if createdAt, ok := parseWatchTime(stringMapValue(row, "created_at")); ok && createdAt.Before(cutoff) {
				remove = true
			}
		}
		if !remove {
			continue
		}
		if _, err := h.service.internalStoreRows(ctx, h.service.storeQuery("task_entries", "id").
			Where(gql.Eq("id", stringMapValue(row, "id"))).
			Delete()); err != nil {
			return err
		}
	}
	return nil
}

func (h taskControlPlane) enforceTaskLimit(ctx context.Context, ownerID, id string) error {
	if h.service == nil || h.service.conf() == nil {
		return nil
	}
	max := h.service.conf().Core.EffectiveTasksConfig().MaxPerOwner
	if max <= 0 {
		return nil
	}
	// This deliberately mirrors the watch cap's read-then-write behavior. A
	// shared store can briefly exceed the cap under a cross-replica race.
	rows, err := h.service.internalStoreAllRows(ctx, h.service.storeQuery("tasks", "id status").
		Where(gql.Eq("owner_id", ownerID), gql.In("status", []string{"open", "verifying"})))
	if err != nil {
		return err
	}
	count := 0
	for _, row := range rows {
		if stringMapValue(row, "id") != id {
			count++
		}
	}
	if count >= max {
		return fmt.Errorf("gj_task max_per_owner exceeded")
	}
	return nil
}

func (s *graphjinService) internalTaskStoreRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("tasks", taskStoreFields).Where(gql.Eq("id", id)))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (s *graphjinService) internalTaskEntryStoreRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("task_entries", taskEntryStoreFields).Where(gql.Eq("id", id)))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func taskStoreRow(row map[string]any, rawIDs bool) map[string]any {
	accountID := stringMapValue(row, "account_id")
	ownerID := stringMapValue(row, "owner_id")
	out := map[string]any{
		"id": stringMapValue(row, "id"), "goal": stringMapValue(row, "goal"),
		"status": taskStatus(stringMapValue(row, "status")), "outcome": stringMapValue(row, "outcome"),
		"snapshot_json": parseJSONValue(jsonMapString(row, "snapshot_json")),
		"verify_json":   parseJSONValue(jsonMapString(row, "verify_json")), "verify_status": stringMapValue(row, "verify_status"),
		"verify_after": stringMapValue(row, "verify_after"), "verify_attempts": int64MapValue(row, "verify_attempts"),
		"owner_role": trustedWatchOwnerRole(stringMapValue(row, "owner_role"), rawIDs), "last_entry_at": stringMapValue(row, "last_entry_at"),
		"created_at": stringMapValue(row, "created_at"), "updated_at": stringMapValue(row, "updated_at"),
		"closed_at":   stringMapValue(row, "closed_at"),
		"account_ref": safeArtifactIdentity(accountID, false), "owner_ref": safeArtifactIdentity(ownerID, false),
	}
	if rawIDs {
		out["account_id"] = accountID
		out["owner_id"] = ownerID
	}
	return out
}

func taskEntryStoreRow(row map[string]any, rawIDs bool) map[string]any {
	accountID := stringMapValue(row, "account_id")
	ownerID := stringMapValue(row, "owner_id")
	out := map[string]any{
		"id": stringMapValue(row, "id"), "task_id": stringMapValue(row, "task_id"),
		"origin": stringMapValue(row, "origin"), "body": stringMapValue(row, "body"),
		"detail_json": parseJSONValue(jsonMapString(row, "detail_json")), "status": stringMapValue(row, "status"),
		"trace_id": stringMapValue(row, "trace_id"), "watch_id": stringMapValue(row, "watch_id"),
		"created_at": stringMapValue(row, "created_at"), "updated_at": stringMapValue(row, "updated_at"),
		"account_ref": safeArtifactIdentity(accountID, false), "owner_ref": safeArtifactIdentity(ownerID, false),
	}
	if rawIDs {
		out["account_id"] = accountID
		out["owner_id"] = ownerID
	}
	return out
}

func normalizeTaskJSON(value string, maxBytes int, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if maxBytes > 0 && len(value) > maxBytes {
		return "", fmt.Errorf("gj_task %s exceeds tasks.snapshot_max_bytes (%d)", field, maxBytes)
	}
	var decoded any
	if err := json.Unmarshal([]byte(value), &decoded); err != nil {
		return "", fmt.Errorf("gj_task %s is invalid JSON", field)
	}
	normalized, err := json.Marshal(decoded)
	if err != nil {
		return "", fmt.Errorf("gj_task %s is invalid JSON", field)
	}
	if maxBytes > 0 && len(normalized) > maxBytes {
		return "", fmt.Errorf("gj_task %s exceeds tasks.snapshot_max_bytes (%d)", field, maxBytes)
	}
	return string(normalized), nil
}

func normalizeTaskStatus(status string) (string, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		return "open", nil
	}
	if status != "open" && status != "verifying" && status != "closed" {
		return "", fmt.Errorf("gj_task status must be open, verifying, or closed")
	}
	return status, nil
}

func taskStatusActive(status string) bool {
	status = taskStatus(status)
	return status == "open" || status == "verifying"
}

func taskStatus(status string) string {
	status, err := normalizeTaskStatus(status)
	if err != nil {
		return "open"
	}
	return status
}

func taskID(ownerID, goal string) string {
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	sum := sha256.Sum256([]byte(ownerID + ":task:" + goal + ":" + stamp + ":" + taskRandomHex()))
	return "task:" + hex.EncodeToString(sum[:16])
}

func taskEntryID(taskID, origin, traceID, watchID, verificationHash string, verificationAttempt int64) string {
	var key string
	switch origin {
	case "agent_run", "review":
		if strings.TrimSpace(traceID) != "" {
			key = taskID + ":" + origin + ":" + strings.TrimSpace(traceID)
		}
	case "watch_created":
		if strings.TrimSpace(watchID) != "" {
			key = taskID + ":watch_created:" + strings.TrimSpace(watchID)
		}
	case "verification":
		if strings.TrimSpace(verificationHash) != "" && verificationAttempt > 0 {
			key = fmt.Sprintf("%s:verification:%s:%d", taskID, strings.TrimSpace(verificationHash), verificationAttempt)
		}
	}
	if key == "" {
		key = taskID + ":caller:" + time.Now().UTC().Format(time.RFC3339Nano) + ":" + taskRandomHex()
	}
	sum := sha256.Sum256([]byte(key))
	return "te:" + hex.EncodeToString(sum[:16])
}

func taskRandomHex() string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err == nil {
		return hex.EncodeToString(nonce[:])
	}
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func trimTaskEntryProjectionRows(rows []map[string]any, cfg core.TasksConfig) []map[string]any {
	if len(rows) == 0 {
		return rows
	}
	cutoff := time.Time{}
	if cfg.EntryRetentionHours > 0 {
		cutoff = time.Now().UTC().Add(-time.Duration(cfg.EntryRetentionHours) * time.Hour)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return stringMapValue(rows[i], "created_at") > stringMapValue(rows[j], "created_at")
	})
	perTask := make(map[string]int)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !cutoff.IsZero() {
			if createdAt, ok := parseWatchTime(stringMapValue(row, "created_at")); ok && createdAt.Before(cutoff) {
				continue
			}
		}
		taskID := stringMapValue(row, "task_id")
		if cfg.MaxEntriesPerTask > 0 && perTask[taskID] >= cfg.MaxEntriesPerTask {
			continue
		}
		perTask[taskID]++
		out = append(out, row)
	}
	return out
}

func (s *graphjinService) tasksEnabled() bool {
	if s == nil {
		return false
	}
	return configTasksEnabled(s.conf())
}

func configTasksEnabled(conf *Config) bool {
	return conf != nil && conf.Core.Artifacts.Enabled && conf.Core.Tasks.Enabled
}

func (s *graphjinService) taskDB() (*sql.DB, string, string, string, bool) {
	if !s.tasksEnabled() {
		return nil, "", "", "", false
	}
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return nil, "", "", "", false
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	return db, dbType, artifactTableName(dbType, schema, "tasks"), artifactTableName(dbType, schema, "task_entries"), true
}

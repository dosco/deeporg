package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const artifactsRootTable = "gj_artifacts"

const artifactStoreFields = `id name kind path source visibility read_only account_id owner_id content content_json metadata_json content_hash status target_ref tier catalog_revision task_id approved_by approved_at revision created_at updated_at`

const revisionStoreFields = `domain revision updated_at`

type artifactControlPlane struct {
	service *graphjinService
}

func newArtifactControlPlane(s *graphjinService) artifactControlPlane {
	return artifactControlPlane{service: s}
}

func (h artifactControlPlane) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || h.service.conf() == nil || !h.service.conf().Core.Artifacts.Enabled {
		return nil
	}
	return []core.ManagedTable{managedTable(artifactsRootTable, artifactColumns())}
}

func (h artifactControlPlane) ManagedMutationTables() []string {
	if h.service == nil || h.service.conf() == nil || !h.service.conf().Core.Artifacts.Enabled {
		return nil
	}
	return []string{artifactsRootTable}
}

// Audience-specific publications are read from the store. Other artifact
// queries can still use the existing NanoDB projection.
func (h artifactControlPlane) NanoDBQueryFilter(ctx context.Context, _ string, _ []string) (func(core.NanoRow) bool, bool) {
	s := h.service
	ctx = restorePublicationScope(ctx)
	visible, err := s.visibleArtifactPublications(ctx)
	if err != nil || len(visible) != 0 {
		return nil, false
	}
	if _, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership); s.workspaceDirectory == nil || !scoped {
		return nil, true
	}
	// Shares that predate the approval workflow still appear in the
	// projection. Verify their revisions before serving a possibly stale row.
	loadLegacy := sync.OnceValue(func() map[string]int64 {
		return s.legacyPublicationRevisions(ctx)
	})
	return func(row core.NanoRow) bool {
		if !isPublishableArtifact(stringMapValue(row, "kind")) || stringMapValue(row, "visibility") != "account" {
			return true
		}
		revision, ok := loadLegacy()[stringMapValue(row, "id")]
		return ok && revision == int64MapValue(row, "revision")
	}, true
}

func artifactColumns() []core.ManagedColumn {
	return []core.ManagedColumn{
		cpCol("id", "text", true),
		cpCol("name", "text", false),
		cpCol("kind", "text", false),
		cpCol("path", "text", false),
		cpCol("source", "text", false),
		cpCol("visibility", "text", false),
		cpCol("read_only", "boolean", false),
		cpCol("account_id", "text", false),
		cpCol("owner_id", "text", false),
		cpCol("content", "text", false),
		cpCol("content_json", "json", false),
		cpCol("metadata_json", "json", false),
		// description is metadata_json.description, surfaced as a column so a
		// GUI reads and writes a skill's one-line description directly.
		cpCol("description", "text", false),
		// icon is metadata_json.icon, an agent profile's console icon.
		cpCol("icon", "text", false),
		cpCol("goals", "text", false),
		cpCol("skill_ids", "json", false),
		cpCol("knowledge", "text", false),
		cpCol("starters", "json", false),
		cpCol("checks", "json", false),
		cpCol("bot_scope", "text", false),
		cpCol("runs_as", "text", false),
		cpCol("content_hash", "text", false),
		cpCol("status", "text", false),
		cpCol("target_ref", "text", false),
		cpCol("tier", "text", false),
		cpCol("catalog_revision", "text", false),
		cpCol("task_id", "text", false),
		cpCol("approved_by", "text", false),
		cpCol("approved_at", "text", false),
		cpCol("revision", "integer", false),
		cpCol("account_ref", "text", false),
		cpCol("owner_ref", "text", false),
		cpCol("author_ref", "text", false),
		cpCol("approved_ref", "text", false),
		cpCol("created_at", "text", false),
		cpCol("updated_at", "text", false),
	}
}

func (h artifactControlPlane) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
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

func (h artifactControlPlane) queryRows(ctx context.Context, root core.ManagedQueryRoot) ([]map[string]any, error) {
	if root.Table != artifactsRootTable {
		return nil, fmt.Errorf("unsupported GraphJin artifact root: %s", root.Table)
	}
	rows, err := h.artifactRows(ctx)
	if err != nil {
		return nil, err
	}
	return applyManagedQuery(rows, root), nil
}

func (h artifactControlPlane) ExecuteManagedMutation(ctx context.Context, req core.ManagedMutationRequest) (json.RawMessage, error) {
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

func (h artifactControlPlane) mutateRow(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	if root.Table != artifactsRootTable {
		return nil, fmt.Errorf("unsupported GraphJin artifact mutation root: %s", root.Table)
	}
	switch root.Operation {
	case "insert", "upsert", "update":
		return h.upsertArtifact(ctx, root)
	case "delete":
		return h.deleteArtifact(ctx, root)
	default:
		return nil, fmt.Errorf("gj_artifacts supports insert, update, upsert, and delete mutations")
	}
}

func (h artifactControlPlane) artifactRows(ctx context.Context) ([]map[string]any, error) {
	return h.dbArtifactRows(ctx)
}

func ownsArtifactRow(row map[string]any, userID, accountID string) bool {
	if stringMapValue(row, "kind") == artifactKindFeedback {
		return matchesThreadOwner(row, userID, accountID)
	}
	return stringMapValue(row, "owner_id") == userID
}

func (h artifactControlPlane) dbArtifactRows(ctx context.Context) ([]map[string]any, error) {
	s := h.service
	if _, _, _, ok := s.artifactDB(); !ok {
		return nil, nil
	}
	ctx = restorePublicationScope(ctx)
	userID, hasUser := artifactUserID(ctx)
	if !hasUser {
		return nil, nil
	}
	admin := s.identityRoleIsAdmin(ctx)
	where := `where: { owner_id: { eq: $owner_id } }`
	vars := map[string]any{"owner_id": userID}
	if s.workspaceDirectory != nil {
		where = `where: { account_id: { eq: $work_account } }`
		vars = map[string]any{"work_account": workAccountID(ctx)}
		if !admin {
			where = `where: { account_id: { eq: $work_account }, or: [{ owner_id: { eq: $owner_id } }, { visibility: { eq: "account" } }] }`
			vars["owner_id"] = userID
		}
	} else if admin {
		where = ""
		vars = nil
	} else if accountID := workAccountID(ctx); accountID != "" {
		where = `where: { or: [{ owner_id: { eq: $owner_id } }, { and: [{ visibility: { eq: "account" } }, { account_id: { eq: $account_id } }] }, { and: [{ visibility: { eq: "account" } }, { account_id: { eq: "" } }] }] }`
		vars["account_id"] = accountID
	} else {
		where = `where: { or: [{ owner_id: { eq: $owner_id } }, { and: [{ visibility: { eq: "account" } }, { account_id: { eq: "" } }] }] }`
	}
	rows, err := s.internalStoreAllRows(ctx, "artifacts", where, artifactStoreFields, vars)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, row := range rows {
		visibility := stringMapValue(row, "visibility")
		if visibility != "user" && visibility != "account" {
			continue
		}
		accountID := stringMapValue(row, "account_id")
		callerAccount := workAccountID(ctx)
		visible := admin || ownsArtifactRow(row, userID, callerAccount) || (visibility == "account" && (accountID == "" || accountID == callerAccount))
		if s.workspaceDirectory != nil {
			visible = accountID == callerAccount && (admin || visibility == "account" || matchesThreadOwner(row, userID, callerAccount))
			if isPublishableArtifact(stringMapValue(row, "kind")) {
				visible = accountID == callerAccount && (visibility == "account" || matchesThreadOwner(row, userID, callerAccount))
			}
		}
		if !visible {
			continue
		}
		out = append(out, artifactProjectionRow(row, admin))
	}
	return s.appendArtifactPublications(ctx, out)
}

func (h artifactControlPlane) allArtifactRowsForProjection(ctx context.Context) ([]map[string]any, error) {
	return h.dbArtifactRowsForProjection(ctx)
}

func (h artifactControlPlane) dbArtifactRowsForProjection(ctx context.Context) ([]map[string]any, error) {
	s := h.service
	if _, _, _, ok := s.artifactDB(); !ok {
		return nil, nil
	}
	rows, err := s.internalStoreAllRows(ctx, "artifacts", "", artifactStoreFields, nil)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, artifactProjectionRow(row, true))
	}
	return out, nil
}

func (h artifactControlPlane) upsertArtifact(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	s := h.service
	if _, _, _, ok := s.artifactDB(); !ok {
		return nil, fmt.Errorf("artifact store database is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		s.recordRuntimeEvent(ctx, runtimeEvent{
			Phase:      "access",
			Status:     runtimeStatusFailed,
			Severity:   "warn",
			Summary:    "Artifact write denied because user identity is missing.",
			NextAction: "Add user_id to the verified identity context before writing gj_artifacts.",
			ErrorCode:  "artifact_user_missing",
			Details:    map[string]any{"root": artifactsRootTable},
		})
		return nil, fmt.Errorf("gj_artifacts write requires user identity")
	}
	requestedKind := normalizeArtifactKind(stringInput(root.Input, "kind", "artifact"))
	requestedID := strings.TrimSpace(stringWhere(root.Where, "id"))
	if requestedID == "" {
		requestedID = strings.TrimSpace(stringInput(root.Input, "id", ""))
	}
	var requestedExisting map[string]any
	var err error
	if requestedID != "" {
		requestedExisting, err = s.internalArtifactStoreRow(ctx, requestedID)
		if err != nil {
			return nil, err
		}
	}
	if requestedKind == artifactKindAnnotation || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindAnnotation {
		return h.upsertAnnotation(ctx, root, requestedExisting)
	}
	if requestedKind == artifactKindMemory || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindMemory {
		return h.upsertMemory(ctx, root, requestedExisting)
	}
	if requestedKind == artifactKindAgentProfile || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindAgentProfile {
		return h.upsertAgentProfile(ctx, root, requestedExisting)
	}
	if requestedKind == artifactKindSkill || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindSkill {
		return h.upsertSkill(ctx, root, requestedExisting)
	}
	if requestedKind == artifactKindFeedback || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindFeedback {
		return h.upsertFeedback(ctx, root)
	}
	visibility := stringInput(root.Input, "visibility", "user")
	if visibility == "global" {
		s.recordRuntimeEvent(ctx, runtimeEvent{
			Phase:      "access",
			Status:     runtimeStatusFailed,
			Severity:   "warn",
			Summary:    "Global artifact write denied.",
			NextAction: "Edit config-folder artifacts through configuration review; db-backed gj_artifacts are user-scoped.",
			ErrorCode:  "artifact_global_write_denied",
			Details:    map[string]any{"root": artifactsRootTable},
		})
		return nil, fmt.Errorf("global gj_artifacts are read-only")
	}
	if visibility != "user" && visibility != "account" {
		visibility = "user"
	}
	name := stringInput(root.Input, "name", "")
	if name == "" {
		return nil, fmt.Errorf("gj_artifacts mutation requires name")
	}
	now := formatWorkflowTime(time.Now().UTC())
	admin := s.identityRoleIsAdmin(ctx)
	kind := normalizeArtifactKind(stringInput(root.Input, "kind", "artifact"))
	if err := s.checkArtifactKindWritable(kind); err != nil {
		s.recordRuntimeEvent(ctx, runtimeEvent{
			Phase:      "access",
			Status:     runtimeStatusFailed,
			Severity:   "warn",
			Summary:    "Artifact write denied because the artifact kind is locked.",
			NextAction: "Remove the kind from core.artifacts.locked or choose a writable artifact kind.",
			ErrorCode:  "artifact_kind_locked",
			Details:    map[string]any{"root": artifactsRootTable, "kind": kind},
		})
		return nil, err
	}
	id := artifactID(ownerID, kind, name)
	if admin {
		id = stringInput(root.Input, "id", id)
	}
	content := stringInput(root.Input, "content", "")
	contentJSON := jsonStringInput(root.Input, "content_json")
	metadataJSON := jsonStringInput(root.Input, "metadata_json")
	contentHash := artifactContentHash(content, contentJSON)
	status := "approved"
	accountID := workAccountID(ctx)
	existing, err := s.internalArtifactStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing != nil && (!s.workspaceRowAllowed(ctx, existing) || (!admin && stringMapValue(existing, "owner_id") != ownerID)) {
		return nil, fmt.Errorf("gj_artifacts write denied")
	}
	if existing == nil {
		if err := h.enforceArtifactOwnerLimit(ctx, ownerID, kind); err != nil {
			return nil, err
		}
	}
	revision := int64(1)
	createdAt := now
	if existing != nil {
		revision = int64MapValue(existing, "revision") + 1
		createdAt = stringMapValue(existing, "created_at")
		if createdAt == "" {
			createdAt = now
		}
	}
	input := map[string]any{
		"id": id, "name": name, "kind": kind, "path": "", "source": "database", "visibility": "user", "read_only": false,
		"account_id": accountID, "owner_id": ownerID, "content": content, "content_json": nullableJSONString(contentJSON),
		"metadata_json": nullableJSONString(metadataJSON), "content_hash": contentHash, "status": status,
		"revision": revision, "created_at": createdAt, "updated_at": now,
	}
	var rows []map[string]any
	if existing == nil {
		rows, err = s.internalStoreMutationRows(ctx, "artifacts", `insert: $input`, artifactStoreFields, map[string]any{"input": input})
	} else {
		update := cloneMap(input)
		delete(update, "id")
		delete(update, "created_at")
		rows, err = s.internalStoreMutationRows(ctx, "artifacts", `where: { id: { eq: $id } }, update: $input`, artifactStoreFields, map[string]any{"id": id, "input": update})
	}
	if err != nil {
		return nil, err
	}
	if err := s.bumpArtifactRevision(ctx, "artifacts"); err != nil {
		return nil, err
	}
	s.markArtifactChanged("artifact mutation")
	if len(rows) != 0 {
		return artifactProjectionRow(rows[0], admin), nil
	}
	return artifactProjectionRow(input, admin), nil
}

func (h artifactControlPlane) deleteArtifact(ctx context.Context, root core.ManagedMutationRoot) (map[string]any, error) {
	s := h.service
	if _, _, _, ok := s.artifactDB(); !ok {
		return nil, fmt.Errorf("artifact store database is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("gj_artifacts delete requires user identity")
	}
	id := stringInput(root.Input, "id", "")
	if id == "" {
		id = stringWhere(root.Where, "id")
	}
	if id == "" {
		return nil, fmt.Errorf("gj_artifacts delete requires id")
	}
	admin := s.identityRoleIsAdmin(ctx)
	existing, err := s.internalArtifactStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	accountID := workAccountID(ctx)
	if existing == nil || !s.workspaceRowAllowed(ctx, existing) || (!admin && !ownsArtifactRow(existing, ownerID, accountID)) {
		return map[string]any{"id": id, "deleted": true}, nil
	}
	existingKind := stringMapValue(existing, "kind")
	if existingKind == artifactKindAgentProfile || s.workspaceDirectory != nil && existingKind == artifactKindSkill {
		if s.workspaceDirectory != nil && !matchesThreadOwner(existing, ownerID, accountID) {
			return map[string]any{"id": id, "deleted": true}, nil
		}
		if err := s.checkArtifactKindWritable(existingKind); err != nil {
			return nil, err
		}
		if err := s.deletePublishedArtifact(ctx, existing); err != nil {
			return nil, err
		}
		if err := s.bumpArtifactRevision(ctx, "artifacts"); err != nil {
			return nil, err
		}
		s.markArtifactChanged(existingKind + " delete")
		return map[string]any{"id": id, "deleted": true}, nil
	}
	kind := normalizeArtifactKind(stringInput(root.Input, "kind", stringWhere(root.Where, "kind")))
	if kind == "artifact" {
		kind = normalizeArtifactKind(stringMapValue(existing, "kind"))
	}
	if err := s.checkArtifactKindWritable(kind); err != nil {
		s.recordRuntimeEvent(ctx, runtimeEvent{
			Phase:      "access",
			Status:     runtimeStatusFailed,
			Severity:   "warn",
			Summary:    "Artifact delete denied because the artifact kind is locked.",
			NextAction: "Remove the kind from core.artifacts.locked before deleting artifacts of this kind.",
			ErrorCode:  "artifact_kind_locked",
			Details:    map[string]any{"root": artifactsRootTable, "kind": kind},
		})
		return nil, err
	}
	if _, err := s.internalStoreMutationRows(ctx, "artifacts", `where: { id: { eq: $id } }, delete: true`, `id`, map[string]any{"id": id}); err != nil {
		return nil, err
	}
	if err := s.bumpArtifactRevision(ctx, "artifacts"); err != nil {
		return nil, err
	}
	s.markArtifactChanged("artifact delete")
	return map[string]any{"id": id, "deleted": true}, nil
}

func (s *graphjinService) internalArtifactStoreRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, "artifacts", `where: { id: { eq: $id } }`, artifactStoreFields, map[string]any{"id": id})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// EnsureArtifactStore creates the artifact (and watch) store tables for the
// configured artifact source. Demo tooling calls this after seeding and before
// generating its schema-DDL cache, so the cached schema, which core loads in
// place of live discovery in demo mode — includes the store tables that
// gj_artifacts/gj_watch role rules and internal-store queries compile against.
func EnsureArtifactStore(conf *Config, dbs map[string]*sql.DB) error {
	if conf == nil || !conf.Core.Artifacts.Enabled {
		return nil
	}
	// The managed store is created by graphjinService after application
	// databases are initialized. Demo bootstrap only owns application sources;
	// it must not mistake the private store for a missing application database.
	if conf.managedArtifactStore {
		return nil
	}
	s := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: conf, dbs: dbs})
	return s.initArtifactsBeforeCore()
}

func (s *graphjinService) initArtifactsBeforeCore() error {
	if s == nil || s.conf() == nil || !s.conf().Core.Artifacts.Enabled {
		return nil
	}
	return s.ensureStoreTables()
}

// ensureStoreTables creates and migrates every control-plane store table.
// The server runs it each time it starts.
func (s *graphjinService) ensureStoreTables() error {
	if s == nil || s.conf() == nil || !s.conf().Core.Artifacts.Enabled {
		return nil
	}
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return fmt.Errorf("artifact store database is not configured")
	}
	// Another copy may be starting on the same store at this moment.
	unlock, err := lockStoreTables(context.Background(), db, dbType)
	if err != nil {
		return err
	}
	defer unlock()
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	if err := ensureStoreSchema(context.Background(), db, dbType, schema); err != nil {
		return fmt.Errorf("create artifact store schema: %w", err)
	}
	for _, stmt := range artifactDDL(dbType, schema) {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+artifactTableName(dbType, schema, profileDefaultsTable)+
		" (id VARCHAR(64) PRIMARY KEY, profile_id VARCHAR(191) NOT NULL)"); err != nil {
		return fmt.Errorf("create bot defaults: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+artifactTableName(dbType, schema, botMemoryTable)+
		" (account_id VARCHAR(191) NOT NULL, owner_id VARCHAR(191) NOT NULL, bot_id VARCHAR(128) NOT NULL, id VARCHAR(64) NOT NULL, content TEXT NOT NULL, updated_at VARCHAR(40) NOT NULL, PRIMARY KEY (account_id,owner_id,bot_id,id))"); err != nil {
		return fmt.Errorf("create bot memory: %w", err)
	}
	// A choice and its regression cases change in the same atomic row.
	// Personal rules must never appear in the shared artifact projection.
	metrics := artifactTableName(dbType, schema, "personal_metrics")
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+metrics+
		" (id VARCHAR(64) PRIMARY KEY, version VARCHAR(64) NOT NULL, document TEXT NOT NULL)"); err != nil {
		return fmt.Errorf("create personal metrics: %w", err)
	}
	for _, stmt := range metricContributionDDL(dbType, schema) {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return fmt.Errorf("create metric contributions: %w", err)
		}
	}
	// Receipts deliberately survive thread deletion. They hold only hashes and
	// timestamps so a repeated delivery cannot replay a forgotten checkpoint.
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+artifactTableName(dbType, schema, "workflow_receipts")+
		" (id VARCHAR(64) PRIMARY KEY, fingerprint VARCHAR(64) NOT NULL, state VARCHAR(16) NOT NULL, started_at VARCHAR(40) NOT NULL, finished_at VARCHAR(40), result_hash VARCHAR(64))"); err != nil {
		return fmt.Errorf("create workflow receipts: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+artifactTableName(dbType, schema, "review_rules")+
		" (id VARCHAR(64) PRIMARY KEY, team_scope VARCHAR(64) NOT NULL, version VARCHAR(64) NOT NULL, document TEXT NOT NULL)"); err != nil {
		return fmt.Errorf("create review rules: %w", err)
	}
	for _, stmt := range workMetricDDL(dbType, schema) {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return fmt.Errorf("create work metric links: %w", err)
		}
	}
	for _, stmt := range humanReviewDDL(dbType, schema) {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return fmt.Errorf("create human reviews: %w", err)
		}
	}
	for _, stmt := range metricPublicationDDL(dbType, schema) {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return fmt.Errorf("create team metric publications: %w", err)
		}
	}
	if s.watchesEnabled() {
		for _, stmt := range watchDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
		if err := s.migrateWatchSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema); err != nil {
			return err
		}
	}
	if s.tasksEnabled() {
		for _, stmt := range taskDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
		if err := s.migrateTaskSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema); err != nil {
			return err
		}
	}
	if s.threadsEnabled() {
		for _, stmt := range threadDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
		if err := migrateThreadSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema); err != nil {
			return err
		}
	}
	if s.approvalsEnabled() {
		for _, stmt := range approvalDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
		if err := migrateApprovalSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema); err != nil {
			return err
		}
	}
	if s.notificationsEnabled() {
		for _, stmt := range notificationDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
	}
	if s.budgetsEnabled() {
		for _, stmt := range usageDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
	}
	if s.keyedStoreInUse() {
		for _, stmt := range authStoreDDL(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema) {
			if _, err := db.ExecContext(context.Background(), stmt); err != nil {
				return err
			}
		}
		if err := migrateAuthStoreSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema); err != nil {
			return err
		}
	}
	return s.migrateArtifactSchema(context.Background(), db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema)
}

func (s *graphjinService) artifactDB() (*sql.DB, string, string, bool) {
	if s == nil || s.conf() == nil || !s.conf().Core.Artifacts.Enabled {
		return nil, "", "", false
	}
	cfg := s.conf().Core.EffectiveArtifactsConfig()
	source := cfg.Source
	if s.conf().managedArtifactStore && s.managedArtifactDB() != "" {
		source = s.managedArtifactDB()
	}
	db := s.dbs()[source]
	if db == nil {
		return nil, "", "", false
	}
	coreConf := &s.conf().Core
	if s.runtimeCore() != nil {
		coreConf = s.runtimeCore()
	}
	dbConf := coreConf.Resolved.Databases[source]
	dbType := strings.ToLower(dbConf.Type)
	if dbType == "" {
		dbType = "postgres"
	}
	return db, dbType, artifactTableName(dbType, cfg.Schema, "artifacts"), true
}

func artifactDDL(dbType, schema string) []string {
	table := artifactTableName(dbType, schema, "artifacts")
	revisions := artifactTableName(dbType, schema, "revisions")
	switch dbType {
	case "postgres", "":
		return []string{
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
id TEXT PRIMARY KEY,
name TEXT NOT NULL,
kind TEXT NOT NULL,
path TEXT NOT NULL DEFAULT '',
source TEXT NOT NULL DEFAULT 'database',
visibility TEXT NOT NULL DEFAULT 'user',
read_only BOOLEAN NOT NULL DEFAULT FALSE,
account_id TEXT NOT NULL DEFAULT '',
owner_id TEXT NOT NULL DEFAULT '',
content TEXT NOT NULL DEFAULT '',
content_json JSONB,
metadata_json JSONB,
content_hash TEXT NOT NULL DEFAULT '',
status TEXT NOT NULL DEFAULT 'approved',
target_ref TEXT NOT NULL DEFAULT '',
tier TEXT NOT NULL DEFAULT '',
catalog_revision TEXT NOT NULL DEFAULT '',
task_id TEXT NOT NULL DEFAULT '',
approved_by TEXT NOT NULL DEFAULT '',
approved_at TEXT NOT NULL DEFAULT '',
revision BIGINT NOT NULL DEFAULT 1,
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`, table),
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
domain TEXT PRIMARY KEY,
revision BIGINT NOT NULL DEFAULT 0,
updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`, revisions),
		}
	case "mysql", "mariadb":
		return []string{
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
id VARCHAR(191) PRIMARY KEY,
name VARCHAR(255) NOT NULL,
kind VARCHAR(64) NOT NULL,
path VARCHAR(1024) NOT NULL DEFAULT '',
source VARCHAR(64) NOT NULL DEFAULT 'database',
visibility VARCHAR(32) NOT NULL DEFAULT 'user',
read_only BOOLEAN NOT NULL DEFAULT FALSE,
account_id VARCHAR(191) NOT NULL DEFAULT '',
owner_id VARCHAR(191) NOT NULL DEFAULT '',
content LONGTEXT NOT NULL,
content_json LONGTEXT,
metadata_json LONGTEXT,
content_hash VARCHAR(128) NOT NULL DEFAULT '',
status VARCHAR(32) NOT NULL DEFAULT 'approved',
target_ref VARCHAR(1024) NOT NULL DEFAULT '',
tier VARCHAR(32) NOT NULL DEFAULT '',
catalog_revision VARCHAR(191) NOT NULL DEFAULT '',
task_id VARCHAR(191) NOT NULL DEFAULT '',
approved_by VARCHAR(191) NOT NULL DEFAULT '',
approved_at VARCHAR(64) NOT NULL DEFAULT '',
revision BIGINT NOT NULL DEFAULT 1,
created_at VARCHAR(64) NOT NULL DEFAULT '',
updated_at VARCHAR(64) NOT NULL DEFAULT '',
KEY idx_graphjin_artifacts_annotation_target (kind, target_ref(191), tier),
KEY idx_graphjin_artifacts_annotation_owner (owner_id, kind, tier)
) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci`, table),
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
domain VARCHAR(64) PRIMARY KEY,
revision BIGINT NOT NULL DEFAULT 0,
updated_at VARCHAR(64) NOT NULL DEFAULT ''
) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci`, revisions),
		}
	default:
		return []string{
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
id TEXT PRIMARY KEY,
name TEXT NOT NULL,
kind TEXT NOT NULL,
path TEXT NOT NULL DEFAULT '',
source TEXT NOT NULL DEFAULT 'database',
visibility TEXT NOT NULL DEFAULT 'user',
read_only BOOLEAN NOT NULL DEFAULT 0,
account_id TEXT NOT NULL DEFAULT '',
owner_id TEXT NOT NULL DEFAULT '',
content TEXT NOT NULL DEFAULT '',
content_json TEXT,
metadata_json TEXT,
content_hash TEXT NOT NULL DEFAULT '',
status TEXT NOT NULL DEFAULT 'approved',
target_ref TEXT NOT NULL DEFAULT '',
tier TEXT NOT NULL DEFAULT '',
catalog_revision TEXT NOT NULL DEFAULT '',
task_id TEXT NOT NULL DEFAULT '',
approved_by TEXT NOT NULL DEFAULT '',
approved_at TEXT NOT NULL DEFAULT '',
revision INTEGER NOT NULL DEFAULT 1,
created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
)`, table),
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
domain TEXT PRIMARY KEY,
revision INTEGER NOT NULL DEFAULT 0,
updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
)`, revisions),
		}
	}
}

func artifactMigrationDDL(dbType, schema string) []string {
	if dbType != "postgres" && dbType != "" {
		return nil
	}
	table := artifactTableName(dbType, schema, "artifacts")
	return []string{
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS content_hash TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'approved'`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS target_ref TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS tier TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS catalog_revision TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS task_id TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS approved_by TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS approved_at TEXT NOT NULL DEFAULT ''`, table),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s ON %s (kind, target_ref, tier)`, quotePGIdent("idx_graphjin_artifacts_annotation_target"), table),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s ON %s (owner_id, kind, tier)`, quotePGIdent("idx_graphjin_artifacts_annotation_owner"), table),
	}
}

func (s *graphjinService) migrateArtifactSchema(ctx context.Context, db *sql.DB, dbType, schema string) error {
	for _, stmt := range artifactMigrationDDL(dbType, schema) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if dbType == "postgres" || dbType == "" {
		return nil
	}
	table := artifactTableName(dbType, schema, "artifacts")
	columns := []struct{ name, definition string }{
		{"content_hash", "TEXT NOT NULL DEFAULT ''"},
		{"status", "TEXT NOT NULL DEFAULT 'approved'"},
		{"target_ref", "TEXT NOT NULL DEFAULT ''"},
		{"tier", "TEXT NOT NULL DEFAULT ''"},
		{"catalog_revision", "TEXT NOT NULL DEFAULT ''"},
		{"task_id", "TEXT NOT NULL DEFAULT ''"},
		{"approved_by", "TEXT NOT NULL DEFAULT ''"},
		{"approved_at", "TEXT NOT NULL DEFAULT ''"},
	}
	if dbType == "mysql" || dbType == "mariadb" {
		columns = []struct{ name, definition string }{
			{"content_hash", "VARCHAR(128) NOT NULL DEFAULT ''"},
			{"status", "VARCHAR(32) NOT NULL DEFAULT 'approved'"},
			{"target_ref", "VARCHAR(1024) NOT NULL DEFAULT ''"},
			{"tier", "VARCHAR(32) NOT NULL DEFAULT ''"},
			{"catalog_revision", "VARCHAR(191) NOT NULL DEFAULT ''"},
			{"task_id", "VARCHAR(191) NOT NULL DEFAULT ''"},
			{"approved_by", "VARCHAR(191) NOT NULL DEFAULT ''"},
			{"approved_at", "VARCHAR(64) NOT NULL DEFAULT ''"},
		}
	}
	for _, column := range columns {
		if err := ensureSQLColumn(ctx, db, dbType, table, column.name, column.definition); err != nil {
			return err
		}
	}
	return ensureArtifactAnnotationIndexes(ctx, db, dbType, table)
}

func ensureArtifactAnnotationIndexes(ctx context.Context, db *sql.DB, dbType, table string) error {
	indexes := []struct {
		name    string
		columns string
	}{
		{"idx_graphjin_artifacts_annotation_target", "kind, target_ref, tier"},
		{"idx_graphjin_artifacts_annotation_owner", "owner_id, kind, tier"},
	}
	for _, index := range indexes {
		if dbType == "mysql" || dbType == "mariadb" {
			rows, err := db.QueryContext(ctx, fmt.Sprintf("SHOW INDEX FROM %s WHERE Key_name = '%s'", table, index.name))
			if err == nil {
				exists := rows.Next()
				_ = rows.Close()
				if exists {
					continue
				}
			}
			columns := index.columns
			if strings.Contains(columns, "target_ref") {
				columns = "kind, target_ref(191), tier"
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", quoteStoreIdent(dbType, index.name), table, columns)); err != nil {
				return err
			}
			continue
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", quoteStoreIdent(dbType, index.name), table, index.columns)); err != nil {
			return err
		}
	}
	return nil
}

func ensureSQLColumn(ctx context.Context, db *sql.DB, dbType, table, column, definition string) error {
	if dbType == "sqlite" {
		exists, err := sqliteColumnExists(ctx, db, table, column)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
	} else {
		q := fmt.Sprintf("SELECT %s FROM %s WHERE 1 = 0", quoteStoreIdent(dbType, column), table)
		rows, err := db.QueryContext(ctx, q)
		if err == nil {
			rows.Close() // nolint:errcheck
			return nil
		}
	}
	_, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, quoteStoreIdent(dbType, column), definition))
	return err
}

func sqliteColumnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func artifactTableName(dbType, schema, table string) string {
	if dbType == "postgres" || dbType == "" {
		return quotePGIdent(schema) + "." + quotePGIdent(table)
	}
	return quoteStoreIdent(dbType, schema+"_"+table)
}

func quotePGIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func quoteSQLIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func quoteStoreIdent(dbType, s string) string {
	switch dbType {
	case "mysql", "mariadb":
		return "`" + strings.ReplaceAll(s, "`", "``") + "`"
	default:
		return quoteSQLIdent(s)
	}
}

func (s *graphjinService) checkArtifactKindWritable(kind string) error {
	if strings.TrimSpace(kind) == "" {
		return nil
	}
	kind = normalizeArtifactKind(kind)
	if s == nil || s.conf() == nil {
		return nil
	}
	cfg := s.conf().Core.EffectiveArtifactsConfig()
	for _, locked := range cfg.Locked {
		if normalizeArtifactKind(locked) == kind {
			return artifactPolicyError{
				Code:        "artifact_kind_locked",
				Kind:        kind,
				PolicyFinal: true,
			}
		}
	}
	return nil
}

func (h artifactControlPlane) enforceArtifactOwnerLimit(ctx context.Context, ownerID, kind string) error {
	if h.service == nil || h.service.conf() == nil {
		return nil
	}
	kind = normalizeArtifactKind(kind)
	switch kind {
	case artifactKindSavedQuery, artifactKindFragment, artifactKindWorkflow:
	default:
		return nil
	}
	max := h.service.conf().Core.EffectiveArtifactsConfig().MaxPerOwner
	if max <= 0 {
		return nil
	}
	kinds := []any{artifactKindSavedQuery, artifactKindFragment, artifactKindWorkflow}
	rows, err := h.service.internalStoreAllRows(
		ctx,
		"artifacts",
		`where: { kind: { in: $kinds }, owner_id: { eq: $owner_id } }`,
		`id`,
		map[string]any{"kinds": kinds, "owner_id": ownerID},
	)
	if err != nil {
		return err
	}
	if len(rows) >= max {
		return artifactPolicyError{
			Code:        "artifact_owner_cap_reached",
			Kind:        kind,
			Limit:       max,
			PolicyFinal: true,
		}
	}
	return nil
}

type artifactPolicyError struct {
	Code        string
	Kind        string
	Limit       int
	PolicyFinal bool
}

func (e artifactPolicyError) Error() string {
	if e.Code == "" {
		e.Code = "artifact_policy_error"
	}
	if e.Code == "artifact_owner_cap_reached" {
		if e.Limit > 0 {
			return fmt.Sprintf("%s: owner catalog artifact cap reached (%d)", e.Code, e.Limit)
		}
		return e.Code
	}
	if e.Kind == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: artifact kind %q is locked by policy", e.Code, e.Kind)
}

func artifactContentHash(content, contentJSON string) string {
	if strings.TrimSpace(content) != "" || strings.TrimSpace(contentJSON) == "" {
		return hashString(content)
	}
	return hashString(contentJSON)
}

func artifactStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		return "approved"
	}
	return status
}

// bumpArtifactRevision moves a domain's revision on by one.
//
// Several replicas bump the same domain at the same moment, so the increment
// is one statement that the database applies atomically. Direct SQL for the
// same reason as claimTaskVerification: the internal GraphQL mutation API
// cannot add to a column or report the affected-row count. Reading the
// revision and writing it back let two replicas both insert a domain's first
// row, and the second failed on the primary key; it also let a slow replica
// write an older number over a newer one.
func (s *graphjinService) bumpArtifactRevision(ctx context.Context, domain string) error {
	if s == nil {
		return nil
	}
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return nil
	}
	domain = strings.TrimSpace(domain)
	if domain == "" {
		domain = "artifacts"
	}
	revisions := artifactTableName(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema, "revisions")
	domainCol := quoteStoreIdent(dbType, "domain")
	revisionCol := quoteStoreIdent(dbType, "revision")
	updatedAtCol := quoteStoreIdent(dbType, "updated_at")
	now := time.Now().UTC()
	var updatedAt any = now.Format(time.RFC3339)
	if dbType == "postgres" || dbType == "" {
		updatedAt = now
	}
	increment := func() (bool, error) {
		res, err := s.internalStoreExec(ctx, db, dbType,
			fmt.Sprintf("UPDATE %s SET %s = %s + 1, %s = %s WHERE %s = %s",
				revisions, revisionCol, revisionCol,
				updatedAtCol, taskVerifySQLPlaceholder(dbType, 1),
				domainCol, taskVerifySQLPlaceholder(dbType, 2)),
			updatedAt, domain)
		if err != nil {
			return false, err
		}
		affected, err := res.RowsAffected()
		return affected > 0, err
	}
	if done, err := increment(); err != nil || done {
		return err
	}
	// The domain has no row yet. If another replica inserts it first, this
	// insert fails on the primary key and the increment applies after all.
	_, insertErr := s.internalStoreExec(ctx, db, dbType,
		fmt.Sprintf("INSERT INTO %s (%s, %s, %s) VALUES (%s, 1, %s)",
			revisions, domainCol, revisionCol, updatedAtCol,
			taskVerifySQLPlaceholder(dbType, 1), taskVerifySQLPlaceholder(dbType, 2)),
		domain, updatedAt)
	if insertErr == nil {
		return nil
	}
	if done, err := increment(); err == nil && done {
		return nil
	}
	return insertErr
}

func identityVarString(ctx context.Context, name string) (string, bool) {
	vars, ok := ctx.Value(core.IdentityVarsKey).(map[string]interface{})
	if !ok {
		return "", false
	}
	v, ok := vars[name]
	if !ok || v == nil {
		return "", false
	}
	s := fmt.Sprint(v)
	return s, s != ""
}

func (s *graphjinService) identityRoleIsAdmin(ctx context.Context) bool {
	if s == nil || s.conf() == nil {
		return false
	}
	var roles []string
	if role, ok := ctx.Value(core.UserRoleKey).(string); ok && role != "" {
		roles = append(roles, role)
	}
	switch rs := ctx.Value(core.IdentityRolesKey).(type) {
	case []string:
		roles = append(roles, rs...)
	case string:
		roles = append(roles, rs)
	}
	for _, role := range roles {
		if s.configuredAdminRole(role) {
			return true
		}
	}
	return false
}

func safeArtifactIdentity(value string, admin bool) string {
	if value == "" || admin {
		return value
	}
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func artifactID(ownerID, kind, name string) string {
	sum := sha256.Sum256([]byte(ownerID + ":" + normalizeArtifactKind(kind) + ":" + name))
	return "artifact:" + hex.EncodeToString(sum[:16])
}

func stringInput(input map[string]interface{}, key, def string) string {
	if input == nil {
		return def
	}
	if v, ok := input[key]; ok && v != nil {
		s := fmt.Sprint(v)
		if s != "" {
			return s
		}
	}
	return def
}

func jsonStringInput(input map[string]interface{}, key string) string {
	if input == nil {
		return ""
	}
	v, ok := input[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.RawMessage:
		return string(t)
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func stringWhere(where map[string]interface{}, key string) string {
	if where == nil {
		return ""
	}
	v, ok := where[key]
	if !ok || v == nil {
		return ""
	}
	// GraphQL where clauses arrive as operator maps ({ id: { eq: "..." } });
	// only equality can identify a single row here.
	if m, ok := v.(map[string]interface{}); ok {
		if ev, ok := m["eq"]; ok && ev != nil {
			return fmt.Sprint(ev)
		}
		return ""
	}
	return fmt.Sprint(v)
}

func artifactProjectionRow(row map[string]any, rawIDs bool) map[string]any {
	accountID := stringMapValue(row, "account_id")
	ownerID := stringMapValue(row, "owner_id")
	approvedBy := stringMapValue(row, "approved_by")
	profile := readProfileMetadata(row)
	return map[string]any{
		"id":                stringMapValue(row, "id"),
		"name":              stringMapValue(row, "name"),
		"kind":              stringMapValue(row, "kind"),
		"path":              stringMapValue(row, "path"),
		"source":            stringMapValue(row, "source"),
		"visibility":        stringMapValue(row, "visibility"),
		"read_only":         boolMapValue(row, "read_only"),
		"account_id":        safeArtifactIdentity(accountID, rawIDs),
		"owner_id":          safeArtifactIdentity(ownerID, rawIDs),
		"content":           stringMapValue(row, "content"),
		"content_truncated": false,
		"content_json":      row["content_json"],
		"metadata_json":     row["metadata_json"],
		"description":       skillDescription(row),
		"icon":              profile.Icon,
		"goals":             profile.Goals,
		"skill_ids":         profile.SkillIDs,
		"knowledge":         profile.Knowledge,
		"starters":          profile.Starters,
		"checks":            profile.Checks,
		"runs_as":           profile.RunsAs,
		"content_hash":      stringMapValue(row, "content_hash"),
		"status":            artifactStatus(stringMapValue(row, "status")),
		"target_ref":        stringMapValue(row, "target_ref"),
		"tier":              stringMapValue(row, "tier"),
		"catalog_revision":  stringMapValue(row, "catalog_revision"),
		"task_id":           stringMapValue(row, "task_id"),
		"approved_by":       safeArtifactIdentity(approvedBy, rawIDs),
		"approved_at":       stringMapValue(row, "approved_at"),
		"revision":          int64MapValue(row, "revision"),
		"account_ref":       safeArtifactIdentity(accountID, false),
		"owner_ref":         safeArtifactIdentity(ownerID, false),
		"author_ref":        safeArtifactIdentity(ownerID, false),
		"approved_ref":      safeArtifactIdentity(approvedBy, false),
		"created_at":        stringMapValue(row, "created_at"),
		"updated_at":        stringMapValue(row, "updated_at"),
	}
}

func stringMapValue(row map[string]any, key string) string {
	if row == nil {
		return ""
	}
	v := row[key]
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	default:
		return fmt.Sprint(t)
	}
}

func boolMapValue(row map[string]any, key string) bool {
	if row == nil {
		return false
	}
	switch t := row[key].(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true") || t == "1"
	case float64:
		return t != 0
	case int:
		return t != 0
	case int64:
		return t != 0
	default:
		return false
	}
}

func int64MapValue(row map[string]any, key string) int64 {
	if row == nil {
		return 0
	}
	switch t := row[key].(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case json.Number:
		v, _ := t.Int64()
		return v
	case string:
		var n int64
		_, _ = fmt.Sscan(t, &n)
		return n
	default:
		return 0
	}
}

func jsonMapString(row map[string]any, key string) string {
	if row == nil || row[key] == nil {
		return ""
	}
	switch v := row[key].(type) {
	case string:
		return v
	case json.RawMessage:
		return string(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

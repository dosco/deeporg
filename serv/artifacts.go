package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const artifactsRootTable = "gj_artifacts"

const artifactStoreFields = `id label_scope name kind path source visibility read_only account_id owner_id content content_json metadata_json content_hash status target_ref tier catalog_revision task_id approved_by approved_at revision created_at updated_at`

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

// Directory-backed accounts require a current label and publication check.
// The shared NanoDB projection has no private label key.
func (h artifactControlPlane) NanoDBQueryFilter(_ context.Context, _ string, _ []string) (func(core.NanoRow) bool, bool) {
	return nil, h.service.workspaceDirectory == nil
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
		cpCol("extension_ids", "json", false),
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
	if kind := stringWhere(root.Where, "kind"); (kind == "" || kind == artifactKindAgentProfile) && h.service.profilesEnabled() {
		rows, err = h.service.projectBotCapabilities(ctx, rows)
		if err != nil {
			return nil, err
		}
	}
	// Agent tools must not bypass the bot-specific recall path by listing
	// primary memories directly (including during a read-only bot test).
	if _, scoped := ctx.Value(botMemoryKey{}).(string); scoped {
		rows = slices.DeleteFunc(rows, func(row map[string]any) bool { return stringMapValue(row, "kind") == artifactKindMemory })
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
	return h.scopedArtifactRows(ctx, "")
}
func (h artifactControlPlane) scopedArtifactRows(ctx context.Context, kind string) ([]map[string]any, error) {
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
	ctx = s.restoreLabelResolver(ctx)
	query := s.storeQuery("artifacts", artifactStoreFields).Where(artifactLabelRows(ctx))
	if kind != "" {
		query = query.Where(gql.Eq("kind", kind))
	}
	owner := gql.Eq("owner_id", userID)
	shared := gql.Eq("visibility", "account")
	if s.workspaceDirectory != nil {
		query = query.Where(gql.Eq("account_id", workAccountID(ctx)))
		if !admin {
			query = query.Where(gql.Or(owner, shared))
		}
	} else if !admin {
		account := gql.Eq("account_id", "")
		if id := workAccountID(ctx); id != "" {
			account = gql.Or(account, gql.Eq("account_id", id))
		}
		query = query.Where(gql.Or(owner, gql.And(shared, account)))
	}
	rows, err := s.internalStoreAllRows(ctx, query)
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
		visible := (admin && stringMapValue(row, "kind") != artifactKindAgentProfile) || ownsArtifactRow(row, userID, callerAccount) || (visibility == "account" && (accountID == "" || accountID == callerAccount))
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
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("artifacts", artifactStoreFields).Where(gql.Eq("label_scope", "")))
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
	if root.Operation == "update" && requestedID != "" && requestedExisting == nil {
		return nil, fmt.Errorf("artifact unavailable")
	}
	if requestedKind == artifactKindAnnotation || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindAnnotation {
		return h.upsertAnnotation(ctx, root, requestedExisting)
	}
	if requestedKind == artifactKindMemory || normalizeArtifactKind(stringMapValue(requestedExisting, "kind")) == artifactKindMemory {
		if _, scoped := ctx.Value(botMemoryKey{}).(string); scoped {
			return nil, errMemoryNotFound
		}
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
	id := scopedArtifactID(ctx, ownerID, kind, name)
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
	label, scopeErr := activeLabel(ctx)
	if scopeErr != nil {
		return nil, scopeErr
	}
	input := map[string]any{
		"label_scope": label.key,
		"id":          id, "name": name, "kind": kind, "path": "", "source": "database", "visibility": "user", "read_only": false,
		"account_id": accountID, "owner_id": ownerID, "content": content, "content_json": nullableJSONString(contentJSON),
		"metadata_json": nullableJSONString(metadataJSON), "content_hash": contentHash, "status": status,
		"revision": revision, "created_at": createdAt, "updated_at": now,
	}
	rows, err := s.writeVersionedArtifact(ctx, func(txCtx context.Context, _ *sql.Tx) ([]map[string]any, error) {
		if existing == nil {
			return s.internalStoreRows(txCtx, s.storeQuery("artifacts", artifactStoreFields).Insert(input))
		}
		update := cloneMap(input)
		delete(update, "id")
		delete(update, "created_at")
		return s.updateArtifactAtRevision(txCtx, existing, update)
	})
	if err != nil {
		return nil, err
	}
	s.markArtifactChanged("artifact mutation")
	if len(rows) != 0 {
		return artifactProjectionRow(rows[0], admin), nil
	}
	return artifactProjectionRow(input, admin), nil
}

// Commit the catalog's invalidation revision with the artifact. Wake local
// readers only after the store transaction succeeds.
func (s *graphjinService) writeVersionedArtifact(ctx context.Context, write func(context.Context, *sql.Tx) ([]map[string]any, error)) ([]map[string]any, error) {
	var rows []map[string]any
	owner, _ := artifactUserID(ctx)
	err := s.writeWithWorkRevision(ctx, "artifacts", workAccountID(ctx), owner, nil, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		rows, err = write(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *graphjinService) writeWithWorkRevision(ctx context.Context, domain, account, owner string, opts *sql.TxOptions, write func(context.Context, *sql.Tx) error) error {
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return fmt.Errorf("artifact store database is not configured")
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	_, err := storeWithBusyRetry(ctx, kind, func() (struct{}, error) {
		err := storeTransactionWithOptions(ctx, db, kind, opts, func(ctx context.Context, tx *sql.Tx) error {
			if err := write(withStoreTx(ctx, tx), tx); err != nil {
				return err
			}
			now := storeRevisionTime(kind)
			if _, err := storeStatement(kind, schema, revisionInitialize).Exec(ctx, tx, now, domain); err != nil {
				return err
			}
			updated, err := storeStatement(kind, schema, revisionIncrement).Exec(ctx, tx, now, domain)
			if err != nil {
				return err
			}
			count, err := updated.RowsAffected()
			if err != nil {
				return err
			}
			if count != 1 {
				return core.ErrRevisionConflict
			}
			return nil
		})
		return struct{}{}, err
	})
	if err == nil {
		s.publishWorkRevision(context.WithoutCancel(ctx), domain, account, owner)
	}
	return err
}

func (s *graphjinService) artifactAtRevision(row map[string]any, fields string) gql.Query {
	return s.storeQuery("artifacts", fields).Where(gql.Eq("id", row["id"])).
		Require(gql.Eq("account_id", row["account_id"]), gql.Eq("owner_id", row["owner_id"]),
			gql.Eq("created_at", row["created_at"]), gql.Eq("revision", row["revision"]))
}

func (s *graphjinService) updateArtifactAtRevision(ctx context.Context, base, update map[string]any) ([]map[string]any, error) {
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		if err := s.mutateArtifactRevisionTx(ctx, tx, base, update); err != nil {
			return nil, err
		}
		row, err := s.rawArtifactRow(ctx, stringMapValue(base, "id"))
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, core.ErrRevisionConflict
		}
		return []map[string]any{row}, nil
	}
	rows, err := s.internalStoreRows(ctx, s.artifactAtRevision(base, artifactStoreFields).Update(update))
	if errors.Is(err, core.ErrMatchCount) {
		return nil, core.ErrRevisionConflict
	}
	return rows, err
}

// Store row mode compares the same snapshot inside the caller's transaction.
// The public Core require operation needs to own its transaction.
func (s *graphjinService) mutateArtifactRevisionTx(ctx context.Context, tx *sql.Tx, base, update map[string]any) error {
	cols := storecols.Artifacts
	query := gql.Rows(cols).Where(
		gql.Match(cols.ID, "eq", gql.Param("v1")),
		gql.Match(cols.AccountID, "eq", gql.Param("v2")),
		gql.Match(cols.OwnerID, "eq", gql.Param("v3")),
		gql.Match(cols.CreatedAt, "eq", gql.Param("v4")),
		gql.Match(cols.Revision, "eq", gql.Param("v5")),
	)
	args := []any{base["id"], base["account_id"], base["owner_id"], base["created_at"], base["revision"]}
	write := query.Delete()
	if update != nil {
		fields := make([]gql.Argument, 0, len(update))
		for _, field := range sortedKeys(update) {
			args = append(args, update[field])
			fields = append(fields, gql.Set(field, gql.Param(fmt.Sprintf("v%d", len(args)))))
		}
		write = query.Update(fields...)
	}
	doc, err := write.Build()
	if err != nil {
		return err
	}
	_, kind, _, _ := s.artifactDB()
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	return storeStatement(kind, schema, doc).ExecRevision(ctx, tx, args...)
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
	if _, scoped := ctx.Value(botMemoryKey{}).(string); scoped && existingKind == artifactKindMemory {
		return nil, errMemoryNotFound
	}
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
	if _, err := s.writeVersionedArtifact(ctx, func(txCtx context.Context, tx *sql.Tx) ([]map[string]any, error) {
		return nil, s.mutateArtifactRevisionTx(txCtx, tx, existing, nil)
	}); err != nil {
		return nil, err
	}
	s.markArtifactChanged("artifact delete")
	return map[string]any{"id": id, "deleted": true}, nil
}

func (s *graphjinService) internalArtifactStoreRow(ctx context.Context, id string) (map[string]any, error) {
	row, err := s.rawArtifactRow(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	if !artifactLabelMatches(ctx, stringMapValue(row, "label_scope")) {
		return nil, nil
	}
	return row, nil
}

// Only authorized publication reads can bypass the original author's label.
func (s *graphjinService) rawArtifactRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("artifacts", artifactStoreFields).Where(gql.Eq("id", id)))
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
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	ctx := context.Background()
	groups := []string{"artifacts", "documents"}
	if s.watchesEnabled() {
		groups = append(groups, "watches")
	}
	if s.tasksEnabled() {
		groups = append(groups, "tasks")
	}
	if s.approvalsEnabled() || s.threadsEnabled() {
		groups = append(groups, "approvals")
	}
	if s.notificationsEnabled() {
		groups = append(groups, "notifications")
	}
	if s.budgetsEnabled() {
		groups = append(groups, "usage")
	}
	if s.keyedStoreInUse() || s.threadsEnabled() && s.liveService().dispatch != nil {
		groups = append(groups, "auth")
	}
	if s.threadsEnabled() {
		groups = append(groups, "threads")
	}
	return migrateStore(ctx, db, dbType, schema, groups...)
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

func artifactTableName(dbType, schema, table string) string {
	if dbType == "postgres" || dbType == "" {
		return quotePGIdent(schema) + "." + quotePGIdent(table)
	}
	if base, ok := strings.CutPrefix(table, "_gj_revision_"); ok {
		return quoteStoreIdent(dbType, "_gj_revision_"+schema+"_"+base)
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
	rows, err := h.service.internalStoreAllRows(ctx, h.service.storeQuery("artifacts", "id").
		Where(gql.In("kind", kinds), gql.Eq("owner_id", ownerID)))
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
// is one statement that the database applies atomically. Reading the
// revision and writing it back let two replicas both insert a domain's first
// row, and the second failed on the primary key; it also let a slow replica
// write an older number over a newer one.
func (s *graphjinService) bumpArtifactRevision(ctx context.Context, domain string) error {
	if s == nil {
		return nil
	}
	domain = strings.TrimSpace(domain)
	if domain == "" {
		domain = "artifacts"
	}
	owner, _ := artifactUserID(ctx)
	return s.bumpWorkRevision(ctx, domain, workAccountID(ctx), owner)
}

// Background workers use the stored owner. Their execution context may be a
// scheduler or an administrator instead of the person watching this work.
func (s *graphjinService) bumpWorkRevision(ctx context.Context, domain, account, owner string) error {
	if err := s.incrementRevision(ctx, domain); err != nil {
		return err
	}
	s.publishWorkRevision(ctx, domain, account, owner)
	return nil
}

func (s *graphjinService) publishWorkRevision(ctx context.Context, domain, account, owner string) {
	s.liveService().revisionChanged(ctx, domain)
	if owner != "" {
		switch domain {
		case "tasks", "watches", "artifacts":
			s.consoleChanged(ctx, domain, account, owner)
		case "watch_events":
			s.consoleChanged(ctx, "watches", account, owner)
		}
	}
}

func storeRevisionTime(dbType string) any {
	now := time.Now().UTC()
	if dbType == "postgres" || dbType == "" {
		return now
	}
	return now.Format(time.RFC3339)
}

func (s *graphjinService) incrementRevision(ctx context.Context, domain string) error {
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return nil
	}
	updatedAt := storeRevisionTime(dbType)
	increment := func() (bool, error) {
		res, err := s.internalStoreExec(ctx, db, dbType,
			revisionIncrement,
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
	_, insertErr := s.internalStoreRows(ctx, s.storeQuery("revisions", "domain").
		Insert(map[string]any{"domain": domain, "revision": 1, "updated_at": updatedAt}))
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
		"extension_ids":     profile.ExtensionIDs,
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

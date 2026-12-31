package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const (
	dependencyIndexTable   = "query_dependencies"
	dependencyWatchKind    = "metric_watch"
	dependencyPreviewLimit = 100
	dependencyIndexFields  = "id kind work_id account_id owner_id owner_role definition scope_revision catalog_revision plan_json last_probe_at last_probe_crossed"
)

var dependencyIndexCols = storecols.QueryDependencies

var (
	dependencyIndexInsert = mustStoreRows(gql.Rows(dependencyIndexCols).Insert(
		gql.Set(dependencyIndexCols.ID, gql.Param("v1")), gql.Set(dependencyIndexCols.Kind, gql.Param("v2")),
		gql.Set(dependencyIndexCols.WorkID, gql.Param("v3")), gql.Set(dependencyIndexCols.AccountID, gql.Param("v4")),
		gql.Set(dependencyIndexCols.OwnerID, gql.Param("v5")), gql.Set(dependencyIndexCols.OwnerRole, gql.Param("v6")),
		gql.Set(dependencyIndexCols.Definition, gql.Param("v7")), gql.Set(dependencyIndexCols.ScopeRevision, gql.Param("v8")),
		gql.Set(dependencyIndexCols.CatalogRevision, gql.Param("v9")), gql.Set(dependencyIndexCols.PlanJSON, gql.Param("v10")),
	).IgnoreConflict(dependencyIndexCols.ID))
	dependencyIndexUpdate = mustStoreRows(gql.Rows(dependencyIndexCols).
				Where(gql.Match(dependencyIndexCols.ID, "eq", gql.Param("v1"))).
				Update(gql.Set(dependencyIndexCols.OwnerRole, gql.Param("v2")),
			gql.Set(dependencyIndexCols.Definition, gql.Param("v3")), gql.Set(dependencyIndexCols.ScopeRevision, gql.Param("v4")),
			gql.Set(dependencyIndexCols.CatalogRevision, gql.Param("v5")), gql.Set(dependencyIndexCols.PlanJSON, gql.Param("v6")),
			gql.Set(dependencyIndexCols.LastProbeAt, gql.Param("v7")), gql.Set(dependencyIndexCols.LastProbeCrossed, gql.Param("v8"))))
	dependencyIndexProbe = mustStoreRows(gql.Rows(dependencyIndexCols).
				Where(gql.Match(dependencyIndexCols.ID, "eq", gql.Param("v1")),
			gql.Match(dependencyIndexCols.Definition, "eq", gql.Param("v2")),
			gql.Match(dependencyIndexCols.ScopeRevision, "eq", gql.Param("v3")),
			gql.Match(dependencyIndexCols.CatalogRevision, "eq", gql.Param("v4"))).
		Update(gql.Set(dependencyIndexCols.LastProbeAt, gql.Param("v5")), gql.Set(dependencyIndexCols.LastProbeCrossed, gql.Param("v6"))))
)

type dependencyWork struct {
	kind, id, owner, account, role, definition string
}

func (work dependencyWork) key() string {
	return documentHash(work.kind, work.id, work.owner, work.account)
}

func (s *graphjinService) dependencyScopeRevision(ctx context.Context, work dependencyWork) (string, bool) {
	if s.workspaceDirectory == nil {
		return "", true
	}
	grant, err := s.workspaceDirectory.grant(ctx, work.owner, work.account)
	if err != nil {
		return "", false
	}
	header, _, _, err := s.workspaceDirectory.memberRoleLabel(ctx, grant.member)
	return header.version, err == nil && header.version != ""
}

func (s *graphjinService) saveDependencyPlan(ctx context.Context, work dependencyWork, scope, catalog string, plan core.QueryDependencyPlan) error {
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return fmt.Errorf("dependency index requires the installation store")
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	insert := storeStatement(kind, schema, dependencyIndexInsert)
	update := storeStatement(kind, schema, dependencyIndexUpdate)
	return storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
		if _, err := insert.Exec(ctx, tx, work.key(), work.kind, work.id, work.account, work.owner, work.role,
			work.definition, scope, catalog, string(encoded)); err != nil {
			return err
		}
		_, err := update.Exec(ctx, tx, work.key(), work.role, work.definition, scope, catalog, string(encoded), "", false)
		return err
	})
}

func (s *graphjinService) removeDependencyPlan(ctx context.Context, work dependencyWork) {
	_, err := s.internalStoreRows(ctx, s.storeQuery(dependencyIndexTable, "id").
		Where(gql.And(gql.Eq("id", work.key()), gql.Eq("owner_id", work.owner), gql.Eq("account_id", work.account))).Delete())
	if err != nil && s.log != nil {
		s.log.Warn("Could not remove obsolete query dependency metadata")
	}
}

func (s *graphjinService) dependencyIndexRow(ctx context.Context, work dependencyWork) (map[string]any, error) {
	rows, err := s.internalStoreRows(core.WithoutDataCache(ctx), s.storeQuery(dependencyIndexTable, dependencyIndexFields).
		Where(gql.And(gql.Eq("id", work.key()), gql.Eq("owner_id", work.owner), gql.Eq("account_id", work.account))).Limit(1))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func currentDependencyPlan(row map[string]any, work dependencyWork, scope, catalog string) (core.QueryDependencyPlan, bool) {
	var plan core.QueryDependencyPlan
	if catalog == "" || stringMapValue(row, "definition") != work.definition ||
		stringMapValue(row, "owner_role") != work.role ||
		stringMapValue(row, "scope_revision") != scope || stringMapValue(row, "catalog_revision") != catalog {
		return plan, false
	}
	err := json.Unmarshal([]byte(stringMapValue(row, "plan_json")), &plan)
	return plan, err == nil
}

func savedQueryDependencyWork(row map[string]any, role string) dependencyWork {
	return dependencyWork{
		kind: artifactKindSavedQuery, id: stringMapValue(row, "id"),
		owner: stringMapValue(row, "owner_id"), account: stringMapValue(row, "account_id"), role: role,
		definition: documentHash(strconv.FormatInt(int64MapValue(row, "revision"), 10), stringMapValue(row, "content_hash")),
	}
}

func metricWatchDependencyWork(row map[string]any) dependencyWork {
	return dependencyWork{
		kind: dependencyWatchKind, id: stringMapValue(row, "id"),
		owner: stringMapValue(row, "owner_id"), account: stringMapValue(row, "account_id"), role: stringMapValue(row, "owner_role"),
		definition: documentHash(metricWatchEditRevision(row), stringMapValue(row, "query"),
			jsonMapString(row, "variables_json"), jsonMapString(row, "metric_json"),
			stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz")),
	}
}

func (s *graphjinService) collectSavedQueryDependencies(ctx context.Context, gj *core.GraphJin, row map[string]any, role string, details *core.SavedQueryDetails, vars json.RawMessage, rc *core.RequestConfig) {
	if s.liveService().dependencyPilot == nil || isAgentCaller(ctx) || rc != nil && rc.Tx != nil {
		return
	}
	if header, err := core.Operation(details.Query); err != nil || header.Type != core.OpQuery {
		return
	}
	owner, ok := artifactUserID(ctx)
	id := stringMapValue(row, "id")
	if !ok || id == "" || s.gj() != gj {
		return
	}
	ctx, cancel := context.WithTimeout(core.WithoutDataCache(ctx), 3*time.Second)
	defer cancel()
	// The normal artifact lookup projects identifiers for display. Resolve
	// the actual owner before persisting private metadata.
	stored, err := s.internalArtifactStoreRow(ctx, id)
	if err != nil || stored == nil || !artifactKindMatches(stored["kind"], artifactKindSavedQuery) ||
		int64MapValue(stored, "revision") != int64MapValue(row, "revision") ||
		stringMapValue(stored, "content_hash") != stringMapValue(row, "content_hash") {
		return
	}
	work := savedQueryDependencyWork(stored, role)
	if work.owner != owner || work.account != workAccountID(ctx) {
		return
	}
	scope, ok := s.dependencyScopeRevision(ctx, work)
	if !ok {
		return
	}
	if s.workspaceDirectory != nil {
		policy, scoped := ctx.Value(workspacePolicyKey{}).(workspacePolicyScope)
		if !scoped || policy.membership != work.owner || policy.version != scope {
			return
		}
	}
	catalog := s.dependencyCatalogRevision((&mcpServer{service: s}).currentConfigCatalogRevision(ctx))
	record, err := s.dependencyIndexRow(ctx, work)
	if err != nil {
		return
	}
	imported := strings.TrimSpace(rowContent(stored)) != strings.TrimSpace(details.Query)
	if _, current := currentDependencyPlan(record, work, scope, catalog); current && !imported {
		return
	}
	planConfig := &core.RequestConfig{}
	if rc != nil {
		*planConfig = *rc
	}
	planConfig.SetNamespace(details.Namespace)
	if len(details.Variables) != 0 {
		vars, _ = json.Marshal(details.Variables)
	}
	plan, err := gj.PlanQueryDependencies(ctx, details.Query, vars, planConfig)
	if err != nil {
		plan = core.QueryDependencyPlan{Incomplete: true}
	}
	// A saved query can run with other bindings or import separately
	// edited fragments. Keep the resolved sources as partial coverage.
	plan.Incomplete = plan.Incomplete || len(vars) != 0 || imported
	if core.SourceAccessStillCurrent(ctx) && s.gj() == gj {
		_ = s.saveDependencyPlan(ctx, work, scope, catalog, plan)
	}
}

func (s *graphjinService) dependencyCatalogRevision(catalog string) string {
	if catalog == "" {
		return ""
	}
	return documentHash(catalog, s.conf().storeVersion)
}

type configDependencyImpact struct {
	Indexed   int  `json:"indexed"`
	Affected  int  `json:"affected"`
	Unknown   int  `json:"unknown"`
	Truncated bool `json:"truncated,omitempty"`
}

func (s *graphjinService) configDependencyImpact(ctx context.Context, catalog string, result ConfigUpdateResult) (configDependencyImpact, error) {
	var summary configDependencyImpact
	ctx = core.WithoutDataCache(ctx)
	if s.workspaceDirectory != nil {
		if _, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership); !scoped {
			return summary, nil
		}
	}
	catalog = s.dependencyCatalogRevision(catalog)
	rows, err := s.internalStoreRows(ctx, s.storeQuery(dependencyIndexTable, dependencyIndexFields).
		Where(gql.Eq("account_id", workAccountID(ctx))).OrderBy(gql.Asc("id")).Limit(dependencyPreviewLimit+1))
	if err != nil {
		return summary, err
	}
	summary.Truncated = len(rows) > dependencyPreviewLimit
	for _, row := range rows[:min(len(rows), dependencyPreviewLimit)] {
		if err := ctx.Err(); err != nil {
			return configDependencyImpact{}, err
		}
		kind, id := stringMapValue(row, "kind"), stringMapValue(row, "work_id")
		owner, account := stringMapValue(row, "owner_id"), stringMapValue(row, "account_id")
		ownerScope := gql.And(gql.Eq("id", id), gql.Eq("owner_id", owner), gql.Eq("account_id", account))
		var work dependencyWork
		switch kind {
		case artifactKindSavedQuery:
			items, err := s.internalStoreRows(ctx, s.storeQuery("artifacts", "id kind owner_id account_id revision content_hash").
				Where(ownerScope).Limit(1))
			if err != nil {
				return summary, err
			}
			if len(items) == 0 || !artifactKindMatches(items[0]["kind"], artifactKindSavedQuery) {
				continue
			}
			work = savedQueryDependencyWork(items[0], stringMapValue(row, "owner_role"))
		case dependencyWatchKind:
			if pilot := s.liveService().dependencyPilot; pilot == nil || pilot.watchID != id {
				continue
			}
			items, err := s.internalStoreRows(ctx, s.storeQuery("watches", watchStoreFields).Where(ownerScope).Limit(1))
			if err != nil {
				return summary, err
			}
			if len(items) == 0 || !watchRowRunnable(items[0]) {
				continue
			}
			work = metricWatchDependencyWork(items[0])
		default:
			continue
		}
		if !s.backgroundWorkspaceMember(ctx, owner, account, work.role) {
			continue
		}
		summary.Indexed++
		scope, ok := s.dependencyScopeRevision(ctx, work)
		plan, current := currentDependencyPlan(row, work, scope, catalog)
		if !ok || !current {
			summary.Unknown++
			continue
		}
		affected := false
		for _, table := range plan.Tables {
			for _, source := range result.ChangedSources {
				affected = affected || strings.EqualFold(table.Source, source)
			}
		}
		switch {
		case affected:
			summary.Affected++
		case plan.Incomplete || result.ReloadStrategy == "full":
			summary.Unknown++
		}
	}
	return summary, nil
}

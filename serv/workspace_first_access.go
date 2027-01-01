package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const routeWorkspaceFirstGrant = routeWorkspacePolicy + "/first-grant"
const routeCheckRead = "/api/v1/access/check-read"

func (s *graphjinService) firstGrantPatch(ctx context.Context, db accessQueryer, account int64, actor accessAuditActor, current workspacePolicy, active []workspaceMember, source, role, comment string) (workspaceAccessPatch, error) {
	if actor.membershipID != 0 || len(active) != 1 || active[0].Role != "admin" || active[0].UserID != actor.userID ||
		len(current.SourceCeiling)+len(current.LabelRoles)+len(current.Labels)+len(current.Assignments)+len(current.Teams) != 0 || current.DefaultLabel != "" {
		return workspaceAccessPatch{}, errWorkspacePolicyConflict
	}
	definition, ok := s.conf().Core.SourceByName(source)
	if !ok || definition.Kind != "database" || role == workspaceIdentityRole || !s.validAccessRole(role) {
		return workspaceAccessPatch{}, errWorkspaceLabelCeiling
	}
	d := s.workspaceDirectory
	var first int64
	if err := d.statement(wsFirstAccount).Row(ctx, db).Scan(&first); err != nil {
		return workspaceAccessPatch{}, err
	}
	if first != account {
		return workspaceAccessPatch{}, errWorkspacePolicyConflict
	}
	var pending int
	err := d.statement(wsPendingAccountInvite).Row(ctx, db, account, time.Now().Unix()).Scan(&pending)
	if err == nil {
		return workspaceAccessPatch{}, errWorkspacePolicyConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return workspaceAccessPatch{}, err
	}
	id, name := "first_reader", "Source reader"
	if source == "sample" {
		id, name = "sample_reader", "Sample reader"
	}
	return workspaceAccessPatch{
		Version: current.Version, Comment: comment, FirstGrant: true,
		Ceiling:     &workspaceAccessCeiling{SourceCeiling: map[string]bool{source: false}, LabelRoles: []string{role}},
		Labels:      []workspaceAccessLabel{{ID: id, Name: name, Role: role, Sources: map[string]bool{source: false}}},
		Assignments: map[string]*string{active[0].ID: &id},
	}, nil
}

func (s *graphjinService) verifyFirstGrant(ctx context.Context, db accessQueryer, account int64, actor accessAuditActor, current workspacePolicy, active []workspaceMember, patch workspaceAccessPatch) error {
	if !patch.FirstGrant {
		return nil
	}
	if patch.Ceiling == nil || len(patch.Ceiling.SourceCeiling) != 1 || len(patch.Ceiling.LabelRoles) != 1 {
		return errWorkspacePolicyConflict
	}
	for source := range patch.Ceiling.SourceCeiling {
		expected, err := s.firstGrantPatch(ctx, db, account, actor, current, active, source, patch.Ceiling.LabelRoles[0], patch.Comment)
		if err != nil {
			return err
		}
		patch.Review = ""
		left, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		right, err := json.Marshal(expected)
		if err != nil {
			return err
		}
		if string(left) != string(right) {
			return errWorkspacePolicyConflict
		}
	}
	return nil
}

func (s *graphjinService) checkWorkspaceRead(ctx context.Context, source, table string) (map[string]string, error) {
	status := func(value string) map[string]string { return map[string]string{"status": value, "source": source} }
	runtime := s.runtime()
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errWorkspacePolicyConflict
	}
	if !core.SourceAccessAllowed(ctx, source, false) {
		return status("no_source_assigned"), nil
	}
	definition, ok := runtime.conf.Core.SourceByName(source)
	engine := runtime.gj
	if !ok || definition.Kind != "database" || engine == nil {
		return status("unsupported"), nil
	}
	scope := ctx
	ctx, cancel := context.WithTimeout(core.WithSourceUsage(ctx, nil), 5*time.Second)
	defer cancel()
	ctx, err := core.WithDatabaseCallBudget(ctx, 64)
	if err != nil {
		return nil, err
	}
	tables := engine.GetTablesForDatabase(source)
	for i, info := range tables {
		if i >= agentStarterTableLimit && table == "" {
			break
		}
		if !starterTableName(info.Name) || info.Type != "table" && info.Type != "" || table != "" && info.Name != table {
			continue
		}
		name := info.Name
		if info.Schema != "" {
			name = info.Schema + "." + name
		}
		meta, err := engine.GetTableSchemaFor(ctx, source, name)
		if err != nil || meta.Blocked || meta.Schema != info.Schema {
			continue
		}
		column := verificationColumn(meta.Columns)
		if column != "" {
			query := gql.From(meta.Name).Schema(meta.Schema).Database(source).Select(column).Limit(1).Fresh()
			result, err := query.Run(core.WithoutDataCache(ctx), engine)
			if !core.SourceAccessStillCurrent(scope) || s.runtime().gj != engine {
				return nil, errWorkspacePolicyConflict
			}
			if err != nil || result == nil || len(result.Errors) != 0 {
				return status("could_not_verify"), nil
			}
			var data map[string][]json.RawMessage
			if json.Unmarshal(result.Data, &data) != nil || len(data) != 1 {
				return status("could_not_verify"), nil
			}
			if len(data[meta.Name]) == 0 {
				return status("no_visible_rows"), nil
			}
			return status("visible_row"), nil
		}
	}
	if !core.SourceAccessStillCurrent(scope) || s.runtime().gj != engine {
		return nil, errWorkspacePolicyConflict
	}
	return status("no_eligible_table"), nil
}

// Prefer the visible primary key. If rules hide it, use an ordinary scalar.
func verificationColumn(columns []core.ColumnInfo) string {
	var fallback string
	for _, column := range columns {
		if column.Array {
			continue
		}
		if column.PrimaryKey {
			return column.Name
		}
		kind := strings.ToLower(column.Type)
		if fallback == "" && (strings.Contains(kind, "int") || strings.Contains(kind, "char") ||
			strings.Contains(kind, "text") || kind == "uuid" || kind == "bool" || kind == "boolean" || kind == "date") {
			fallback = column.Name
		}
	}
	return fallback
}

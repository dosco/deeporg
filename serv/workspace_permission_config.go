package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// An installation revision can be written by a different process, without
// going through the account editor. Check the sealed revision chain, including
// intervening withdrawals and undo operations. Cache only successful proofs
// for immutable intervals. Never keep decrypted settings on a grant.
type permissionConfigScope struct {
	source, table, role, fields string
	write, scheduled            bool
	automatic                   bool
	documentSection             bool
	workflows                   PermissionWorkflowConfig
	workflowsDefaultOn          bool
}

type permissionConfigProof struct {
	first, last int64
}

func (s *graphjinService) permissionConfigCurrent(ctx context.Context, p permission, current string) bool {
	if p.Config == current {
		return true
	}
	first, err := parseConfigRevision(p.Config)
	if err != nil {
		return false
	}
	last, err := parseConfigRevision(current)
	if err != nil || last <= first {
		return false
	}
	scope := permissionConfigScope{workflows: p.workflows(), workflowsDefaultOn: p.WorkflowsDefaultOn}
	if p.sectionAccess() {
		scope.documentSection = true
		return s.permissionScopeCurrent(ctx, scope, first, last)
	}
	scope.source, scope.table, scope.fields = p.Scope.Source, p.Scope.Table, strings.Join(p.Scope.Fields, ",")
	scope.role, scope.write, scope.scheduled = p.Role, p.Scope.To != "", p.Trigger != ""
	if p.ActionPolicy != nil {
		scope.automatic = p.ActionPolicy.Automatic
		for _, c := range p.ActionPolicy.conditions() {
			scope.fields += "," + c.Field
		}
		for _, c := range p.ActionPolicy.Then {
			scope.fields += "," + c.Field
		}
		scope.scheduled = true
	}
	if scope.role == workspaceIdentityRole {
		scope.role = p.IdentityRole
	}
	if !s.permissionScopeCurrent(ctx, scope, first, last) {
		return false
	}
	if p.Kind == "record" && p.Issuer != p.Recipient && p.RecipientRole != scope.role {
		// Only the issuer needs the update and scheduling privileges.
		// Another person's future identity claims cannot be predicted.
		scope.role, scope.write, scope.scheduled = p.RecipientRole, false, false
		if scope.role == workspaceIdentityRole {
			scope.role = ""
		}
		return s.permissionScopeCurrent(ctx, scope, first, last)
	}
	return true
}

func (s *graphjinService) permissionScopeCurrent(ctx context.Context, scope permissionConfigScope, first, last int64) bool {
	st := s.configStore()
	if st == nil || s.workspaceDirectory == nil {
		return false
	}
	if strings.Contains(scope.role, core.UnionRoleSeparator) {
		for _, role := range strings.Split(scope.role, core.UnionRoleSeparator) {
			component := scope
			component.role = role
			if !s.permissionScopeCurrent(ctx, component, first, last) {
				return false
			}
		}
		return true
	}
	start := first
	cache := &s.workspaceDirectory.permissionProofs
	if v, ok := cache.Load(scope); ok {
		proof := v.(permissionConfigProof)
		if proof.first <= first && last <= proof.last {
			return true
		}
		if proof.first <= first && first <= proof.last {
			start, first = proof.first, proof.last
		}
	}
	var prior string
	for revision := first; ; revision++ {
		snapshot, err := st.readConfigSnapshot(ctx, s.conf().storeSealKey, revision)
		if err != nil {
			return false
		}
		key, ok := scope.policyKey(s.gj(), snapshot.Document)
		if !ok || revision > first && prior != key {
			return false
		}
		prior = key
		if revision == last {
			break
		}
	}
	cache.Store(scope, permissionConfigProof{first: start, last: last})
	return true
}

// Work from the stored declarations, before defaults or local environment
// overrides. Keep global identity, compiler, relationship and unknown policy
// inputs. Filters on related tables can affect even a single-record read.
func (scope permissionConfigScope) policyKey(engine *core.GraphJin, doc string) (string, bool) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", false
	}
	for _, k := range []string{"app_name", "access_usage_days", "debug", "log_vars", "web_ui", "cache", "tracing", "metrics", "telemetry", "subs_poll_duration", "db_schema_poll_duration"} {
		delete(settings, k)
	}
	if !scope.scheduled {
		delete(settings, "watches")
	}
	// Keep unknown settings and changes to required switches, including
	// withdrawals later undone. Only new grants treat true and omission
	// as equivalent. The proof cache also separates the two defaults.
	if switches, ok := settings["permission_workflows"].(map[string]any); ok {
		for key, required := range map[string]bool{
			"team_reports":    scope.workflows.TeamReports,
			"report_sections": scope.workflows.ReportSections,
			"bot_checks":      scope.workflows.BotChecks,
		} {
			if !required || scope.workflowsDefaultOn && switches[key] == true {
				delete(switches, key)
			}
		}
		if len(switches) == 0 {
			delete(settings, "permission_workflows")
		}
	}
	if !scope.write {
		delete(settings, "agent")
		delete(settings, "mcp")
	} else if agent, ok := settings["agent"].(map[string]any); ok {
		// Approval policy is independent of model, provider and prompts.
		for key := range agent {
			if key != "read_only" && key != "write_approval" && !(scope.automatic && key == "autonomy") {
				delete(agent, key)
			}
		}
		if len(agent) == 0 {
			delete(settings, "agent")
		}
	}
	if scope.documentSection {
		// Captures can depend on several sources, relationships and previous
		// edits. Keep the data policy intact until per-section evidence can
		// prove a finer dependency set. Model settings and other unrelated
		// runtime options above do not affect a frozen text release.
		data, err := json.Marshal(settings)
		return hashString(string(data)), err == nil
	}
	sources, _ := settings["sources"].([]any)
	var src map[string]any
	for _, entry := range sources {
		item, ok := entry.(map[string]any)
		name, _ := item["name"].(string)
		if !ok || name == "" {
			return "", false
		}
		if strings.EqualFold(strings.TrimSpace(name), scope.source) {
			if src != nil {
				return "", false
			}
			src = item
		}
	}
	if src == nil {
		return "", false
	}
	settings["sources"] = []any{src}
	for _, k := range []string{"max_open_conns", "max_idle_conns", "max_connections", "max_conn_idle_time", "max_conn_life_time", "ping_timeout", "pool_size"} {
		delete(src, k)
	}
	access, _ := src["access"].(map[string]any)
	if !scope.write {
		delete(src, "read_only")
		delete(access, "write")
		delete(access, "delete")
	}
	if scope.role != "" {
		// Fixed-role execution does not inherit rules from other roles.
		for _, set := range []struct {
			m          map[string]any
			key, field string
		}{{access, "grants", "role"}, {settings, "roles", "name"}} {
			if rows, ok := set.m[set.key].([]any); ok {
				selected := slices.DeleteFunc(rows, func(raw any) bool {
					row, _ := raw.(map[string]any)
					name, _ := row[set.field].(string)
					return name != "" && !strings.EqualFold(strings.TrimSpace(name), scope.role)
				})
				if len(selected) == 0 {
					delete(set.m, set.key)
				} else {
					set.m[set.key] = selected
				}
			}
		}
		if engine != nil {
			// A filter on a parent table may change the row predicate for
			// this table. Let Core do the propagation for each revision.
			raw, err := json.Marshal(access)
			if err != nil {
				return "", false
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			var declarations core.SourceAccessConfig
			if dec.Decode(&declarations) != nil {
				return "", false
			}
			rule, err := engine.PreviewSourceRule(scope.source, scope.table, scope.role, declarations)
			if err != nil {
				return "", false
			}
			// The grant can only select its named scalar columns by key.
			// Changes to visibility of other columns leave it intact.
			if scope.fields != "" {
				meta, err := engine.GetTableSchemaForDatabase(scope.source, scope.table)
				if err != nil || meta == nil || meta.PrimaryKey == "" {
					return "", false
				}
				columns := rule.Query.Columns
				rule.Query.Columns = nil
				for _, field := range append(strings.Split(scope.fields, ","), meta.PrimaryKey) {
					if len(columns) == 0 || slices.Contains(columns, field) {
						rule.Query.Columns = append(rule.Query.Columns, field)
					}
				}
			}
			delete(src, "access")
			settings["compiled_read"] = rule.Query
			if scope.write {
				settings["compiled_update"] = rule.Update
			}
		}
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return "", false
	}
	return hashString(string(data)), true
}

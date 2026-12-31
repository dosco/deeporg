package serv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/openapi"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
)

// handleValidateConfig runs the update pipeline in validate mode: full
// validation and reload classification with a staged runtime that is always
// discarded. See handleUpdateCurrentConfig for the mode: "validate" path.
func (ms *mcpServer) handleValidateConfig(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if args == nil {
		args = map[string]interface{}{}
	}
	args["mode"] = "validate"
	delete(args, "preview_id")
	req.Params.Arguments = args
	return ms.handleUpdateCurrentConfig(ctx, req)
}

// MCPConfigResponse represents a section of the configuration for MCP
type MCPConfigResponse struct {
	ActiveDatabase string               `json:"active_database,omitempty"`
	Sources        any                  `json:"sources,omitempty"`
	Identity       map[string][]string  `json:"identity,omitempty"`
	System         core.SystemConfig    `json:"system,omitempty"`
	Workflows      core.WorkflowsConfig `json:"workflows,omitempty"`
	Relationships  any                  `json:"relationships,omitempty"`
	Tables         any                  `json:"tables,omitempty"`
	Roles          any                  `json:"roles,omitempty"`
	Blocklist      []string             `json:"blocklist,omitempty"`
	Functions      any                  `json:"functions,omitempty"`
	Resolvers      any                  `json:"resolvers,omitempty"`
	MCP            MCPConfig            `json:"mcp,omitempty"`
}

// RoleInfo provides role information safe for JSON serialization
type RoleInfo struct {
	Name    string `json:"name"`
	Comment string `json:"comment,omitempty"`
	Match   string `json:"match,omitempty"`
}

// handleGetCurrentConfig returns the current configuration
func (ms *mcpServer) handleGetCurrentConfig(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx = ms.effectiveContext(ctx)
	args := req.GetArguments()
	section, _ := args["section"].(string)
	if section == "" {
		section = "all"
	}

	conf := &ms.service.conf().Core
	result := MCPConfigResponse{}

	// Determine the active database
	result.ActiveDatabase = ms.getActiveDatabase()

	switch strings.ToLower(section) {
	case "sources":
		result.Sources = redactedConfigValue(conf.Sources)
	case "identity":
		result.Identity = configIdentityLists(conf)
	case "system":
		result.System = conf.System
	case "workflows":
		result.Workflows = conf.Workflows
	case "relationships":
		result.Relationships = redactedConfigValue(conf.Relationships)
	case "tables":
		result.Tables = redactedConfigValue(durableSourceTables(conf.Tables))
	case "roles":
		result.Roles = redactedConfigValue(convertRolesToInfo(conf.Roles))
	case "blocklist":
		result.Blocklist = conf.Blocklist
	case "functions":
		result.Functions = redactedConfigValue(conf.Functions)
	case "resolvers":
		result.Resolvers = redactedConfigValue(conf.Resolvers)
	case "mcp":
		result.MCP = ms.service.conf().MCP
	case "all":
		result.Sources = redactedConfigValue(conf.Sources)
		result.Identity = configIdentityLists(conf)
		result.System = conf.System
		result.Workflows = conf.Workflows
		result.Relationships = redactedConfigValue(conf.Relationships)
		result.Tables = redactedConfigValue(durableSourceTables(conf.Tables))
		result.Roles = redactedConfigValue(convertRolesToInfo(conf.Roles))
		result.Blocklist = conf.Blocklist
		result.Functions = redactedConfigValue(conf.Functions)
		result.Resolvers = redactedConfigValue(conf.Resolvers)
		result.MCP = ms.service.conf().MCP
	default:
		return mcp.NewToolResultError(fmt.Sprintf("unknown section: %s. Valid sections: sources, identity, system, workflows, relationships, tables, roles, blocklist, functions, resolvers, mcp, all", section)), nil
	}
	return ms.toolResultJSON("get_current_config", args, result)
}

// getActiveDatabase returns the name of the first configured database (sorted).
// All databases are equal; this returns the first entry in sorted order for determinism.
func (ms *mcpServer) getActiveDatabase() string {
	names := make([]string, 0, len(ms.service.conf().Core.Resolved.Databases))
	for name := range ms.service.conf().Core.Resolved.Databases {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > 0 {
		return names[0]
	}
	return ""
}

// convertRolesToInfo converts roles to a JSON-safe format
func convertRolesToInfo(roles []core.Role) []RoleInfo {
	roles = durableSourceRoles(roles)
	result := make([]RoleInfo, len(roles))
	for i, r := range roles {
		result[i] = RoleInfo{
			Name:    r.Name,
			Comment: r.Comment,
			Match:   r.Match,
		}
	}
	return result
}

// ConfigUpdateResult represents the result of a config update
type ConfigUpdateResult struct {
	Success           bool                    `json:"success"`
	Message           string                  `json:"message"`
	Changes           []string                `json:"changes,omitempty"`
	Errors            []string                `json:"errors,omitempty"`
	ErrorCode         string                  `json:"error_code,omitempty"`
	Databases         []string                `json:"databases,omitempty"`
	Scope             string                  `json:"scope,omitempty"`
	ReloadMode        string                  `json:"reload_mode,omitempty"`
	ReloadStrategy    string                  `json:"reload_strategy,omitempty"`
	ChangedSources    []string                `json:"changed_sources,omitempty"`
	ReloadFallback    bool                    `json:"reload_fallback,omitempty"`
	Valid             bool                    `json:"valid,omitempty"`
	Applied           bool                    `json:"applied,omitempty"`
	Mode              string                  `json:"mode,omitempty"`
	PreviewID         string                  `json:"preview_id,omitempty"`
	ExpiresAt         string                  `json:"expires_at,omitempty"`
	CatalogRevision   string                  `json:"catalog_revision,omitempty"`
	ChangeSummaryJSON string                  `json:"change_summary_json,omitempty"`
	FindingsJSON      string                  `json:"findings_json,omitempty"`
	ErrorsJSON        string                  `json:"errors_json,omitempty"`
	Next              *NextGuidance           `json:"next,omitempty"`
	DependencyImpact  *configDependencyImpact `json:"dependency_impact,omitempty"`
}

type configUpdateImpact struct {
	scope          string
	reloadMode     string
	reloadStrategy string
	changedSources []string
	reloadFallback bool
}

func classifyConfigUpdateImpact(coreChanged bool, plan configRuntimeReloadPlan, mcpChanged, servChanged bool, servReload string) configUpdateImpact {
	servChanged = servChanged || mcpChanged
	if !coreChanged && !servChanged {
		return configUpdateImpact{}
	}

	impact := configUpdateImpact{reloadMode: servReloadHot}
	switch {
	case coreChanged && servChanged:
		impact.scope = ConfigScopeMixed
	case coreChanged:
		impact.scope = ConfigScopeCore
	default:
		impact.scope = ConfigScopeServ
	}
	if servReload == servReloadRestart {
		impact.reloadMode = servReloadRestart
	}
	if coreChanged {
		impact.reloadStrategy = plan.mode
		impact.changedSources = plan.changedSources
		impact.reloadFallback = plan.fallback
	}
	return impact
}

func (impact configUpdateImpact) apply(result *ConfigUpdateResult) {
	if result == nil || impact.scope == "" {
		return
	}
	result.Scope = impact.scope
	result.ReloadMode = impact.reloadMode
	result.ReloadStrategy = impact.reloadStrategy
	result.ChangedSources = impact.changedSources
	result.ReloadFallback = impact.reloadFallback
}

func (ms *mcpServer) ensureConfigPreviewStore() *configPreviewStore {
	if ms == nil || ms.service == nil {
		return nil
	}
	if ms.service.configPreviews == nil {
		ms.service.configPreviews = newConfigPreviewStore()
	}
	return ms.service.configPreviews
}

func configStringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	if s, ok := args[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func configUpdatePatchHash(args map[string]interface{}) string {
	clean := make(map[string]any, len(args))
	for key, value := range args {
		switch key {
		case "mode", "preview_id", "valid", "applied", "expires_at", "change_summary_json", "findings_json", "errors_json":
			continue
		default:
			clean[key] = value
		}
	}
	data, _ := json.Marshal(clean)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func jsonStringValue(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func (ms *mcpServer) currentConfigCatalogRevision(ctx context.Context) string {
	if ms == nil {
		return ""
	}
	if ms.service != nil {
		if snap, err := ms.service.catalogSnapshot(); err == nil && snap != nil {
			return snap.Revision
		}
	}
	if rev := ms.catalogRevisionGraphQL(ctx); strings.TrimSpace(rev) != "" {
		return rev
	}
	return ""
}

func (ms *mcpServer) currentConfigSourceRevisions() map[string]string {
	if ms == nil || ms.service == nil {
		return nil
	}
	snap, err := ms.service.catalogSnapshot()
	if err != nil || snap == nil {
		return nil
	}
	return snap.SourceRevisions
}

// previewToleratesCatalogDrift reports whether an apply may proceed although
// the catalog revision moved after its preview started. Discovery refreshes
// can change the schema of sources the patch does not touch; that is not a
// conflict. Any other change is.
func (ms *mcpServer) previewToleratesCatalogDrift(mode, previewID, expectedRev string) bool {
	if mode != "apply" || previewID == "" {
		return false
	}
	rec, ok := ms.ensureConfigPreviewStore().get(previewID)
	if !ok || rec.BaseCatalogRevision != expectedRev || len(rec.BaseSourceRevisions) == 0 {
		return false
	}
	current := ms.currentConfigSourceRevisions()
	if len(current) == 0 {
		return false
	}
	return len(catalogDriftConflicts(rec.BaseSourceRevisions, current, rec.ChangedSources)) == 0
}

// catalogDriftConflicts lists the revision keys that changed between base and
// current, ignoring schema metadata of sources outside changedSources.
func catalogDriftConflicts(base, current map[string]string, changedSources []string) []string {
	changed := make(map[string]struct{}, len(changedSources))
	for _, name := range changedSources {
		changed[name] = struct{}{}
	}
	keys := make(map[string]struct{}, len(base)+len(current))
	for key := range base {
		keys[key] = struct{}{}
	}
	for key := range current {
		keys[key] = struct{}{}
	}
	var conflicts []string
	for key := range keys {
		if base[key] == current[key] {
			continue
		}
		if key == "schema" {
			continue
		}
		if name, ok := strings.CutPrefix(key, "schema:"); ok {
			if _, touched := changed[name]; !touched {
				continue
			}
		}
		conflicts = append(conflicts, key)
	}
	sort.Strings(conflicts)
	return conflicts
}

func (ms *mcpServer) configUpdateGate(ctx context.Context, args map[string]interface{}) (mode string, expectedRev string, patchHash string, previewID string, fail *ConfigUpdateResult) {
	mode = strings.ToLower(configStringArg(args, "mode"))
	expectedRev = configStringArg(args, "expected_catalog_revision")
	previewID = configStringArg(args, "preview_id")
	patchHash = configUpdatePatchHash(args)
	currentRev := ms.currentConfigCatalogRevision(ctx)
	failure := func(message string, errs ...string) *ConfigUpdateResult {
		if len(errs) == 0 {
			errs = []string{message}
		}
		return &ConfigUpdateResult{
			Success:         false,
			Message:         message,
			Errors:          errs,
			Valid:           false,
			Applied:         false,
			Mode:            mode,
			CatalogRevision: currentRev,
			ErrorsJSON:      jsonStringValue(errs),
		}
	}
	switch mode {
	case "preview", "apply":
	case "validate":
		// Stateless dry-run: no preview record is created and the revision
		// guard is optional; a provided expected_catalog_revision is still
		// checked for staleness.
		if expectedRev != "" && currentRev != "" && expectedRev != currentRev {
			return mode, expectedRev, patchHash, previewID, failure("expected_catalog_revision is stale; read gj_config again before retrying", fmt.Sprintf("expected_catalog_revision %q does not match current catalog_revision %q", expectedRev, currentRev))
		}
		return mode, expectedRev, patchHash, previewID, nil
	default:
		return mode, expectedRev, patchHash, previewID, failure("gj_config updates require mode: \"preview\" first, then mode: \"apply\" with preview_id", "missing or unsupported mode for configuration update; next_action: query_catalog(search: \"safe gj_config preview apply source_patches\")")
	}
	if currentRev != "" && expectedRev == "" {
		return mode, expectedRev, patchHash, previewID, failure("gj_config updates require expected_catalog_revision", "read gj_config(id: \"current\") { catalog_revision } before preview/apply")
	}
	if currentRev != "" && expectedRev != "" && expectedRev != currentRev && !ms.previewToleratesCatalogDrift(mode, previewID, expectedRev) {
		return mode, expectedRev, patchHash, previewID, failure("expected_catalog_revision is stale; read gj_config again before retrying", fmt.Sprintf("expected_catalog_revision %q does not match current catalog_revision %q", expectedRev, currentRev))
	}
	if mode == "apply" {
		if previewID == "" {
			return mode, expectedRev, patchHash, previewID, failure("configuration apply requires preview_id", "run mode: \"preview\" first, then resend the same payload with mode: \"apply\" and preview_id")
		}
		rec, ok := ms.ensureConfigPreviewStore().get(previewID)
		if !ok {
			return mode, expectedRev, patchHash, previewID, failure("config preview is unknown or expired; run preview again", "unknown or expired preview_id")
		}
		if rec.BaseCatalogRevision != expectedRev {
			return mode, expectedRev, patchHash, previewID, failure("config preview was created for a different catalog revision; run preview again", "preview catalog revision mismatch")
		}
		if rec.PatchHash != patchHash {
			return mode, expectedRev, patchHash, previewID, failure("config apply payload does not match preview payload; resend the exact same patch", "preview payload hash mismatch")
		}
	}
	return mode, expectedRev, patchHash, previewID, nil
}

func (ms *mcpServer) finishConfigUpdate(ctx context.Context, result ConfigUpdateResult) (*mcp.CallToolResult, error) {
	if result.Success && result.Mode == "preview" && result.PreviewID != "" &&
		(result.Scope == ConfigScopeCore || result.Scope == ConfigScopeMixed) &&
		ms.service != nil && ms.service.liveService().dependencyPilot != nil {
		impactCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		summary, err := ms.service.configDependencyImpact(impactCtx, result.CatalogRevision, result)
		cancel()
		if err == nil && core.SourceAccessStillCurrent(ctx) {
			result.DependencyImpact = &summary
		}
	}
	result.Next = ms.nextForConfigUpdate(result)
	ms.recordConfigUpdateRuntimeEvent(ctx, result)
	data, err := mcpMarshalJSON(result, true)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("failed to marshal result: %v", err)), nil
	}
	return mcpToolResultJSONBytes(data), nil
}

// handleUpdateCurrentConfig updates the configuration and reloads
func (ms *mcpServer) handleUpdateCurrentConfig(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx = ms.effectiveContext(ctx)
	// A dry run changes nothing, so validate_config stays open to everyone
	// who can call it.
	if mode, _ := req.GetArguments()["mode"].(string); isAgentCaller(ctx) && !strings.EqualFold(strings.TrimSpace(mode), "validate") {
		errs := []string{errAgentConfigChange.Error()}
		return ms.finishConfigUpdate(ctx, ConfigUpdateResult{
			Message: errAgentConfigChange.Error(), Errors: errs, Mode: mode, ErrorsJSON: jsonStringValue(errs),
		})
	}
	if ms.service != nil {
		lock := ms.service.configLocker()
		lock.Lock()
		defer lock.Unlock()
	}
	refreshDiscovery := false
	defer func() {
		if refreshDiscovery {
			ms.service.reconfigureDiscoveryInBackground(ctx)
		}
	}()

	args := req.GetArguments()
	mode, expectedRev, patchHash, previewID, gateFailure := ms.configUpdateGate(ctx, args)
	if gateFailure != nil {
		return ms.finishConfigUpdate(ctx, *gateFailure)
	}
	var baseSourceRevisions map[string]string
	if mode == "preview" {
		baseSourceRevisions = ms.currentConfigSourceRevisions()
	}

	storeBacked := ms.service.hasConfigStore()
	baseVersion := configStringArg(args, "expected_config_revision")
	caller, _ := artifactUserID(ctx)
	if storeBacked && (mode != "validate" || baseVersion != "") {
		s := ms.service
		if mode == "apply" {
			rec, ok := ms.ensureConfigPreviewStore().get(previewID)
			if !ok || rec.Caller != caller || rec.BaseConfigRevision == "" {
				message := "Configuration preview is unavailable. Review the settings and preview the change again."
				return ms.finishConfigUpdate(ctx, ConfigUpdateResult{Message: message, Mode: mode, Errors: []string{message}})
			}
			baseVersion = rec.BaseConfigRevision
			s.storeApplyMu.Lock()
			defer s.storeApplyMu.Unlock()
		}
		var err error
		baseVersion, err = s.configEditRevision(ctx, baseVersion)
		if err != nil {
			message, code := "The configuration revision is unavailable.", ""
			if stderrors.Is(err, ErrStoredConfigChanged) {
				message, code = storedConfigConflictMessage, "PRECONDITION_FAILED"
			}
			return ms.finishConfigUpdate(ctx, ConfigUpdateResult{Message: message, Mode: mode, Errors: []string{message}, ErrorCode: code})
		}
	}
	if paths := plaintextSecretUpdatePaths(args); len(paths) > 0 {
		var err error
		if !storeBacked || ms.service.configStore() == nil {
			err = fmt.Errorf("secret updates require the encrypted database store")
		} else {
			_, err = storeCipher(ms.service.conf().storeSealKey)
		}
		if err != nil {
			result := ConfigUpdateResult{
				Success: false,
				Message: "Secret config update rejected, changes not applied",
				Errors:  []string{redactRuntimeError(err)},
				Mode:    mode,
			}
			result.Valid = false
			result.Applied = false
			result.CatalogRevision = expectedRev
			result.ChangeSummaryJSON = "[]"
			result.ErrorsJSON = jsonStringValue(result.Errors)
			return ms.finishConfigUpdate(ctx, result)
		}
	}

	var changes []string
	var errors []string

	stagedCore := cloneCoreConfig(ms.service.conf().Core)
	conf := &stagedCore
	managedArtifactStore := ms.service.conf().managedArtifactStore

	// Parse create_if_not_exists early
	createIfNotExists := false
	if ci, ok := args["create_if_not_exists"].(bool); ok {
		createIfNotExists = ci
	}
	var mcpPatch map[string]interface{}
	if rawMCP, ok := args["mcp"].(map[string]interface{}); ok && len(rawMCP) > 0 {
		if _, err := validateMCPConfigPatch(rawMCP); err != nil {
			errors = append(errors, err.Error())
		} else {
			mcpPatch = rawMCP
			changes = append(changes, "updated mcp config")
		}
	}

	// Server-side settings (serv.Config) flow through the same machinery as the
	// core sections. Restart-class changes are persisted and take effect on the next
	// start.
	var servPatch map[string]any
	var servReload string
	if rawServ, ok := args["serv"].(map[string]interface{}); ok && len(rawServ) > 0 {
		servChanges, reload, err := validateServConfigPatchFor(ms.service.conf(), rawServ)
		if err != nil {
			errors = append(errors, err.Error())
		} else {
			servPatch = rawServ
			servReload = reload
			changes = append(changes, servChanges...)
		}
	}

	if sources, ok := args["sources"].([]any); ok {
		parsed, err := parseSourceConfigList(sources)
		if err != nil {
			errors = append(errors, fmt.Sprintf("sources: %v", err))
		} else {
			preserved := preserveProtectedReadOnlySources(parsed, ms.service.startupReadOnlySources)
			conf.Sources = parsed
			if err := renormalizeCoreSourcesWithManagedArtifacts(managedArtifactStore, conf); err != nil {
				errors = append(errors, fmt.Sprintf("sources: %v", err))
			} else {
				changes = append(changes, "updated sources")
				changes = append(changes, preserved...)
			}
		}
	}

	if patches, ok := args["update_sources"].([]any); ok {
		updated, patchChanges, err := applySourceConfigMergePatches(conf.Sources, patches)
		if err != nil {
			errors = append(errors, fmt.Sprintf("update_sources: %v", err))
		} else {
			preserved := preserveProtectedReadOnlySources(updated, ms.service.startupReadOnlySources)
			conf.Sources = updated
			if err := renormalizeCoreSourcesWithManagedArtifacts(managedArtifactStore, conf); err != nil {
				errors = append(errors, fmt.Sprintf("update_sources: %v", err))
			} else {
				changes = append(changes, patchChanges...)
				changes = append(changes, preserved...)
			}
		}
	}

	if removeSources, ok := args["remove_sources"].([]any); ok {
		updated, removeChanges, err := removeSourceConfigs(conf.Sources, removeSources)
		if err != nil {
			errors = append(errors, fmt.Sprintf("remove_sources: %v", err))
		} else if len(removeChanges) != 0 {
			conf.Sources = updated
			if err := renormalizeCoreSourcesWithManagedArtifacts(managedArtifactStore, conf); err != nil {
				errors = append(errors, fmt.Sprintf("remove_sources: %v", err))
			} else {
				changes = append(changes, removeChanges...)
			}
		}
	}

	if sourcePatches, ok := args["source_patches"].([]any); ok {
		patchChanges, err := applySourceAccessConfigPatches(conf, sourcePatches, managedArtifactStore)
		if err != nil {
			errors = append(errors, fmt.Sprintf("source_patches: %v", err))
		} else {
			changes = append(changes, patchChanges...)
		}
	}

	if raw, ok := args["identity"]; ok {
		switch {
		case mode != "validate" && !ms.service.identityRoleIsAdmin(ctx):
			errors = append(errors, "identity changes require an admin")
		default:
			if err := applyIdentityConfigPatch(conf, raw); err != nil {
				errors = append(errors, fmt.Sprintf("identity: %v", err))
			} else if err := validateServiceIdentity(&Config{Serv: ms.service.conf().Serv, Core: *conf}); err != nil {
				errors = append(errors, err.Error())
			} else {
				changes = append(changes, "updated identity configuration")
			}
		}
	}

	if patch, ok := args["system"].(map[string]interface{}); ok {
		var next core.SystemConfig
		if err := mergeConfigSection(conf.System, patch, &next); err != nil {
			errors = append(errors, fmt.Sprintf("system: %v", err))
		} else {
			conf.System = next
			changes = append(changes, "updated system feature configuration")
		}
	}
	if patch, ok := args["workflows"].(map[string]interface{}); ok {
		var next core.WorkflowsConfig
		if err := mergeConfigSection(conf.Workflows, patch, &next); err != nil {
			errors = append(errors, fmt.Sprintf("workflows: %v", err))
		} else if _, removed := patch["path"]; removed {
			errors = append(errors, "workflow directories are unsupported. Store workflows in the database")
		} else {
			conf.Workflows = next
			changes = append(changes, "updated workflow feature configuration")
		}
	}
	for _, key := range removedProviderKeys {
		if _, ok := args[key]; ok {
			errors = append(errors, legacyProviderError(key).Error())
		}
	}
	if _, ok := args["remove_databases"]; ok {
		errors = append(errors, "remove_databases was removed. Use remove_sources")
	}

	if relationships, ok := args["relationships"].([]any); ok {
		parsed, err := parseRelationshipConfigList(relationships)
		if err != nil {
			errors = append(errors, fmt.Sprintf("relationships: %v", err))
		} else {
			conf.Relationships = parsed
			changes = append(changes, "updated relationships")
		}
	}

	// Process tables
	if tables, ok := args["tables"].([]any); ok && len(tables) > 0 {
		for _, tableAny := range tables {
			tableMap, ok := tableAny.(map[string]any)
			if !ok {
				errors = append(errors, "invalid table config")
				continue
			}
			table, err := parseTableConfig(tableMap)
			if err != nil {
				errors = append(errors, fmt.Sprintf("table: %v", err))
				continue
			}
			// Update existing or add new
			found := false
			for i, t := range conf.Tables {
				if strings.EqualFold(t.Name, table.Name) {
					conf.Tables[i] = table
					found = true
					changes = append(changes, fmt.Sprintf("updated table: %s", table.Name))
					break
				}
			}
			if !found {
				conf.Tables = append(conf.Tables, table)
				changes = append(changes, fmt.Sprintf("added table: %s", table.Name))
			}
		}
	}

	// Process roles
	if roles, ok := args["roles"].([]any); ok && len(roles) > 0 {
		for _, roleAny := range roles {
			roleMap, ok := roleAny.(map[string]any)
			if !ok {
				errors = append(errors, "invalid role config")
				continue
			}
			role, err := parseRoleConfig(roleMap)
			if err != nil {
				errors = append(errors, fmt.Sprintf("role: %v", err))
				continue
			}
			// Update existing or add new
			found := false
			for i, r := range conf.Roles {
				if strings.EqualFold(r.Name, role.Name) {
					conf.Roles[i] = role
					found = true
					changes = append(changes, fmt.Sprintf("updated role: %s", role.Name))
					break
				}
			}
			if !found {
				conf.Roles = append(conf.Roles, role)
				changes = append(changes, fmt.Sprintf("added role: %s", role.Name))
			}
		}
	}

	// Process blocklist
	if blocklist, ok := args["blocklist"].([]any); ok && len(blocklist) > 0 {
		for _, item := range blocklist {
			if s, ok := item.(string); ok && s != "" {
				// Check if already in blocklist
				found := false
				for _, existing := range conf.Blocklist {
					if strings.EqualFold(existing, s) {
						found = true
						break
					}
				}
				if !found {
					conf.Blocklist = append(conf.Blocklist, s)
					changes = append(changes, fmt.Sprintf("added to blocklist: %s", s))
				}
			}
		}
	}

	// Process functions
	if functions, ok := args["functions"].([]any); ok && len(functions) > 0 {
		for _, fnAny := range functions {
			fnMap, ok := fnAny.(map[string]any)
			if !ok {
				errors = append(errors, "invalid function config")
				continue
			}
			fn, err := parseFunctionConfig(fnMap)
			if err != nil {
				errors = append(errors, fmt.Sprintf("function: %v", err))
				continue
			}
			// Update existing or add new
			found := false
			for i, f := range conf.Functions {
				if strings.EqualFold(f.Name, fn.Name) {
					conf.Functions[i] = fn
					found = true
					changes = append(changes, fmt.Sprintf("updated function: %s", fn.Name))
					break
				}
			}
			if !found {
				conf.Functions = append(conf.Functions, fn)
				changes = append(changes, fmt.Sprintf("added function: %s", fn.Name))
			}
		}
	}

	// Process resolvers
	if resolvers, ok := args["resolvers"].([]any); ok && len(resolvers) > 0 {
		for _, rAny := range resolvers {
			rMap, ok := rAny.(map[string]any)
			if !ok {
				errors = append(errors, "invalid resolver config")
				continue
			}
			rc, err := parseResolverConfig(rMap)
			if err != nil {
				errors = append(errors, fmt.Sprintf("resolver: %v", err))
				continue
			}
			// Update existing or add new
			found := false
			for i, r := range conf.Resolvers {
				if strings.EqualFold(r.Name, rc.Name) {
					conf.Resolvers[i] = rc
					found = true
					changes = append(changes, fmt.Sprintf("updated resolver: %s", rc.Name))
					break
				}
			}
			if !found {
				conf.Resolvers = append(conf.Resolvers, rc)
				changes = append(changes, fmt.Sprintf("added resolver: %s", rc.Name))
			}
		}
	}

	// Process remove_tables
	if removeTables, ok := args["remove_tables"].([]any); ok {
		for _, item := range removeTables {
			if name, ok := item.(string); ok && name != "" {
				for i, t := range conf.Tables {
					if strings.EqualFold(t.Name, name) {
						conf.Tables = append(conf.Tables[:i], conf.Tables[i+1:]...)
						changes = append(changes, fmt.Sprintf("removed table: %s", name))
						break
					}
				}
			}
		}
	}

	// Process remove_roles
	if removeRoles, ok := args["remove_roles"].([]any); ok {
		for _, item := range removeRoles {
			if name, ok := item.(string); ok && name != "" {
				for i, r := range conf.Roles {
					if strings.EqualFold(r.Name, name) {
						conf.Roles = append(conf.Roles[:i], conf.Roles[i+1:]...)
						changes = append(changes, fmt.Sprintf("removed role: %s", name))
						break
					}
				}
			}
		}
	}

	// Process remove_blocklist_items
	if removeBlocklist, ok := args["remove_blocklist_items"].([]any); ok {
		for _, item := range removeBlocklist {
			if s, ok := item.(string); ok && s != "" {
				for i, existing := range conf.Blocklist {
					if strings.EqualFold(existing, s) {
						conf.Blocklist = append(conf.Blocklist[:i], conf.Blocklist[i+1:]...)
						changes = append(changes, fmt.Sprintf("removed from blocklist: %s", s))
						break
					}
				}
			}
		}
	}

	// Process remove_functions
	if removeFunctions, ok := args["remove_functions"].([]any); ok {
		for _, item := range removeFunctions {
			if name, ok := item.(string); ok && name != "" {
				for i, f := range conf.Functions {
					if strings.EqualFold(f.Name, name) {
						conf.Functions = append(conf.Functions[:i], conf.Functions[i+1:]...)
						changes = append(changes, fmt.Sprintf("removed function: %s", name))
						break
					}
				}
			}
		}
	}

	// Process remove_resolvers
	if removeResolvers, ok := args["remove_resolvers"].([]any); ok {
		for _, item := range removeResolvers {
			if name, ok := item.(string); ok && name != "" {
				for i, r := range conf.Resolvers {
					if strings.EqualFold(r.Name, name) {
						conf.Resolvers = append(conf.Resolvers[:i], conf.Resolvers[i+1:]...)
						changes = append(changes, fmt.Sprintf("removed resolver: %s", name))
						break
					}
				}
			}
		}
	}

	for _, key := range []string{"update_saved_queries", "remove_saved_queries"} {
		if _, exists := args[key]; exists {
			errors = append(errors, key+" was removed. Save an account artifact instead")
		}
	}

	// If no changes were made, return early
	if len(changes) == 0 && len(errors) == 0 {
		result := ConfigUpdateResult{
			Success: true,
			Message: "No changes provided",
			Mode:    mode,
		}
		if mode == "validate" {
			result.Valid = true
		}
		result.Valid = true
		result.Applied = false
		result.CatalogRevision = expectedRev
		result.ChangeSummaryJSON = "[]"
		result.ErrorsJSON = "[]"
		return ms.finishConfigUpdate(ctx, result)
	}
	if len(errors) > 0 {
		result := ConfigUpdateResult{
			Success: false,
			Message: "Config validation failed, changes not applied",
			Changes: changes,
			Errors:  errors,
			Mode:    mode,
		}
		result.Valid = false
		result.Applied = false
		result.CatalogRevision = expectedRev
		result.ChangeSummaryJSON = jsonStringValue(changes)
		result.ErrorsJSON = jsonStringValue(errors)
		return ms.finishConfigUpdate(ctx, result)
	}

	var availableDBs []string
	oldCore := cloneCoreConfig(ms.service.conf().Core)
	var reloadPlan configRuntimeReloadPlan
	var impact configUpdateImpact
	var committedVersion string
	persist := func(candidate *core.Config) *ConfigUpdateResult {
		if !storeBacked || len(changes) == 0 {
			return nil
		}
		var err error
		committedVersion, err = ms.saveConfigToStore(ctx, baseVersion, candidate, args, mcpPatch, servPatch)
		if err != nil {
			message, code := "configuration was not persisted: "+redactRuntimeError(err), ""
			if stderrors.Is(err, ErrStoredConfigChanged) {
				message, code = storedConfigConflictMessage, "PRECONDITION_FAILED"
			}
			result := &ConfigUpdateResult{Message: message, Errors: []string{message}, Mode: mode,
				ErrorCode: code, CatalogRevision: expectedRev, ErrorsJSON: jsonStringValue([]string{message})}
			impact.apply(result)
			return result
		}
		changes = append(changes, "configuration saved to store")
		return nil
	}
	coreChanged := !reflect.DeepEqual(stagedCore, ms.service.conf().Core)
	if coreChanged {
		reloadPlan = classifyConfigRuntimeReload(oldCore, stagedCore)
		if reloadPlan.mode == "source_scoped" && ms.service.systemNanoDB() == nil && ms.service.metadataGraphEnabledForCore(&stagedCore) {
			reloadPlan.mode = "full"
			reloadPlan.fallback = true
		}
		impact = classifyConfigUpdateImpact(true, reloadPlan, mcpPatch != nil, servPatch != nil, servReload)
		var stage *stagedRuntimeState
		var err error
		if reloadPlan.mode == "source_scoped" {
			stage, err = ms.prepareSourceScopedRuntime(conf, reloadPlan.changedSources, createIfNotExists)
		} else {
			stage, err = ms.prepareStagedRuntime(conf, createIfNotExists)
		}
		if err != nil {
			if stage != nil {
				availableDBs = stage.availableDBs
				stage.close()
			}

			errText := redactRuntimeError(err)
			message := fmt.Sprintf("Config reload failed, changes not persisted: %s", errText)
			errs := append(errors, fmt.Sprintf("reload error: %s", errText))
			if stage != nil && stage.schemaNotReady {
				message = "Config validation failed, changes not applied: database connected but schema discovery found no tables. Try a different database from the databases list, or create tables first."
				errs = append(errs, "schema not ready after staged reload")
			}

			result := ConfigUpdateResult{
				Success:   false,
				Message:   message,
				Changes:   changes,
				Errors:    errs,
				Databases: availableDBs,
				Mode:      mode,
			}
			impact.apply(&result)
			result.Valid = false
			result.Applied = false
			result.CatalogRevision = expectedRev
			result.ChangeSummaryJSON = jsonStringValue(changes)
			result.ErrorsJSON = jsonStringValue(errs)
			return ms.finishConfigUpdate(ctx, result)
		}

		availableDBs = stage.availableDBs
		if mode == "validate" {
			var findingsJSON string
			findingsJSON = ms.stagedConfigSecurityFindingsJSON(conf)
			stage.close()
			result := ConfigUpdateResult{
				Success:           true,
				Message:           "Config is valid; validate mode never applies changes",
				Changes:           changes,
				Databases:         availableDBs,
				Valid:             true,
				Applied:           false,
				Mode:              mode,
				CatalogRevision:   ms.currentConfigCatalogRevision(ctx),
				ChangeSummaryJSON: jsonStringValue(changes),
				FindingsJSON:      findingsJSON,
				ErrorsJSON:        "[]",
			}
			impact.apply(&result)
			return ms.finishConfigUpdate(ctx, result)
		}
		if mode == "preview" {
			findingsJSON := ms.stagedConfigSecurityFindingsJSON(conf)
			stage.close()
			rec := ms.ensureConfigPreviewStore().put(configPreviewRecord{
				PatchHash:           patchHash,
				BaseCatalogRevision: expectedRev,
				BaseConfigRevision:  baseVersion,
				Caller:              caller,
				BaseSourceRevisions: baseSourceRevisions,
				ChangedSources:      reloadPlan.changedSources,
				ChangeSummaryJSON:   jsonStringValue(changes),
				FindingsJSON:        findingsJSON,
				ErrorsJSON:          "[]",
			})
			result := ConfigUpdateResult{
				Success:           true,
				Message:           "Config preview is valid; resend the same payload with mode: \"apply\" and preview_id before expiry.",
				Changes:           changes,
				Databases:         availableDBs,
				Valid:             true,
				Applied:           false,
				Mode:              mode,
				PreviewID:         rec.ID,
				ExpiresAt:         rec.ExpiresAt.Format(time.RFC3339Nano),
				CatalogRevision:   expectedRev,
				ChangeSummaryJSON: rec.ChangeSummaryJSON,
				FindingsJSON:      rec.FindingsJSON,
				ErrorsJSON:        rec.ErrorsJSON,
			}
			impact.apply(&result)
			return ms.finishConfigUpdate(ctx, result)
		}

		persistedCore := cloneCoreConfig(stagedCore)
		if reloadPlan.mode == "source_scoped" {
			var persistFailure *ConfigUpdateResult
			commit := func() error {
				if failed := persist(&persistedCore); failed != nil {
					persistFailure = failed
					return fmt.Errorf("%s", failed.Message)
				}
				return nil
			}
			if err := ms.commitSourceScopedRuntime(&persistedCore, stage, reloadPlan, commit); err != nil {
				stage.close()
				if persistFailure != nil {
					return ms.finishConfigUpdate(ctx, *persistFailure)
				}
				errText := redactRuntimeError(err)
				result := ConfigUpdateResult{
					Success:   false,
					Message:   fmt.Sprintf("Config reload failed, changes not persisted: %s", errText),
					Changes:   changes,
					Errors:    append(errors, fmt.Sprintf("reload error: %s", errText)),
					Databases: availableDBs,
					Mode:      mode,
				}
				impact.apply(&result)
				result.Valid = false
				result.Applied = false
				result.CatalogRevision = expectedRev
				result.ChangeSummaryJSON = jsonStringValue(changes)
				result.ErrorsJSON = jsonStringValue(result.Errors)
				return ms.finishConfigUpdate(ctx, result)
			}
		} else {
			if failed := persist(&persistedCore); failed != nil {
				stage.close()
				return ms.finishConfigUpdate(ctx, *failed)
			}
			ms.commitStagedRuntime(persistedCore, stage)
		}
		// The live engine already serves the new config. The discovery
		// generation only caches schema for restarts and other replicas, and
		// on large catalogs it outlasts the caller's request deadline. It
		// starts when the handler returns, after every write of this update.
		refreshDiscovery = true
		if reloadPlan.mode == "source_scoped" {
			// commitSourceScopedRuntime refreshed the system catalog for the
			// changed sources.
			ms.service.recordCatalogRefreshRuntimeEvent(context.Background(), "source_scoped", reloadPlan.changedSources, "config mutation", nil)
		} else if err := ms.service.refreshCatalogAfterCoreConfigChange(oldCore, persistedCore, "config mutation"); err != nil {
			errors = append(errors, fmt.Sprintf("catalog refresh error: %s", redactRuntimeError(err)))
		}
		if ms.service.gj() != nil && ms.service.gj().SchemaReady() {
			if reloadPlan.mode == "source_scoped" {
				changes = append(changes, "configuration validated and runtime reloaded source-scoped")
			} else {
				changes = append(changes, "configuration validated and runtime reloaded transactionally")
			}
		}
	}
	if !coreChanged {
		impact = classifyConfigUpdateImpact(false, reloadPlan, mcpPatch != nil, servPatch != nil, servReload)
	}

	if mode == "preview" {
		findingsJSON := ms.stagedConfigSecurityFindingsJSON(conf)
		rec := ms.ensureConfigPreviewStore().put(configPreviewRecord{
			PatchHash:           patchHash,
			BaseCatalogRevision: expectedRev,
			BaseConfigRevision:  baseVersion,
			Caller:              caller,
			BaseSourceRevisions: baseSourceRevisions,
			ChangedSources:      reloadPlan.changedSources,
			ChangeSummaryJSON:   jsonStringValue(changes),
			FindingsJSON:        findingsJSON,
			ErrorsJSON:          "[]",
		})
		result := ConfigUpdateResult{
			Success:           true,
			Message:           "Config preview is valid; resend the same payload with mode: \"apply\" and preview_id before expiry.",
			Changes:           changes,
			Databases:         availableDBs,
			Valid:             true,
			Applied:           false,
			Mode:              mode,
			PreviewID:         rec.ID,
			ExpiresAt:         rec.ExpiresAt.Format(time.RFC3339Nano),
			CatalogRevision:   expectedRev,
			ChangeSummaryJSON: rec.ChangeSummaryJSON,
			FindingsJSON:      rec.FindingsJSON,
			ErrorsJSON:        rec.ErrorsJSON,
		}
		impact.apply(&result)
		return ms.finishConfigUpdate(ctx, result)
	}

	// Validate mode with no core changes (e.g. an mcp-only patch or a no-op
	// payload): report validity without touching the running config.
	if mode == "validate" {
		var findingsJSON string
		findingsJSON = ms.stagedConfigSecurityFindingsJSON(conf)
		result := ConfigUpdateResult{
			Success:           true,
			Message:           "Config is valid; validate mode never applies changes",
			Changes:           changes,
			Databases:         availableDBs,
			Valid:             true,
			Applied:           false,
			Mode:              mode,
			CatalogRevision:   ms.currentConfigCatalogRevision(ctx),
			ChangeSummaryJSON: jsonStringValue(changes),
			FindingsJSON:      findingsJSON,
			ErrorsJSON:        "[]",
		}
		impact.apply(&result)
		return ms.finishConfigUpdate(ctx, result)
	}

	if !coreChanged {
		if failed := persist(&stagedCore); failed != nil {
			return ms.finishConfigUpdate(ctx, *failed)
		}
	}

	if mcpPatch != nil && len(errors) == 0 {
		mcpChanges, err := ms.service.patchConf(func(next *Config) ([]string, error) {
			return applyMCPConfigPatch(next, mcpPatch)
		})
		if err != nil {
			errors = append(errors, err.Error())
		} else {
			changes = append(changes, mcpChanges...)
			ms.service.markCatalogChanged("config mutation")
		}
	}

	if servPatch != nil && len(errors) == 0 {
		_, _ = ms.service.patchConf(func(next *Config) ([]string, error) {
			applyServConfigPatch(next, servPatch)
			return nil, nil
		})
		if rawAgent, ok := servPatch["agent"].(map[string]any); ok {
			if _, rateLimitChanged := rawAgent["rate_limit"]; rateLimitChanged {
				// Validation above guarantees this update cannot fail. Apply it to
				// the existing limiter now so queued calls wake and re-evaluate the
				// hot limits without waiting for another agent request.
				_, _ = ms.service.providerAgentRateLimiter(ms.service.conf().Agent.RateLimit)
			}
		}
		ms.service.markCatalogChanged("config mutation")
		if servReload == servReloadRestart {
			changes = append(changes, "restart required for serv changes to take effect")
		}
	}

	if committedVersion != "" && len(errors) == 0 {
		ms.service.publishConfigRevision(committedVersion)
	}

	result := ConfigUpdateResult{
		Success:   len(errors) == 0,
		Message:   "Configuration updated and reloaded successfully",
		Changes:   changes,
		Errors:    errors,
		Databases: availableDBs,
		Mode:      mode,
	}
	result.Applied = len(errors) == 0 && mode == "apply"
	result.Valid = len(errors) == 0
	result.PreviewID = previewID
	result.CatalogRevision = ms.currentConfigCatalogRevision(ctx)
	result.ChangeSummaryJSON = jsonStringValue(changes)
	result.ErrorsJSON = jsonStringValue(errors)
	if result.Applied {
		ms.ensureConfigPreviewStore().delete(previewID)
	}
	impact.apply(&result)
	if snap, err := ms.service.catalogSnapshot(); err == nil && snap != nil {
		result.CatalogRevision = snap.Revision
	}

	if len(errors) > 0 {
		result.Message = "Configuration partially updated with some errors"
	}
	return ms.finishConfigUpdate(ctx, result)
}

func parseSourceConfigList(items []any) ([]core.SourceConfig, error) {
	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	var out []core.SourceConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func preserveProtectedReadOnlySources(sources []core.SourceConfig, protected map[string]bool) []string {
	var changes []string
	for i := range sources {
		if protected[canonicalSourcePolicyName(sources[i].Name)] && !sources[i].ReadOnly {
			sources[i].ReadOnly = true
			changes = append(changes, fmt.Sprintf("source %s: read_only preserved as true (tamper-protected)", sources[i].Name))
		}
	}
	return changes
}

func canonicalSourcePolicyName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Keep the identity enrichment query and trusted ID claims out of the
// editable surface. The same three lists are available to GraphQL and MCP.
func configIdentityLists(conf *core.Config) map[string][]string {
	id := conf.EffectiveIdentityConfig()
	return map[string][]string{
		"role_claims":  id.RoleClaims,
		"group_claims": id.GroupClaims,
		"admin_roles":  id.AdminRoles,
	}
}

func applyIdentityConfigPatch(conf *core.Config, raw any) error {
	patch, ok := raw.(map[string]any)
	if !ok || len(patch) == 0 {
		return fmt.Errorf("expected an object with role_claims, group_claims or admin_roles")
	}
	next := conf.Identity
	fields := map[string]*[]string{
		"role_claims":  &next.RoleClaims,
		"group_claims": &next.GroupClaims,
		"admin_roles":  &next.AdminRoles,
	}
	for _, key := range sortedKeys(patch) {
		dst, ok := fields[key]
		if !ok {
			return fmt.Errorf("unsupported setting %q", key)
		}
		data, err := json.Marshal(patch[key])
		var names []string
		if err != nil || json.Unmarshal(data, &names) != nil || len(names) == 0 {
			return fmt.Errorf("%s must be a non-empty array of names", key)
		}
		for i, name := range names {
			names[i] = strings.TrimSpace(name)
			if names[i] == "" {
				return fmt.Errorf("%s names must not be blank", key)
			}
		}
		*dst = names
	}
	conf.Identity = next
	return nil
}

func mergeConfigSection(current any, patch map[string]interface{}, out any) error {
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	base := make(map[string]any)
	if err := json.Unmarshal(data, &base); err != nil {
		return err
	}
	mergeJSONPatch(base, patch)
	data, err = json.Marshal(base)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func sourceConfigInputSchema(required []string) map[string]any {
	props := map[string]any{
		"name":              map[string]any{"type": "string", "description": "Source name"},
		"kind":              map[string]any{"type": "string", "enum": []string{"database", "code", "file", "api"}, "description": "External source kind"},
		"default":           map[string]any{"type": "boolean", "description": "Default source"},
		"type":              map[string]any{"type": "string", "description": "Database type"},
		"connection_string": map[string]any{"type": "string", "description": "Database connection string"},
		"host":              map[string]any{"type": "string", "description": "Database host"},
		"port":              map[string]any{"type": "number", "description": "Database port"},
		"dbname":            map[string]any{"type": "string", "description": "Database name"},
		"user":              map[string]any{"type": "string", "description": "Database user"},
		"password":          map[string]any{"type": "string", "description": "Database password"},
		"path":              map[string]any{"type": "string", "description": "Database/file path"},
		"schema":            map[string]any{"type": "string", "description": "Database schema"},
		"read_only":         map[string]any{"type": "boolean", "description": "Read-only source"},
		"infer_db_refs":     map[string]any{"type": "boolean", "description": "Infer database references"},
		"backend":           map[string]any{"type": "string", "description": "Filesystem backend"},
		"bucket":            map[string]any{"type": "string", "description": "Filesystem bucket"},
		"region":            map[string]any{"type": "string", "description": "Cloud region"},
		"endpoint":          map[string]any{"type": "string", "description": "Cloud endpoint"},
		"prefix":            map[string]any{"type": "string", "description": "Filesystem prefix"},
		"root":              map[string]any{"type": "string", "description": "Filesystem root"},

		"specs": map[string]any{
			"type": "object", "description": "OpenAPI spec configurations keyed by spec name",
			"additionalProperties": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"base_url":           map[string]any{"type": "string"},
					"timeout":            map[string]any{"type": "integer", "minimum": 0, "description": "Upstream timeout in nanoseconds (Go duration); YAML accepts values such as 5s"},
					"max_request_bytes":  map[string]any{"type": "integer", "minimum": 0},
					"max_response_bytes": map[string]any{"type": "integer", "minimum": 0},
					"operations": map[string]any{
						"type": "object",
						"additionalProperties": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"expose_as":             map[string]any{"type": "string"},
								"expose_mutation":       map[string]any{"type": "boolean"},
								"allowed_roles":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"retry_on_auth_failure": map[string]any{"type": "boolean"},
							},
						},
					},
				},
			},
		},
		"capabilities":             map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "boolean"}, "description": "Source capabilities"},
		"access":                   map[string]any{"type": "object", "description": "Source access policy"},
		"max_open_conns":           map[string]any{"type": "number", "description": "Maximum open connections"},
		"max_idle_conns":           map[string]any{"type": "number", "description": "Maximum idle connections"},
		"pool_size":                map[string]any{"type": "number", "description": "Pool size"},
		"max_connections":          map[string]any{"type": "number", "description": "Maximum connections"},
		"enable_tls":               map[string]any{"type": "boolean", "description": "Enable TLS"},
		"server_name":              map[string]any{"type": "string", "description": "TLS server name"},
		"server_cert":              map[string]any{"type": "string", "description": "TLS server certificate"},
		"client_cert":              map[string]any{"type": "string", "description": "TLS client certificate"},
		"client_key":               map[string]any{"type": "string", "description": "TLS client key"},
		"encrypt":                  map[string]any{"type": "boolean", "description": "MSSQL encrypt"},
		"trust_server_certificate": map[string]any{"type": "boolean", "description": "MSSQL trust server certificate"},
		"credentials_json":         map[string]any{"type": "string", "description": "BigQuery service account JSON"},
		"private_key_pem":          map[string]any{"type": "string", "description": "Snowflake private key PEM"},
		"key_passphrase":           map[string]any{"type": "string", "description": "Snowflake private key passphrase"},
	}
	return map[string]any{
		"type":                 "object",
		"required":             required,
		"properties":           props,
		"additionalProperties": true,
	}
}

func applySourceConfigMergePatches(existing []core.SourceConfig, patches []any) ([]core.SourceConfig, []string, error) {
	out := append([]core.SourceConfig{}, existing...)
	positions := make(map[string]int, len(out))
	for i, source := range out {
		name := strings.TrimSpace(source.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("existing source at index %d is missing name", i)
		}
		key := strings.ToLower(name)
		if _, ok := positions[key]; ok {
			return nil, nil, fmt.Errorf("duplicate existing source %q", name)
		}
		positions[key] = i
	}

	seenPatches := make(map[string]struct{}, len(patches))
	changes := make([]string, 0, len(patches))
	for i, item := range patches {
		patch, name, err := sourcePatchMap(item)
		if err != nil {
			return nil, nil, fmt.Errorf("[%d]: %w", i, err)
		}
		key := strings.ToLower(name)
		if _, ok := seenPatches[key]; ok {
			return nil, nil, fmt.Errorf("[%d]: duplicate source patch %q", i, name)
		}
		seenPatches[key] = struct{}{}

		pos, exists := positions[key]
		var base map[string]any
		if exists {
			base, err = sourceConfigMap(out[pos])
			if err != nil {
				return nil, nil, fmt.Errorf("[%d]: source %q: %w", i, name, err)
			}
		} else {
			if strings.TrimSpace(sourcePatchString(patch, "kind")) == "" {
				return nil, nil, fmt.Errorf("[%d]: new source %q requires kind", i, name)
			}
			base = make(map[string]any)
		}

		mergeJSONPatch(base, patch)
		base["name"] = name
		if strings.TrimSpace(sourcePatchString(base, "kind")) == "" {
			return nil, nil, fmt.Errorf("[%d]: source %q kind cannot be empty", i, name)
		}
		parsed, err := parseSourceConfigList([]any{base})
		if err != nil {
			return nil, nil, fmt.Errorf("[%d]: source %q: %w", i, name, err)
		}
		if len(parsed) != 1 {
			return nil, nil, fmt.Errorf("[%d]: source %q parsed to %d entries", i, name, len(parsed))
		}
		if exists {
			out[pos] = parsed[0]
			changes = append(changes, fmt.Sprintf("updated source: %s", name))
			continue
		}
		positions[key] = len(out)
		out = append(out, parsed[0])
		changes = append(changes, fmt.Sprintf("added source: %s", name))
	}

	return out, changes, nil
}

func removeSourceConfigs(existing []core.SourceConfig, names []any) ([]core.SourceConfig, []string, error) {
	remove := make(map[string]string, len(names))
	for i, item := range names {
		name, ok := item.(string)
		if !ok {
			return nil, nil, fmt.Errorf("[%d]: source name must be a string", i)
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, nil, fmt.Errorf("[%d]: source name is required", i)
		}
		key := strings.ToLower(name)
		if _, ok := remove[key]; !ok {
			remove[key] = name
		}
	}
	if len(remove) == 0 {
		return append([]core.SourceConfig{}, existing...), nil, nil
	}

	out := make([]core.SourceConfig, 0, len(existing))
	changes := make([]string, 0, len(remove))
	for _, source := range existing {
		key := strings.ToLower(strings.TrimSpace(source.Name))
		name, shouldRemove := remove[key]
		if !shouldRemove {
			out = append(out, source)
			continue
		}
		changes = append(changes, fmt.Sprintf("removed source: %s", name))
		delete(remove, key)
	}
	return out, changes, nil
}

func sourcePatchMap(item any) (map[string]any, string, error) {
	patch, ok := item.(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("source patch must be an object")
	}
	rawName, ok := patch["name"]
	if !ok {
		return nil, "", fmt.Errorf("source patch requires name")
	}
	name, ok := rawName.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil, "", fmt.Errorf("source patch name must be a non-empty string")
	}
	if patch["name"] == nil {
		return nil, "", fmt.Errorf("source patch name cannot be null")
	}
	cp := make(map[string]any, len(patch))
	for k, v := range patch {
		cp[k] = v
	}
	return cp, strings.TrimSpace(name), nil
}

func sourceConfigMap(source core.SourceConfig) (map[string]any, error) {
	data, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func sourcePatchString(m map[string]any, key string) string {
	value, ok := m[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func mergeJSONPatch(dst, patch map[string]any) {
	for key, value := range patch {
		if value == nil {
			delete(dst, key)
			continue
		}
		pm, patchIsMap := value.(map[string]any)
		dm, dstIsMap := dst[key].(map[string]any)
		if patchIsMap && dstIsMap {
			mergeJSONPatch(dm, pm)
			dst[key] = dm
			continue
		}
		dst[key] = value
	}
}

type sourceConfigPatch struct {
	Name   string                   `json:"name"`
	Access *sourceAccessConfigPatch `json:"access,omitempty"`
}

type sourceAccessConfigPatch struct {
	Read                   *string           `json:"read,omitempty"`
	Write                  *string           `json:"write,omitempty"`
	Delete                 *string           `json:"delete,omitempty"`
	NamespaceColumn        *string           `json:"namespace_column,omitempty"`
	OwnerColumn            *string           `json:"owner_column,omitempty"`
	MissingNamespaceColumn *string           `json:"missing_namespace_column,omitempty"`
	PublicTablesAdd        []string          `json:"public_tables_add,omitempty"`
	PublicTablesRemove     []string          `json:"public_tables_remove,omitempty"`
	AdminTablesAdd         []string          `json:"admin_tables_add,omitempty"`
	AdminTablesRemove      []string          `json:"admin_tables_remove,omitempty"`
	BlockedTablesAdd       []string          `json:"blocked_tables_add,omitempty"`
	BlockedTablesRemove    []string          `json:"blocked_tables_remove,omitempty"`
	RootsSet               map[string]string `json:"roots_set,omitempty"`
	RootsRemove            []string          `json:"roots_remove,omitempty"`
}

func applySourceAccessConfigPatches(conf *core.Config, items []any, managedArtifactStore bool) ([]string, error) {
	if conf == nil {
		return nil, fmt.Errorf("config is nil")
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("at least one source patch is required")
	}
	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	var patches []sourceConfigPatch
	if err := json.Unmarshal(data, &patches); err != nil {
		return nil, err
	}
	if len(patches) == 0 {
		return nil, fmt.Errorf("at least one source patch is required")
	}

	exact := make(map[string]int, len(conf.Sources))
	folded := make(map[string][]string, len(conf.Sources))
	for i, source := range conf.Sources {
		name := strings.TrimSpace(source.Name)
		if name == "" {
			continue
		}
		if _, exists := exact[name]; exists {
			return nil, fmt.Errorf("duplicate configured source name %q", name)
		}
		exact[name] = i
		key := strings.ToLower(name)
		folded[key] = append(folded[key], name)
	}

	seenPatch := make(map[string]struct{}, len(patches))
	var changes []string
	for _, patch := range patches {
		name := strings.TrimSpace(patch.Name)
		if name == "" {
			return changes, fmt.Errorf("source patch name is required")
		}
		if _, exists := seenPatch[name]; exists {
			return changes, fmt.Errorf("duplicate source patch for %q", name)
		}
		seenPatch[name] = struct{}{}

		idx, ok := exact[name]
		if !ok {
			matches := folded[strings.ToLower(name)]
			switch len(matches) {
			case 0:
				return changes, fmt.Errorf("source %q is not configured", name)
			case 1:
				return changes, fmt.Errorf("source %q is not configured; source names must match exactly (did you mean %q?)", name, matches[0])
			default:
				return changes, fmt.Errorf("source %q is ambiguous; configured source names differ only by case: %s", name, strings.Join(matches, ", "))
			}
		}

		if patch.Access == nil {
			continue
		}
		source := &conf.Sources[idx]
		patchChanges, err := applySourceAccessPatch(source, *patch.Access)
		if err != nil {
			return changes, fmt.Errorf("%s.access: %w", name, err)
		}
		changes = append(changes, patchChanges...)
	}
	if err := validateSourceConfig(managedArtifactStore, conf); err != nil {
		return changes, err
	}
	sort.Strings(changes)
	return changes, nil
}

func applySourceAccessPatch(source *core.SourceConfig, patch sourceAccessConfigPatch) ([]string, error) {
	var changes []string
	setMode := func(label string, ptr *string, valid func(string) bool) error {
		if ptr == nil {
			return nil
		}
		mode := strings.ToLower(strings.TrimSpace(*ptr))
		if mode == "" {
			return fmt.Errorf("%s must not be empty", label)
		}
		if !valid(mode) {
			return fmt.Errorf("%s: unsupported access mode %q", label, *ptr)
		}
		switch label {
		case "read":
			source.Access.Read = mode
		case "write":
			source.Access.Write = mode
		case "delete":
			source.Access.Delete = mode
		}
		changes = append(changes, fmt.Sprintf("updated source %s access.%s", source.Name, label))
		return nil
	}
	if err := setMode("read", patch.Read, validSourcePatchReadMode); err != nil {
		return changes, err
	}
	if err := setMode("write", patch.Write, validSourcePatchWriteMode); err != nil {
		if patch.Write != nil && strings.EqualFold(strings.TrimSpace(*patch.Write), core.AccessModePublic) {
			return changes, fmt.Errorf("write: public write is not supported")
		}
		return changes, err
	}
	if err := setMode("delete", patch.Delete, validSourcePatchWriteMode); err != nil {
		if patch.Delete != nil && strings.EqualFold(strings.TrimSpace(*patch.Delete), core.AccessModePublic) {
			return changes, fmt.Errorf("delete: public delete is not supported")
		}
		return changes, err
	}
	if patch.NamespaceColumn != nil {
		value := strings.TrimSpace(*patch.NamespaceColumn)
		if value == "" {
			return changes, fmt.Errorf("namespace_column must not be empty")
		}
		source.Access.NamespaceColumn = value
		changes = append(changes, fmt.Sprintf("updated source %s access.namespace_column", source.Name))
	}
	if patch.OwnerColumn != nil {
		value := strings.TrimSpace(*patch.OwnerColumn)
		if value == "" {
			return changes, fmt.Errorf("owner_column must not be empty")
		}
		source.Access.OwnerColumn = value
		changes = append(changes, fmt.Sprintf("updated source %s access.owner_column", source.Name))
	}
	if patch.MissingNamespaceColumn != nil {
		value := strings.ToLower(strings.TrimSpace(*patch.MissingNamespaceColumn))
		switch value {
		case core.MissingNamespaceBlock, core.MissingNamespaceAllow:
			source.Access.MissingNamespaceColumn = value
			changes = append(changes, fmt.Sprintf("updated source %s access.missing_namespace_column", source.Name))
		default:
			return changes, fmt.Errorf("missing_namespace_column: unsupported behavior %q", *patch.MissingNamespaceColumn)
		}
	}
	classChanges, err := applySourceClassificationPatch(source, patch)
	if err != nil {
		return changes, err
	}
	changes = append(changes, classChanges...)

	if len(patch.RootsSet) != 0 || len(patch.RootsRemove) != 0 {
		return changes, fmt.Errorf("roots_set and roots_remove were removed from source_patches; use system.root_access")
	}
	return changes, nil
}

func validSourcePatchReadMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case core.AccessModeBlocked, core.AccessModePublic, core.AccessModeAuthenticated, core.AccessModeAccount, core.AccessModeOwner, core.AccessModeAdmin:
		return true
	default:
		return false
	}
}

func validSourcePatchWriteMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case core.AccessModeBlocked, core.AccessModeAuthenticated, core.AccessModeAccount, core.AccessModeOwner, core.AccessModeAdmin:
		return true
	default:
		return false
	}
}

func applySourceClassificationPatch(source *core.SourceConfig, patch sourceAccessConfigPatch) ([]string, error) {
	adds := map[string][]string{
		"public_tables":  patch.PublicTablesAdd,
		"admin_tables":   patch.AdminTablesAdd,
		"blocked_tables": patch.BlockedTablesAdd,
	}
	removes := map[string][]string{
		"public_tables":  patch.PublicTablesRemove,
		"admin_tables":   patch.AdminTablesRemove,
		"blocked_tables": patch.BlockedTablesRemove,
	}
	addTargets := make(map[string]string)
	for group, values := range adds {
		seen, err := normalizedStringSet(values)
		if err != nil {
			return nil, fmt.Errorf("%s_add: %w", group, err)
		}
		for table := range seen {
			key := strings.ToLower(table)
			if other, exists := addTargets[key]; exists && other != group {
				return nil, fmt.Errorf("table %q appears in multiple classification add lists (%s, %s)", table, other, group)
			}
			addTargets[key] = group
		}
	}

	var changes []string
	for group, values := range removes {
		set, err := normalizedStringSet(values)
		if err != nil {
			return changes, fmt.Errorf("%s_remove: %w", group, err)
		}
		for table := range set {
			switch group {
			case "public_tables":
				source.Access.PublicTables = removeStringFold(source.Access.PublicTables, table)
			case "admin_tables":
				source.Access.AdminTables = removeStringFold(source.Access.AdminTables, table)
			case "blocked_tables":
				source.Access.BlockedTables = removeStringFold(source.Access.BlockedTables, table)
			}
			changes = append(changes, fmt.Sprintf("removed %s from source %s access.%s", table, source.Name, group))
		}
	}
	for group, values := range adds {
		set, err := normalizedStringSet(values)
		if err != nil {
			return changes, fmt.Errorf("%s_add: %w", group, err)
		}
		for table := range set {
			source.Access.PublicTables = removeStringFold(source.Access.PublicTables, table)
			source.Access.AdminTables = removeStringFold(source.Access.AdminTables, table)
			source.Access.BlockedTables = removeStringFold(source.Access.BlockedTables, table)
			switch group {
			case "public_tables":
				source.Access.PublicTables = appendUniqueFold(source.Access.PublicTables, table)
			case "admin_tables":
				source.Access.AdminTables = appendUniqueFold(source.Access.AdminTables, table)
			case "blocked_tables":
				source.Access.BlockedTables = appendUniqueFold(source.Access.BlockedTables, table)
			}
			changes = append(changes, fmt.Sprintf("added %s to source %s access.%s", table, source.Name, group))
		}
	}
	return changes, nil
}

func normalizedStringSet(values []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, fmt.Errorf("values must not be empty")
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out[value] = struct{}{}
	}
	return out, nil
}

func appendUniqueFold(values []string, value string) []string {
	for _, existing := range values {
		if strings.EqualFold(existing, value) {
			return values
		}
	}
	return append(values, value)
}

func removeStringFold(values []string, value string) []string {
	out := values[:0]
	for _, existing := range values {
		if strings.EqualFold(existing, value) {
			continue
		}
		out = append(out, existing)
	}
	return out
}

func parseRelationshipConfigList(items []any) ([]core.RelationshipConfig, error) {
	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	var out []core.RelationshipConfig
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// mcpPatchKeys enumerates the settings that can change through gj_config.
var mcpPatchKeys = []string{"allow_dev_tools", "allow_raw_queries", "allow_schema_reload", "allow_schema_updates", "allow_workflow_updates"}

func validateMCPConfigPatch(patch map[string]interface{}) ([]string, error) {
	var changes []string
	for key, value := range patch {
		if !slices.Contains(mcpPatchKeys, key) {
			return changes, fmt.Errorf("unsupported mcp config key: %s; a gj_config change can set mcp.%s, and other mcp settings require an installation configuration update", key, strings.Join(mcpPatchKeys, ", mcp."))
		}
		if _, ok := value.(bool); !ok {
			return changes, fmt.Errorf("mcp.%s must be boolean", key)
		}
		changes = append(changes, "updated mcp."+key)
	}
	sort.Strings(changes)
	return changes, nil
}

func applyMCPConfigPatch(conf *Config, patch map[string]interface{}) ([]string, error) {
	changes, err := validateMCPConfigPatch(patch)
	if err != nil {
		return changes, err
	}
	for key, value := range patch {
		v := value.(bool)
		switch key {
		case "allow_workflow_updates":
			conf.MCP.AllowWorkflowUpdates = v
		case "allow_schema_reload":
			conf.MCP.AllowSchemaReload = v
		case "allow_schema_updates":
			conf.MCP.AllowSchemaUpdates = v
		case "allow_dev_tools":
			conf.MCP.AllowDevTools = v
		case "allow_raw_queries":
			conf.MCP.AllowRawQueries = v
		}
	}
	return changes, nil
}

// Serv-config patching lets the runtime config machinery reach server-side
// settings (serv.Config), not just the compiler core. The writable set is a
// deliberately small v1 allowlist; secret-bearing sections (auth, redis,
// uploads) stay read-only on gj_config until secret-ref handling lands.
const (
	servReloadHot     = "hot"     // read live, effective immediately
	servReloadRestart = "restart" // persisted, effective after a restart
)

// servWritableReload maps each writable serv key to how a change takes effect.
var servWritableReload = map[string]string{
	"agent":         servReloadHot, // the agent runtime reads config per request
	"log_level":     servReloadRestart,
	"log_format":    servReloadRestart,
	"web_ui":        servReloadRestart,
	"http_compress": servReloadRestart,
	"server_timing": servReloadRestart,
	"rate_limiter":  servReloadRestart,
}

// agentWritableFields is the subset of agent settings safe to change at
// runtime. enabled stays structural: it gates startup wiring (routes, the MCP
// tool). The model source — provider, base_url and the key source — is hot:
// every request builds its client from the live config, so a change applies
// to the next request without a schema reload.
var agentWritableFields = map[string]bool{
	"model": true, "max_steps": true, "timeout_seconds": true,
	"provider": true, "base_url": true, "api_key_env": true,
	"structured_output_mode": true,
	"service_tier":           true,
	"read_only":              true, "return_trace": true,
	"seed_limit": true, "catalog_default_limit": true,
	"rate_limit": true,
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func strInSet(s string, allowed ...string) bool {
	for _, a := range allowed {
		if s == a {
			return true
		}
	}
	return false
}

// validateServConfigPatchFor validates a serv patch against the live config:
// agent changes are checked as the config they produce, so a patch that would
// leave the agent unable to build a client is refused before it applies.
func validateServConfigPatchFor(conf *Config, patch map[string]any) (changes []string, reload string, err error) {
	reload = servReloadHot
	for _, key := range sortedKeys(patch) {
		cls, ok := servWritableReload[key]
		if !ok {
			return nil, "", fmt.Errorf("serv: %q is not a writable server setting; writable keys: %s", key, strings.Join(sortedKeys(servWritableReload), ", "))
		}
		switch key {
		case "agent":
			m, ok := patch[key].(map[string]any)
			if !ok {
				return nil, "", fmt.Errorf("serv.agent must be an object")
			}
			if _, removed := m["sampling"]; removed {
				return nil, "", fmt.Errorf("serv.agent.sampling was removed: configure GraphJin-owned agent.provider, agent.model, and agent.api_key_env credentials")
			}
			for f := range m {
				if !agentWritableFields[f] {
					return nil, "", fmt.Errorf("serv.agent.%s is not writable; writable agent fields: %s", f, strings.Join(sortedKeys(agentWritableFields), ", "))
				}
			}
			if mode, ok := m["structured_output_mode"]; ok {
				value, ok := mode.(string)
				if !ok {
					return nil, "", fmt.Errorf("serv.agent.structured_output_mode must be a string")
				}
				if err := gjagent.ValidateStructuredOutputMode(value); err != nil {
					return nil, "", err
				}
			}
			if serviceTier, ok := m["service_tier"]; ok {
				value, ok := serviceTier.(string)
				if !ok {
					return nil, "", fmt.Errorf("serv.agent.service_tier must be a string")
				}
				if err := gjagent.ValidateServiceTier(value); err != nil {
					return nil, "", err
				}
			}
			if err := validateAgentModelSourcePatch(conf, m); err != nil {
				return nil, "", err
			}
			if raw, exists := m["rate_limit"]; exists {
				rateLimit, ok := raw.(map[string]any)
				if !ok {
					return nil, "", fmt.Errorf("serv.agent.rate_limit must be an object")
				}
				for field := range rateLimit {
					if !strInSet(field, "requests_per_minute", "tokens_per_minute") {
						return nil, "", fmt.Errorf("serv.agent.rate_limit.%s is not writable; writable fields: requests_per_minute, tokens_per_minute", field)
					}
				}
				config := gjagent.RateLimitConfig{}
				var valid bool
				if value, exists := rateLimit["requests_per_minute"]; exists {
					config.RequestsPerMinute, valid = configExactInt(value)
					if !valid {
						return nil, "", fmt.Errorf("serv.agent.rate_limit.requests_per_minute must be an integer")
					}
				}
				if value, exists := rateLimit["tokens_per_minute"]; exists {
					config.TokensPerMinute, valid = configExactInt(value)
					if !valid {
						return nil, "", fmt.Errorf("serv.agent.rate_limit.tokens_per_minute must be an integer")
					}
				}
				if err := config.Validate(); err != nil {
					return nil, "", err
				}
			}
			changes = append(changes, "updated serv.agent")
		case "log_level":
			if s, ok := patch[key].(string); !ok || !strInSet(s, "debug", "error", "warn", "info") {
				return nil, "", fmt.Errorf("serv.log_level must be one of debug, error, warn, info")
			}
			changes = append(changes, "updated serv.log_level")
		case "log_format":
			if s, ok := patch[key].(string); !ok || !strInSet(s, "auto", "json", "simple") {
				return nil, "", fmt.Errorf("serv.log_format must be one of auto, json, simple")
			}
			changes = append(changes, "updated serv.log_format")
		case "web_ui", "http_compress", "server_timing":
			if _, ok := patch[key].(bool); !ok {
				return nil, "", fmt.Errorf("serv.%s must be a boolean", key)
			}
			changes = append(changes, "updated serv."+key)
		case "rate_limiter":
			m, ok := patch[key].(map[string]any)
			if !ok {
				return nil, "", fmt.Errorf("serv.rate_limiter must be an object")
			}
			for f := range m {
				if !strInSet(f, "rate", "bucket", "ip_header") {
					return nil, "", fmt.Errorf("serv.rate_limiter.%s is not writable; writable fields: bucket, ip_header, rate", f)
				}
			}
			changes = append(changes, "updated serv.rate_limiter")
		}
		if cls == servReloadRestart {
			reload = servReloadRestart
		}
	}
	return changes, reload, nil
}

// applyServConfigPatch mutates conf.Serv in place. It assumes the patch already
// passed validateServConfigPatch, so it coerces defensively but does not
// re-report type errors.
func applyServConfigPatch(conf *Config, patch map[string]any) {
	for key, raw := range patch {
		switch key {
		case "agent":
			applyAgentConfigPatch(&conf.Serv.Agent, raw.(map[string]any), conf)
		case "log_level":
			conf.Serv.LogLevel, _ = raw.(string)
		case "log_format":
			conf.Serv.LogFormat, _ = raw.(string)
		case "web_ui":
			conf.Serv.WebUI, _ = raw.(bool)
		case "http_compress":
			conf.Serv.HTTPGZip, _ = raw.(bool)
		case "server_timing":
			conf.Serv.ServerTiming, _ = raw.(bool)
		case "rate_limiter":
			applyRateLimiterPatch(&conf.Serv.RateLimiter, raw.(map[string]any))
		}
	}
}

// runtimeAPIKeyEnvPattern is what a runtime write may name as the key
// variable. A gj_config write together
// with base_url could otherwise send any secret in the process environment
// (a database password, a JWT signing key) to a server of the writer's choice.
var runtimeAPIKeyEnvPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*_API_KEY$`)

// validateAgentModelSourcePatch limits credential selection during hot updates.
func validateAgentModelSourcePatch(conf *Config, m map[string]any) error {
	str := func(field string) (string, bool, error) {
		raw, exists := m[field]
		if !exists {
			return "", false, nil
		}
		value, ok := raw.(string)
		if !ok {
			return "", true, fmt.Errorf("serv.agent.%s must be a string", field)
		}
		return strings.TrimSpace(value), true, nil
	}
	provider, hasProvider, err := str("provider")
	if err != nil {
		return err
	}
	if hasProvider && (provider == "" || strings.ContainsAny(provider, " \t\r\n")) {
		return fmt.Errorf("serv.agent.provider must be a non-empty Ax deployment profile name")
	}
	baseURL, _, err := str("base_url")
	if err != nil {
		return err
	}
	if baseURL != "" {
		u, perr := url.Parse(baseURL)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("serv.agent.base_url must be an absolute http or https URL")
		}
		if u.User != nil {
			return fmt.Errorf("serv.agent.base_url must not carry credentials; use api_key_env")
		}
	}
	keyEnv, hasKeyEnv, err := str("api_key_env")
	if err != nil {
		return err
	}
	if hasKeyEnv && !runtimeAPIKeyEnvPattern.MatchString(keyEnv) {
		return fmt.Errorf("serv.agent.api_key_env must name a provider key variable ending in _API_KEY")
	}
	if conf == nil || !(hasProvider || hasKeyEnv) {
		return nil
	}
	// Check the agent config the patch produces: a provider switch must still
	// satisfy the lead's own-key rule.
	next := conf.Agent
	applyAgentConfigPatch(&next, m, conf)
	return next.ValidateLead()
}

func applyAgentConfigPatch(a *AgentConfig, m map[string]any, conf *Config) {
	if v, ok := m["model"].(string); ok {
		a.Model = v
	}
	if v, ok := m["provider"].(string); ok {
		a.Provider = strings.TrimSpace(v)
	}
	if v, ok := m["base_url"].(string); ok {
		a.BaseURL = strings.TrimSpace(v)
	}
	if v, ok := m["api_key_env"].(string); ok {
		a.APIKeyEnv = strings.TrimSpace(v)
	}
	if v, ok := m["structured_output_mode"].(string); ok {
		a.StructuredOutputMode = gjagent.EffectiveStructuredOutputMode(v)
	}
	if v, ok := m["service_tier"].(string); ok {
		a.ServiceTier = gjagent.EffectiveServiceTier(v)
	}
	if v, ok := configInt(m["max_steps"]); ok {
		a.MaxSteps = v
	}
	if v, ok := configInt(m["timeout_seconds"]); ok {
		a.TimeoutSeconds = v
	}
	if v, ok := configInt(m["seed_limit"]); ok {
		a.SeedLimit = v
	}
	if v, ok := configInt(m["catalog_default_limit"]); ok {
		a.CatalogDefaultLimit = v
	}
	if v, ok := m["read_only"].(bool); ok {
		a.ReadOnly = v
	}
	if v, ok := m["return_trace"].(bool); ok {
		a.ReturnTrace = v
	}
	if raw, ok := m["rate_limit"].(map[string]any); ok {
		if v, ok := configExactInt(raw["requests_per_minute"]); ok {
			a.RateLimit.RequestsPerMinute = v
		}
		if v, ok := configExactInt(raw["tokens_per_minute"]); ok {
			a.RateLimit.TokensPerMinute = v
		}
	}
}

func applyRateLimiterPatch(r *RateLimiter, m map[string]any) {
	if v, ok := m["rate"].(float64); ok {
		r.Rate = v
	}
	if v, ok := configInt(m["bucket"]); ok {
		r.Bucket = v
	}
	if v, ok := m["ip_header"].(string); ok {
		r.IPHeader = v
	}
}

// configInt coerces a JSON number (float64) or int into an int.
func configInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func configExactInt(v any) (int, bool) {
	n, ok := configInt(v)
	if !ok {
		return 0, false
	}
	if f, ok := v.(float64); ok && f != float64(n) {
		return 0, false
	}
	return n, true
}

// parseTableConfig parses a table config from a map
func parseTableConfig(m map[string]any) (core.Table, error) {
	var table core.Table

	if name, ok := m["name"].(string); ok && name != "" {
		table.Name = name
	} else {
		return table, fmt.Errorf("table name is required")
	}

	if _, ok := m["database"]; ok {
		return table, fmt.Errorf("tables[%q]: use source instead of database", table.Name)
	}
	if source, ok := m["source"].(string); ok {
		table.Source = source
	}
	if readOnly, ok := m["read_only"].(bool); ok {
		table.ReadOnly = readOnly
	}
	if schema, ok := m["schema"].(string); ok {
		table.Schema = schema
	}
	if t, ok := m["type"].(string); ok {
		table.Type = t
	}

	if bl, ok := m["blocklist"].([]any); ok {
		for _, item := range bl {
			if s, ok := item.(string); ok {
				table.Blocklist = append(table.Blocklist, s)
			}
		}
	}

	if cols, ok := m["columns"].([]any); ok {
		for _, colAny := range cols {
			if colMap, ok := colAny.(map[string]any); ok {
				col := core.Column{}
				if name, ok := colMap["name"].(string); ok {
					col.Name = name
				}
				if t, ok := colMap["type"].(string); ok {
					col.Type = t
				}
				if primary, ok := colMap["primary"].(bool); ok {
					col.Primary = primary
				}
				if array, ok := colMap["array"].(bool); ok {
					col.Array = array
				}
				if ft, ok := colMap["full_text"].(bool); ok {
					col.FullText = ft
				}
				if fk, ok := colMap["related_to"].(string); ok {
					col.ForeignKey = fk
				}
				table.Columns = append(table.Columns, col)
			}
		}
	}

	if orderBy, ok := m["order_by"].(map[string]any); ok {
		table.OrderBy = make(map[string][]string)
		for key, val := range orderBy {
			if arr, ok := val.([]any); ok {
				for _, item := range arr {
					if s, ok := item.(string); ok {
						table.OrderBy[key] = append(table.OrderBy[key], s)
					}
				}
			}
		}
	}

	return table, nil
}

// parseRoleConfig parses a role config from a map
func parseRoleConfig(m map[string]any) (core.Role, error) {
	var role core.Role

	if name, ok := m["name"].(string); ok && name != "" {
		role.Name = name
	} else {
		return role, fmt.Errorf("role name is required")
	}

	if comment, ok := m["comment"].(string); ok {
		role.Comment = comment
	}
	if match, ok := m["match"].(string); ok {
		role.Match = match
	}

	if _, ok := m["tables"]; ok {
		return role, fmt.Errorf("roles[%q].tables was removed. Use sources[].access", role.Name)
	}
	return role, nil
}

// parseFunctionConfig parses a function config from a map
func parseFunctionConfig(m map[string]any) (core.Function, error) {
	var fn core.Function

	if name, ok := m["name"].(string); ok && name != "" {
		fn.Name = name
	} else {
		return fn, fmt.Errorf("function name is required")
	}

	if schema, ok := m["schema"].(string); ok {
		fn.Schema = schema
	}
	if rt, ok := m["return_type"].(string); ok {
		fn.ReturnType = rt
	}

	return fn, nil
}

// parseResolverConfig parses a resolver config from a map
func parseResolverConfig(m map[string]any) (core.ResolverConfig, error) {
	var rc core.ResolverConfig

	if name, ok := m["name"].(string); ok && name != "" {
		rc.Name = name
	} else {
		return rc, fmt.Errorf("resolver name is required")
	}

	if t, ok := m["type"].(string); ok && t != "" {
		if !strings.EqualFold(t, "remote_api") {
			return rc, fmt.Errorf("invalid resolver type: %s (must be 'remote_api')", t)
		}
		rc.Type = t
	} else {
		return rc, fmt.Errorf("resolver type is required")
	}

	if table, ok := m["table"].(string); ok && table != "" {
		rc.Table = table
	} else {
		return rc, fmt.Errorf("resolver table is required")
	}

	if column, ok := m["column"].(string); ok {
		rc.Column = column
	}
	if schema, ok := m["schema"].(string); ok {
		rc.Schema = schema
	}
	if stripPath, ok := m["strip_path"].(string); ok {
		rc.StripPath = stripPath
	}

	// Build Props map from url, debug, pass_headers, set_headers
	props := make(core.ResolverProps)

	if url, ok := m["url"].(string); ok && url != "" {
		props["url"] = url
	}
	if debug, ok := m["debug"].(bool); ok {
		props["debug"] = debug
	}
	if passHeaders, ok := m["pass_headers"].([]any); ok {
		var headers []string
		for _, h := range passHeaders {
			if s, ok := h.(string); ok {
				headers = append(headers, s)
			}
		}
		if len(headers) > 0 {
			props["pass_headers"] = headers
		}
	}
	if setHeaders, ok := m["set_headers"].([]any); ok {
		headerMap := make(map[string]string)
		for _, sh := range setHeaders {
			if shMap, ok := sh.(map[string]any); ok {
				name, _ := shMap["name"].(string)
				value, _ := shMap["value"].(string)
				if name != "" {
					headerMap[name] = value
				}
			}
		}
		if len(headerMap) > 0 {
			props["set_headers"] = headerMap
		}
	}

	if len(props) > 0 {
		rc.Props = props
	}

	return rc, nil
}

type stagedRuntimeState struct {
	dbs               map[string]*sql.DB
	managedDBs        map[string]managedDB
	runtimeCore       *core.Config
	metadataDB        string
	managedArtifactDB string
	systemNanoDB      *core.NanoDB
	gj                *core.GraphJin
	availableDBs      []string
	newConnections    map[string]*sql.DB
	schemaNotReady    bool
}

func (ms *mcpServer) initStagedSystemNano(stagedCore *core.Config, stage *stagedRuntimeState) error {
	if ms == nil || ms.service == nil || stagedCore == nil || stage == nil || stage.runtimeCore == nil {
		return nil
	}
	scopedConf := *ms.service.conf()
	scopedConf.Core = *stagedCore
	roots := registeredSystemRoots(&scopedConf)
	if len(roots) == 0 {
		stage.metadataDB = ""
		stage.systemNanoDB = nil
		return nil
	}
	metadataDB := allocateRuntimeDatabaseName(internalSystemDatabaseBase, stagedCore, stage.runtimeCore, stage.dbs)
	rows := make(map[string][]core.NanoRow, len(roots))
	if ms.service.systemNanoDB() != nil {
		if current := ms.service.systemNanoDB().Snapshot(); current != nil {
			for _, root := range roots {
				if currentRows, ok := current.Rows("", root); ok {
					rows[root] = currentRows
				}
			}
		}
	}
	nano, err := core.NewNanoDB(systemNanoSnapshotForRoots("", rows, roots))
	if err != nil {
		return err
	}
	stage.metadataDB = metadataDB
	stage.systemNanoDB = nano
	if stage.runtimeCore.Resolved.Databases == nil {
		stage.runtimeCore.Resolved.Databases = make(map[string]core.DatabaseConfig)
	}
	stage.runtimeCore.Resolved.Databases[metadataDB] = core.DatabaseConfig{Type: "nanodb", ReadOnly: true}
	injectSystemNanoTablesInto(&scopedConf, stage.runtimeCore, metadataDB)
	applySystemRoleQueryDefaults(&scopedConf, stage.runtimeCore, metadataDB)
	if stagedCore.CatalogEnabled() {
		codeDBs := ms.service.selectedCodeSQLDatabasesFor(stagedCore, stage.managedDBs)
		if len(codeDBs) == 1 {
			injectMetadataCodeRelationships(stage.runtimeCore, metadataDB, codeDBs[0])
		} else if len(codeDBs) > 1 {
			ms.service.log.Warnf("metadata auto_code_relations skipped: multiple CodeSQL databases selected: %s", strings.Join(codeDBs, ", "))
		}
	}
	return nil
}

// injectStagedInternalStoreRole gives the staged runtime the internal role
// GraphJin reads and writes its own store with, as startup does. Without it
// every store read and write (approvals, watches, artifacts, threads) failed
// after a reload until the server restarted.
func (ms *mcpServer) injectStagedInternalStoreRole(stagedCore *core.Config, stage *stagedRuntimeState) {
	if ms == nil || ms.service == nil || stagedCore == nil || stage == nil || stage.runtimeCore == nil {
		return
	}
	scopedConf := *ms.service.conf()
	scopedConf.Core = *stagedCore
	scoped := seedRuntime(&graphjinService{

		log: ms.service.log,
	}, runtimeSnapshot{conf: &scopedConf, runtimeCore: stage.runtimeCore, dbs: stage.dbs, managedDBs: stage.managedDBs, metadataDB: stage.metadataDB, managedArtifactDB: stage.managedArtifactDB})
	scoped.injectInternalStoreRole()
}

func (ms *mcpServer) attachStagedManagedArtifactStore(stagedCore *core.Config, stage *stagedRuntimeState) {
	if ms == nil || ms.service == nil || stagedCore == nil || stage == nil || stage.runtimeCore == nil ||
		!ms.service.conf().managedArtifactStore || !stagedCore.Artifacts.Enabled {
		return
	}
	oldName := ms.service.managedArtifactDB()
	db := ms.service.dbs()[oldName]
	if oldName == "" || db == nil {
		return
	}
	if stage.dbs[oldName] == db {
		delete(stage.dbs, oldName)
	}
	delete(stage.runtimeCore.Resolved.Databases, oldName)
	name := allocateRuntimeDatabaseName(internalArtifactDatabaseBase, stagedCore, stage.runtimeCore, stage.dbs)
	dbConf := core.DatabaseConfig{Type: "sqlite", MaxOpenConns: 1, MaxIdleConns: 1}
	if ms.service.runtimeCore() != nil {
		if current, ok := ms.service.runtimeCore().Resolved.Databases[oldName]; ok {
			dbConf = current
		}
	}
	stage.dbs[name] = db
	stage.runtimeCore.Resolved.Databases[name] = dbConf
	stage.runtimeCore.Artifacts.Source = name
	stage.managedArtifactDB = name
}

func (ms *mcpServer) stagedCoreOptions(stagedCore *core.Config, stage *stagedRuntimeState) []core.Option {
	scopedConf := *ms.service.conf()
	scopedConf.Core = *stagedCore
	return ms.service.buildCoreOptionsForState(stage.dbs, stage.managedDBs, &scopedConf, stage.metadataDB, stage.managedArtifactDB, stage.systemNanoDB)
}

func (st *stagedRuntimeState) close() {
	if st.gj != nil {
		st.gj.Close()
	}
	closedManaged := make(map[string]struct{})
	for name, managed := range st.managedDBs {
		if managed.handle != nil {
			if st.newConnections[name] != managed.handle.DB {
				continue
			}
			managed.handle.Close() //nolint:errcheck
			closedManaged[name] = struct{}{}
		}
	}
	for name, db := range st.newConnections {
		if _, ok := closedManaged[name]; ok {
			continue
		}
		if db != nil {
			db.Close() //nolint:errcheck
		}
	}
}

func cloneCoreConfig(src core.Config) core.Config {
	dst := src

	if src.Resolved.Databases != nil {
		dst.Resolved.Databases = make(map[string]core.DatabaseConfig, len(src.Resolved.Databases))
		for name, dbConf := range src.Resolved.Databases {
			dst.Resolved.Databases[name] = dbConf
		}
	}
	if src.Sources != nil {
		dst.Sources = append([]core.SourceConfig{}, src.Sources...)
		for i := range dst.Sources {
			dst.Sources[i].Access = cloneSourceAccessConfig(src.Sources[i].Access)
			if src.Sources[i].Capabilities != nil {
				dst.Sources[i].Capabilities = make(map[string]bool, len(src.Sources[i].Capabilities))
				for name, value := range src.Sources[i].Capabilities {
					dst.Sources[i].Capabilities[name] = value
				}
			}
			if src.Sources[i].Specs != nil {
				dst.Sources[i].Specs = make(map[string]openapi.SpecConfig, len(src.Sources[i].Specs))
				for name, spec := range src.Sources[i].Specs {
					dst.Sources[i].Specs[name] = spec.Clone()
				}
			}
		}
	}
	if src.Resolved.OpenAPI != nil {
		dst.Resolved.OpenAPI = make(map[string]openapi.SpecConfig, len(src.Resolved.OpenAPI))
		for name, spec := range src.Resolved.OpenAPI {
			dst.Resolved.OpenAPI[name] = spec.Clone()
		}
	}
	if src.System.Capabilities != nil {
		dst.System.Capabilities = make(map[string]bool, len(src.System.Capabilities))
		for key, value := range src.System.Capabilities {
			dst.System.Capabilities[key] = value
		}
	}
	if src.System.RootAccess != nil {
		dst.System.RootAccess = make(map[string]string, len(src.System.RootAccess))
		for root, mode := range src.System.RootAccess {
			dst.System.RootAccess[root] = mode
		}
	}
	if src.Workflows.Capabilities != nil {
		dst.Workflows.Capabilities = make(map[string]bool, len(src.Workflows.Capabilities))
		for key, value := range src.Workflows.Capabilities {
			dst.Workflows.Capabilities[key] = value
		}
	}
	if src.Relationships != nil {
		dst.Relationships = append([]core.RelationshipConfig(nil), src.Relationships...)
	}
	if src.Tables != nil {
		dst.Tables = append([]core.Table(nil), src.Tables...)
		for i := range dst.Tables {
			if src.Tables[i].Blocklist != nil {
				dst.Tables[i].Blocklist = append([]string(nil), src.Tables[i].Blocklist...)
			}
			if src.Tables[i].Columns != nil {
				dst.Tables[i].Columns = append([]core.Column(nil), src.Tables[i].Columns...)
			}
			if src.Tables[i].OrderBy != nil {
				dst.Tables[i].OrderBy = make(map[string][]string, len(src.Tables[i].OrderBy))
				for key, cols := range src.Tables[i].OrderBy {
					dst.Tables[i].OrderBy[key] = append([]string(nil), cols...)
				}
			}
		}
	}
	if src.Roles != nil {
		dst.Roles = append([]core.Role(nil), src.Roles...)
		for i := range dst.Roles {
			dst.Roles[i].Tables = append([]core.RoleTable(nil), src.Roles[i].Tables...)
			for j := range dst.Roles[i].Tables {
				dst.Roles[i].Tables[j] = cloneRoleTable(src.Roles[i].Tables[j])
			}
		}
	}
	if src.Blocklist != nil {
		dst.Blocklist = append([]string(nil), src.Blocklist...)
	}
	if src.Functions != nil {
		dst.Functions = append([]core.Function(nil), src.Functions...)
	}
	if src.Resolvers != nil {
		dst.Resolvers = append([]core.ResolverConfig(nil), src.Resolvers...)
		for i := range dst.Resolvers {
			if src.Resolvers[i].Props != nil {
				dst.Resolvers[i].Props = make(core.ResolverProps, len(src.Resolvers[i].Props))
				for key, val := range src.Resolvers[i].Props {
					dst.Resolvers[i].Props[key] = val
				}
			}
		}
	}

	return dst
}

func cloneSourceAccessConfig(src core.SourceAccessConfig) core.SourceAccessConfig {
	dst := src
	dst.PublicTables = append([]string(nil), src.PublicTables...)
	dst.AdminTables = append([]string(nil), src.AdminTables...)
	dst.BlockedTables = append([]string(nil), src.BlockedTables...)
	return dst
}

func cloneRoleTable(src core.RoleTable) core.RoleTable {
	dst := src
	if src.Query != nil {
		query := *src.Query
		query.Filters = append([]string(nil), src.Query.Filters...)
		query.Columns = append([]string(nil), src.Query.Columns...)
		dst.Query = &query
	}
	if src.Insert != nil {
		insert := *src.Insert
		insert.Filters = append([]string(nil), src.Insert.Filters...)
		insert.Columns = append([]string(nil), src.Insert.Columns...)
		if src.Insert.Presets != nil {
			insert.Presets = make(map[string]string, len(src.Insert.Presets))
			for key, val := range src.Insert.Presets {
				insert.Presets[key] = val
			}
		}
		dst.Insert = &insert
	}
	if src.Update != nil {
		update := *src.Update
		update.Filters = append([]string(nil), src.Update.Filters...)
		update.Columns = append([]string(nil), src.Update.Columns...)
		if src.Update.Presets != nil {
			update.Presets = make(map[string]string, len(src.Update.Presets))
			for key, val := range src.Update.Presets {
				update.Presets[key] = val
			}
		}
		dst.Update = &update
	}
	if src.Upsert != nil {
		upsert := *src.Upsert
		upsert.Filters = append([]string(nil), src.Upsert.Filters...)
		upsert.Columns = append([]string(nil), src.Upsert.Columns...)
		if src.Upsert.Presets != nil {
			upsert.Presets = make(map[string]string, len(src.Upsert.Presets))
			for key, val := range src.Upsert.Presets {
				upsert.Presets[key] = val
			}
		}
		dst.Upsert = &upsert
	}
	if src.Delete != nil {
		del := *src.Delete
		del.Filters = append([]string(nil), src.Delete.Filters...)
		del.Columns = append([]string(nil), src.Delete.Columns...)
		dst.Delete = &del
	}
	return dst
}

func anyDBFromMap(conf *core.Config, dbs map[string]*sql.DB) *sql.DB {
	names := make([]string, 0, len(dbs))
	for name := range dbs {
		if !isInternalArtifactDatabase(conf, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if dbs[name] != nil {
			return dbs[name]
		}
	}
	return nil
}

func primaryDBTypeFromCore(conf *core.Config) string {
	if len(conf.Resolved.Databases) == 0 {
		return conf.Resolved.DBType
	}
	names := make([]string, 0, len(conf.Resolved.Databases))
	for name := range conf.Resolved.Databases {
		if !isInternalArtifactDatabase(conf, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return conf.Resolved.DBType
	}
	return conf.Resolved.Databases[names[0]].Type
}

type configRuntimeReloadPlan struct {
	mode           string
	changedSources []string
	fallback       bool
}

func classifyConfigRuntimeReload(oldCore, newCore core.Config) configRuntimeReloadPlan {
	plan := configRuntimeReloadPlan{mode: "full"}
	changed := changedCatalogSources(oldCore, newCore)
	if len(changed) == 0 {
		return plan
	}
	plan.changedSources = sortedSourceSet(changed)
	plan.fallback = true

	if !sourceScopedCatalogPatchAllowed(oldCore, newCore, changed) ||
		!coreConfigChangeScopedToSources(oldCore, newCore, changed) {
		return plan
	}
	if !databaseSourceRuntimePatchAllowed(oldCore, newCore, changed) {
		return plan
	}

	plan.mode = "source_scoped"
	plan.fallback = false
	return plan
}

func databaseSourceRuntimePatchAllowed(oldCore, newCore core.Config, sources map[string]struct{}) bool {
	oldSources := sourceConfigByCatalogName(oldCore.Sources)
	newSources := sourceConfigByCatalogName(newCore.Sources)
	for name := range sources {
		oldSource, hadOldSource := oldSources[name]
		newSource, hasNewSource := newSources[name]
		if !hadOldSource && !hasNewSource {
			return false
		}
		if apiSourcePatch(oldSource, hadOldSource, newSource, hasNewSource) {
			continue
		}
		if hadOldSource && oldSource.CanonicalKind() != sourcecap.KindDatabase {
			return false
		}
		if hasNewSource && newSource.CanonicalKind() != sourcecap.KindDatabase {
			return false
		}
		if hasNewSource {
			dbConf, ok := newCore.Resolved.Databases[name]
			if !ok {
				return false
			}
			if !reflect.DeepEqual(newSourceDatabaseConfig(newSource), dbConf) {
				return false
			}
		}
		if hadOldSource {
			dbConf, ok := oldCore.Resolved.Databases[name]
			if !ok {
				return false
			}
			if !reflect.DeepEqual(newSourceDatabaseConfig(oldSource), dbConf) {
				return false
			}
		}
	}
	return true
}

// apiSourcePatch reports whether a changed source is an API source on both
// sides of the patch. API sources open no database connection.
func apiSourcePatch(oldSource core.SourceConfig, hadOld bool, newSource core.SourceConfig, hasNew bool) bool {
	if hadOld && oldSource.CanonicalKind() != sourcecap.KindAPI {
		return false
	}
	if hasNew && newSource.CanonicalKind() != sourcecap.KindAPI {
		return false
	}
	return true
}

func newSourceDatabaseConfig(source core.SourceConfig) core.DatabaseConfig {
	dbConf := core.DatabaseConfig{
		Type:                   source.Type,
		ConnString:             source.ConnString,
		Host:                   source.Host,
		Port:                   source.Port,
		DBName:                 source.DBName,
		User:                   source.User,
		Password:               source.Password,
		Path:                   source.Path,
		MaxOpenConns:           source.MaxOpenConns,
		MaxIdleConns:           source.MaxIdleConns,
		Schema:                 source.Schema,
		PoolSize:               source.PoolSize,
		MaxConnections:         source.MaxConnections,
		MaxConnIdleTime:        source.MaxConnIdleTime,
		MaxConnLifeTime:        source.MaxConnLifeTime,
		PingTimeout:            source.PingTimeout,
		EnableTLS:              source.EnableTLS,
		ServerName:             source.ServerName,
		ServerCert:             source.ServerCert,
		ClientCert:             source.ClientCert,
		ClientKey:              source.ClientKey,
		Encrypt:                source.Encrypt,
		TrustServerCertificate: source.TrustServerCertificate,
		PrivateKeyPEM:          source.PrivateKeyPEM,
		CredentialsJSON:        source.CredentialsJSON,
		KeyPassphrase:          source.KeyPassphrase,
		ReadOnly:               source.ReadOnly,
		InferDBRefs:            source.InferDBRefs,
	}
	if dbConf.Type == "" {
		dbConf.Type = "postgres"
	}
	return dbConf
}

func (ms *mcpServer) prepareStagedRuntime(stagedCore *core.Config, createIfNotExists bool) (*stagedRuntimeState, error) {
	runtimeCore := cloneCoreConfig(*stagedCore)
	if err := ms.service.hydrateCoreConfigSecrets(&runtimeCore); err != nil {
		return nil, err
	}
	ms.service.injectInternalStoreRoleInto(&runtimeCore)
	stage := &stagedRuntimeState{
		dbs:            make(map[string]*sql.DB),
		managedDBs:     make(map[string]managedDB),
		runtimeCore:    &runtimeCore,
		newConnections: make(map[string]*sql.DB),
	}

	if len(stagedCore.Resolved.Databases) > 0 {
		currentDBs := ms.service.dbs()
		currentConfigs := ms.service.conf().Core.Resolved.Databases

		dbNames := make([]string, 0, len(stagedCore.Resolved.Databases))
		for name := range stagedCore.Resolved.Databases {
			dbNames = append(dbNames, name)
		}
		sort.Strings(dbNames)

		for _, name := range dbNames {
			dbConf := stagedCore.Resolved.Databases[name]
			runtimeDBConf := dbConf
			if runtimeCore.Resolved.Databases != nil {
				if hydrated, ok := runtimeCore.Resolved.Databases[name]; ok {
					runtimeDBConf = hydrated
				}
			}
			if existing, ok := currentDBs[name]; ok && reflect.DeepEqual(currentConfigs[name], dbConf) {
				stage.dbs[name] = existing
				if managed, ok := ms.service.managedDBs()[name]; ok {
					stage.managedDBs[name] = managed
				}
				if ms.service.runtimeCore() != nil {
					if runtime, ok := ms.service.runtimeCore().Resolved.Databases[name]; ok {
						stage.runtimeCore.Resolved.Databases[name] = runtime
					}
				}
				continue
			}

			if createIfNotExists && !isCodeSQLType(dbConf.Type) {
				dbType := strings.ToLower(runtimeDBConf.Type)
				dbName := runtimeDBConf.DBName
				if dbName == "" {
					dbName = name
				}
				if err := createDatabaseOnServer(dbType, runtimeDBConf.Host, runtimeDBConf.Port, runtimeDBConf.User, runtimeDBConf.Password, dbName, ms.service.log); err != nil {
					ms.service.log.Warnf("create_if_not_exists for '%s': %s", name, redactRuntimeError(err))
				}
			}

			if runtimeDBConf.ConnString == "" && runtimeDBConf.Host == "" && runtimeDBConf.Path == "" {
				continue
			}

			db, err := ms.service.newDBFromDatabaseConfigInto(name, runtimeDBConf, stage.runtimeCore, stage.managedDBs)
			if err != nil {
				return stage, fmt.Errorf("database '%s' connection failed: %s", name, redactRuntimeError(err))
			}
			stage.dbs[name] = db
			stage.newConnections[name] = db
		}

		if len(stage.dbs) == 0 {
			return stage, fmt.Errorf("database connection failed: no connections established")
		}
	} else if len(ms.service.dbs()) > 0 {
		for name, db := range ms.service.dbs() {
			stage.dbs[name] = db
		}
	} else {
		return stage, nil
	}

	ms.attachStagedManagedArtifactStore(stagedCore, stage)
	if oldMetadataDB := ms.service.metadataDB(); oldMetadataDB != "" {
		if _, configured := stagedCore.Resolved.Databases[oldMetadataDB]; !configured {
			delete(stage.dbs, oldMetadataDB)
		}
	}
	if err := ms.initStagedSystemNano(stagedCore, stage); err != nil {
		return stage, err
	}
	ms.injectStagedInternalStoreRole(stagedCore, stage)

	gj, err := core.NewGraphJin(stage.runtimeCore, anyDBFromMap(stage.runtimeCore, stage.dbs), ms.stagedCoreOptions(stagedCore, stage)...)
	if err != nil {
		return stage, err
	}
	stage.gj = gj

	if db := anyDBFromMap(stage.runtimeCore, stage.dbs); db != nil {
		stage.availableDBs, _ = listDatabaseNames(db, primaryDBTypeFromCore(stage.runtimeCore))
		if !ms.service.conf().MCP.DefaultDBAllowed {
			stage.availableDBs = filterSystemDatabases(primaryDBTypeFromCore(stage.runtimeCore), stage.availableDBs)
		}
	}

	if stage.gj != nil && !stage.gj.SchemaReady() {
		stage.schemaNotReady = true
		return stage, fmt.Errorf("database connected but schema discovery found no tables")
	}
	if stage.metadataDB != "" && stagedRuntimeHasApplicationDatabase(stagedCore, stage.managedDBs) {
		snapshot, err := stage.gj.MetadataSnapshot(ms.service.metadataSnapshotExcludesFor(stage.metadataDB, stagedCore, stage.managedDBs)...)
		if err != nil {
			return stage, err
		}
		if len(snapshot.Tables) == 0 {
			stage.schemaNotReady = true
			return stage, fmt.Errorf("database connected but schema discovery found no tables")
		}
	}
	if stage.systemNanoDB != nil {
		scopedConf := *ms.service.conf()
		scopedConf.Core = *stagedCore
		scoped := ms.service.stagedViewOf(&scopedConf, stage)
		if err := scoped.refreshSystemNanoDB(); err != nil {
			return stage, err
		}
	}

	return stage, nil
}

func (ms *mcpServer) prepareSourceScopedRuntime(stagedCore *core.Config, changedSources []string, createIfNotExists bool) (*stagedRuntimeState, error) {
	runtimeCore := cloneCoreConfig(*stagedCore)
	if err := ms.service.hydrateCoreConfigSecrets(&runtimeCore); err != nil {
		return nil, err
	}
	ms.service.injectInternalStoreRoleInto(&runtimeCore)
	stage := &stagedRuntimeState{
		dbs:            make(map[string]*sql.DB),
		managedDBs:     make(map[string]managedDB),
		runtimeCore:    &runtimeCore,
		newConnections: make(map[string]*sql.DB),
	}
	changed := make(map[string]struct{}, len(changedSources))
	for _, name := range changedSources {
		name = strings.TrimSpace(name)
		if name != "" {
			changed[name] = struct{}{}
		}
	}
	if len(changed) == 0 {
		return stage, fmt.Errorf("source-scoped reload requires at least one changed source")
	}

	currentDBs := ms.service.dbs()
	currentConfigs := ms.service.conf().Core.Resolved.Databases
	dbNames := make([]string, 0, len(stagedCore.Resolved.Databases))
	for name := range stagedCore.Resolved.Databases {
		dbNames = append(dbNames, name)
	}
	sort.Strings(dbNames)

	for _, name := range dbNames {
		dbConf := stagedCore.Resolved.Databases[name]
		runtimeDBConf := dbConf
		if runtimeCore.Resolved.Databases != nil {
			if hydrated, ok := runtimeCore.Resolved.Databases[name]; ok {
				runtimeDBConf = hydrated
			}
		}
		_, isChanged := changed[name]
		if existing, ok := currentDBs[name]; ok && !isChanged && reflect.DeepEqual(currentConfigs[name], dbConf) {
			stage.dbs[name] = existing
			if managed, ok := ms.service.managedDBs()[name]; ok {
				stage.managedDBs[name] = managed
			}
			if ms.service.runtimeCore() != nil {
				if runtime, ok := ms.service.runtimeCore().Resolved.Databases[name]; ok {
					stage.runtimeCore.Resolved.Databases[name] = runtime
				}
			}
			continue
		}
		if !isChanged {
			return stage, fmt.Errorf("source-scoped reload encountered unclassified database change: %s", name)
		}

		if createIfNotExists && !isCodeSQLType(dbConf.Type) {
			dbType := strings.ToLower(runtimeDBConf.Type)
			dbName := runtimeDBConf.DBName
			if dbName == "" {
				dbName = name
			}
			if err := createDatabaseOnServer(dbType, runtimeDBConf.Host, runtimeDBConf.Port, runtimeDBConf.User, runtimeDBConf.Password, dbName, ms.service.log); err != nil {
				ms.service.log.Warnf("create_if_not_exists for '%s': %s", name, redactRuntimeError(err))
			}
		}

		if runtimeDBConf.ConnString == "" && runtimeDBConf.Host == "" && runtimeDBConf.Path == "" {
			continue
		}

		db, err := ms.service.newDBFromDatabaseConfigInto(name, runtimeDBConf, stage.runtimeCore, stage.managedDBs)
		if err != nil {
			return stage, fmt.Errorf("database '%s' connection failed: %s", name, redactRuntimeError(err))
		}
		stage.dbs[name] = db
		stage.newConnections[name] = db
	}

	if len(stage.dbs) == 0 && len(stagedCore.Resolved.Databases) > 0 {
		return stage, fmt.Errorf("database connection failed: no connections established")
	}

	ms.attachStagedManagedArtifactStore(stagedCore, stage)
	if oldMetadataDB := ms.service.metadataDB(); oldMetadataDB != "" {
		if _, configured := stagedCore.Resolved.Databases[oldMetadataDB]; !configured {
			delete(stage.dbs, oldMetadataDB)
		}
	}
	if err := ms.initStagedSystemNano(stagedCore, stage); err != nil {
		return stage, err
	}
	ms.injectStagedInternalStoreRole(stagedCore, stage)

	if db := anyDBFromMap(stage.runtimeCore, stage.dbs); db != nil {
		stage.availableDBs, _ = listDatabaseNames(db, primaryDBTypeFromCore(stage.runtimeCore))
		if !ms.service.conf().MCP.DefaultDBAllowed {
			stage.availableDBs = filterSystemDatabases(primaryDBTypeFromCore(stage.runtimeCore), stage.availableDBs)
		}
	}

	return stage, nil
}

func stagedRuntimeHasApplicationDatabase(conf *core.Config, managedDBs map[string]managedDB) bool {
	if conf == nil {
		return false
	}
	for name, dbConf := range conf.Resolved.Databases {
		if _, ok := managedDBs[name]; ok {
			continue
		}
		if isCodeSQLType(dbConf.Type) {
			continue
		}
		return true
	}
	return false
}

func (ms *mcpServer) recordConfigUpdateRuntimeEvent(ctx context.Context, result ConfigUpdateResult) {
	if ms == nil || ms.service == nil {
		return
	}
	phase := "config"
	switch result.Mode {
	case "preview":
		phase = "config.preview"
	case "apply":
		phase = "config.apply"
	}
	status := runtimeStatusReady
	severity := "info"
	summary := "Guarded config update completed."
	nextAction := "Query gj_runtime again before workflow, config, or schema actions if system state matters."
	errorCode := ""
	if !result.Success {
		status = runtimeStatusFailed
		severity = "warn"
		summary = "Guarded config update did not apply cleanly."
		nextAction = "Review config update errors and retry with a smaller, validated change."
		errorCode = "config_update_failed"
	}
	details := map[string]any{
		"message":        result.Message,
		"change_count":   len(result.Changes),
		"error_count":    len(result.Errors),
		"database_count": len(result.Databases),
	}
	if result.Mode != "" {
		details["mode"] = result.Mode
		details["valid"] = result.Valid
		details["applied"] = result.Applied
	}
	if result.Scope != "" {
		details["scope"] = result.Scope
	}
	if result.ReloadMode != "" {
		details["reload_mode"] = result.ReloadMode
	}
	if result.ReloadStrategy != "" {
		details["reload_strategy"] = result.ReloadStrategy
	}
	if len(result.ChangedSources) != 0 {
		details["changed_sources"] = result.ChangedSources
	}
	if result.ReloadFallback {
		details["reload_fallback"] = true
	}
	if result.CatalogRevision != "" {
		details["catalog_revision"] = result.CatalogRevision
	}
	ms.service.recordRuntimeEvent(ctx, runtimeEvent{
		Phase:      phase,
		Status:     status,
		Severity:   severity,
		Summary:    summary,
		NextAction: nextAction,
		ErrorCode:  errorCode,
		Details:    details,
	})
}

func (ms *mcpServer) commitSourceScopedRuntime(stagedCore *core.Config, stage *stagedRuntimeState, plan configRuntimeReloadPlan, commit func() error) error {
	oldRuntime := ms.service.runtime()
	oldDBs := ms.service.dbs()
	oldManagedDBs := ms.service.managedDBs()

	opts := ms.stagedCoreOptions(stagedCore, stage)
	if err := ms.service.gj().ReloadConfigDatabasesWithCommit(stage.runtimeCore, plan.changedSources, commit, opts...); err != nil {
		return err
	}
	scopedConf := *ms.service.conf()
	scopedConf.Core = *stagedCore
	// The source-scoped reload keeps the live engine and reloads it in
	// place, so stage.gj is unset and the view keeps the live engine.
	scoped := ms.service.stagedViewOf(&scopedConf, stage)
	if err := scoped.refreshSystemNanoDBForSources(plan.changedSources); err != nil {
		return err
	}
	ms.service.catalogMu.Lock()
	ms.service.catalogCache = scoped.catalogCache
	ms.service.catalogMu.Unlock()

	ms.service.runtimeSwapMu.Lock()
	ms.service.runtimeEventsMu.Lock()
	// The next config is a copy: requests may be reading the live one.
	nextConf := *ms.service.conf()
	nextConf.Core = *stagedCore
	nextConf.DB = Database{}
	nextConf.Resolved.DBType = ""
	syncRuntimeDBFromDatabases(&nextConf, stage.runtimeCore)
	ms.service.publishRuntime(stage.runtimeFor(&nextConf, ms.service.gj()))
	ms.service.closeRuntimeEventsLocked()
	if err := ms.service.initRuntimeObservabilityLocked(); err != nil && ms.service.log != nil {
		ms.service.log.Warnf("runtime observability init error: %s", err)
	}
	ms.service.recordRuntimeEventLocked(context.Background(), runtimeEvent{
		Phase:      "config",
		Status:     runtimeStatusReady,
		Severity:   "info",
		Summary:    "GraphJin runtime was source-scoped reloaded after a guarded config update.",
		NextAction: "Query gj_runtime before the next workflow, config, or schema action if system state matters.",
		Details: map[string]any{
			"database_count":  len(stage.dbs),
			"metadata_db":     stage.metadataDB,
			"reload_mode":     plan.mode,
			"changed_sources": plan.changedSources,
			"reload_fallback": plan.fallback,
		},
	})
	ms.service.runtimeEventsMu.Unlock()
	ms.service.runtimeSwapMu.Unlock()
	ms.service.registerRuntimeSchemaCallbacks()
	ms.service.closeWhenIdle(oldRuntime, func() {
		ms.closeSupersededConnections(oldDBs, oldManagedDBs, stage.dbs)
	})
	return nil
}

// stagedConfigSecurityFindingsJSON lists the high and critical findings a
// configuration change adds: findings of the staged configuration that the
// running one does not have. Findings already present are the server's
// standing posture, not something the change does, so they are left out; a
// reviewer and the agent read this list as "what this change makes worse".
func (ms *mcpServer) stagedConfigSecurityFindingsJSON(stagedCore *core.Config) string {
	if ms == nil || ms.service == nil || stagedCore == nil {
		return "[]"
	}
	current := map[string]bool{}
	for _, finding := range ms.highSecurityFindings(ms.service.conf().Core) {
		current[securityFindingKey(finding)] = true
	}
	out := make([]map[string]any, 0)
	for _, finding := range ms.highSecurityFindings(*stagedCore) {
		if current[securityFindingKey(finding)] {
			continue
		}
		out = append(out, finding)
		if len(out) >= 20 {
			break
		}
	}
	return jsonStringValue(out)
}

// highSecurityFindings is the high and critical findings of the server with
// coreConf as its core configuration.
func (ms *mcpServer) highSecurityFindings(coreConf core.Config) []map[string]any {
	conf := *ms.service.conf()
	conf.Core = cloneCoreConfig(coreConf)
	temp := seedRuntime(&graphjinService{fs: ms.service.fs}, runtimeSnapshot{conf: &conf})
	now := nowNanoTimestamp()
	reportCtx := securityRuntimeContext(temp, now)
	policies := securityPolicyEvaluationsForContext(reportCtx)
	rows := securityFindingNanoRows(reportCtx, policies, now)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		severity := strings.ToLower(fmt.Sprint(row["severity"]))
		if severity != "high" && severity != "critical" {
			continue
		}
		finding := map[string]any{}
		for _, key := range []string{"kind", "severity", "source", "source_kind", "table_name", "surface", "capability", "action", "reason", "recommendation"} {
			if value, ok := row[key]; ok && value != nil && strings.TrimSpace(fmt.Sprint(value)) != "" {
				finding[key] = value
			}
		}
		out = append(out, finding)
	}
	return out
}

// securityFindingKey names what a finding is about, so the same finding on
// two configurations matches.
func securityFindingKey(finding map[string]any) string {
	parts := make([]string, 0, 6)
	for _, key := range []string{"severity", "source", "table_name", "surface", "capability", "action"} {
		parts = append(parts, fmt.Sprint(finding[key]))
	}
	return strings.Join(parts, "|")
}

func (ms *mcpServer) commitStagedRuntime(stagedCore core.Config, stage *stagedRuntimeState) {
	oldGJ := ms.service.gj()
	oldRuntime := ms.service.runtime()
	oldDBs := ms.service.dbs()
	oldManagedDBs := ms.service.managedDBs()

	ms.service.runtimeSwapMu.Lock()
	ms.service.runtimeEventsMu.Lock()
	// The next config is a copy: requests may be reading the live one.
	nextConf := *ms.service.conf()
	nextConf.Core = stagedCore
	nextConf.DB = Database{}
	nextConf.Resolved.DBType = ""
	syncRuntimeDBFromDatabases(&nextConf, stage.runtimeCore)
	ms.service.publishRuntime(stage.runtimeFor(&nextConf, ms.service.gj()))
	ms.service.closeRuntimeEventsLocked()
	if err := ms.service.initRuntimeObservabilityLocked(); err != nil && ms.service.log != nil {
		ms.service.log.Warnf("runtime observability init error: %s", err)
	}
	ms.service.recordRuntimeEventLocked(context.Background(), runtimeEvent{
		Phase:      "config",
		Status:     runtimeStatusReady,
		Severity:   "info",
		Summary:    "GraphJin runtime was reloaded after a guarded config update.",
		NextAction: "Query gj_runtime before the next workflow, config, or schema action if system state matters.",
		Details: map[string]any{
			"database_count": len(stage.dbs),
			"metadata_db":    stage.metadataDB,
			"reload_mode":    "full",
		},
	})
	ms.service.runtimeEventsMu.Unlock()
	ms.service.runtimeSwapMu.Unlock()
	ms.service.registerRuntimeSchemaCallbacks()
	if oldGJ != nil && oldGJ != stage.gj {
		oldGJ.Close()
	}
	ms.service.closeWhenIdle(oldRuntime, func() {
		ms.closeSupersededConnections(oldDBs, oldManagedDBs, stage.dbs)
	})
}

func (ms *mcpServer) closeSupersededConnections(oldDBs map[string]*sql.DB, oldManagedDBs map[string]managedDB, newDBs map[string]*sql.DB) {
	closedManaged := make(map[string]struct{})
	for name, managed := range oldManagedDBs {
		if managed.handle == nil {
			continue
		}
		if newDBs[name] == managed.handle.DB {
			continue
		}
		managed.handle.Close() //nolint:errcheck
		closedManaged[name] = struct{}{}
		ms.service.log.Infof("Closed replaced managed codesql database: %s", name)
	}
	for name, db := range oldDBs {
		if db == nil {
			continue
		}
		if _, ok := closedManaged[name]; ok {
			continue
		}
		if newDBs[name] == db || sqlDBMapContains(newDBs, db) {
			continue
		}
		db.Close() //nolint:errcheck
		ms.service.log.Infof("Closed replaced database connection: %s", name)
	}
}

func sqlDBMapContains(databases map[string]*sql.DB, target *sql.DB) bool {
	for _, db := range databases {
		if db == target {
			return true
		}
	}
	return false
}

// syncDBFromDatabases copies the first entry from conf.Core.Databases
// into conf.DB so that newDBOnce/newDB can use it (they read from conf.DB)
func syncDBFromDatabases(conf *Config) bool {
	if len(conf.Core.Resolved.Databases) == 0 {
		return false
	}

	// Use the first entry (sorted for deterministic behavior)
	names := make([]string, 0, len(conf.Core.Resolved.Databases))
	for name := range conf.Core.Resolved.Databases {
		if !isInternalArtifactDatabase(&conf.Core, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return false
	}
	dbConf := conf.Core.Resolved.Databases[names[0]]

	conf.DB.Type = dbConf.Type
	conf.DB.Host = dbConf.Host
	if dbConf.Port > 0 {
		conf.DB.Port = uint16(dbConf.Port)
	}
	conf.DB.DBName = dbConf.DBName
	conf.DB.User = dbConf.User
	conf.DB.Password = dbConf.Password
	conf.DB.Schema = dbConf.Schema
	conf.DB.Path = dbConf.Path
	conf.DB.ConnString = dbConf.ConnString

	// Connection pool settings
	if dbConf.PoolSize > 0 {
		conf.DB.PoolSize = dbConf.PoolSize
	}
	if dbConf.MaxConnections > 0 {
		conf.DB.MaxConnections = dbConf.MaxConnections
	}
	conf.DB.MaxConnIdleTime = dbConf.MaxConnIdleTime
	conf.DB.MaxConnLifeTime = dbConf.MaxConnLifeTime
	conf.DB.PingTimeout = dbConf.PingTimeout

	// TLS settings
	conf.DB.EnableTLS = dbConf.EnableTLS
	conf.DB.ServerName = dbConf.ServerName
	conf.DB.ServerCert = dbConf.ServerCert
	conf.DB.ClientCert = dbConf.ClientCert
	conf.DB.ClientKey = dbConf.ClientKey

	conf.DB.Encrypt = dbConf.Encrypt
	conf.DB.TrustServerCertificate = dbConf.TrustServerCertificate

	// Snowflake key pair auth
	conf.DB.PrivateKeyPEM = dbConf.PrivateKeyPEM
	conf.DB.CredentialsJSON = dbConf.CredentialsJSON
	conf.DB.KeyPassphrase = dbConf.KeyPassphrase

	conf.Resolved.DBType = dbConf.Type
	return true
}

func syncRuntimeDBFromDatabases(conf *Config, runtimeCore *core.Config) bool {
	if runtimeCore == nil {
		return syncDBFromDatabases(conf)
	}
	tmp := &Config{Core: *runtimeCore}
	if !syncDBFromDatabases(tmp) {
		return false
	}
	conf.DB = tmp.DB
	conf.Resolved.DBType = tmp.Resolved.DBType
	return true
}

// durableSourceTables drops what source normalization derives: generated
// tables and the database each table inherits from its source.
func durableSourceTables(tables []core.Table) []core.Table {
	out := make([]core.Table, 0, len(tables))
	for _, table := range tables {
		if table.Generated {
			continue
		}
		if table.Source != "" {
			table.Database = ""
		}
		out = append(out, table)
	}
	return out
}

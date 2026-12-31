package serv

import (
	"fmt"
	"os"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// Only validated DeepORG configurations may expose system roots.
func (c *Config) agenticSurfaceEnabled() bool {
	return c != nil && (c.Core.Mode == "" || c.Core.Mode == modeAgentic)
}

func (c *Config) catalogToolsEnabled() bool {
	if c == nil {
		return false
	}
	return c.Core.CatalogEnabled() && c.agenticSurfaceEnabled()
}

func (c *Config) mcpDisabled() bool {
	return !c.agenticSurfaceEnabled() || c.MCP.Disable
}

func (c *Config) systemControlPlaneEnabled() bool {
	// gj_config is always writable by an admin (an agent's change is held
	// for approval), so the control plane is mounted wherever the agentic
	// surface is.
	return c != nil && c.agenticSurfaceEnabled()
}

func (c *Config) workflowsEnabled() bool {
	return c != nil && c.agenticSurfaceEnabled() && (c.effectiveFeatureCapability(featurecap.KindWorkflows, featurecap.KeyWorkflowExecute) ||
		c.effectiveFeatureCapability(featurecap.KindWorkflows, featurecap.KeyWorkflowRead) ||
		c.effectiveFeatureCapability(featurecap.KindWorkflows, featurecap.KeyWorkflowWrite))
}

func (c *Config) runtimeRootEnabled() bool {
	if !c.runtimeRootRegistered() {
		return false
	}
	return c.effectiveFeatureCapability(featurecap.KindSystem, featurecap.KeyRuntimeRead)
}

func (c *Config) runtimeRootRegistered() bool {
	if c == nil {
		return false
	}
	return c.effectiveFeatureCapability(featurecap.KindSystem, featurecap.KeyRuntimeRead)
}

func (c *Config) artifactSourceReadOnly() bool {
	if c == nil || !c.Core.Artifacts.Enabled {
		return false
	}
	source, ok := c.Core.SourceByName(c.Core.EffectiveArtifactsConfig().Source)
	return ok && source.ReadOnly
}

func (c *Config) needsSystemHostDB() bool {
	if c == nil {
		return false
	}
	if c.Core.Artifacts.Enabled {
		return true
	}
	if c.catalogToolsEnabled() || c.systemControlPlaneEnabled() || c.runtimeRootRegistered() || c.workflowsEnabled() {
		return true
	}
	for _, source := range c.Core.Sources {
		switch source.CanonicalKind() {
		case sourcecap.KindFile, sourcecap.KindAPI:
			return true
		}
	}
	return false
}

func validateServiceSources(conf *Config) error {
	if conf == nil {
		return nil
	}
	if conf.Core.Watches.Enabled && !conf.Core.Artifacts.Enabled {
		return fmt.Errorf("watches require artifacts.enabled")
	}
	if err := validateServiceTasksConfig(conf); err != nil {
		return err
	}
	if conf.DB.Type == "codesql" {
		return fmt.Errorf("configure code sources with kind: code")
	}
	if conf.DB.Host != "" || conf.DB.ConnString != "" || conf.DB.Path != "" || conf.DB.DBName != "" || conf.DB.Type != "" {
		return fmt.Errorf("database is unsupported. Configure connections in sources")
	}
	if err := validateCoreSourcesWithManagedArtifacts(conf); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, name := range conf.Caching.MutationEventSources {
		source, ok := conf.Core.SourceByName(name)
		if !ok || seen[name] || source.CanonicalKind() != sourcecap.KindDatabase ||
			!conf.managedArtifactStore && conf.Core.Artifacts.Enabled && name == conf.Core.EffectiveArtifactsConfig().Source {
			return fmt.Errorf("caching.mutation_event_sources requires distinct business database sources, got %q", name)
		}
		if conf.Caching.Disable {
			return fmt.Errorf("caching.mutation_event_sources requires caching")
		}
		seen[name] = true
	}
	return nil
}

// Managed artifact stores are injected after public source validation, so the
// source validator temporarily disables their dependent roots. Keep task
// scalar validation here so that temporary disablement cannot hide bad input.
func validateServiceTasksConfig(conf *Config) error {
	if conf == nil || !conf.Core.Tasks.Enabled {
		return nil
	}
	if !conf.Core.Artifacts.Enabled {
		return fmt.Errorf("tasks require artifacts.enabled")
	}
	checks := []struct {
		name  string
		value int
	}{
		{"max_per_owner", conf.Core.Tasks.MaxPerOwner},
		{"max_entries_per_task", conf.Core.Tasks.MaxEntriesPerTask},
		{"entry_retention_hours", conf.Core.Tasks.EntryRetentionHours},
		{"snapshot_max_bytes", conf.Core.Tasks.SnapshotMaxBytes},
	}
	for _, check := range checks {
		if check.value < 0 {
			return fmt.Errorf("tasks.%s must be greater than or equal to 0", check.name)
		}
	}
	return nil
}

func withManagedArtifactValidationBypass(managed bool, c *core.Config, fn func() error) error {
	if !managed || c == nil {
		return fn()
	}
	artifacts, watches, tasks := c.Artifacts, c.Watches, c.Tasks
	c.Artifacts.Enabled = false
	c.Artifacts.Source = ""
	c.Watches.Enabled = false
	c.Tasks.Enabled = false
	err := fn()
	c.Artifacts, c.Watches, c.Tasks = artifacts, watches, tasks
	return err
}

func validateSourceConfig(managed bool, c *core.Config) error {
	if c == nil {
		return nil
	}
	return withManagedArtifactValidationBypass(managed, c, c.ValidateSources)
}

func renormalizeCoreSourcesWithManagedArtifacts(managed bool, c *core.Config) error {
	if c == nil {
		return nil
	}
	return withManagedArtifactValidationBypass(managed, c, c.RenormalizeSources)
}

func validateCoreSourcesWithManagedArtifacts(conf *Config) error {
	if conf == nil {
		return nil
	}
	return validateSourceConfig(conf.managedArtifactStore, &conf.Core)
}

// An empty list is a fresh installation. It must retain source access rules
// through setup, configuration changes and restarts.
var removedProviderKeys = []string{
	"database", "databases", "db_type", "filesystems", "openapi", "openapi_specs_dir",
	"metadata", "catalog", "roles_query", "analytics_mode",
}

// Reject obsolete nested fields before decoding. Otherwise an empty field
// could silently disappear, or a generated runtime field could be mistaken
// for a user-supplied access rule.
func rejectLegacyBindings(root string, value any) error {
	var obsolete string
	switch root {
	case "sources":
		obsolete = "specs_dir"
	case "tables":
		obsolete = "database"
	case "roles":
		obsolete = "tables"
	default:
		return nil
	}
	items, _ := value.([]any)
	for i, item := range items {
		entry, _ := item.(map[string]any)
		for key := range entry {
			if strings.EqualFold(key, obsolete) || (root == "sources" && (strings.EqualFold(key, "analytics_mode") || strings.EqualFold(key, "private_key_path"))) {
				return legacyProviderError(fmt.Sprintf("%s[%d].%s", root, i, key))
			}
		}
	}
	return nil
}

func rejectLegacyEnvironment() error {
	for _, key := range removedProviderKeys {
		if removedSettingEnvPresent(strings.ToUpper(key)) {
			return legacyProviderError(key)
		}
	}
	for _, pair := range os.Environ() {
		if strings.HasPrefix(pair, "GJ_DATABASE_") || strings.HasPrefix(pair, "GJ_DATABASES_") {
			return legacyProviderError("database")
		}
	}
	return nil
}

func legacyProviderError(key string) error {
	return fmt.Errorf("%s is unsupported in DeepORG 4. Configure providers in sources, roles in identity and capabilities in system", key)
}

// NormalizeSources prepares connectors without assigning the installation
// store to the first writable customer database. Demo seeding and service
// startup must use the same settings.
func (conf *Config) NormalizeSources() error {
	if conf == nil {
		return nil
	}
	if conf.Core.Sources == nil {
		conf.Core.Sources = []core.SourceConfig{}
	}
	for i := range conf.Core.Sources {
		source := &conf.Core.Sources[i]
		if source.CanonicalKind() != sourcecap.KindDatabase {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(source.Type)) {
		case "redshift", "databricks":
			source.ReadOnly = true
		}
	}
	return withManagedArtifactValidationBypass(conf.managedArtifactStore, &conf.Core, conf.Core.NormalizeSources)
}

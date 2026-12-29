package serv

import (
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestNewConfigParsesOpenAPITimeout(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
sources:
  - name: upstream
    kind: api
    specs:
      billing:
        timeout: 5s
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if got := conf.Core.Sources[0].Specs["billing"].Timeout; got != 5*time.Second {
		t.Fatalf("OpenAPI timeout = %s, want 5s", got)
	}
}

func TestNewConfigParsesSourceAccessGrants(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
roles:
  - name: finance
sources:
  - name: shop
    kind: database
    type: sqlite
    access:
      read: admin
      grants:
        - role: finance
          tables:
            - name: Sales_Order
              columns: [entity_id, grand_total]
              filter: "{ store_id: { in: [1, 2] } }"
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	grants := conf.Core.Sources[0].Access.Grants
	if len(grants) != 1 || grants[0].Role != "finance" || len(grants[0].Tables) != 1 {
		t.Fatalf("grants = %+v", grants)
	}
	table := grants[0].Tables[0]
	if table.Name != "Sales_Order" || strings.Join(table.Columns, ",") != "entity_id,grand_total" || table.Filter != "{ store_id: { in: [1, 2] } }" {
		t.Fatalf("grant table = %+v", table)
	}
}

func TestNewConfigCatalogEnabledAuto(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
sources:
  - name: graphjin
    kind: database
    type: sqlite
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if !conf.Core.CatalogEnabled() {
		t.Fatal("catalog.enabled: auto should use the agent catalog")
	}

}

func TestNewConfigPreservesDottedFeatureCapabilityKeys(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
system:
  capabilities:
    catalog.read: false
    runtime.read: true
workflows:
  capabilities:
    execute: false
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if got, ok := conf.Core.System.Capabilities["catalog.read"]; !ok || got {
		t.Fatalf("system capability catalog.read = %v, present=%v", got, ok)
	}
	if got, ok := conf.Core.System.Capabilities["runtime.read"]; !ok || !got {
		t.Fatalf("system capability runtime.read = %v, present=%v", got, ok)
	}
	if got, ok := conf.Core.Workflows.Capabilities["execute"]; !ok || got {
		t.Fatalf("workflow capability execute = %v, present=%v", got, ok)
	}
}

func TestDiscoveryAndSemanticNestedEnvironmentOverrides(t *testing.T) {
	t.Setenv("GJ_DISCOVERY_CACHE_ENABLED", "true")
	t.Setenv("GJ_DISCOVERY_CACHE_PATH", ".graphjin/semantic-smoke")
	t.Setenv("GJ_DISCOVERY_CACHE_REFRESH_INTERVAL", "1h")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_ENABLED", "true")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_PROVIDER", "openai")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_EMBEDDING_MODEL", "coffee-semantic-smoke-v1")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_API_KEY_ENV", "COFFEE_EMBEDDING_KEY")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_BASE_URL", "http://127.0.0.1:18081/v1")
	t.Setenv("GJ_CATALOG_SEARCH_SEMANTIC_DIMENSIONS", "tiny")

	conf, err := NewConfig("", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := normalizeDiscoveryAndSemanticConfig(conf); err != nil {
		t.Fatal(err)
	}
	if !conf.DiscoveryCache.enabled() || conf.DiscoveryCache.Path != ".graphjin/semantic-smoke" || conf.DiscoveryCache.RefreshInterval.String() != "1h0m0s" {
		t.Fatalf("discovery cache environment overrides were not applied: %+v", conf.DiscoveryCache)
	}
	semantic := conf.CatalogSearch.Semantic
	if !semantic.Enabled || semantic.Provider != "openai" || semantic.EmbeddingModel != "coffee-semantic-smoke-v1" || semantic.APIKeyEnv != "COFFEE_EMBEDDING_KEY" || semantic.BaseURL != "http://127.0.0.1:18081/v1" || semantic.Dimensions != "tiny" {
		t.Fatalf("semantic environment overrides were not applied: %+v", semantic)
	}
}

func TestAgentModelAndBaseURLEnvironmentOverrides(t *testing.T) {
	t.Setenv("GJ_AGENT_MODEL", "coffee-agent-smoke-v1")
	t.Setenv("GJ_AGENT_BASE_URL", "http://127.0.0.1:18081/v1")
	t.Setenv("GJ_AGENT_STRUCTURED_OUTPUT_MODE", "json_object")

	conf, err := NewConfig("", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if conf.Agent.Model != "coffee-agent-smoke-v1" || conf.Agent.BaseURL != "http://127.0.0.1:18081/v1" || conf.Agent.StructuredOutputMode != "json_object" {
		t.Fatalf("agent environment overrides were not applied: %+v", conf.Agent)
	}
}

func TestModeAgenticKeepsMCPEnabledByDefault(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if conf.Core.Mode != "agentic" {
		t.Fatalf("mode=%q", conf.Core.Mode)
	}
	if conf.mcpDisabled() {
		t.Fatal("agentic config should keep MCP enabled by default")
	}
}

func TestAgentConfigDefaultsAndOverrides(t *testing.T) {
	conf, err := NewConfig(`
agent:
  enabled: true
  provider: openai-compatible
  model: local-model
  api_key_env: GRAPHJIN_AGENT_KEY
  base_url: http://127.0.0.1:11434/v1
  structured_output_mode: json_object
  service_tier: flex
  rate_limit:
    requests_per_minute: 30
    tokens_per_minute: 75000
  max_steps: 3
  timeout_seconds: 11
  read_only: true
  return_trace: true
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if conf.Agent.Provider != "openai-compatible" || conf.Agent.Model != "local-model" {
		t.Fatalf("agent provider config drift: %+v", conf.Agent)
	}
	if conf.Agent.APIKeyEnv != "GRAPHJIN_AGENT_KEY" || conf.Agent.BaseURL != "http://127.0.0.1:11434/v1" || conf.Agent.StructuredOutputMode != "json_object" {
		t.Fatalf("agent connection config drift: %+v", conf.Agent)
	}
	if conf.Agent.ServiceTier != gjagent.ServiceTierFlex {
		t.Fatalf("agent service tier = %q, want %q", conf.Agent.ServiceTier, gjagent.ServiceTierFlex)
	}
	if conf.Agent.RateLimit.RequestsPerMinute != 30 || conf.Agent.RateLimit.TokensPerMinute != 75000 {
		t.Fatalf("agent provider rate-limit config drift: %+v", conf.Agent.RateLimit)
	}
	if conf.Agent.MaxSteps != 3 || conf.Agent.TimeoutSeconds != 11 || !conf.Agent.ReadOnly || !conf.Agent.ReturnTrace {
		t.Fatalf("agent runtime config drift: %+v", conf.Agent)
	}

	defaults, err := NewConfig(``, "yaml")
	if err != nil {
		t.Fatalf("NewConfig defaults: %v", err)
	}
	if defaults.Agent.Provider != "openai" || defaults.Agent.APIKeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("unexpected agent defaults: %+v", defaults.Agent)
	}
	if defaults.Agent.StructuredOutputMode != "auto" {
		t.Fatalf("unexpected structured output defaults: %+v", defaults.Agent)
	}
	if defaults.Agent.ServiceTier != gjagent.ServiceTierAuto {
		t.Fatalf("unexpected agent service tier default: %+v", defaults.Agent)
	}
	if defaults.Agent.MaxSteps != 8 || defaults.Agent.TimeoutSeconds != 50 || defaults.Agent.ReadOnly || defaults.Agent.ReturnTrace {
		t.Fatalf("unexpected agent runtime defaults: %+v", defaults.Agent)
	}
	if defaults.Agent.RateLimit != (gjagent.RateLimitConfig{}) {
		t.Fatalf("unexpected default agent rate limits: %+v", defaults.Agent.RateLimit)
	}
}

func TestAgentServiceTierEnvironmentOverrides(t *testing.T) {
	t.Setenv("GJ_AGENT_SERVICE_TIER", "priority")
	c, err := NewConfig("", "yaml")
	if err != nil || c.Agent.ServiceTier != gjagent.ServiceTierPriority {
		t.Fatalf("service tier was not applied: %v", err)
	}
}

func TestAgentConfigRejectsInvalidServiceTier(t *testing.T) {
	if _, err := NewConfig("agent:\n  service_tier: express\n", "yaml"); err == nil {
		t.Fatal("expected invalid agent.service_tier to be rejected")
	}
}

func TestAgentRateLimitEnvironmentOverrides(t *testing.T) {
	t.Setenv("GJ_AGENT_RATE_LIMIT_REQUESTS_PER_MINUTE", "17")
	t.Setenv("GJ_AGENT_RATE_LIMIT_TOKENS_PER_MINUTE", "42000")
	c, err := NewConfig("", "yaml")
	if err != nil || c.Agent.RateLimit.RequestsPerMinute != 17 || c.Agent.RateLimit.TokensPerMinute != 42000 {
		t.Fatalf("rate limits were not applied: %v", err)
	}
}

func TestOldOverridesCannotRedirectTheModel(t *testing.T) {
	t.Setenv("GJ_AGENT_BASE_URL", "")
	t.Setenv("SJ_AGENT_BASE_URL", "https://old.example")
	t.Setenv("SG_AGENT_BASE_URL", "https://other.example")
	c, err := NewConfig("agent: {base_url: https://selected.example}", "yaml")
	if err != nil || c.Agent.BaseURL != "https://selected.example" {
		t.Fatalf("obsolete alias affected the provider: %v", err)
	}
}

func TestAgentRateLimitRejectsNegativeValues(t *testing.T) {
	if _, err := NewConfig("agent:\n  rate_limit:\n    requests_per_minute: -1\n", "yaml"); err == nil {
		t.Fatal("expected a negative agent request limit to be rejected")
	}
	if _, err := NewConfig("agent:\n  rate_limit:\n    tokens_per_minute: -1\n", "yaml"); err == nil {
		t.Fatal("expected a negative agent token limit to be rejected")
	}
}

func TestAgentConfigRejectsInvalidResponseFormat(t *testing.T) {
	if _, err := NewConfig("agent:\n  response_format: xml\n", "yaml"); err == nil {
		t.Fatal("expected invalid agent.response_format to be rejected")
	}
}

func TestParsedAgenticRuntimeDefaults(t *testing.T) {
	for _, mode := range []string{"", "agentic"} {
		t.Run(mode, func(t *testing.T) {
			conf, err := NewConfig("mode: "+mode+"\n", "yaml")
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			if !conf.Core.Artifacts.Enabled || conf.Core.Artifacts.Source != "" || !conf.managedArtifactStore {
				t.Fatalf("artifact defaults = %+v managed=%v", conf.Core.Artifacts, conf.managedArtifactStore)
			}
			if !conf.Core.Watches.Enabled || conf.Core.Watches.Runner != "all" {
				t.Fatalf("watch defaults = %+v", conf.Core.Watches)
			}
			if !conf.Core.Tasks.Enabled {
				t.Fatalf("task defaults = %+v", conf.Core.Tasks)
			}
			if !conf.MCP.IncludeToolsWithAgent {
				t.Fatalf("service defaults: agent=%+v mcp=%+v", conf.Agent, conf.MCP)
			}
			listed := strings.Join(mcpToolList(conf), ",")
			for _, tool := range []string{"graphql_help", "query_catalog", "execute_saved_query", "validate_where_clause", "ask_graphjin_agent"} {
				if !strings.Contains(","+listed+",", ","+tool+",") {
					t.Fatalf("default MCP toolset %q is missing %q", listed, tool)
				}
			}
		})
	}
}

func TestDirectConfigKeepsLiteralDefaults(t *testing.T) {
	direct := &Config{Core: Core{Mode: "agentic"}}
	if err := normalizeConfigMode(direct); err != nil {
		t.Fatal(err)
	}
	applyRuntimeModeDefaults(direct)
	if direct.Core.Artifacts.Enabled || direct.Core.Watches.Enabled || direct.Core.Tasks.Enabled || direct.MCP.IncludeToolsWithAgent {
		t.Fatalf("direct Go config received parsed defaults: %+v", direct)
	}
}

func TestParsedRuntimeDefaultsRespectOptOutsAndDependencies(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
artifacts:
  enabled: false
watches:
  runner: all
agent:
  enabled: false
mcp:
  include_tools_with_agent: false
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if conf.Core.Artifacts.Enabled || conf.Core.Watches.Enabled || conf.Core.Tasks.Enabled || conf.MCP.IncludeToolsWithAgent {
		t.Fatalf("explicit opt-outs not preserved: artifacts=%+v watches=%+v tasks=%+v agent=%+v mcp=%+v", conf.Core.Artifacts, conf.Core.Watches, conf.Core.Tasks, conf.Agent, conf.MCP)
	}
	if conf.Core.Watches.Runner != "all" {
		t.Fatalf("explicit runner = %q, want all", conf.Core.Watches.Runner)
	}

	invalid, err := NewConfig(`
mode: agentic
artifacts:
  enabled: false
watches:
  enabled: true
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig invalid dependency parse: %v", err)
	}
	if err := validateServiceSources(invalid); err == nil || !strings.Contains(err.Error(), "watches require artifacts.enabled") {
		t.Fatalf("dependency validation error = %v", err)
	}
}

func TestParsedRuntimeDefaultsRespectTaskOptOut(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
tasks:
  enabled: false
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if !conf.Core.Artifacts.Enabled || !conf.Core.Watches.Enabled || conf.Core.Tasks.Enabled {
		t.Fatalf("task opt-out changed related defaults: artifacts=%+v watches=%+v tasks=%+v", conf.Core.Artifacts, conf.Core.Watches, conf.Core.Tasks)
	}

}

func TestManagedArtifactStoreStillValidatesTaskLimits(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
tasks:
  max_entries_per_task: -1
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if !conf.managedArtifactStore || !conf.Core.Tasks.Enabled {
		t.Fatalf("expected managed-store task defaults, got managed=%v tasks=%+v", conf.managedArtifactStore, conf.Core.Tasks)
	}
	if err := validateServiceSources(conf); err == nil || !strings.Contains(err.Error(), "tasks.max_entries_per_task") {
		t.Fatalf("managed-store task validation error = %v", err)
	}
}

func TestParsedRuntimeDefaultsRespectEnvironmentOverrides(t *testing.T) {
	t.Setenv("GJ_ARTIFACTS_ENABLED", "false")
	t.Setenv("GJ_AGENT_ENABLED", "false")
	t.Setenv("GJ_MCP_INCLUDE_TOOLS_WITH_AGENT", "false")
	conf, err := NewConfig("mode: agentic\n", "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if conf.Core.Artifacts.Enabled || conf.Core.Watches.Enabled || conf.Core.Tasks.Enabled || conf.MCP.IncludeToolsWithAgent {
		t.Fatalf("environment opt-outs not preserved: artifacts=%+v watches=%+v tasks=%+v agent=%+v mcp=%+v", conf.Core.Artifacts, conf.Core.Watches, conf.Core.Tasks, conf.Agent, conf.MCP)
	}
}

func TestRemovedMCPSettingsAreRejected(t *testing.T) {
	for _, config := range []string{
		"agent:\n  sampling: off\n",
		"mcp:\n  http_stateful: true\n",
	} {
		if _, err := NewConfig(config, "yaml"); err == nil || !strings.Contains(err.Error(), "was removed") {
			t.Fatalf("removed config %q error = %v", config, err)
		}
	}
	t.Setenv("GJ_AGENT_SAMPLING", "auto")
	if _, err := NewConfig("", "yaml"); err == nil || !strings.Contains(err.Error(), "agent.sampling was removed") {
		t.Fatalf("removed environment alias error = %v", err)
	}
}

func TestExplicitArtifactEnableUsesManagedStore(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
sources:
  - name: app
    kind: database
    type: sqlite
    path: app.sqlite3
artifacts:
  enabled: true
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if !conf.managedArtifactStore || conf.Core.Artifacts.Source != "" {
		t.Fatalf("explicit enable must keep the managed store: source=%q managed=%v", conf.Core.Artifacts.Source, conf.managedArtifactStore)
	}
	if err := conf.NormalizeSources(); err != nil {
		t.Fatalf("normalizeServiceSources: %v", err)
	}
	if conf.Core.Artifacts.Source != "" {
		t.Fatalf("artifact store leaked into the application database %q", conf.Core.Artifacts.Source)
	}
}

func TestFormerManagedArtifactSourceNameIsAllowed(t *testing.T) {
	conf, err := NewConfig(`
mode: agentic
sources:
  - name: __graphjin_artifacts
    kind: database
    type: sqlite
    path: user.sqlite3
`, "yaml")
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	if err := validateServiceSources(conf); err != nil {
		t.Fatalf("former internal alias should be a valid application source name: %v", err)
	}
}

func TestWebUIDefaultsFollowMode(t *testing.T) {
	clearWebUIEnv(t)

	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{name: "implicit dev", config: `app_name: test`, want: true},
		{name: "agentic", config: `mode: agentic`, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conf, err := NewConfig(tt.config, "yaml")
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			if conf.Serv.WebUI != tt.want {
				t.Fatalf("web_ui = %v, want %v", conf.Serv.WebUI, tt.want)
			}
		})
	}
}

func TestWebUIExplicitOverride(t *testing.T) {
	clearWebUIEnv(t)

	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{name: "default disabled", config: `
mode: agentic
web_ui: false
`, want: false},
		{name: "agentic disabled", config: `
mode: agentic
web_ui: false
`, want: false},
		{name: "explicit enabled", config: `
mode: agentic
web_ui: true
`, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conf, err := NewConfig(tt.config, "yaml")
			if err != nil {
				t.Fatalf("NewConfig: %v", err)
			}
			if conf.Serv.WebUI != tt.want {
				t.Fatalf("web_ui = %v, want %v", conf.Serv.WebUI, tt.want)
			}
			if !conf.webUIExplicit {
				t.Fatal("web_ui explicit marker should be set")
			}
		})
	}
}

func clearWebUIEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"GJ_WEB_UI", "SG_WEB_UI", "SJ_WEB_UI"} {
		value, ok := os.LookupEnv(key)
		if !ok {
			continue
		}
		k, v := key, value
		t.Cleanup(func() {
			os.Setenv(k, v) //nolint:errcheck
		})
		os.Unsetenv(key) //nolint:errcheck
	}
}

func TestInvalidModeIsRejected(t *testing.T) {
	_, err := NewConfig(`
mode: secure-ish
`, "yaml")
	if err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("expected unsupported mode error, got %v", err)
	}
}

func TestSourcesAreTheOnlyProviderConfiguration(t *testing.T) {
	clearLegacyDatabaseEnv(t)
	for _, doc := range []string{"", "sources: []", "app_name: test"} {
		conf, err := NewConfig(doc, "yaml")
		if err != nil || conf.Core.Sources == nil || cloneCoreConfig(conf.Core).Sources == nil || conf.DB.Host != "" {
			t.Fatalf("empty install must use sources: %q, %v", doc, err)
		}
	}
	for _, key := range removedProviderKeys {
		for _, prefix := range []string{"", "sources: []\n"} {
			doc := prefix + key + ": {}"
			if _, err := NewConfig(doc, "yaml"); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("accepted obsolete setting %q: %v", doc, err)
			}
			if err := ValidateStoredConfig(doc); err == nil {
				t.Errorf("accepted stored setting %q", doc)
			}
		}
	}
	for _, doc := range []string{
		"tables: [{name: orders, database: shop}]",
		"roles: [{name: staff, tables: [{name: orders}]}]",
		"roles: [{name: staff, tables: []}]",
		"enable_introspection: true", "enable_schema: true", "seed_file: seed.js",
	} {
		if _, err := NewConfig(doc, "yaml"); err == nil {
			t.Errorf("obsolete setting accepted: %s", doc)
		}
		if err := ValidateStoredConfig(doc); err == nil {
			t.Errorf("obsolete stored setting accepted: %s", doc)
		}
	}
	t.Setenv("GJ_DATABASE_HOST", "legacy-host")
	if _, err := NewConfig("sources: []", "yaml"); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("legacy environment accepted: %v", err)
	}
}

// clearLegacyDatabaseEnv removes any GJ_DATABASE_* / SJ_DATABASE_* /
// SG_DATABASE_* values from the process environment for the duration
// of the test, so a developer's shell can't make these tests flaky.
func clearLegacyDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, e := range os.Environ() {
		kv := strings.SplitN(e, "=", 2)
		k := kv[0]
		if strings.HasPrefix(k, "GJ_DATABASE_") ||
			strings.HasPrefix(k, "SJ_DATABASE_") ||
			strings.HasPrefix(k, "SG_DATABASE_") {
			t.Setenv(k, kv[1])
			os.Unsetenv(k) //nolint:errcheck
		}
	}
}

func TestDocumentAuthorConfig(t *testing.T) {
	conf, err := NewConfig("agent:\n  document_author: axagent\n", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if conf.Agent.DocumentAuthor != "axagent" || conf.Agent.Selection.Documents {
		t.Fatal("document author and selection should be independent")
	}
	if _, err := NewConfig("agent:\n  document_author: unknown\n", "yaml"); err == nil || !strings.Contains(err.Error(), "agent.document_author") {
		t.Fatal("invalid document author accepted", err)
	}
}

func TestRemovedAgentSettingsDoNotAffectTheLead(t *testing.T) {
	t.Setenv("GJ_AGENT_ENABLED", "false")
	t.Setenv("GJ_AGENT_LEAD_ENABLED", "false")
	conf, err := NewConfig(`
agent:
  enabled: false
  max_steps: 10
  timeout_seconds: 360
  lead:
    enabled: false
    max_steps: 1
    max_parallel: 1
    max_questions: 1
    timeout_seconds: 800
    model: lead-test
`, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !conf.Core.Threads.Enabled || !conf.Memory.Enabled || conf.Agent.Lead.Model != "lead-test" {
		t.Fatalf("lead settings or conversation storage were lost: %+v", conf.Agent.Lead)
	}
	if !strings.Contains(strings.Join(mcpToolList(conf), ","), mcpToolAskGraphJinAgent) {
		t.Fatal("the old switches removed the lead from MCP")
	}
	if conf.Agent.MaxSteps != 10 || conf.Agent.TurnSeconds() != 360 {
		t.Fatalf("worker limits were lost: steps=%d turn_seconds=%d", conf.Agent.MaxSteps, conf.Agent.TurnSeconds())
	}
}

func TestRemovedOptionsCannotBeEnabledOrDisabled(t *testing.T) {
	for _, v := range []string{"true", "false"} {
		for _, prefix := range []string{"artifacts:\n  auto_init: ", "mcp:\n  allow_config_updates: ", "system:\n  capabilities:\n    config.write: ", "auth:\n  development: "} {
			if _, err := NewConfig(prefix+v, "yaml"); err == nil {
				t.Errorf("accepted removed option %s%s", prefix, v)
			}
		}
		t.Setenv("GJ_ARTIFACTS_AUTO_INIT", v)
		if _, err := NewConfig("", "yaml"); err == nil {
			t.Error("accepted removed environment setting")
		}
		os.Unsetenv("GJ_ARTIFACTS_AUTO_INIT")
	}
}

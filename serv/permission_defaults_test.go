package serv

import (
	"strings"
	"testing"
)

// Keep the installer's settings separate from the machine running the test.
func clearPermissionEnv(t *testing.T) {
	t.Helper()
	for _, key := range configEnvKeys {
		if strings.HasPrefix(key, "permission_workflows.") || strings.HasPrefix(key, "agent.selection.") {
			t.Setenv("GJ_"+strings.ToUpper(strings.ReplaceAll(key, ".", "_")), "")
		}
	}
}

func parsedPermissionConfig(t *testing.T, doc string) *Config {
	t.Helper()
	c, err := NewConfig(doc, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPermissionInstallationDefaults(t *testing.T) {
	clearPermissionEnv(t)
	c := parsedPermissionConfig(t, "")
	all := PermissionWorkflowConfig{TeamReports: true, ReportSections: true, BotChecks: true}
	if c.PermissionWorkflows != all || c.AccessUsageDays != 30 || c.Agent.Selection.Active() {
		t.Fatal("unexpected empty installation defaults", c.PermissionWorkflows, c.AccessUsageDays, c.Agent.Selection)
	}
	if all.allows(permission{Kind: "unknown"}) {
		t.Fatal("unknown operation became available")
	}

	c = parsedPermissionConfig(t, "permission_workflows: {report_sections: false}\naccess_usage_days: 0")
	if c.PermissionWorkflows != (PermissionWorkflowConfig{TeamReports: true, BotChecks: true}) || c.AccessUsageDays != 0 {
		t.Fatal("explicit opt-outs lost", c.PermissionWorkflows, c.AccessUsageDays)
	}
	t.Setenv("GJ_PERMISSION_WORKFLOWS_TEAM_REPORTS", "false")
	t.Setenv("GJ_PERMISSION_WORKFLOWS_BOT_CHECKS", "false")
	c = parsedPermissionConfig(t, "permission_workflows: {team_reports: true, report_sections: false}\naccess_usage_days: 365")
	if c.PermissionWorkflows != (PermissionWorkflowConfig{}) || c.AccessUsageDays != 365 {
		t.Fatal("environment overrides or custom retention lost", c.PermissionWorkflows, c.AccessUsageDays)
	}
	for _, days := range []string{"-1", "366"} {
		if _, err := NewConfig("access_usage_days: "+days, "yaml"); err == nil {
			t.Fatal("invalid retention accepted", days)
		}
	}
}

const permissionSelectionProfile = "provider: scripted, model: selector, api_key_env: TEST_SELECTION_KEY"

func TestPermissionSelectionDefaults(t *testing.T) {
	clearPermissionEnv(t)
	t.Setenv("TEST_SELECTION_KEY", "fixture")
	for _, profile := range []string{
		"", "provider: scripted, model: selector", "provider: scripted, api_key_env: TEST_SELECTION_KEY",
		"model: selector, api_key_env: TEST_SELECTION_KEY", "provider: scripted, model: '  ', api_key_env: TEST_SELECTION_KEY",
		permissionSelectionProfile + ", permissions: false",
	} {
		c := parsedPermissionConfig(t, "agent: {provider: openai, model: gpt-6-luna, selection: {"+profile+"}}")
		if c.Agent.Selection.Active() {
			t.Fatalf("unexpected selection for %q", profile)
		}
	}
	t.Setenv("GJ_AGENT_SELECTION_PROVIDER", "scripted")
	t.Setenv("GJ_AGENT_SELECTION_MODEL", "selector")
	t.Setenv("GJ_AGENT_SELECTION_API_KEY_ENV", "TEST_SELECTION_KEY")
	c := parsedPermissionConfig(t, "")
	s := c.Agent.Selection
	if !s.Permissions || s.Reviews || s.Documents || s.Enabled || agentStatusFromConfig(c.Agent, nil).Selection == nil {
		t.Fatal("expected only permission lookups", s)
	}
	if parsedPermissionConfig(t, "agent: {selection: {permissions: false}}").Agent.Selection.Permissions {
		t.Fatal("configured profile overrode permission opt-out")
	}
	t.Setenv("GJ_AGENT_SELECTION_PERMISSIONS", "false")
	s = parsedPermissionConfig(t, "agent: {selection: {reviews: true, permissions: true}}").Agent.Selection
	if s.Permissions || !s.Reviews {
		t.Fatal("independent opt-out lost", s)
	}
	// A copied profile must not drop false and silently re-enable lookups.
	clearPermissionEnv(t)
	restored, err := NewConfig(jsonText(map[string]any{"agent": map[string]any{"selection": s}}), "json")
	if err != nil || restored.Agent.Selection.Permissions || !restored.Agent.Selection.Reviews {
		t.Fatal("permission opt-out lost in JSON", err)
	}
}

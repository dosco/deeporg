package serv

import (
	"context"
	"sort"
	"strings"
)

// NextOption is a machine-readable next-step option for MCP orchestration.
type NextOption struct {
	Tool         string         `json:"tool"`
	Priority     int            `json:"priority"`
	Reason       string         `json:"reason,omitempty"`
	When         string         `json:"when,omitempty"`
	RequiredArgs []string       `json:"required_args,omitempty"`
	OptionalArgs []string       `json:"optional_args,omitempty"`
	ArgsTemplate map[string]any `json:"args_template,omitempty"`
}

// NextGuidance contains the recommended next MCP tool call and alternatives.
type NextGuidance struct {
	StateCode       string       `json:"state_code"`
	RecommendedTool string       `json:"recommended_tool,omitempty"`
	Options         []NextOption `json:"options,omitempty"`
}

func nextOption(
	tool string,
	priority int,
	reason string,
	when string,
	requiredArgs []string,
	optionalArgs []string,
) NextOption {
	return NextOption{
		Tool:         tool,
		Priority:     priority,
		Reason:       reason,
		When:         when,
		RequiredArgs: requiredArgs,
		OptionalArgs: optionalArgs,
	}
}

func (ms *mcpServer) toolAvailable(tool string) bool {
	if ms.srv != nil {
		_, ok := ms.srv.ListTools()[tool]
		return ok
	}

	if ms.service == nil || ms.service.conf() == nil {
		return false
	}

	for _, name := range dataToolList(ms.service.conf()) {
		if name == tool {
			return true
		}
	}
	return false
}

func (ms *mcpServer) newNextGuidance(stateCode string, options []NextOption) *NextGuidance {
	out := &NextGuidance{StateCode: stateCode}

	for _, opt := range options {
		if ms.toolAvailable(opt.Tool) {
			opt.ArgsTemplate = ms.enrichNextOptionTemplate(opt)
			out.Options = append(out.Options, opt)
		}
	}

	sort.SliceStable(out.Options, func(i, j int) bool {
		if out.Options[i].Priority != out.Options[j].Priority {
			return out.Options[i].Priority < out.Options[j].Priority
		}
		return out.Options[i].Tool < out.Options[j].Tool
	})

	if len(out.Options) > 0 {
		out.RecommendedTool = out.Options[0].Tool
	}

	return out
}

func (ms *mcpServer) newNextGuidanceForContext(ctx context.Context, stateCode string, options []NextOption) *NextGuidance {
	out := &NextGuidance{StateCode: stateCode}

	for _, opt := range options {
		if ms.toolAvailableForContext(ctx, opt.Tool) {
			opt.ArgsTemplate = ms.enrichNextOptionTemplate(opt)
			out.Options = append(out.Options, opt)
		}
	}

	sort.SliceStable(out.Options, func(i, j int) bool {
		if out.Options[i].Priority != out.Options[j].Priority {
			return out.Options[i].Priority < out.Options[j].Priority
		}
		return out.Options[i].Tool < out.Options[j].Tool
	})

	if len(out.Options) > 0 {
		out.RecommendedTool = out.Options[0].Tool
	}

	return out
}

func (ms *mcpServer) nextForConfigUpdate(result ConfigUpdateResult) *NextGuidance {
	msg := strings.ToLower(result.Message)
	hasConnFailure := strings.Contains(msg, "connection test failed")
	hasSchemaFailure := strings.Contains(msg, "schema discovery found no tables")

	for _, e := range result.Errors {
		le := strings.ToLower(e)
		if strings.Contains(le, "connection failed") {
			hasConnFailure = true
		}
		if strings.Contains(le, "schema not ready") {
			hasSchemaFailure = true
		}
	}

	if hasConnFailure {
		return ms.newNextGuidance("config_connection_failed", []NextOption{
			nextOption(
				"discover_databases",
				1,
				"Config update failed due to connection issues.",
				"Discover reachable endpoints before retrying config update.",
				nil,
				[]string{"targets", "user", "password", "scan_unix_sockets"},
			),
			nextOption(
				"test_database_connection",
				2,
				"Validate explicit endpoint credentials before applying config.",
				"Use candidate_id or config payload for verification.",
				nil,
				[]string{"candidate_id", "config"},
			),
			nextOption(
				"update_current_config",
				3,
				"Retry config update with corrected connection details.",
				"Use explicit databases host/port/user/password/dbname values.",
				nil,
				[]string{"databases"},
			),
		})
	}

	if hasSchemaFailure {
		return ms.newNextGuidance("config_schema_not_ready", []NextOption{
			nextOption(
				"list_databases",
				1,
				"Config reloaded but no tables were discovered.",
				"Inspect available databases and pick one with user tables.",
				nil,
				nil,
			),
			nextOption(
				"update_current_config",
				2,
				"Adjust dbname or create a database.",
				"An administrator can create the source if needed.",
				nil,
				[]string{"databases", "create_if_not_exists"},
			),
			nextOption(
				"get_onboarding_status",
				3,
				"Check current schema readiness.",
				"Confirm state after config adjustments.",
				nil,
				nil,
			),
		})
	}

	if result.Success {
		if ms.service.gj() != nil && ms.service.gj().SchemaReady() {
			return ms.newNextGuidance("config_applied_schema_ready", []NextOption{
				nextOption(
					"query_catalog",
					1,
					"Configuration applied and schema is ready.",
					"Proceed to catalog discovery and query planning.",
					nil,
					[]string{"search", "where"},
				),
			})
		}
		return ms.newNextGuidance("config_applied_schema_pending", []NextOption{
			nextOption(
				"get_onboarding_status",
				1,
				"Configuration applied but schema readiness is not confirmed.",
				"Check onboarding status before querying.",
				nil,
				nil,
			),
			nextOption(
				"reload_schema",
				2,
				"Refresh schema if database objects changed recently.",
				"Use when tables were created after service startup.",
				nil,
				nil,
			),
		})
	}

	return ms.newNextGuidance("config_update_with_errors", []NextOption{
		nextOption(
			"get_onboarding_status",
			1,
			"Configuration update returned errors.",
			"Inspect current readiness before next change.",
			nil,
			nil,
		),
		nextOption(
			"update_current_config",
			2,
			"Retry with corrected configuration values.",
			"Apply targeted updates to the failed sections.",
			nil,
			nil,
		),
	})
}

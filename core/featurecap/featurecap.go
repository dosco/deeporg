// Package featurecap defines capabilities for GraphJin-owned features.
//
// These are deliberately separate from sourcecap: sources are external graph
// providers, while system roots and workflows are built into GraphJin.
package featurecap

import (
	"sort"
	"strings"
)

const (
	ModeAgentic = "agentic"
)

const (
	KindSystem    = "system"
	KindWorkflows = "workflows"
)

const (
	ActionRead    = "read"
	ActionWrite   = "write"
	ActionExecute = "execute"
	ActionReload  = "reload"
	ActionQuery   = "query"
	ActionMutate  = "mutate"
)

const EnforcementRuntime = "runtime"

const (
	MCPAllowSchemaReload    = "allow_schema_reload"
	MCPAllowSchemaUpdates   = "allow_schema_updates"
	MCPAllowRawQueries      = "allow_raw_queries"
	MCPAllowMutations       = "allow_mutations"
	MCPAllowDevTools        = "allow_dev_tools"
	MCPAllowWorkflowUpdates = "allow_workflow_updates"
)

const (
	KeyCatalogRead      = "catalog.read"
	KeySecurityRead     = "security.read"
	KeyConfigRead       = "config.read"
	KeyRuntimeRead      = "runtime.read"
	KeyPulseRead        = "pulse.read"
	KeyRawGraphQLQuery  = "raw_graphql.query"
	KeyRawGraphQLMutate = "raw_graphql.mutate"
	KeySchemaReload     = "schema.reload"
	KeySchemaWrite      = "schema.write"
	KeyConnectorWrite   = "connector.write"
	KeyDevToolsRead     = "dev_tools.read"

	KeyWorkflowExecute = "execute"
	KeyWorkflowRead    = "read"
	KeyWorkflowWrite   = "write"
)

// Definition is the source of truth for a public feature capability.
type Definition struct {
	Kind           string
	Key            string
	Action         string
	Summary        string
	Reason         string
	Recommendation string
	Severity       string
	Enforcement    string
	ReadOnlyBlocks bool
	DefaultAgentic bool
	MCPFlag        string
	ExampleValue   string
}

var kindOrder = []string{KindSystem, KindWorkflows}

var systemRoots = []string{
	"gj_catalog", "gj_security", "gj_runtime", "gj_config", "gj_artifacts",
	"gj_watch", "gj_watch_event", "gj_task", "gj_task_entry", "gj_workflow", "gj_workflow_execution",
	"gj_document", "gj_thread", "gj_thread_message", "gj_thread_run", "gj_approval", "gj_notification", "gj_review", "gj_access_history", "gj_pulse",
}

var definitions = []Definition{
	def(KindSystem, KeyCatalogRead, ActionRead, true, "medium", false, "Read the GraphJin catalog."),
	def(KindSystem, KeySecurityRead, ActionRead, false, "high", false, "Read detailed GraphJin security audit rows."),
	def(KindSystem, KeyConfigRead, ActionRead, true, "high", false, "Read GraphJin configuration rows."),
	def(KindSystem, KeyRuntimeRead, ActionRead, true, "medium", false, "Read compact GraphJin runtime status and recent redacted events."),
	def(KindSystem, KeyPulseRead, ActionRead, true, "medium", false, "Read a personal summary of verified tasks and pending decisions."),
	def(KindSystem, KeyRawGraphQLQuery, ActionQuery, false, "high", false, "Allow direct GraphQL queries from data commands.", mcp(MCPAllowRawQueries)),
	def(KindSystem, KeyRawGraphQLMutate, ActionMutate, false, "critical", true, "Allow data commands to submit GraphQL mutations.", mcp(MCPAllowMutations)),
	def(KindSystem, KeySchemaReload, ActionReload, false, "high", true, "Reload GraphJin schema metadata.", mcp(MCPAllowSchemaReload)),
	def(KindSystem, KeySchemaWrite, ActionWrite, false, "critical", true, "Write schema changes through GraphJin tools.", mcp(MCPAllowSchemaUpdates)),
	def(KindSystem, KeyConnectorWrite, ActionExecute, false, "critical", true, "Allow admin-enabled MCP writes after individual human approval."),
	def(KindSystem, KeyDevToolsRead, ActionRead, false, "medium", false, "Read development and diagnostic tool output.", mcp(MCPAllowDevTools)),

	def(KindWorkflows, KeyWorkflowExecute, ActionExecute, true, "critical", true, "Execute approved workflows."),
	def(KindWorkflows, KeyWorkflowRead, ActionRead, false, "high", false, "Read workflow definitions and code."),
	def(KindWorkflows, KeyWorkflowWrite, ActionWrite, false, "high", true, "Write workflow definitions and code.", mcp(MCPAllowWorkflowUpdates)),
}

var byKind map[string][]Definition
var byKindKey map[string]Definition

func init() {
	byKind = make(map[string][]Definition)
	byKindKey = make(map[string]Definition)
	for _, definition := range definitions {
		byKind[definition.Kind] = append(byKind[definition.Kind], definition)
		byKindKey[definition.Kind+"\x00"+definition.Key] = definition
	}
}

func def(kind, key, action string, agentic bool, severity string, readOnlyBlocks bool, summary string, opts ...func(*Definition)) Definition {
	d := Definition{
		Kind: kind, Key: key, Action: action, Summary: summary,
		Reason:         "Built-in feature capabilities expose GraphJin-owned behavior.",
		Recommendation: "Keep this capability disabled unless the deployment needs it.",
		Severity:       severity, Enforcement: EnforcementRuntime, ReadOnlyBlocks: readOnlyBlocks,
		DefaultAgentic: agentic,
	}
	for _, opt := range opts {
		opt(&d)
	}
	if agentic {
		d.ExampleValue = "true"
	} else {
		d.ExampleValue = "false"
	}
	return d
}

func mcp(flag string) func(*Definition) {
	return func(d *Definition) { d.MCPFlag = flag }
}

func Kinds() []string { return append([]string(nil), kindOrder...) }

func SystemRoots() []string { return append([]string(nil), systemRoots...) }

func ValidSystemRoot(root string) bool {
	root = strings.ToLower(strings.TrimSpace(root))
	for _, candidate := range systemRoots {
		if root == candidate {
			return true
		}
	}
	return false
}

func Definitions(kind string) []Definition {
	return append([]Definition(nil), byKind[strings.ToLower(strings.TrimSpace(kind))]...)
}

func Lookup(kind, key string) (Definition, bool) {
	d, ok := byKindKey[strings.ToLower(strings.TrimSpace(kind))+"\x00"+strings.TrimSpace(key)]
	return d, ok
}

func ValidKeys(kind string) []string {
	defs := Definitions(kind)
	keys := make([]string, 0, len(defs))
	for _, d := range defs {
		keys = append(keys, d.Key)
	}
	return keys
}

func ValidKeyList(kind string) string { return strings.Join(ValidKeys(kind), ", ") }

func CapabilityMap() map[string][]string {
	out := make(map[string][]string, len(kindOrder))
	for _, kind := range kindOrder {
		out[kind] = ValidKeys(kind)
	}
	return out
}

func SortedDefinitions() []Definition {
	out := append([]Definition(nil), definitions...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Key < out[j].Key
	})
	return out
}

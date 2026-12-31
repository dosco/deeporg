package serv

// MCPCLIResource describes a first-class CLI shortcut for a static MCP resource.
// The server owns this catalog so GraphJin's client and server surfaces stay aligned.
type MCPCLIResource struct {
	Command string
	URI     string
	Short   string
}

const (
	CatalogOverviewResourceURI     = "graphjin://catalog/overview"
	CatalogEntrypointsResourceURI  = "graphjin://catalog/entrypoints"
	CatalogCapabilitiesResourceURI = "graphjin://catalog/capabilities"
	QuerySyntaxResourceURI         = "graphjin://syntax/query"
	MutationSyntaxResourceURI      = "graphjin://syntax/mutation"
	WorkflowGuideResourceURI       = "graphjin://guides/workflow"
)

var mcpCLIResources = []MCPCLIResource{
	{
		Command: "catalog_overview",
		URI:     CatalogOverviewResourceURI,
		Short:   "Read the GraphJin catalog overview resource",
	},
	{
		Command: "catalog_entrypoints",
		URI:     CatalogEntrypointsResourceURI,
		Short:   "Read the GraphJin catalog entrypoints resource",
	},
	{
		Command: "catalog_capabilities",
		URI:     CatalogCapabilitiesResourceURI,
		Short:   "Read the GraphJin catalog capabilities resource",
	},
	{
		Command: "js_runtime_api",
		URI:     JSRuntimeResourceURI,
		Short:   "Read the GraphJin JS runtime API resource",
	},
}

// MCPAllToolNames lists the public tools. Data commands use normal API credentials.
func MCPAllToolNames() []string { return []string{mcpToolAskGraphJinAgent} }

// CLIDataCommands lists the non-MCP database commands supported by the CLI.
func CLIDataCommands() []string {
	return []string{"graphql_help", "query_catalog", "validate_where_clause", "execute_saved_query", "execute_graphql"}
}

// MCPCLIResources returns the static resource shortcuts GraphJin CLI should expose.
func MCPCLIResources() []MCPCLIResource {
	out := make([]MCPCLIResource, len(mcpCLIResources))
	copy(out, mcpCLIResources)
	return out
}

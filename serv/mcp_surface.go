package serv

const (
	CatalogOverviewResourceURI     = "graphjin://catalog/overview"
	CatalogEntrypointsResourceURI  = "graphjin://catalog/entrypoints"
	CatalogCapabilitiesResourceURI = "graphjin://catalog/capabilities"
	QuerySyntaxResourceURI         = "graphjin://syntax/query"
	MutationSyntaxResourceURI      = "graphjin://syntax/mutation"
	WorkflowGuideResourceURI       = "graphjin://guides/workflow"
)

// MCPAllToolNames lists the public tools. Data commands use normal API credentials.
func MCPAllToolNames() []string { return []string{mcpToolAskGraphJinAgent} }

// CLIDataCommands lists the non-MCP database commands supported by the CLI.
func CLIDataCommands() []string {
	return []string{"graphql_help", "query_catalog", "validate_where_clause", "execute_saved_query", "execute_graphql"}
}

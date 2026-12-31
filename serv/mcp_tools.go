package serv

import (
	"context"
	"encoding/json"
	"fmt"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
)

// registerExecutionTools registers the query execution tools
func (ms *mcpServer) registerExecutionTools() {
	// execute_graphql - Only registered when AllowRawQueries is true
	if ms.service.conf().MCP.AllowRawQueries {
		ms.srv.AddTool(mcp.NewTool(
			"execute_graphql",
			mcp.WithDescription("Execute a GraphJin GraphQL query or mutation against the database. "+
				"Use query_catalog and query_catalog(id: ...) to learn the DSL syntax first."),
			mcp.WithString("query",
				mcp.Required(),
				mcp.Description("The GraphQL query or mutation to execute. Use GraphJin DSL syntax."),
			),
			mcp.WithObject("variables",
				mcp.Description("Variables to pass to the query"),
			),
			mcp.WithString("namespace",
				mcp.Description("Optional namespace for multi-tenant deployments"),
			),
		), ms.handleExecuteGraphQL)
	}

	// execute_saved_query - Execute a pre-defined saved query
	ms.srv.AddTool(mcp.NewTool(
		"execute_saved_query",
		mcp.WithDescription("Run a saved query by name with the caller's current permissions. "+
			"Use query_catalog to find available saved queries and inspect the variable contract."),
		mcp.WithString("name",
			mcp.Required(),
			mcp.Description("Name of the saved query to execute"),
		),
		mcp.WithObject("variables",
			mcp.Description("Variables to pass to the query"),
		),
		mcp.WithString("namespace",
			mcp.Description("Optional namespace for multi-tenant deployments"),
		),
	), ms.handleExecuteSavedQuery)
}

// ExecuteResult represents the result of a query execution
type ExecuteResult struct {
	Data       json.RawMessage        `json:"data"`
	Errors     []ErrorInfo            `json:"errors,omitempty"`
	Extensions *core.ResultExtensions `json:"extensions,omitempty"`
	// Truncation marks result lists that reached their compiled row limit —
	// pages, not populations. Callers must not aggregate over them.
	Truncation *gjagent.TruncationInfo `json:"truncation,omitempty"`
	// Naming marks rows identified only by key while the schema has a
	// column that names them.
	Naming *gjagent.NamingInfo `json:"naming,omitempty"`
}

// attachExecuteTruncation decorates a successful execution result with the
// shared truncation marker when any list hit its compiled limit.
func attachExecuteTruncation(result ExecuteResult, res *core.Result) ExecuteResult {
	if res == nil || len(result.Errors) != 0 {
		return result
	}
	if roots := res.TruncatedRoots(); len(roots) != 0 {
		result.Truncation = &gjagent.TruncationInfo{Roots: roots, Message: gjagent.TruncationMessage(roots)}
	}
	result.Naming = gjagent.NamingFor(res)
	return result
}

// ErrorInfo represents an error from query execution
type ErrorInfo struct {
	Message    string         `json:"message"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

// heldRunWriteRefusal answers a write made inside an agent run whose writes
// wait for the user's approval, by code the run started (a workflow script)
// rather than by the agent itself: only the agent's own writes can be held.
const heldRunWriteRefusal = "this write did NOT run: it needs the user's approval, and a workflow the agent starts cannot ask for it. " +
	"Make the change with execute_graphql instead, where it is held for the user's approval."

// handleExecuteGraphQL executes a GraphQL query or mutation
func (ms *mcpServer) handleExecuteGraphQL(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx = ms.effectiveContext(ctx)
	if isAgentCaller(ctx) {
		ctx = core.WithoutDataCache(ctx)
	}
	// Check if raw queries are allowed
	if !ms.service.conf().MCP.AllowRawQueries {
		return mcp.NewToolResultError("raw queries are not allowed. Use execute_saved_query instead or enable allow_raw_queries in config."), nil
	}

	args := req.GetArguments()
	query, _ := args["query"].(string)
	namespace, _ := args["namespace"].(string)

	if query == "" {
		return mcp.NewToolResultError("query is required"), nil
	}

	// Check if this is a mutation and if mutations are allowed
	if isMutation(query) && !ms.service.conf().MCP.AllowMutations {
		return mcp.NewToolResultError("mutations are not allowed. Enable allow_mutations in config."), nil
	}
	if isMutation(query) && gjagent.WritesHeld(ctx) {
		return mcp.NewToolResultError(heldRunWriteRefusal), nil
	}

	// Convert variables map to JSON
	var varsJSON json.RawMessage
	if vars, ok := args["variables"].(map[string]any); ok && len(vars) > 0 {
		// Expand cursor IDs to full encrypted cursors
		expandedVars, err := ms.expandCursorIDs(ctx, vars)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("cursor lookup failed: %v", err)), nil
		}
		varsJSON, err = json.Marshal(expandedVars)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid variables: %v", err)), nil
		}
	}

	var rc core.RequestConfig
	if namespace != "" {
		rc.SetNamespace(namespace)
	} else {
		rc.SetNamespace(ms.getNamespace())
	}
	ctx = ms.service.applyIdentityContext(ctx)

	if err := ms.service.checkGraphJinInitialized(); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	if isAgentCaller(ctx) && isMutation(query) && ms.service.mayProposeConfigChange(ctx) {
		// An admin's client proposes a configuration change; it is held for
		// the admin's approval, never applied here. Anyone else's runs as
		// them below, where gj_config reads as a root that does not exist.
		if touches, _ := configChangeActions(gjagent.MutationActionsWith(query, ms.service.apiRootActions())); touches {
			ns, _ := rc.GetNamespace()
			return ms.proposeConfigChange(ctx, args, query, varsJSON, ns)
		}
	}

	res, err := ms.service.gj().GraphQL(ctx, query, varsJSON, &rc)
	ms.service.recordGraphQLAccessFailures(ctx, query, res, err)

	result := ms.executionResult(ctx, "execute_graphql", query, res, err)
	return ms.toolResultJSON("execute_graphql", args, result)
}

// Plans and receipts can be the entire response. A failed multi-source
// write can still carry committed outcomes needed to recover safely.
func (ms *mcpServer) executionResult(ctx context.Context, tool, query string, res *core.Result, err error) ExecuteResult {
	var result ExecuteResult
	if res != nil {
		result.Extensions = res.Extensions
		for _, e := range res.Errors {
			result.Errors = append(result.Errors, ms.errorInfoFromCoreError(ctx, query, e, tool))
		}
	}
	if err != nil {
		if len(result.Errors) == 0 {
			result.Errors = []ErrorInfo{ms.errorInfo(ctx, query, err.Error(), tool)}
		}
		return result
	}
	if res != nil {
		result.Data = ms.processCursorsForMCP(ctx, res.Data)
	}
	return attachExecuteTruncation(result, res)
}

// handleExecuteSavedQuery executes a saved query by name
func (ms *mcpServer) handleExecuteSavedQuery(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx = ms.effectiveContext(ctx)
	if isAgentCaller(ctx) {
		ctx = core.WithoutDataCache(ctx)
	}
	args := req.GetArguments()
	name, _ := args["name"].(string)
	namespace, _ := args["namespace"].(string)

	if name == "" {
		return mcp.NewToolResultError("query name is required"), nil
	}

	// Convert variables map to JSON
	var varsJSON json.RawMessage
	if vars, ok := args["variables"].(map[string]any); ok && len(vars) > 0 {
		// Expand cursor IDs to full encrypted cursors
		expandedVars, err := ms.expandCursorIDs(ctx, vars)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("cursor lookup failed: %v", err)), nil
		}
		varsJSON, err = json.Marshal(expandedVars)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid variables: %v", err)), nil
		}
	}

	var rc core.RequestConfig
	if namespace != "" {
		rc.SetNamespace(namespace)
	} else {
		rc.SetNamespace(ms.getNamespace())
	}

	if err := ms.service.checkGraphJinInitialized(); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	ctx = ms.service.applyIdentityContext(ctx)
	if held := gjagent.WritesHeld(ctx); held || !ms.service.conf().MCP.AllowMutations {
		mutation, err := ms.service.savedQueryIsMutation(ctx, name, &rc)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if mutation && !ms.service.conf().MCP.AllowMutations {
			return mcp.NewToolResultError("mutations are not allowed. Enable allow_mutations in config."), nil
		}
		if mutation {
			return mcp.NewToolResultError(heldRunWriteRefusal), nil
		}
	}
	res, err := ms.service.executeSavedQueryByName(ctx, name, varsJSON, &rc)

	result := ms.executionResult(ctx, "execute_saved_query", "", res, err)
	return ms.toolResultJSON("execute_saved_query", args, result)
}

// isMutation checks if a GraphQL document contains a mutation operation.
func isMutation(query string) bool {
	return gjagent.ContainsMutationOperation(query)
}

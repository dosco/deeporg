package serv

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/server"
)

// A legacy installation that explicitly opted out of data tools must
// not silently gain a direct CLI API. Go configurations use literal values.
func (cfg *Config) cliDataEnabled() bool {
	if cfg.mcpDisabled() || cfg.MCP.Only {
		return false
	}
	return cfg.MCP.IncludeToolsWithAgent || (cfg.parsedConfig && !cfg.settingExplicit("mcp.include_tools_with_agent"))
}

// The CLI signs in to the regular account API. An MCP session or MCP-only
// OAuth token must never grant access to direct data commands.
func (s1 *HttpService) cliDataHandler(ns *string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		cfg := s.conf()
		if !cfg.cliDataEnabled() {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		var req struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxReadBytes))
		if err != nil || json.Unmarshal(body, &req) != nil || req.Name == "" {
			http.Error(w, "invalid CLI request", http.StatusBadRequest)
			return
		}
		ctx := withAgentCaller(s.applyIdentityContext(r.Context()))
		ms := &mcpServer{service: s, ctx: ctx}
		if !slices.Contains(dataToolList(cfg), req.Name) || !ms.toolVisibleForContext(ctx, req.Name) {
			http.Error(w, "tool not found", http.StatusNotFound)
			return
		}
		// Reuse the handlers' source policies and approval checks. Keep this
		// dispatch explicit, so a new internal tool never becomes a CLI API.
		var run server.ToolHandler
		switch req.Name {
		case "graphql_help":
			run = ms.handleGraphQLHelp
		case "query_catalog":
			run = ms.handleQueryCatalog
		case "execute_graphql":
			extendDeadlineForWorkflow(w, cfg)
			run = ms.handleExecuteGraphQL
		case "execute_saved_query":
			extendDeadlineForWorkflow(w, cfg)
			run = ms.handleExecuteSavedQuery
		case "validate_where_clause":
			run = ms.handleValidateWhereClause
		default:
			http.NotFound(w, r)
			return
		}
		if ns != nil {
			if req.Arguments == nil {
				req.Arguments = make(map[string]any)
			}
			req.Arguments["namespace"] = *ns
		}
		result, err := run(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: req.Name, Arguments: req.Arguments}})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		value, err := decodeWorkflowToolResult(result)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !core.SourceAccessStillCurrent(ctx) {
			http.Error(w, "account access changed", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	})
}

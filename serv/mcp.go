package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/server"
)

// mcpMarshalJSON marshals data to JSON without HTML escaping.
// This ensures characters like <, >, and & are not converted to Unicode escapes
// (e.g., \u003c, \u003e, \u0026) making output more readable for LLM clients.
func mcpMarshalJSON(v any, indent bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// Encode adds a trailing newline; trim it to match MarshalIndent behavior
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// mcpToolResultJSONBytes returns a tool result with both JSON text fallback and
// StructuredContent so MCP clients can consume typed data without reparsing text.
func mcpToolResultJSONBytes(data []byte) *mcp.CallToolResult {
	var structured any
	if err := json.Unmarshal(data, &structured); err != nil {
		return mcp.NewToolResultText(string(data))
	}
	return mcp.NewToolResultStructured(structured, string(data))
}

func mcpInjectNextJSON(data []byte, next *NextGuidance) ([]byte, error) {
	if next == nil {
		return data, nil
	}

	var payload any
	if err := json.Unmarshal(data, &payload); err != nil {
		return data, nil
	}

	body, ok := payload.(map[string]any)
	if !ok {
		return data, nil
	}
	if _, exists := body["next"]; exists {
		return data, nil
	}

	body["next"] = next
	return mcpMarshalJSON(body, true)
}

func (ms *mcpServer) toolResultJSON(tool string, args map[string]any, payload any) (*mcp.CallToolResult, error) {
	data, err := mcpMarshalJSON(payload, true)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	if next := ms.nextForToolCall(tool, args, payload); next != nil {
		data, err = mcpInjectNextJSON(data, next)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}

	return mcpToolResultJSONBytes(data), nil
}

// Public transports always use the lead, including on upgraded installations.
func mcpToolList(conf *Config) []string {
	if conf.mcpDisabled() {
		return nil
	}
	return MCPAllToolNames()
}

// Data workers, workflows and isolated evaluations use a separate registry.
// Never use this list to register or advertise the public MCP endpoint.
func dataToolList(conf *Config) []string {
	if conf.mcpDisabled() {
		return nil
	}
	tools := []string{"graphql_help"}
	if conf.catalogToolsEnabled() {
		tools = append(tools, "query_catalog")
	}
	tools = append(tools, "execute_saved_query", "validate_where_clause")
	if conf.MCP.AllowRawQueries {
		tools = append(tools, "execute_graphql")
	}
	return append(tools, mcpToolAskGraphJinAgent)
}

// mcpServer wraps the MCP server instance
type mcpServer struct {
	srv              *server.MCPServer
	service          *graphjinService
	ctx              context.Context // Auth context (user_id, user_role)
	workflowToolUsed bool            // Only the per-script local registry records this.
}

// The public transport has no data tools or catalog instructions. In
// particular, a client cannot call an unlisted tool by guessing its name.
func (s *graphjinService) newMCPServerWithContext(ctx context.Context) *mcpServer {
	ms := &mcpServer{service: s, ctx: ctx}
	ms.srv = server.NewMCPServer("graphjin", version,
		server.WithInstructions(mcpServerInstructions(s.conf())),
		server.WithToolFilter(func(callCtx context.Context, tools []mcp.Tool) []mcp.Tool {
			if !ms.toolVisibleForContext(ms.effectiveContext(callCtx), mcpToolAskGraphJinAgent) {
				return nil
			}
			return tools
		}),
		server.WithSubscribeHandler(ms.subscribeWatchResource, ms.unsubscribeWatchResource),
	)
	if s.mcpToolRecorder != nil {
		installMCPToolRecorder(ms.srv, s.mcpToolRecorder)
	}
	ms.registerTools()
	ms.registerResources()
	return ms
}

// Only the isolated external-agent benchmark gives a model direct tools so
// its own queries can be graded. Never mount this on a normal service.
func (s *graphjinService) newEvaluationMCPServer(ctx context.Context) *mcpServer {
	ms := &mcpServer{service: s, ctx: ctx}
	ms.srv = server.NewMCPServer("graphjin", version,
		server.WithToolFilter(ms.applyCallerToolMetadata),
		server.WithInstructionsFunc(ms.evaluationInstructionsFor),
	)
	if s.mcpToolRecorder != nil {
		installMCPToolRecorder(ms.srv, s.mcpToolRecorder)
	}
	ms.registerEvaluationTools()
	return ms
}

func (s *graphjinService) captureStartupReadOnlyPolicy() {
	if s == nil || s.conf() == nil {
		return
	}
	if s.startupReadOnlySources == nil {
		s.startupReadOnlySources = make(map[string]bool)
		for _, source := range s.conf().Core.Sources {
			if source.ReadOnly {
				s.startupReadOnlySources[canonicalSourcePolicyName(source.Name)] = true
			}
		}
	}
}

type mcpHTTPTransportCache struct {
	handler *server.StreamableHTTPServer
	server  *mcpServer
}

func (s *graphjinService) closeMCPHTTPTransport() {
	if s == nil {
		return
	}
	s.mcpHTTPMu.Lock()
	cached := s.mcpHTTP
	s.mcpHTTP = nil
	s.mcpHTTPMu.Unlock()

	if cached == nil || cached.handler == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = cached.handler.Shutdown(ctx)
}

func (s *graphjinService) mcpHTTPTransport() *server.StreamableHTTPServer {
	s.mcpHTTPMu.Lock()
	defer s.mcpHTTPMu.Unlock()

	if s.mcpHTTP == nil || s.mcpHTTP.handler == nil {
		mcpSrv := s.newMCPServerWithContext(context.Background())
		s.mcpHTTP = &mcpHTTPTransportCache{
			handler: server.NewDualStreamableHTTPServer(mcpSrv.srv),
			server:  mcpSrv,
		}
	}
	return s.mcpHTTP.handler
}

// registerTools is the production allowlist.
func (ms *mcpServer) registerTools() {
	if ms.service.conf().mcpDisabled() {
		return
	}

	ms.registerAgentTools()
}

func (ms *mcpServer) registerEvaluationTools() {
	if ms.config().mcpDisabled() {
		return
	}
	ms.registerPrimitiveTools()
	ms.registerAgentTools()
}

func (ms *mcpServer) registerPrimitiveTools() {
	ms.registerCatalogTools()
	ms.registerExecutionTools()
	ms.registerSchemaTools()
}

// Only AttachForDataAgentEvaluation mounts this handler in a disposable
// world with a recorder. No request header or deployment flag enables it.
func (s *graphjinService) externalEvaluationHandler() http.Handler {
	ms := s.newEvaluationMCPServer(context.Background())
	transport := server.NewDualStreamableHTTPServer(ms.srv)
	s.addCloseFn(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = transport.Shutdown(ctx)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extendDeadlineForMCPRequest(w, r, s.conf())
		transport.ServeHTTP(w, mcpAgentRequest(r))
	})
}

// mcpAgentRequest marks an MCP request as an agent's on a deployed server
// (agent_config_guard.go).
func mcpAgentRequest(r *http.Request) *http.Request {
	if r == nil {
		return r
	}
	return r.WithContext(withAgentCaller(r.Context()))
}

// MCPHandler returns an HTTP handler for MCP HTTP transport
// This uses StreamableHTTPServer which handles POST requests directly
func (s *HttpService) MCPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s1 := s.Load().(*graphjinService)

		if s1.conf().mcpDisabled() {
			http.Error(w, "MCP is disabled", http.StatusNotFound)
			return
		}

		extendDeadlineForMCPRequest(w, r, s1.conf())

		w, r = s1.withOpenAPIRequestHeaders(w, r)
		r = mcpAgentRequest(r)
		s1.mcpHTTPTransport().ServeHTTP(w, r)
	})
}

// MCPHandlerWithAuth returns an HTTP handler for MCP HTTP transport with authentication
// This wraps the MCP handler with the same auth middleware as GraphQL/REST endpoints
func (s *HttpService) MCPHandlerWithAuth(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s, nil, s.MCPHandler(), ah)
}

// extendDeadlineForMCPRequest lifts per-request deadlines for long-running MCP
// tool calls. Workflow calls use mcp.workflow_timeout; ask_graphjin_agent can
// run up to agent.timeout_seconds while waiting on an LLM provider.
func extendDeadlineForMCPRequest(w http.ResponseWriter, r *http.Request, conf *Config) {
	// The Streamable HTTP GET channel remains open for server notifications.
	// It must not inherit the global 10-second server deadline while waiting
	// for a watch event or another asynchronous notification.
	if r != nil && ((r.Method == http.MethodGet && isSSERequest(r)) ||
		(r.Method == http.MethodPost && mcpRequestMethod(r) == "subscriptions/listen")) {
		clearStreamDeadline(w)
		return
	}

	extendDeadlineForWorkflow(w, conf)
	if !conf.mcpDisabled() && mcpRequestCallsTool(r, mcpToolAskGraphJinAgent) {
		extendDeadlineForAgent(w, conf)
	}
}

func mcpRequestCallsTool(r *http.Request, tool string) bool {
	if r == nil || r.Body == nil || r.Method != http.MethodPost || strings.TrimSpace(tool) == "" {
		return false
	}
	body, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return false
	}

	var req struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Method != "tools/call" {
		return false
	}
	name := strings.TrimSpace(req.Params.Name)
	if idx := strings.LastIndex(name, ":"); idx != -1 {
		name = name[idx+1:]
	}
	return name == tool
}

func mcpRequestMethod(r *http.Request) string {
	if r == nil || r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	var req struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	return req.Method
}

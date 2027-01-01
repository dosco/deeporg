package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func assertLeadDiscovery(t *testing.T, instructions string, tools any) {
	t.Helper()
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	var list []struct{ Name string }
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 1 || list[0].Name != "ask_graphjin_agent" {
		t.Fatalf("want only the lead, got %v (%v)", list, err)
	}
	if !strings.Contains(instructions, "ask_graphjin_agent") || !strings.Contains(instructions, "instruction") {
		t.Fatalf("missing plain-language instructions: %q", instructions)
	}
	surface := strings.ToLower(instructions + string(raw))
	for _, name := range []string{"graphql", "gj_catalog", "query_catalog", "execute_saved_query", "validate_where_clause", "help:data_operations",
		"gj_access_history", "workspace_permission_events", "workspace_access_events", "inspect_permissions", "plan_permissions"} {
		if strings.Contains(surface, name) {
			t.Errorf("public MCP discovery exposes %q", name)
		}
	}
}

func TestMCPLeadOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		legacy bool
		caller context.Context
	}{
		{"member", false, approvalUserCtx("user_1")},
		{"upgraded member", true, approvalUserCtx("user_1")},
		{"upgraded admin", true, configAdminCtx()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := configApprovalService(t, func(c *Config) { c.MCP.IncludeToolsWithAgent = tc.legacy })
			lead := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "All caught up."}}
			withMCPTestLead(t, lead)
			session := mcpSessionAs(t, svc, tc.caller)
			tools, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			assertLeadDiscovery(t, session.InitializeResult().Instructions, tools.Tools)
			for _, name := range append(CLIDataCommands(), "deeporg:execute_graphql", "gj_access_history", "inspect_permissions", "plan_permissions") {
				// A protocol error may close this SDK session. Exercise each call on a fresh connection.
				probe := mcpSessionAs(t, svc, tc.caller)
				got, err := probe.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{"query": "query { users { id } }"}})
				if err == nil || !strings.Contains(err.Error(), "unknown tool") || !strings.Contains(err.Error(), strings.TrimPrefix(name, "deeporg:")) {
					t.Fatalf("direct call to %s was not rejected as unknown: %+v %v", name, got, err)
				}
			}
			const question = "What needs my attention?"
			got, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "ask_graphjin_agent", Arguments: map[string]any{"instruction": question}})
			if err != nil || got.IsError || lead.req.Instruction != question {
				t.Fatalf("plain question did not reach only the lead: %+v %v", got, err)
			}
		})
	}
}

// Run the public MCP handler without a model. Keep the lead and worker
// distinct and give each concurrent request its own worker.
func withMCPTestLead(t *testing.T, lead graphjinAgentRunner) {
	t.Helper()
	prevWorker, prevLead := newGraphJinAgentRunner, newGraphJinLeadRunner
	t.Cleanup(func() { newGraphJinAgentRunner, newGraphJinLeadRunner = prevWorker, prevLead })
	newGraphJinAgentRunner = func(_ *graphjinService, _ gjagent.Config, _ ...gjagent.Option) (graphjinAgentRunner, error) {
		return &scriptedAgentRunner{}, nil
	}
	newGraphJinLeadRunner = func(_ *graphjinService, _ gjagent.Config, _ graphjinAgentRunner) (graphjinAgentRunner, error) {
		return lead, nil
	}
}

func TestCLIDataAccessAndApproval(t *testing.T) {
	svc, _ := configApprovalService(t)
	hs := &HttpService{}
	hs.Store(svc)
	handler := hs.cliDataHandler(nil)
	call := func(ctx context.Context, name string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"name": name, "arguments": map[string]string{"query": proposeBlocklistChange}})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, routeCLI, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	admin := configAdminCtx()
	for _, name := range []string{"ask_graphjin_agent", "update_current_config", "tools/call"} {
		if res := call(admin, name); res.Code != http.StatusNotFound {
			t.Fatalf("unexpected command %s: %d %s", name, res.Code, res.Body)
		}
	}
	user := approvalUserCtx("user_1")
	if res := call(user, "execute_graphql"); !strings.Contains(res.Body.String(), "table not found: main.gj_config") || len(configApprovalRows(t, svc, user)) != 0 {
		t.Fatalf("member could see or change config: %d %s", res.Code, res.Body)
	}
	if res := call(admin, "execute_graphql"); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "needs_approval") || len(configApprovalRows(t, svc, admin)) != 1 || blocklisted(svc, "users.name") {
		t.Fatalf("admin change was not held for review: %d %s", res.Code, res.Body)
	}
}

func TestCLIDataRoutes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings string
		path     string
		command  string
	}{
		{"no evaluation tools on a deployment", "include_tools_with_agent: true", "/api/v1/eval/tools", "query_catalog"},
		{"MCP only", "only: true", routeCLI, "graphql_help"},
		{"legacy opt out", "include_tools_with_agent: false", routeCLI, "graphql_help"},
		{"MCP disabled", "disable: true", routeCLI, "graphql_help"},
		{"raw queries disabled", "allow_raw_queries: false", routeCLI, "execute_graphql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := NewConfig("mcp:\n  "+tc.settings+"\n", "yaml")
			if err != nil {
				t.Fatal(err)
			}
			cfg.WebUI = false
			handler := newLegacySurfaceRouteHandler(t, cfg)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"name":"`+tc.command+`","arguments":{}}`))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusNotFound {
				t.Fatalf("expected no access to %s: %d %s", tc.path, res.Code, res.Body)
			}
		})
	}
}

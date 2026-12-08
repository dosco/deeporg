package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v3"
	"github.com/dosco/graphjin/core/v3"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// configGuardService is an agentic server whose config may be changed: the
// MCP switch is on and the gj_config write capability is granted, so only
// the rule that agents change no configuration stands between an admin's
// agent and a change.
func configGuardService(t *testing.T) *graphjinService {
	t.Helper()
	return newControlPlaneGraphQLTestServiceWithConfig(t,
		MCPConfig{AllowConfigUpdates: true, AllowRawQueries: true, AllowMutations: true},
		createSQLiteDBFile(t, "config-guard.sqlite3", true),
		func(conf *Config) {
			allowAgenticGraphJinConfigWrite(conf)
			conf.Agent.Enabled = true
			conf.MCP.IncludeToolsWithAgent = true
		})
}

func configPreviewMutation(t *testing.T, svc *graphjinService) string {
	t.Helper()
	return fmt.Sprintf(`mutation {
		gj_config(id: "current", update: {
			mode: "preview"
			expected_catalog_revision: %q
			blocklist: ["users.name"]
		}) { valid preview_id }
	}`, controlPlaneConfigRevision(t, svc))
}

func assertBlocklistUnchanged(t *testing.T, svc *graphjinService) {
	t.Helper()
	for _, item := range svc.conf.Core.Blocklist {
		if item == "users.name" {
			t.Fatalf("the agent changed the config: blocklist = %v", svc.conf.Core.Blocklist)
		}
	}
}

// An agent turn run as an admin is refused a configuration change at the
// server, while the admin's own GraphQL call still makes it.
func TestAgentTurnAsAdminIsRefusedConfigChange(t *testing.T) {
	svc := configGuardService(t)
	rt, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf))
	if err != nil {
		t.Fatal(err)
	}

	out, err := rt.ExecuteGraphQL(sourceModeAdminTestContext(), map[string]any{"query": configPreviewMutation(t, svc)})
	if err != nil {
		t.Fatalf("ExecuteGraphQL: %v", err)
	}
	raw, _ := json.Marshal(out)
	body := string(raw)
	if !strings.Contains(body, errAgentConfigChange.Error()) {
		t.Fatalf("the agent's config change was not refused: %s", body)
	}
	// The refusal reads as policy, so the agent reports it instead of retrying.
	if !strings.Contains(body, `"policy_final":true`) || !strings.Contains(body, `"code":"access_blocked"`) {
		t.Fatalf("refusal is not marked policy-final: %s", body)
	}
	assertBlocklistUnchanged(t, svc)

	// The admin's own call, not through the agent, still changes it.
	_ = applyControlPlaneConfigUpdate(t, svc, `blocklist: ["users.name"]`, "id")
	found := false
	for _, item := range svc.conf.Core.Blocklist {
		found = found || item == "users.name"
	}
	if !found {
		t.Fatalf("the admin's own config change did not land: blocklist = %v", svc.conf.Core.Blocklist)
	}
}

// Reading the redacted config stays open to an admin's agent.
func TestAgentTurnAsAdminStillReadsConfig(t *testing.T) {
	svc := configGuardService(t)
	rt, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf))
	if err != nil {
		t.Fatal(err)
	}
	out, err := rt.ExecuteGraphQL(sourceModeAdminTestContext(), map[string]any{"query": `query { gj_config(id: "current") { id mcp } }`})
	if err != nil {
		t.Fatalf("ExecuteGraphQL: %v", err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), `"errors"`) || !strings.Contains(string(raw), `"current"`) {
		t.Fatalf("admin agent could not read config: %s", raw)
	}
}

// The data agent's runner and the lead mark everything they do as an
// agent's, whichever entry point started the turn.
func TestAgentRunnersMarkTheirRequests(t *testing.T) {
	var seen context.Context
	inner := runnerFunc(func(ctx context.Context, _ gjagent.Request) (gjagent.Response, error) {
		seen = ctx
		return gjagent.Response{}, nil
	})
	if _, err := (agentCallerRunner{inner: inner}).Run(sourceModeAdminTestContext(), gjagent.Request{}); err != nil {
		t.Fatal(err)
	}
	if !isAgentCaller(seen) {
		t.Fatal("the data agent's runner did not mark its request")
	}
	if isAgentCaller(sourceModeAdminTestContext()) {
		t.Fatal("an admin's own request is marked as an agent's")
	}
}

type runnerFunc func(context.Context, gjagent.Request) (gjagent.Response, error)

func (f runnerFunc) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	return f(ctx, req)
}

// The agent's capability profile offers an admin no configuration write, so
// no guide or rule invites one; the same admin's own profile keeps it.
func TestAgentProfileOffersNoConfigWrite(t *testing.T) {
	svc := configGuardService(t)
	ctx := sourceModeAdminTestContext()
	direct := (&mcpServer{service: svc, ctx: ctx}).callerAllowedActions(ctx)
	if !containsAction(direct, "gj_config.update") {
		t.Fatalf("the admin's own actions lack gj_config.update: %v", direct)
	}
	profile := svc.agentCapabilityProfile(ctx)
	if profile == nil {
		t.Fatal("no agent profile")
	}
	for _, action := range profile.AllowedActions {
		if configWriteAction(action) {
			t.Fatalf("the agent profile offers %s: %v", action, profile.AllowedActions)
		}
	}
	marked := withAgentCaller(ctx)
	if actions := (&mcpServer{service: svc, ctx: marked}).callerAllowedActions(marked); containsAction(actions, "gj_config.update") {
		t.Fatalf("an agent's MCP actions offer gj_config.update: %v", actions)
	}
}

func containsAction(actions []string, want string) bool {
	for _, action := range actions {
		if action == want {
			return true
		}
	}
	return false
}

// An MCP client on a deployed server acts for someone, so it is an agent: an
// admin's client is refused a config change over the real HTTP handler. In
// dev mode the client is the developer's own tool and is not marked.
func TestMCPClientAsAdminIsRefusedConfigChange(t *testing.T) {
	svc := configGuardService(t)
	hs := &HttpService{}
	hs.Store(svc)
	handler := hs.MCPHandler()
	admin := sourceModeAdminTestContext()
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		for _, key := range []any{core.UserIDKey, core.IdentityVarsKey, core.IdentityRolesKey} {
			ctx = context.WithValue(ctx, key, admin.Value(key))
		}
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(httpServer.Close)

	client := sdk.NewClient(&sdk.Implementation{Name: "config-guard", Version: "0.0.0"}, nil)
	session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "execute_graphql",
		Arguments: map[string]any{"query": configPreviewMutation(t, svc)},
	})
	if err != nil {
		t.Fatalf("call execute_graphql: %v", err)
	}
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), "configuration changes are blocked for agents") {
		t.Fatalf("an admin's MCP client changed the config: %s", raw)
	}
	assertBlocklistUnchanged(t, svc)

	if mcpCallerIsAgent(&Config{Core: core.Config{Mode: "dev"}}) {
		t.Fatal("a dev-mode MCP client is treated as an agent")
	}
	if !mcpCallerIsAgent(&Config{Core: core.Config{Mode: "agentic"}}) || !mcpCallerIsAgent(&Config{Core: core.Config{Mode: "prod"}}) {
		t.Fatal("a deployed server's MCP client is not treated as an agent")
	}
}

// The agent cannot hold a configuration change for an admin to approve, and
// an approval that names one is refused when decided.
func TestApprovalsNeverCarryAConfigChange(t *testing.T) {
	_, svc, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	configWrite := `mutation { gj_config(id: "current", update: { mode: "preview", blocklist: ["users.name"] }) { valid } }`
	if _, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": configWrite}); err == nil || approval != nil ||
		!strings.Contains(err.Error(), "configuration changes are blocked for agents") {
		t.Fatalf("a config change was held for approval: approval=%+v err=%v", approval, err)
	}
	if rows, _ := svc.listApprovals(ctx); len(rows) != 0 {
		t.Fatalf("a config change was stored: %v", rows)
	}

	// A row that names one anyway (stored before this rule) runs as the
	// agent's write when approved, and is refused.
	_, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	row, err := svc.approvalRow(ctx, approval.ID)
	if err != nil || row == nil {
		t.Fatalf("approval row: %v %v", row, err)
	}
	hash := approvalHash(configWrite, stringMapValue(row, "variables_json"), stringMapValue(row, "namespace"),
		stringMapValue(row, "owner_id"), stringMapValue(row, "owner_role"))
	if _, err := svc.internalStoreMutationRows(ctx, "approvals", `where: { id: { eq: $id } }, update: $input`, "id",
		map[string]any{"id": approval.ID, "input": map[string]any{"query": configWrite, "hash": hash}}); err != nil {
		t.Fatal(err)
	}
	settled, err := svc.decideApproval(ctx, approval.ID, "approve", hash)
	if err == nil && stringMapValue(settled, "status") == approvalStatusExecuted {
		t.Fatalf("an approved config change ran: %v", settled)
	}
}

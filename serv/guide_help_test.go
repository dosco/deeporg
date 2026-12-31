package serv

import (
	"encoding/json"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestGuideHelpEvaluationAndWorker(t *testing.T) {
	svc, rt := configApprovalService(t)
	caller := approvalUserCtx("user_1")
	session := evaluationSessionAs(t, svc, caller)
	if !strings.Contains(session.InitializeResult().Instructions, core.GuidePrompt) {
		t.Fatal("missing Core guide routing")
	}
	requests := []map[string]any{{"search": "retry a lost write"}, {"search": "nonsensicalxxyy"}}
	for _, hit := range core.SearchGuides("", 0) {
		requests = append(requests, map[string]any{"id": hit.ID})
	}
	for _, args := range requests {
		res, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "graphql_help", Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("MCP call %v: %v %+v", args, err, res)
		}
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var actual gjagent.GuideResult
		if err = json.Unmarshal(data, &actual); err != nil {
			t.Fatal(err)
		}
		want, err := rt.GraphQLHelp(withAgentCaller(caller), args)
		require.NoError(t, err)
		// JSON object key order may change in transport, including in the
		// raw sample variables used by callers of the Go API.
		workerJSON, err := json.Marshal(want)
		require.NoError(t, err)
		mcpJSON, err := json.Marshal(actual)
		require.NoError(t, err)
		require.JSONEq(t, string(workerJSON), string(mcpJSON), "guide %v", args)
		if _, ok := args["search"]; ok && (len(data) > 1200 || strings.Contains(string(data), "\"examples\"")) {
			t.Fatalf("search sent details: %s", data)
		}
	}
	for _, args := range []map[string]any{{"search": "filter", "for": "config"}, {"id": "help:config"}, {"id": "table:users"}} {
		res, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "graphql_help", Arguments: args})
		if err == nil && !res.IsError {
			t.Errorf("unexpected document %v", args)
		}
	}
}

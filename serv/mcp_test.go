package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap/zaptest"
)

// mockMcpServerWithConfig creates a mock with custom MCP config
func mockMcpServerWithConfig(cfg MCPConfig) *mcpServer {
	cfg.IncludeToolsWithAgent = true
	svc := seedRuntime(&graphjinService{
		cursorCache: NewMemoryCursorCache(100, time.Hour),
	}, runtimeSnapshot{conf: &Config{
		Core: core.Config{Mode: "agentic", Sources: []core.SourceConfig{{Name: "graphjin", Kind: "database", Type: "sqlite"}},
			System: core.SystemConfig{Capabilities: map[string]bool{
				"raw_graphql.query": cfg.AllowRawQueries,
				"schema.reload":     cfg.AllowSchemaReload,
				"schema.write":      cfg.AllowSchemaUpdates,
				"dev_tools.read":    cfg.AllowDevTools,
			}},
			Artifacts: core.ArtifactsConfig{Enabled: true},
			Watches:   core.WatchesConfig{Enabled: true},
		},
		Serv: Serv{MCP: cfg},
	}})
	return &mcpServer{service: svc, ctx: context.Background()}
}

func mockLegacyMcpServerWithConfig(cfg MCPConfig) *mcpServer {
	cfg.IncludeToolsWithAgent = true
	svc := seedRuntime(&graphjinService{
		cursorCache: NewMemoryCursorCache(100, time.Hour),
	}, runtimeSnapshot{conf: &Config{
		Core: core.Config{},
		Serv: Serv{MCP: cfg},
	}})
	return &mcpServer{service: svc, ctx: context.Background()}
}

// newToolRequest builds a CallToolRequest with the given arguments
func newToolRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Arguments: args,
		},
	}
}

// assertToolError asserts that the result is an error containing the given substring
func assertToolError(t *testing.T, result *mcp.CallToolResult, contains string) {
	t.Helper()
	if result == nil {
		t.Fatal("Expected error result, got nil")
	}
	if !result.IsError {
		t.Fatalf("Expected error result, got success")
	}
	if len(result.Content) == 0 {
		t.Fatal("Expected error content, got empty")
	}
	textContent, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("Expected TextContent, got %T", result.Content[0])
	}
	if !strings.Contains(textContent.Text, contains) {
		t.Errorf("Expected error containing %q, got %q", contains, textContent.Text)
	}
}

// assertToolSuccess asserts that the result is a success and returns the text content
//
//nolint:unused
func assertToolSuccess(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if result == nil {
		t.Fatal("Expected success result, got nil")
	}
	if result.IsError {
		if len(result.Content) > 0 {
			if tc, ok := result.Content[0].(mcp.TextContent); ok {
				t.Fatalf("Expected success, got error: %s", tc.Text)
			}
		}
		t.Fatal("Expected success, got error")
	}
	if len(result.Content) == 0 {
		t.Fatal("Expected content, got empty")
	}
	textContent, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("Expected TextContent, got %T", result.Content[0])
	}
	return textContent.Text
}

// =============================================================================
// Execution Handler Tests
// =============================================================================

func TestHandleExecuteGraphQLCoreMetadata(t *testing.T) {
	db, svc, _ := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	ms := svc.newMCPServerWithContext(ctx)
	execute := func(query string) ExecuteResult {
		t.Helper()
		response, err := ms.handleExecuteGraphQL(ctx, newToolRequest(map[string]any{"query": query}))
		if err != nil {
			t.Fatal(err)
		}
		var result ExecuteResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, response)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	plan := execute(`mutation @explain { orders(id: 1, require_one: true, update: {status: "closed"}) { id } }`)
	if plan.Extensions == nil || plan.Extensions.Plan == nil || len(plan.Extensions.Plan.Roots) != 1 || !plan.Extensions.Plan.Roots[0].MatchOne || orderStatus(t, db, 1) != "open" {
		t.Fatalf("expected a guarded plan without a write: %+v", plan)
	}
	contract := execute(`query @contract { orders(id: 1) { id status } }`)
	if contract.Extensions == nil || contract.Extensions.Contract == nil || !contract.Extensions.Contract.Permissions.Visible {
		t.Fatalf("missing authorized contract: %+v", contract)
	}
	rejected := execute(`mutation { orders(id: 1, require: {status: {eq: "shipped"}}, update: {status: "closed"}) { id } }`)
	if len(rejected.Errors) != 1 || rejected.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" || orderStatus(t, db, 1) != "open" {
		t.Fatalf("expected the original precondition error: %+v", rejected)
	}
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err := svc.gj().Reload(); err != nil {
		t.Fatal(err)
	}
	const closeOrders = `mutation Close @recover(key: "batch", coordinator: "app") {
		first: orders(id: 1, require: {status: {eq: "open"}}, update: {status: "closed"}) { id }
		second: orders(id: 2, require: {status: {eq: "shipped"}}, update: {status: "closed"}) { id }
	}`
	partial := execute(closeOrders)
	if len(partial.Errors) == 0 || partial.Extensions == nil || len(partial.Extensions.ChangeSetWrites) != 2 ||
		partial.Extensions.ChangeSetWrites[0].Status != core.SourceWriteApplied ||
		partial.Extensions.ChangeSetWrites[1].Status != core.SourceWriteNotRun || orderStatus(t, db, 1) != "closed" {
		t.Fatalf("partial commit: %+v, errors=%+v", partial.Extensions, partial.Errors)
	}
	for _, replay := range []bool{false, true} {
		ship := execute(`mutation Ship @receipt(key: "shipment") { orders(id: 2, require: {status: {eq: "open"}}, update: {status: "shipped"}) { id } }`)
		if len(ship.Errors) != 0 || ship.Extensions == nil || ship.Extensions.Receipt == nil || ship.Extensions.Receipt.Replay != replay {
			t.Fatalf("shipment replay=%t: %+v, errors=%+v", replay, ship.Extensions, ship.Errors)
		}
	}
	resumed := execute(closeOrders)
	if len(resumed.Errors) != 0 || resumed.Extensions == nil || len(resumed.Extensions.ChangeSetWrites) != 2 ||
		!resumed.Extensions.ChangeSetWrites[0].Replay || resumed.Extensions.ChangeSetWrites[1].Replay ||
		orderStatus(t, db, 2) != "closed" {
		t.Fatalf("resumed batch: %+v, errors=%+v", resumed.Extensions, resumed.Errors)
	}
}

func TestMCPCompensatingAction(t *testing.T) {
	receipt, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	conf := &Config{}
	conf.DataDir = t.TempDir()
	conf.MCP.AllowRawQueries = true
	conf.MCP.AllowMutations = true
	dbs := make(map[string]*sql.DB)
	for _, name := range []string{"east", "west"} {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		crashExec(t, db, "CREATE TABLE orders (id INTEGER PRIMARY KEY,status TEXT)", "INSERT INTO orders VALUES(1,'open')", receipt)
		dbs[name] = db
		conf.Core.Sources = append(conf.Core.Sources, core.SourceConfig{Name: name, Kind: "database", Type: "sqlite", Default: name == "east",
			Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}, Capabilities: map[string]bool{sourcecap.KeyDataWrite: true}})
	}
	if err := conf.Core.NormalizeSources(); err != nil {
		t.Fatal(err)
	}
	s := seedRuntime(&graphjinService{fs: &fixtureAssets{}, tracer: otel.Tracer("test")}, runtimeSnapshot{conf: conf, dbs: dbs, metadataDB: "east"})
	move := func(source, from, to string) gql.Query {
		return gql.From("orders").Database(source).ByID(1).Require(gql.Eq("status", from)).Update(gql.Values{"status": to}).Returning("id")
	}
	forward := gql.Roots(move("east", "open", "reserved").As("reserve"), move("west", "ready", "sent").As("ship")).Recoverable("east", gql.Param("key"))
	action, err := gql.CompensatingAction("dispatchOrder", forward, map[string]gql.Query{
		"reserve": move("east", "reserved", "open"), "ship": move("west", "sent", "ready"),
	}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if err := OptionSetActions(action)(s); err != nil {
		t.Fatal(err)
	}
	ctx := approvalUserCtx("operator")
	for _, replay := range []bool{false, true} {
		engine, err := core.NewGraphJin(&conf.Core, dbs["east"], s.buildCoreOptions()...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		s.setGJ(engine)
		ms := s.newMCPServerWithContext(ctx)
		response, err := ms.handleExecuteGraphQL(ctx, newToolRequest(map[string]any{"query": `mutation @action { dispatchOrder(key:"order-1") }`}))
		if err != nil {
			t.Fatal(err)
		}
		var got ExecuteResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, response)), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Errors) == 0 || got.Extensions == nil || len(got.Extensions.ChangeSetWrites) != 2 {
			t.Fatalf("missing recovery results: %+v", got)
		}
		writes := got.Extensions.ChangeSetWrites
		if writes[0].Status != core.SourceWriteApplied || writes[0].Compensation != core.SourceWriteApplied ||
			writes[0].CompensationReplay != replay || writes[1].Status != core.SourceWriteNotRun ||
			orderStatus(t, dbs["east"], 1) != "open" || orderStatus(t, dbs["west"], 1) == "sent" {
			t.Fatalf("unexpected compensation: %+v", writes)
		}
		crashExec(t, dbs["west"], "UPDATE orders SET status='ready' WHERE id=1")
	}
}

func TestHandleExecuteGraphQL_RawQueriesDisabled(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: false,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"query": "{ users { id name } }",
	})

	result, err := ms.handleExecuteGraphQL(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "raw queries are not allowed")
}

func TestHandleExecuteGraphQL_MissingQuery(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		// No query provided
	})

	result, err := ms.handleExecuteGraphQL(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "query is required")
}

func TestHandleExecuteGraphQL_EmptyQuery(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"query": "",
	})

	result, err := ms.handleExecuteGraphQL(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "query is required")
}

func TestHandleExecuteGraphQL_MutationBlocked(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  false,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"query": "mutation { createUser(input: {name: \"test\"}) { id } }",
	})

	result, err := ms.handleExecuteGraphQL(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "mutations are not allowed")
}

func TestHandleExecuteGraphQL_InvalidCursorID(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"query": "{ users { id } }",
		"variables": map[string]any{
			"cursor": "999", // Non-existent cursor ID
		},
	})

	result, err := ms.handleExecuteGraphQL(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "cursor lookup failed")
}

func TestHandleExecuteSavedQuery_MissingName(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		// No name provided
	})

	result, err := ms.handleExecuteSavedQuery(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "query name is required")
}

func TestHandleExecuteSavedQuery_EmptyName(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"name": "",
	})

	result, err := ms.handleExecuteSavedQuery(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "query name is required")
}

func TestHandleExecuteSavedQuery_InvalidCursorID(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	req := newToolRequest(map[string]any{
		"name": "getUsers",
		"variables": map[string]any{
			"after": "999", // Non-existent cursor ID
		},
	})

	result, err := ms.handleExecuteSavedQuery(ctx, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "cursor lookup failed")
}

// =============================================================================
// Cursor Integration Tests
// =============================================================================

func TestMCP_CursorRoundtripIntegration(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Simulate response with encrypted cursor
	responseData := json.RawMessage(`{
		"users": [{"id": 1}],
		"users_cursor": "__gj-enc:encrypted-cursor-abc123"
	}`)

	// Process response - should replace cursor with numeric ID
	processed := ms.processCursorsForMCP(ctx, responseData)

	var resp map[string]any
	if err := json.Unmarshal(processed, &resp); err != nil {
		t.Fatalf("Failed to unmarshal processed response: %v", err)
	}
	cursorID := resp["users_cursor"].(string)

	// Verify it's a numeric ID
	if cursorID == "__gj-enc:encrypted-cursor-abc123" {
		t.Error("Expected numeric ID, got encrypted cursor")
	}

	// Now use that ID in a subsequent request
	vars := map[string]any{"users_cursor": cursorID}
	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Fatalf("Cursor expansion failed: %v", err)
	}

	// Should get back the original encrypted cursor
	if expanded["users_cursor"] != "__gj-enc:encrypted-cursor-abc123" {
		t.Errorf("Cursor roundtrip failed: expected encrypted cursor, got %v", expanded["users_cursor"])
	}
}

func TestMCP_CursorExpansionInVariables(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Store a cursor first
	encryptedCursor := "__gj-enc:my-encrypted-cursor-xyz"
	id, err := ms.service.cursorCache.Set(ctx, encryptedCursor)
	if err != nil {
		t.Fatalf("Failed to set cursor: %v", err)
	}

	// Create variables with numeric cursor ID
	vars := map[string]any{
		"cursor": "1", // numeric ID as string
		"limit":  10,
		"name":   "test",
	}

	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Fatalf("expandCursorIDs failed: %v", err)
	}

	// Cursor should be expanded
	if expanded["cursor"] != encryptedCursor {
		t.Errorf("Expected cursor to be expanded to %q, got %q", encryptedCursor, expanded["cursor"])
	}

	// Non-cursor variables should be unchanged
	if expanded["limit"] != 10 {
		t.Error("Non-cursor variable 'limit' should be unchanged")
	}
	if expanded["name"] != "test" {
		t.Error("Non-cursor variable 'name' should be unchanged")
	}

	_ = id
}

func TestMCP_CursorProcessingInResponse(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Test data with multiple cursors at different levels
	input := json.RawMessage(`{
		"products": [{"id": 1}],
		"products_cursor": "__gj-enc:products-cursor-value",
		"nested": {
			"orders": [{"id": 2}],
			"orders_cursor": "__gj-enc:orders-cursor-value"
		}
	}`)

	result := ms.processCursorsForMCP(ctx, input)

	var parsed map[string]any
	if err := json.Unmarshal(result, &parsed); err != nil {
		t.Fatalf("Failed to parse result: %v", err)
	}

	// Check top-level cursor was replaced
	productsCursor, ok := parsed["products_cursor"].(string)
	if !ok {
		t.Fatal("products_cursor not found")
	}
	if productsCursor == "__gj-enc:products-cursor-value" {
		t.Error("products_cursor should have been replaced with numeric ID")
	}

	// Check nested cursor was replaced
	nested, ok := parsed["nested"].(map[string]any)
	if !ok {
		t.Fatal("nested not found")
	}
	ordersCursor, ok := nested["orders_cursor"].(string)
	if !ok {
		t.Fatal("orders_cursor not found")
	}
	if ordersCursor == "__gj-enc:orders-cursor-value" {
		t.Error("orders_cursor should have been replaced with numeric ID")
	}

	// Cursors should be different numeric IDs
	if productsCursor == ordersCursor {
		t.Error("Expected different cursor IDs for different cursors")
	}
}

func TestMCP_InvalidCursorReturnsError(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Try to expand a non-existent cursor ID
	vars := map[string]any{
		"cursor": "99999", // Invalid/expired cursor ID
	}

	_, err := ms.expandCursorIDs(ctx, vars)
	if err == nil {
		t.Error("Expected error for non-existent cursor ID")
	}

	if !strings.Contains(err.Error(), "invalid cursor ID") {
		t.Errorf("Expected 'invalid cursor ID' error, got: %v", err)
	}
}

func TestMCP_CursorDeduplication(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Process same cursor twice
	input1 := json.RawMessage(`{"users_cursor": "__gj-enc:same-cursor-value"}`)
	input2 := json.RawMessage(`{"users_cursor": "__gj-enc:same-cursor-value"}`)

	result1 := ms.processCursorsForMCP(ctx, input1)
	result2 := ms.processCursorsForMCP(ctx, input2)

	var parsed1, parsed2 map[string]any
	json.Unmarshal(result1, &parsed1) //nolint:errcheck
	json.Unmarshal(result2, &parsed2) //nolint:errcheck

	cursor1 := parsed1["users_cursor"].(string)
	cursor2 := parsed2["users_cursor"].(string)

	// Same encrypted cursor should map to same ID (deduplication)
	if cursor1 != cursor2 {
		t.Errorf("Expected same cursor ID for duplicate cursors, got %q and %q", cursor1, cursor2)
	}
}

// =============================================================================
// Configuration Tests
// =============================================================================

func TestMCP_DefaultConfigAllowsRawQueries(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})

	// Just verify the config is set correctly
	if !ms.service.conf().MCP.AllowRawQueries {
		t.Error("Expected AllowRawQueries to be true")
	}
	if !ms.service.conf().MCP.AllowMutations {
		t.Error("Expected AllowMutations to be true")
	}
}

func TestMCP_DisabledFeaturesReturnErrors(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name        string
		cfg         MCPConfig
		query       string
		expectError string
	}{
		{
			name:        "raw queries disabled",
			cfg:         MCPConfig{AllowRawQueries: false, AllowMutations: true},
			query:       "{ users { id } }",
			expectError: "raw queries are not allowed",
		},
		{
			name:        "mutations disabled",
			cfg:         MCPConfig{AllowRawQueries: true, AllowMutations: false},
			query:       "mutation { deleteUser(id: 1) { id } }",
			expectError: "mutations are not allowed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ms := mockMcpServerWithConfig(tc.cfg)
			req := newToolRequest(map[string]any{"query": tc.query})

			result, err := ms.handleExecuteGraphQL(ctx, req)
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}

			assertToolError(t, result, tc.expectError)
		})
	}
}

// =============================================================================
// isMutation Helper Function Tests
// =============================================================================

func TestIsMutation(t *testing.T) {
	testCases := []struct {
		query    string
		expected bool
	}{
		// Positive cases - mutations
		{"mutation { createUser { id } }", true},
		{"Mutation { createUser { id } }", true},
		{"MUTATION { createUser { id } }", true},
		{"mutation createUser { createUser { id } }", true},
		{"  mutation { createUser { id } }", true},
		{"\n\tmutation { createUser { id } }", true},
		{"\r\n  mutation { createUser { id } }", true},

		// Comment handling
		{"# comment\nmutation { createUser { id } }", true},
		{"# line1\n# line2\nmutation { createUser { id } }", true},
		{"# comment\n  mutation { createUser { id } }", true},
		{"fragment userBits on users { id }\nmutation CreateUser { users(insert: { id: 1 }) { id } }", true},
		{"# comment\nquery { users { id } }", false},

		// Case-insensitive
		{"mUtAtIoN { createUser { id } }", true},
		{"MuTaTiOn { createUser { id } }", true},

		// Negative cases - queries
		{"{ users { id } }", false},
		{"query { users { id } }", false},
		{"query GetUsers { users { id } }", false},
		{"query GetUsers($input: MutationInput) { users { id } }", false},
		{"query mutation { users { id } }", false},
		{`query { logs(where: { message: { eq: "mutation { unsafe }" } }) { id } }`, false},
		{"query { logs(where: { message: { eq: \"\"\"mutation { unsafe }\"\"\" } }) { id } }", false},
		{"fragment userBits on Mutation { id }\nquery { users { id } }", false},
		{"{ mutation_field { id } }", false}, // field named mutation_field is a query
		{"", false},
		{"  ", false},
		{"q", false},
		{"que", false},
	}

	for _, tc := range testCases {
		t.Run(tc.query, func(t *testing.T) {
			result := isMutation(tc.query)
			if result != tc.expected {
				t.Errorf("isMutation(%q) = %v, expected %v", tc.query, result, tc.expected)
			}
		})
	}
}

// =============================================================================
// Edge Cases
// =============================================================================

func TestMCP_CursorCacheNotSet(t *testing.T) {
	// Create service without cursor cache
	svc := seedRuntime(&graphjinService{
		cursorCache: nil,
	}, runtimeSnapshot{conf: &Config{
		Serv: Serv{MCP: MCPConfig{
			AllowRawQueries: true,
			AllowMutations:  true,
		}},
	}})
	ms := &mcpServer{service: svc, ctx: context.Background()}
	ctx := context.Background()

	// processCursorsForMCP should handle nil cache gracefully
	input := json.RawMessage(`{"users_cursor": "__gj-enc:test"}`)
	result := ms.processCursorsForMCP(ctx, input)

	// Should return input unchanged
	if string(result) != string(input) {
		t.Errorf("Expected unchanged input when cache is nil, got %s", result)
	}

	// expandCursorIDs should handle nil cache gracefully
	vars := map[string]any{"cursor": "1"}
	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Errorf("Expected no error when cache is nil, got %v", err)
	}
	if expanded["cursor"] != "1" {
		t.Error("Expected unchanged vars when cache is nil")
	}
}

func TestMCP_EmptyVariables(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Empty variables should be handled gracefully
	vars := map[string]any{}
	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Errorf("Expected no error for empty vars, got %v", err)
	}
	if len(expanded) != 0 {
		t.Error("Expected empty result for empty vars")
	}

	// Nil variables
	nilVars := map[string]any(nil)
	expandedNil, err := ms.expandCursorIDs(ctx, nilVars)
	if err != nil {
		t.Errorf("Expected no error for nil vars, got %v", err)
	}
	if len(expandedNil) != 0 {
		t.Error("Expected empty result for nil vars")
	}
}

func TestMCP_ProcessInvalidJSON(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Invalid JSON should be returned unchanged
	invalidJSON := json.RawMessage(`{invalid json}`)
	result := ms.processCursorsForMCP(ctx, invalidJSON)

	if string(result) != string(invalidJSON) {
		t.Errorf("Expected unchanged invalid JSON, got %s", result)
	}
}

func TestMCP_ProcessEmptyData(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Empty data should be handled gracefully
	emptyData := json.RawMessage(``)
	result := ms.processCursorsForMCP(ctx, emptyData)

	if string(result) != string(emptyData) {
		t.Errorf("Expected unchanged empty data, got %s", result)
	}
}

func TestMCP_AlreadyEncryptedCursorUnchanged(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Variables with already-encrypted cursor should be unchanged
	vars := map[string]any{
		"cursor": "__gj-enc:already-encrypted-value",
	}

	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Fatalf("expandCursorIDs failed: %v", err)
	}

	cursor, ok := expanded["cursor"].(string)
	if !ok {
		t.Fatal("cursor not found or not a string")
	}

	if cursor != "__gj-enc:already-encrypted-value" {
		t.Errorf("Expected unchanged encrypted cursor, got %q", cursor)
	}
}

func TestMCP_NonNumericCursorKeyUnchanged(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Variables with non-numeric cursor value should be unchanged
	vars := map[string]any{
		"cursor": "not-a-number",
	}

	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Fatalf("expandCursorIDs failed: %v", err)
	}

	cursor, ok := expanded["cursor"].(string)
	if !ok {
		t.Fatal("cursor not found or not a string")
	}

	if cursor != "not-a-number" {
		t.Errorf("Expected unchanged non-numeric cursor, got %q", cursor)
	}
}

func TestMCP_ArrayInResponse(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Test data with array containing objects with cursors
	input := json.RawMessage(`[
		{"users_cursor": "__gj-enc:cursor1"},
		{"users_cursor": "__gj-enc:cursor2"}
	]`)

	result := ms.processCursorsForMCP(ctx, input)

	var parsed []map[string]any
	if err := json.Unmarshal(result, &parsed); err != nil {
		t.Fatalf("Failed to parse result: %v", err)
	}

	if len(parsed) != 2 {
		t.Fatalf("Expected 2 items, got %d", len(parsed))
	}

	cursor1 := parsed[0]["users_cursor"].(string)
	cursor2 := parsed[1]["users_cursor"].(string)

	// Both should be numeric IDs, not encrypted cursors
	if cursor1 == "__gj-enc:cursor1" {
		t.Error("First cursor should have been replaced")
	}
	if cursor2 == "__gj-enc:cursor2" {
		t.Error("Second cursor should have been replaced")
	}

	// They should be different IDs since cursors are different
	if cursor1 == cursor2 {
		t.Error("Expected different cursor IDs for different cursor values")
	}
}

func TestMCP_NonCursorKeyNotExpanded(t *testing.T) {
	ms := mockMcpServerWithConfig(MCPConfig{
		AllowRawQueries: true,
		AllowMutations:  true,
	})
	ctx := context.Background()

	// Store a cursor
	_, err := ms.service.cursorCache.Set(ctx, "__gj-enc:test")
	if err != nil {
		t.Fatalf("Failed to set cursor: %v", err)
	}

	// Variables with numeric value but non-cursor key should be unchanged
	vars := map[string]any{
		"limit":  "1", // This is "1" but not a cursor key
		"offset": "2",
		"id":     "3",
	}

	expanded, err := ms.expandCursorIDs(ctx, vars)
	if err != nil {
		t.Fatalf("expandCursorIDs failed: %v", err)
	}

	// All should be unchanged
	if expanded["limit"] != "1" {
		t.Errorf("limit should be unchanged, got %v", expanded["limit"])
	}
	if expanded["offset"] != "2" {
		t.Errorf("offset should be unchanged, got %v", expanded["offset"])
	}
	if expanded["id"] != "3" {
		t.Errorf("id should be unchanged, got %v", expanded["id"])
	}
}

// =============================================================================
// Config Update Tests
// =============================================================================

func TestHandleUpdateCurrentConfig_NilGraphJin(t *testing.T) {
	// Test that update works even when gj is nil (no DB configured)
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{
			// Not initialized

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"tables": []any{
			map[string]any{"name": "users"},
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Should succeed (with a warning about GraphJin not initialized)
	if result == nil {
		t.Fatal("Expected result, got nil")
	}

	// Parse result to verify
	if len(result.Content) > 0 {
		if tc, ok := result.Content[0].(mcp.TextContent); ok {
			// Should contain info about table being added
			if !strings.Contains(tc.Text, "users") {
				t.Errorf("Expected result to mention 'users', got: %s", tc.Text)
			}
		}
	}
}

func TestParseResolverConfig_FullConfig(t *testing.T) {
	input := map[string]any{
		"name":         "payments",
		"type":         "remote_api",
		"table":        "customers",
		"column":       "stripe_id",
		"schema":       "public",
		"strip_path":   "data",
		"url":          "http://payments-service/payments/$id",
		"debug":        true,
		"pass_headers": []any{"cookie", "authorization"},
		"set_headers": []any{
			map[string]any{"name": "Host", "value": "payments-service"},
			map[string]any{"name": "X-Api-Key", "value": "secret"},
		},
	}

	rc, err := parseResolverConfig(input)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if rc.Name != "payments" {
		t.Errorf("Expected name 'payments', got %q", rc.Name)
	}
	if rc.Type != "remote_api" {
		t.Errorf("Expected type 'remote_api', got %q", rc.Type)
	}
	if rc.Table != "customers" {
		t.Errorf("Expected table 'customers', got %q", rc.Table)
	}
	if rc.Column != "stripe_id" {
		t.Errorf("Expected column 'stripe_id', got %q", rc.Column)
	}
	if rc.Schema != "public" {
		t.Errorf("Expected schema 'public', got %q", rc.Schema)
	}
	if rc.StripPath != "data" {
		t.Errorf("Expected strip_path 'data', got %q", rc.StripPath)
	}

	// Verify Props
	if rc.Props == nil {
		t.Fatal("Expected Props to be set")
	}
	if rc.Props["url"] != "http://payments-service/payments/$id" {
		t.Errorf("Expected url in Props, got %v", rc.Props["url"])
	}
	if rc.Props["debug"] != true {
		t.Errorf("Expected debug=true in Props, got %v", rc.Props["debug"])
	}
	passHeaders, ok := rc.Props["pass_headers"].([]string)
	if !ok {
		t.Fatal("Expected pass_headers to be []string")
	}
	if len(passHeaders) != 2 || passHeaders[0] != "cookie" || passHeaders[1] != "authorization" {
		t.Errorf("Expected pass_headers [cookie, authorization], got %v", passHeaders)
	}
	setHeaders, ok := rc.Props["set_headers"].(map[string]string)
	if !ok {
		t.Fatal("Expected set_headers to be map[string]string")
	}
	if setHeaders["Host"] != "payments-service" {
		t.Errorf("Expected Host header 'payments-service', got %q", setHeaders["Host"])
	}
	if setHeaders["X-Api-Key"] != "secret" {
		t.Errorf("Expected X-Api-Key header 'secret', got %q", setHeaders["X-Api-Key"])
	}
}

func TestParseResolverConfig_MinimalConfig(t *testing.T) {
	input := map[string]any{
		"name":  "payments",
		"type":  "remote_api",
		"table": "customers",
	}

	rc, err := parseResolverConfig(input)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if rc.Name != "payments" {
		t.Errorf("Expected name 'payments', got %q", rc.Name)
	}
	if rc.Props != nil {
		t.Errorf("Expected nil Props for minimal config, got %v", rc.Props)
	}
}

func TestParseResolverConfig_MissingName(t *testing.T) {
	input := map[string]any{
		"type":  "remote_api",
		"table": "customers",
	}

	_, err := parseResolverConfig(input)
	if err == nil {
		t.Fatal("Expected error for missing name")
	}
	if !strings.Contains(err.Error(), "resolver name is required") {
		t.Errorf("Expected 'resolver name is required' error, got: %v", err)
	}
}

func TestParseResolverConfig_MissingType(t *testing.T) {
	input := map[string]any{
		"name":  "payments",
		"table": "customers",
	}

	_, err := parseResolverConfig(input)
	if err == nil {
		t.Fatal("Expected error for missing type")
	}
	if !strings.Contains(err.Error(), "resolver type is required") {
		t.Errorf("Expected 'resolver type is required' error, got: %v", err)
	}
}

func TestParseResolverConfig_InvalidType(t *testing.T) {
	input := map[string]any{
		"name":  "payments",
		"type":  "graphql",
		"table": "customers",
	}

	_, err := parseResolverConfig(input)
	if err == nil {
		t.Fatal("Expected error for invalid type")
	}
	if !strings.Contains(err.Error(), "invalid resolver type") {
		t.Errorf("Expected 'invalid resolver type' error, got: %v", err)
	}
}

func TestParseResolverConfig_MissingTable(t *testing.T) {
	input := map[string]any{
		"name": "payments",
		"type": "remote_api",
	}

	_, err := parseResolverConfig(input)
	if err == nil {
		t.Fatal("Expected error for missing table")
	}
	if !strings.Contains(err.Error(), "resolver table is required") {
		t.Errorf("Expected 'resolver table is required' error, got: %v", err)
	}
}

func TestParseResolverConfig_EmptySetHeaders(t *testing.T) {
	input := map[string]any{
		"name":        "payments",
		"type":        "remote_api",
		"table":       "customers",
		"set_headers": []any{},
	}

	rc, err := parseResolverConfig(input)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Empty set_headers should not be added to Props
	if rc.Props != nil {
		if _, exists := rc.Props["set_headers"]; exists {
			t.Error("Expected set_headers to be absent from Props when empty")
		}
	}
}

func TestHandleGetCurrentConfig_ResolversSection(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{
						Name:  "payments",
						Type:  "remote_api",
						Table: "customers",
					},
				},
			},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"section": "resolvers",
	})

	result, err := ms.handleGetCurrentConfig(context.Background(), req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)

	if !strings.Contains(text, "payments") {
		t.Errorf("Expected result to contain 'payments', got: %s", text)
	}
	if !strings.Contains(text, "remote_api") {
		t.Errorf("Expected result to contain 'remote_api', got: %s", text)
	}
}

func TestHandleGetCurrentConfig_AllIncludesResolvers(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{
						Name:  "subscriptions",
						Type:  "remote_api",
						Table: "users",
					},
				},
			},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"section": "all",
	})

	result, err := ms.handleGetCurrentConfig(context.Background(), req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)

	if !strings.Contains(text, "subscriptions") {
		t.Errorf("Expected 'all' section to include resolvers, got: %s", text)
	}
}

func TestHandleGetCurrentConfig_UnknownSectionListsResolvers(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{conf: &Config{
			Core: core.Config{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"section": "invalid_section",
	})

	result, err := ms.handleGetCurrentConfig(context.Background(), req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	assertToolError(t, result, "resolvers")
}

func TestHandleUpdateCurrentConfig_AddResolver(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"resolvers": []any{
			map[string]any{
				"name":  "payments",
				"type":  "remote_api",
				"table": "customers",
				"url":   "http://payments-api/payments/$id",
			},
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "added resolver: payments") {
		t.Errorf("Expected 'added resolver: payments' in result, got: %s", text)
	}

	// Verify resolver was actually added to config
	if len(ms.service.conf().Core.Resolvers) != 1 {
		t.Fatalf("Expected 1 resolver, got %d", len(ms.service.conf().Core.Resolvers))
	}
	if ms.service.conf().Core.Resolvers[0].Name != "payments" {
		t.Errorf("Expected resolver name 'payments', got %q", ms.service.conf().Core.Resolvers[0].Name)
	}
}

func TestHandleUpdateCurrentConfig_UpdateResolver(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{
						Name:  "payments",
						Type:  "remote_api",
						Table: "customers",
					},
				},
			},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"resolvers": []any{
			map[string]any{
				"name":  "payments",
				"type":  "remote_api",
				"table": "orders",
				"url":   "http://new-api/payments/$id",
			},
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "updated resolver: payments") {
		t.Errorf("Expected 'updated resolver: payments' in result, got: %s", text)
	}

	// Verify it was updated, not appended
	if len(ms.service.conf().Core.Resolvers) != 1 {
		t.Fatalf("Expected 1 resolver after update, got %d", len(ms.service.conf().Core.Resolvers))
	}
	if ms.service.conf().Core.Resolvers[0].Table != "orders" {
		t.Errorf("Expected table 'orders' after update, got %q", ms.service.conf().Core.Resolvers[0].Table)
	}
}

func TestHandleUpdateCurrentConfig_UpdateResolverCaseInsensitive(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{Name: "Payments", Type: "remote_api", Table: "customers"},
				},
			},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"resolvers": []any{
			map[string]any{
				"name":  "payments", // lowercase, should match "Payments"
				"type":  "remote_api",
				"table": "orders",
			},
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "updated resolver") {
		t.Errorf("Expected update (not add) for case-insensitive match, got: %s", text)
	}
	if len(ms.service.conf().Core.Resolvers) != 1 {
		t.Fatalf("Expected 1 resolver after case-insensitive update, got %d", len(ms.service.conf().Core.Resolvers))
	}
}

func TestHandleUpdateCurrentConfig_RemoveResolver(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{Name: "payments", Type: "remote_api", Table: "customers"},
					{Name: "subscriptions", Type: "remote_api", Table: "users"},
				},
			},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"remove_resolvers": []any{"payments"},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "removed resolver: payments") {
		t.Errorf("Expected 'removed resolver: payments' in result, got: %s", text)
	}

	// Verify only the correct resolver was removed
	if len(ms.service.conf().Core.Resolvers) != 1 {
		t.Fatalf("Expected 1 resolver after removal, got %d", len(ms.service.conf().Core.Resolvers))
	}
	if ms.service.conf().Core.Resolvers[0].Name != "subscriptions" {
		t.Errorf("Expected 'subscriptions' to remain, got %q", ms.service.conf().Core.Resolvers[0].Name)
	}
}

func TestHandleUpdateCurrentConfig_RemoveResolverCaseInsensitive(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{
				Resolvers: []core.ResolverConfig{
					{Name: "Payments", Type: "remote_api", Table: "customers"},
				},
			},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"remove_resolvers": []any{"payments"}, // lowercase
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "removed resolver") {
		t.Errorf("Expected resolver removal with case-insensitive match, got: %s", text)
	}
	if len(ms.service.conf().Core.Resolvers) != 0 {
		t.Errorf("Expected 0 resolvers after removal, got %d", len(ms.service.conf().Core.Resolvers))
	}
}

func TestHandleUpdateCurrentConfig_InvalidResolverConfig(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"resolvers": []any{
			map[string]any{
				"name": "payments",
				"type": "graphql", // invalid type
			},
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "invalid resolver type") {
		t.Errorf("Expected error about invalid resolver type, got: %s", text)
	}
}

func TestHandleUpdateCurrentConfig_InvalidResolverNotMap(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ms := &mcpServer{
		service: seedRuntime(&graphjinService{

			log: logger.Sugar(),
		}, runtimeSnapshot{gj: nil, conf: &Config{
			Core: core.Config{},
			Serv: Serv{},
		}}),
		ctx: context.Background(),
	}

	req := newToolRequest(map[string]any{
		"resolvers": []any{
			"not-a-map",
		},
	})

	result, err := previewAndApply(t, ms, req)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	text := assertToolSuccess(t, result)
	if !strings.Contains(text, "invalid resolver config") {
		t.Errorf("Expected error about invalid resolver config, got: %s", text)
	}
}

func TestQuerySyntaxReference_HasRemoteJoins(t *testing.T) {
	if len(querySyntaxReference.Examples.RemoteJoins) == 0 {
		t.Error("Expected RemoteJoins examples in query syntax reference")
	}
	for _, example := range querySyntaxReference.Examples.RemoteJoins {
		if example.Description == "" {
			t.Error("Expected description for remote join example")
		}
		if example.Query == "" {
			t.Error("Expected query for remote join example")
		}
	}
	foundOpenAPIFilter := false
	for _, example := range querySyntaxReference.Examples.RemoteJoins {
		if strings.Contains(example.Description, "OpenAPI") && strings.Contains(example.Query, "where:") {
			foundOpenAPIFilter = true
			break
		}
	}
	if !foundOpenAPIFilter {
		t.Error("Expected OpenAPI filtering example in remote join syntax reference")
	}
}

func TestQuerySyntaxReference_HasBothAggregateForms(t *testing.T) {
	ref := querySyntaxReference.Aggregations
	if !strings.Contains(ref.Usage, "count_id") {
		t.Fatalf("native aggregate syntax missing: %q", ref.Usage)
	}
	for _, want := range []string{"products_aggregate", "aggregate", "count", "sum { price }"} {
		if !strings.Contains(ref.HasuraCompatible, want) {
			t.Fatalf("Hasura-compatible aggregate syntax missing %q: %q", want, ref.HasuraCompatible)
		}
	}
}

func TestQuerySyntaxReference_HasAnalyticsDirectives(t *testing.T) {
	ref := querySyntaxReference
	if len(ref.AnalyticsDirectives.Directives) == 0 {
		t.Fatal("expected analytics directive syntax reference")
	}
	for _, want := range []string{
		"@running",
		"@moving",
		"@previous",
		"@next",
		"@first",
		"@last",
		"@rank",
		"@denseRank",
		"@rowNumber",
	} {
		if !strings.Contains(strings.Join(ref.AnalyticsDirectives.Directives, "\n"), want) {
			t.Errorf("analytics directives should mention %q; got %#v", want, ref.AnalyticsDirectives.Directives)
		}
	}
	if !strings.Contains(ref.AnalyticsDirectives.Arguments, "orderBy") {
		t.Errorf("analytics arguments should describe orderBy syntax; got %q", ref.AnalyticsDirectives.Arguments)
	}
	if len(ref.AnalyticsDirectives.Rules) == 0 {
		t.Fatal("expected analytics directive rules")
	}
	if len(ref.Examples.Analytics) == 0 {
		t.Fatal("expected analytics examples")
	}
	refJSON, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []string{
		"@window",
		"window_functions",
		"lag_",
		"lead_",
		"first_value",
		"last_value",
		"partition:",
		"frame:",
		"NULLS FIRST",
		"NULLS LAST",
	} {
		if strings.Contains(string(refJSON), stale) {
			t.Errorf("query syntax reference should not expose stale analytics syntax %q", stale)
		}
	}
}

// =============================================================================
// enhanceError Tests
// =============================================================================

// =============================================================================
// Read-Only Database Tests
// =============================================================================

func TestHandleUpdateCurrentConfig_ReadOnlyTamperProtection(t *testing.T) {
	ms := newTransactionalConfigMCPServer(t, createSQLiteDBFile(t, "main.sqlite", true))
	ms.service.startupReadOnlySources = map[string]bool{"main": true}
	out := applySourceModeConfigUpdate(t, ms, map[string]any{"update_sources": []any{map[string]any{"name": "main", "read_only": false}}})
	if !out.Applied || !configUpdateChangesContain(out.Changes, "tamper-protected") || !ms.service.conf().Core.Resolved.Databases["main"].ReadOnly {
		t.Fatalf("source lost read-only protection: %+v", out)
	}
}

func TestHandleUpdateCurrentConfig_ReadOnlyNewSource(t *testing.T) {
	ms := newTransactionalConfigMCPServer(t, createSQLiteDBFile(t, "main.sqlite", true))
	out := applySourceModeConfigUpdate(t, ms, map[string]any{"update_sources": []any{map[string]any{
		"name": "newdb", "kind": "database", "type": "sqlite", "path": createSQLiteDBFile(t, "newdb.sqlite", true), "read_only": true,
	}}})
	if !out.Applied || configUpdateChangesContain(out.Changes, "tamper-protected") || !ms.service.conf().Core.Resolved.Databases["newdb"].ReadOnly {
		t.Fatalf("new read-only source failed: %+v", out)
	}
}

func TestEnhanceError(t *testing.T) {
	testCases := []struct {
		name          string
		errMsg        string
		currentTool   string
		shouldEnhance bool
		expectedTool  string
		notContains   string // substring that should NOT appear in enhanced output
	}{
		// Table-related errors
		{
			name:          "table not found",
			errMsg:        "table not found: users",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "relation does not exist",
			errMsg:        "ERROR: relation \"orders\" does not exist",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "no such table",
			errMsg:        "no such table: products",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "unknown table",
			errMsg:        "unknown table 'items'",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},

		// Column-related errors
		{
			name:          "column not found",
			errMsg:        "column not found: email",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "unknown column",
			errMsg:        "unknown column 'age' in field list",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "no such column",
			errMsg:        "no such column: phone",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},

		// Operator-related errors
		{
			name:          "invalid operator",
			errMsg:        "invalid operator: LIKE",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "unsupported operator",
			errMsg:        "unsupported operator 'between'",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},

		// Syntax errors
		{
			name:          "syntax error",
			errMsg:        "syntax error at or near '}'",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},
		{
			name:          "parse error",
			errMsg:        "parse error: unexpected token",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "query_catalog",
		},

		// Permission errors
		{
			name:          "permission denied",
			errMsg:        "permission denied for table users",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "",
		},
		{
			name:          "access denied",
			errMsg:        "access denied for user 'guest'",
			currentTool:   "execute_graphql",
			shouldEnhance: true,
			expectedTool:  "",
		},

		// Should NOT enhance - avoid false positives from Bug 3 fix
		{
			name:          "generic error with table word in context",
			errMsg:        "pivot table calculation failed",
			currentTool:   "execute_graphql",
			shouldEnhance: false,
		},
		{
			name:          "generic error with column word in context",
			errMsg:        "column chart rendering error",
			currentTool:   "execute_graphql",
			shouldEnhance: false,
		},
		{
			name:          "generic error with operator word in context",
			errMsg:        "operator needs training",
			currentTool:   "execute_graphql",
			shouldEnhance: false,
		},
		{
			name:          "completely unrelated error",
			errMsg:        "connection timeout after 30s",
			currentTool:   "execute_graphql",
			shouldEnhance: false,
		},
		{
			name:          "empty error",
			errMsg:        "",
			currentTool:   "execute_graphql",
			shouldEnhance: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := enhanceError(tc.errMsg, tc.currentTool)

			if tc.shouldEnhance {
				// Should return JSON with suggestion
				if result == tc.errMsg {
					t.Errorf("Expected enhanced error for %q, but got original message back", tc.errMsg)
					return
				}

				// Parse the JSON to verify structure
				var enhanced EnhancedError
				if err := json.Unmarshal([]byte(result), &enhanced); err != nil {
					t.Errorf("Expected valid JSON for enhanced error, got: %s", result)
					return
				}

				if enhanced.Message != tc.errMsg {
					t.Errorf("Expected message %q, got %q", tc.errMsg, enhanced.Message)
				}
				if enhanced.Suggestion == "" {
					t.Error("Expected non-empty suggestion")
				}
				if tc.expectedTool != "" && enhanced.RelatedTool != tc.expectedTool {
					t.Errorf("Expected related tool %q, got %q", tc.expectedTool, enhanced.RelatedTool)
				}
			} else {
				// Should return original message unchanged
				if result != tc.errMsg {
					t.Errorf("Expected original error %q, but got enhanced: %s", tc.errMsg, result)
				}
			}
		})
	}
}

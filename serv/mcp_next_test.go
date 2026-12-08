package serv

import "testing"

func TestNextForConfigUpdate_ConnectionFailed(t *testing.T) {
	ms := mockLegacyMcpServerWithConfig(MCPConfig{
		AllowDevTools: true,
	})

	next := ms.nextForConfigUpdate(ConfigUpdateResult{
		Success: false,
		Message: "Database connection test failed — config changes not applied",
	})
	if next == nil {
		t.Fatal("expected next guidance")
	}
	if next.StateCode != "config_connection_failed" {
		t.Fatalf("expected state_code=config_connection_failed, got %s", next.StateCode)
	}
	if next.RecommendedTool != "" {
		t.Fatalf("expected no recommended_tool for removed discovery tool, got %s", next.RecommendedTool)
	}
}

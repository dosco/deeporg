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
	// Dev mode always has update_current_config, so the retry points at it.
	if next.RecommendedTool != "update_current_config" {
		t.Fatalf("expected recommended_tool update_current_config, got %s", next.RecommendedTool)
	}
}

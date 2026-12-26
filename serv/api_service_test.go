package serv

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

func TestDeepORGOnlyStartsAgenticProjects(t *testing.T) {
	for _, mode := range []string{"api", "dev", "development", "prod", "production"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := NewConfig("mode: "+mode+"\nsources: []", "yaml"); err == nil {
				t.Fatal("accepted a retired mode")
			}
			if _, err := newGraphJinService(&Config{Core: core.Config{Mode: mode}}, nil); err == nil || !strings.Contains(err.Error(), "unsupported mode") {
				t.Fatalf("Go service accepted a retired mode: %v", err)
			}
		})
	}
	for _, setting := range []string{"inherits: common", "config_path: /tmp", "disable_allow_list: false", "reload_on_config_change: true", "secrets: {keystore: {path: file}}", "production: true", "production: false", "disable_production_security: true", "auth:\n  development: true"} {
		if _, err := NewConfig(setting, "yaml"); err == nil {
			t.Fatalf("accepted %s", setting)
		}
	}
	t.Setenv("GJ_MODE", "dev")
	if _, err := NewConfig("mode: agentic", "yaml"); err == nil {
		t.Fatal("ignored a retired environment mode")
	}
}

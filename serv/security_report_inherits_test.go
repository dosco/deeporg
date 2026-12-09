package serv

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v3"
)

// A config that inherits by name ("inherits: dev", as every demo's
// agentic.yml and prod.yml do) loads in the security audit as it does at
// boot, instead of reporting "Config could not be loaded".
func TestSecurityAuditLoadsAConfigThatInheritsByName(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("dev.yml", "app_name: inherited\nmode: dev\n")
	write("agentic.yml", "inherits: dev\nmode: agentic\n")

	conf, inherited, err := readSecurityConfigFile("agentic.yml", dir, core.NewOsFS(dir))
	if err != nil {
		t.Fatalf("a config that inherits dev did not load: %v", err)
	}
	if inherited != "dev" || conf.AppName != "inherited" || conf.Core.Mode != "agentic" {
		t.Fatalf("inherited=%q app_name=%q mode=%q", inherited, conf.AppName, conf.Core.Mode)
	}
}

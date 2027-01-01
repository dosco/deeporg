package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
)

func TestCLIHelpGroups(t *testing.T) {
	root := newRootCmd()
	var help bytes.Buffer
	root.SetOut(&help)
	root.SetArgs([]string{"--help"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	text := help.String()
	for _, title := range []string{"Server and administration:", "Automation and guides:", "Developer tools:"} {
		if !strings.Contains(text, title) {
			t.Errorf("root help is missing %q", title)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (fields[0] == "mcp" || fields[0] == "sample-data") {
			t.Errorf("root help advertises a compatibility or internal command: %q", line)
		}
	}
}

func TestCLIExposesWorkingScriptCommands(t *testing.T) {
	root := newRootCmd()
	paths := [][]string{
		{"cli", "setup"}, {"cli", "setup", "show"}, {"cli", "setup", "logout"},
		{"cli", "query", "exec"}, {"cli", "query", "run"}, {"cli", "query", "subscribe"},
		{"cli", "artifacts", "export"}, {"cli", "artifact", "import"},
		{"cli", "schema", "describe"}, {"cli", "schema", "tables"},
		{"cli", "resources", "list"}, {"cli", "resources", "read"},
		{"cli", "ask_graphjin_agent"},
	}
	for _, name := range serv.CLIDataCommands() {
		paths = append(paths, []string{"cli", name})
	}
	for _, path := range paths {
		cmd, rest, err := root.Find(path)
		if err != nil || len(rest) != 0 || !cmd.Runnable() || !cmd.IsAvailableCommand() {
			t.Errorf("%v is unavailable: command=%v remaining args=%v error=%v", path, cmd, rest, err)
		}
	}
}

func TestCLIRetiredCommandsFail(t *testing.T) {
	paths := [][]string{
		{"fragment", "list"}, {"workflow", "run"}, {"health"}, {"audit"}, {"explain"},
		{"query", "list"}, {"query", "search"}, {"query", "get"},
		{"schema", "explore"}, {"schema", "path"}, {"config", "show"},
		{"catalog_overview"}, {"catalog_entrypoints"}, {"catalog_capabilities"}, {"js_runtime_api"},
	}
	for _, path := range paths {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			cmd := newRootCmd()
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			cmd.SetArgs(append([]string{"cli"}, path...))
			err := cmd.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), "unknown command") {
				t.Fatalf("retired CLI command returned %v, output %q", err, output.String())
			}
		})
	}
}

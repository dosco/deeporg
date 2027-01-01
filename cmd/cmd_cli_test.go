package main

import (
	"bytes"
	"os"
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
			t.Errorf("root help advertises a removed or internal command: %q", line)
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

// The root command is `deeporg`. `graphjin` survives only as a second name on
// the PATH for the same file, so the name the binary was started under must
// not change what it parses or prints.
func TestRootCommandIsDeeporgUnderEitherName(t *testing.T) {
	origArgs := os.Args
	defer func() { os.Args = origArgs }()

	var help [2]string
	for i, argv0 := range []string{"/usr/local/bin/deeporg", "/usr/local/bin/graphjin"} {
		os.Args = []string{argv0, "--help"}
		root := newRootCmd()
		if root.Name() != "deeporg" {
			t.Fatalf("started as %s: root command is %q, want deeporg", argv0, root.Name())
		}
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs([]string{"--help"})
		if err := root.Execute(); err != nil {
			t.Fatalf("started as %s: %v", argv0, err)
		}
		help[i] = out.String()
	}
	if help[0] != help[1] {
		t.Fatalf("help differs by the name the binary was started under:\n--- deeporg\n%s\n--- graphjin\n%s", help[0], help[1])
	}
	if !strings.Contains(help[0], "deeporg [command]") {
		t.Fatalf("help does not name the deeporg command:\n%s", help[0])
	}
	if strings.Contains(help[0], "graphjin [command]") {
		t.Fatalf("help still names the graphjin command:\n%s", help[0])
	}
}

func TestMCPInstallerCommandWasRemoved(t *testing.T) {
	for _, args := range [][]string{{"mcp"}, {"mcp", "add", "codex"}} {
		root := newRootCmd()
		var output bytes.Buffer
		root.SetOut(&output)
		root.SetErr(&output)
		root.SetArgs(args)
		err := root.ExecuteContext(t.Context())
		if err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("%v returned %v, output %q", args, err, output.String())
		}
		if strings.Contains(output.String(), "deprecated") {
			t.Fatalf("%v emitted a deprecation warning: %q", args, output.String())
		}
	}
}

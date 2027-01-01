package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeInstallClient(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "claude", want: "claude"},
		{in: "codex", want: "codex"},
		{in: "all", want: "all"},
		{in: "both", want: "all"},
		{in: "invalid", wantErr: true},
	}

	for _, tt := range tests {
		got, err := normalizeInstallClient(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Fatalf("normalizeInstallClient(%q): expected error", tt.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("normalizeInstallClient(%q): unexpected error: %s", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("normalizeInstallClient(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeInstallScope(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "project", want: "project"},
		{in: "global", want: "global"},
		{in: "local", want: "local"},
		{in: "user", want: "global"},
		{in: "workspace", wantErr: true},
	}

	for _, tt := range tests {
		got, err := normalizeInstallScope(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Fatalf("normalizeInstallScope(%q): expected error", tt.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("normalizeInstallScope(%q): unexpected error: %s", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("normalizeInstallScope(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestResolveInstallOptions_DefaultsNonInteractive(t *testing.T) {
	opts, err := resolveInstallOptions(mcpInstallResolveInput{
		Interactive: false,
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if opts.Client != "codex" {
		t.Fatalf("client = %q, want codex", opts.Client)
	}
	if opts.Scope != "project" {
		t.Fatalf("scope = %q, want project", opts.Scope)
	}
	if opts.Server != "http://localhost:8080/api/v1/mcp" {
		t.Fatalf("server = %q, want normalized local MCP endpoint", opts.Server)
	}
}

func TestResolveInstallOptions_ExplicitFlagsOverridePrompts(t *testing.T) {
	calls := 0
	opts, err := resolveInstallOptions(mcpInstallResolveInput{
		Client:      "both",
		ClientSet:   true,
		Scope:       "global",
		ScopeSet:    true,
		Server:      "http://localhost:9090/",
		ServerSet:   true,
		Interactive: true,
		PromptFn: func(kind, prompt string, options []string, defaultValue string) (string, error) {
			calls++
			return defaultValue, nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if calls != 0 {
		t.Fatalf("expected no prompt calls when explicit flags are set, got %d", calls)
	}
	if opts.Client != "all" || opts.Scope != "global" {
		t.Fatalf("unexpected resolved values: %+v", opts)
	}
	if opts.Server != "http://localhost:9090/api/v1/mcp" {
		t.Fatalf("server = %q, want explicit URL", opts.Server)
	}
}

func TestResolveInstallOptions_InteractivePrompts(t *testing.T) {
	opts, err := resolveInstallOptions(mcpInstallResolveInput{
		Interactive: true,
		PromptFn: func(kind, prompt string, options []string, defaultValue string) (string, error) {
			switch kind {
			case "client":
				return "all", nil
			case "scope":
				return "local", nil
			default:
				return defaultValue, nil
			}
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if opts.Client != "all" || opts.Scope != "local" {
		t.Fatalf("unexpected resolved values: %+v", opts)
	}
	if opts.Server != "http://localhost:8080/api/v1/mcp" {
		t.Fatalf("server = %q, want normalized local MCP endpoint", opts.Server)
	}
}

func TestResolveInstallOptions_InvalidServer(t *testing.T) {
	_, err := resolveInstallOptions(mcpInstallResolveInput{
		Server:    "ftp://example.com",
		ServerSet: true,
	})
	if err == nil {
		t.Fatal("expected invalid --server error")
	}
	if !strings.Contains(err.Error(), "invalid server URL") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestNormalizeMCPAddURL(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "localhost:8080", want: "http://localhost:8080/api/v1/mcp"},
		{in: "http://localhost:8080", want: "http://localhost:8080/api/v1/mcp"},
		{in: "http://localhost:8080/api/v1", want: "http://localhost:8080/api/v1/mcp"},
	}
	for _, tt := range tests {
		got, err := normalizeMCPAddURL(tt.in)
		if err != nil {
			t.Fatalf("normalizeMCPAddURL(%q): %s", tt.in, err)
		}
		if got != tt.want {
			t.Fatalf("normalizeMCPAddURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestProbeMCPServerNoAuth(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer ts.Close()

	origClient := mcpProbeHTTPClient
	mcpProbeHTTPClient = ts.Client()
	defer func() { mcpProbeHTTPClient = origClient }()

	signIn, err := probeMCPServer(context.Background(), ts.URL)
	if err != nil {
		t.Fatalf("probeMCPServer: %s", err)
	}
	if signIn {
		t.Fatal("public endpoint prompted for sign-in")
	}
}

func TestProbeMCPServerOAuthChallenge(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://example.com/.well-known/oauth-protected-resource/api/v1/mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer ts.Close()

	origClient := mcpProbeHTTPClient
	mcpProbeHTTPClient = ts.Client()
	defer func() { mcpProbeHTTPClient = origClient }()

	signIn, err := probeMCPServer(context.Background(), ts.URL)
	if err != nil {
		t.Fatalf("probeMCPServer: %s", err)
	}
	if !signIn {
		t.Fatal("OAuth endpoint did not prompt for sign-in")
	}
}

func TestProbeMCPServerRequiresNativeAuthentication(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != routeMCPPath {
			t.Errorf("unexpected probe request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer ts.Close()

	signIn, err := probeMCPServer(t.Context(), ts.URL+routeMCPPath)
	if signIn || err == nil || !strings.Contains(err.Error(), "Enable MCP OAuth") {
		t.Fatalf("expected native authentication guidance, got signIn=%t, err=%v", signIn, err)
	}
}

func TestCodexHelpHasScope(t *testing.T) {
	if !codexHelpHasScope("Usage...\n  --scope <SCOPE>\n") {
		t.Fatalf("expected scope support to be detected")
	}
	if codexHelpHasScope("Usage...\n  --url <URL>\n") {
		t.Fatalf("did not expect scope support")
	}
}

func TestBuildCodexAddArgs(t *testing.T) {
	opts := mcpInstallOptions{
		Scope:  "global",
		Server: "http://localhost:8080/",
	}

	args := buildCodexAddArgs(opts, true)
	want := []string{"mcp", "add", "deeporg", "--scope", "user", "--url", "http://localhost:8080/"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
	}
}

func TestBuildCodexAddArgs_WithoutScope(t *testing.T) {
	opts := mcpInstallOptions{
		Scope:  "project",
		Server: "http://localhost:9090/",
	}

	args := buildCodexAddArgs(opts, false)
	want := []string{"mcp", "add", "deeporg", "--url", "http://localhost:9090/"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
	}
}

func TestBuildCodexRemoveArgs(t *testing.T) {
	opts := mcpInstallOptions{
		Scope: "global",
	}

	args := buildCodexRemoveArgs(opts, true)
	want := []string{"mcp", "remove", "deeporg", "--scope", "user"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
	}
}

func TestBuildCodexRemoveArgs_WithoutScope(t *testing.T) {
	opts := mcpInstallOptions{
		Scope: "project",
	}

	args := buildCodexRemoveArgs(opts, false)
	want := []string{"mcp", "remove", "deeporg"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %v, want %v", args, want)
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

func TestCodexConfigTargetPath(t *testing.T) {
	wd := "/tmp/work"

	got, err := codexConfigTargetPath("project", wd)
	if err != nil {
		t.Fatalf("unexpected error for project scope: %s", err)
	}
	if got != "/tmp/work/.codex/config.toml" {
		t.Fatalf("project target path = %q, want %q", got, "/tmp/work/.codex/config.toml")
	}

	got, err = codexConfigTargetPath("local", wd)
	if err != nil {
		t.Fatalf("unexpected error for local scope: %s", err)
	}
	if got != "/tmp/work/.codex/config.toml" {
		t.Fatalf("local target path = %q, want %q", got, "/tmp/work/.codex/config.toml")
	}
}

func TestUpsertCodexConfig_PreservesUnrelated(t *testing.T) {
	input := []byte(`model = "o3"

[profiles.default]
approval_policy = "on-request"
`)

	out, err := upsertCodexConfig(input, "graphjin", "http://localhost:8080/")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	s := string(out)
	if !strings.Contains(s, "model =") || !strings.Contains(s, "o3") {
		t.Fatalf("expected unrelated root key to be preserved:\n%s", s)
	}
	if !strings.Contains(s, "[mcp_servers.graphjin]") {
		t.Fatalf("expected mcp server section:\n%s", s)
	}
	if !strings.Contains(s, "url =") || !strings.Contains(s, "http://localhost:8080/") {
		t.Fatalf("expected graphjin URL:\n%s", s)
	}
}

func TestUpsertCodexConfigReplacesOldDeepORGEntries(t *testing.T) {
	input := []byte(`[mcp_servers.graphjin]
url = "http://localhost:8080/"

[mcp_servers.deeporg]
command = "deeporg"
args = ["mcp"]

[mcp_servers.other]
url = "http://localhost:1/"
`)
	out, err := upsertCodexConfig(input, graphjinMCPName, "http://localhost:9090/")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "mcp_servers.graphjin") || !strings.Contains(s, "[mcp_servers.deeporg]") || !strings.Contains(s, "http://localhost:9090/") {
		t.Fatalf("the old entry was not replaced:\n%s", s)
	}
	if strings.Contains(s, "command =") || strings.Contains(s, "args =") {
		t.Fatalf("the old process configuration was not removed:\n%s", s)
	}
	if !strings.Contains(s, "[mcp_servers.other]") {
		t.Fatalf("another server's entry was lost:\n%s", s)
	}
}

func TestPrintInstallPreview(t *testing.T) {
	var b bytes.Buffer
	printInstallPreview(&b, mcpInstallOptions{
		Client: "all",
		Scope:  "global",
		Server: "http://localhost:8080/",
	})

	out := b.String()
	if !strings.Contains(out, "Install target: all") {
		t.Fatalf("expected install target in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Scope: global") {
		t.Fatalf("expected scope in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Server: http://localhost:8080/") {
		t.Fatalf("expected server in output, got:\n%s", out)
	}
}

func TestPrintPostInstallGuide(t *testing.T) {
	var b bytes.Buffer
	printPostInstallGuide(&b, mcpInstallOptions{
		Client: "all",
		Server: "http://localhost:8080/",
	}, codexInstallPlan{
		UseCLI:     false,
		ConfigPath: "/tmp/.codex/config.toml",
	})

	out := b.String()
	if !strings.Contains(out, "DeepORG MCP connection added.") {
		t.Fatalf("expected completion message, got:\n%s", out)
	}
	if !strings.Contains(out, "Claude Desktop / Claude Code") {
		t.Fatalf("expected claude quick guide, got:\n%s", out)
	}
	if !strings.Contains(out, "OpenAI Codex") {
		t.Fatalf("expected codex quick guide, got:\n%s", out)
	}
	if !strings.Contains(out, "Config written to: /tmp/.codex/config.toml") {
		t.Fatalf("expected codex config path note, got:\n%s", out)
	}
}

// The legacy installer accepts the client and server as positional arguments.
func TestSplitMCPAddArgs(t *testing.T) {
	for _, tc := range []struct {
		args           []string
		client, server string
	}{
		{nil, "", ""},
		{[]string{"claude"}, "claude", ""},
		{[]string{"http://127.0.0.1:8080"}, "", "http://127.0.0.1:8080"},
		{[]string{"localhost:8080"}, "", "localhost:8080"},
		{[]string{"claude", "http://127.0.0.1:8080"}, "claude", "http://127.0.0.1:8080"},
		{[]string{"all", "data.example.com"}, "all", "data.example.com"},
	} {
		client, server := splitMCPAddArgs(tc.args)
		if client != tc.client || server != tc.server {
			t.Errorf("splitMCPAddArgs(%q) = %q, %q; want %q, %q", tc.args, client, server, tc.client, tc.server)
		}
	}

	// The client named as an argument is the one set up, with no prompt.
	client, _ := splitMCPAddArgs([]string{"claude", "http://127.0.0.1:8080"})
	opts, err := resolveInstallOptions(mcpInstallResolveInput{Client: client, ClientSet: client != "", Server: "http://127.0.0.1:8080", ServerSet: true})
	if err != nil || opts.Client != "claude" {
		t.Fatalf("the named client was not used: %q, %v", opts.Client, err)
	}
}

// When the server has the client sign in for itself, the next step is in
// Claude Code, and the person has to be told what it is.
func TestPostInstallGuideSaysHowToSignIn(t *testing.T) {
	var out bytes.Buffer
	printPostInstallGuide(&out, mcpInstallOptions{Client: "claude", Server: "http://127.0.0.1:8080/api/v1/mcp", SignIn: true}, codexInstallPlan{})
	for _, want := range []string{"type /mcp", "then Authenticate", "choose Allow"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the guide does not say %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	printPostInstallGuide(&out, mcpInstallOptions{Client: "claude", Server: "http://127.0.0.1:8080/api/v1/mcp"}, codexInstallPlan{})
	if strings.Contains(out.String(), "Authenticate") {
		t.Errorf("a server with no sign-in was given sign-in steps:\n%s", out.String())
	}
}

func TestDeprecatedMCPAddKeepsConnectionSetupWithoutInstallingSkills(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, client := range []string{".claude", ".codex"} {
		skillPath := filepath.Join(dir, client, "skills", "graphjin-core", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(skillPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(skillPath, []byte("local guidance\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/mcp" {
			t.Errorf("unexpected MCP probe path %s", req.URL.Path)
		}
		w.Header().Set("WWW-Authenticate", "Bearer resource_metadata=\"https://example.test/oauth-metadata\"")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	previousLookPath, previousCommandContext := lookPathFn, commandContextFn
	t.Cleanup(func() { lookPathFn, commandContextFn = previousLookPath, previousCommandContext })
	lookPathFn = func(string) (string, error) { return executable, nil }
	var invocations [][]string
	commandContextFn = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		invocations = append(invocations, append([]string{name}, args...))
		return exec.CommandContext(ctx, executable, "-test.list=^$")
	}

	cmd := newRootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"mcp", "add", "all", server.URL, "--yes"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "deprecated") {
		t.Fatalf("legacy installer emitted no deprecation warning: %q", output.String())
	}
	url := server.URL + "/api/v1/mcp"
	wantClaude := []string{"claude", "mcp", "add", "--transport", "http", "--scope", "project", "deeporg", url}
	if !slices.ContainsFunc(invocations, func(args []string) bool { return slices.Equal(args, wantClaude) }) {
		t.Fatalf("missing native Claude configuration: %v", invocations)
	}
	codex, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
	if err != nil || !bytes.Contains(codex, []byte(url)) {
		t.Fatalf("Codex connection was not configured: %s, %v", codex, err)
	}
	for _, client := range []string{".claude", ".codex"} {
		skillsDir := filepath.Join(dir, client, "skills")
		entries, err := os.ReadDir(skillsDir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "graphjin-core" {
			t.Fatalf("%s skills changed: %v, %v", client, entries, err)
		}
		data, err := os.ReadFile(filepath.Join(skillsDir, "graphjin-core", "SKILL.md"))
		if err != nil || string(data) != "local guidance\n" {
			t.Fatalf("%s local skill changed: %q, %v", client, data, err)
		}
	}
}

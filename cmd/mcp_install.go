package main

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
)

const (
	defaultMCPServerURL = "http://localhost:8080"
	// The name the server is added under in an AI client. It is the name the
	// console's Connect page uses too, so a server added either way is one
	// entry and not two.
	graphjinMCPName     = "deeporg"
	claudeMCPServerName = "deeporg"

	// The names earlier versions used. Adding again removes them, so an
	// upgrade does not leave the old entry beside the new one.
	legacyCodexMCPName  = "graphjin"
	legacyClaudeMCPName = "GraphJin"
)

var (
	lookPathFn         = exec.LookPath
	commandContextFn   = exec.CommandContext
	mcpProbeHTTPClient = &http.Client{Timeout: 5 * time.Second}
)

type mcpInstallOptions struct {
	Client string
	Scope  string
	Server string
	// SignIn is true when the server asked the client to sign in for itself.
	SignIn bool
}

type mcpInstallResolveInput struct {
	Client      string
	ClientSet   bool
	Scope       string
	ScopeSet    bool
	Server      string
	ServerSet   bool
	Global      bool
	Interactive bool
	PromptFn    func(kind, prompt string, options []string, defaultValue string) (string, error)
}

type codexInstallPlan struct {
	UseCLI         bool
	AddArgs        []string
	ConfigPath     string
	ScopeSupported bool
}

func mcpAddCmd() *cobra.Command {
	var client string
	var scope string
	var server string
	var global bool
	var yes bool

	c := &cobra.Command{
		Use:   "add [client] [server-url]",
		Short: "Add DeepORG to Claude Code or OpenAI Codex",
		Long: `Add DeepORG to an MCP-capable AI client. Also install the bundled deployment,
GraphJin core, environment and evaluation skills for the selected client and scope.

Defaults:
  client: codex
  server: http://localhost:8080
  scope:  project

Examples:
  deeporg mcp add
  deeporg mcp add claude
  deeporg mcp add all https://graphjin.example.com
  deeporg mcp add codex http://localhost:8080 --global

The server URL is normalized to /api/v1/mcp. When the server offers OAuth,
the MCP client handles sign-in.`,
		Args: cobra.MaximumNArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			posClient, posServer := splitMCPAddArgs(args)
			if posClient != "" && !cmd.Flags().Changed("client") {
				client = posClient
			}
			if posServer != "" && !cmd.Flags().Changed("server") {
				server = posServer
			}
			// A client or server named on the command line has been chosen,
			// whether it came as a flag or as a plain argument.
			clientSet := cmd.Flags().Changed("client") || posClient != ""
			serverSet := cmd.Flags().Changed("server") || posServer != ""

			interactive := isInteractiveTTY() && !yes
			promptFn := promptChoiceFn(nil)
			if interactive {
				promptFn = promptChoiceFn(newPromptIO(cmd.InOrStdin(), cmd.OutOrStdout()))
			}

			opts, err := resolveInstallOptions(mcpInstallResolveInput{
				Client:      client,
				ClientSet:   clientSet,
				Scope:       scope,
				ScopeSet:    cmd.Flags().Changed("scope"),
				Server:      server,
				ServerSet:   serverSet,
				Global:      global,
				Interactive: interactive,
				PromptFn:    promptFn,
			})
			if err != nil {
				log.Fatalf("%s", err)
			}

			opts.SignIn, err = probeMCPServer(cmd.Context(), opts.Server)
			if err != nil {
				log.Fatalf("%s", err)
			}

			if err := validateInstallPrereqs(opts); err != nil {
				log.Fatalf("%s", err)
			}

			var codexPlan codexInstallPlan
			if usesCodex(opts.Client) {
				codexPlan, err = buildCodexInstallPlan(cmd, opts)
				if err != nil {
					log.Fatalf("failed to build codex install plan: %s", err)
				}
			}

			if interactive {
				printInstallPreview(cmd.OutOrStdout(), opts)
				ok, err := promptConfirm(newPromptIO(cmd.InOrStdin(), cmd.OutOrStdout()),
					"Proceed with MCP add?", false)
				if err != nil {
					log.Fatalf("failed to read confirmation: %s", err)
				}
				if !ok {
					log.Infof("Aborted")
					return
				}
			}

			if usesClaude(opts.Client) {
				if err := runClaudeInstall(cmd, opts); err != nil {
					log.Fatalf("Claude install failed: %s", err)
				}
			}

			if usesCodex(opts.Client) {
				if err := runCodexInstall(cmd, opts, codexPlan); err != nil {
					log.Fatalf("Codex install failed: %s", err)
				}
			}

			printPostInstallGuide(cmd.OutOrStdout(), opts, codexPlan)
			printEvalSkillInstallResults(cmd.OutOrStdout(), installGraphJinEvalSkills(opts))
		},
	}

	c.Flags().StringVar(&client, "client", "", "Target client: claude, codex, or all")
	c.Flags().StringVar(&scope, "scope", "", "Install scope: project, global, or local")
	c.Flags().StringVar(&server, "server", "", "DeepORG server URL (default http://localhost:8080)")
	c.Flags().BoolVar(&global, "global", false, "Install globally (shortcut for --scope global)")
	c.Flags().BoolVar(&yes, "yes", false, "Skip interactive prompts and confirmation")

	return c
}

func resolveInstallOptions(in mcpInstallResolveInput) (mcpInstallOptions, error) {
	var opts mcpInstallOptions

	clientValue := in.Client
	if !in.ClientSet {
		if in.Interactive && in.PromptFn != nil {
			v, err := in.PromptFn(
				"client",
				"Select MCP target client",
				[]string{"codex", "claude", "all"},
				"codex",
			)
			if err != nil {
				return opts, err
			}
			clientValue = v
		} else {
			clientValue = "codex"
		}
	}

	scopeValue := in.Scope
	if in.Global {
		scopeValue = "global"
		in.ScopeSet = true
	}
	if !in.ScopeSet {
		if in.Interactive && in.PromptFn != nil {
			v, err := in.PromptFn(
				"scope",
				"Select install scope",
				[]string{"project", "global", "local"},
				"project",
			)
			if err != nil {
				return opts, err
			}
			scopeValue = v
		} else {
			scopeValue = "project"
		}
	}

	serverValue := in.Server
	if !in.ServerSet {
		serverValue = defaultMCPServerURL
	}
	if serverValue == "" {
		serverValue = defaultMCPServerURL
	}

	client, err := normalizeInstallClient(clientValue)
	if err != nil {
		return opts, err
	}

	scope, err := normalizeInstallScope(scopeValue)
	if err != nil {
		return opts, err
	}

	mcpURL, err := normalizeMCPAddURL(serverValue)
	if err != nil {
		return opts, fmt.Errorf("invalid server URL %q: %w", serverValue, err)
	}
	opts.Client = client
	opts.Scope = scope
	opts.Server = mcpURL

	return opts, nil
}

// splitMCPAddArgs reads `deeporg mcp add [client] [server-url]`. Either part
// may be left out, so a lone argument is told apart by whether it looks like
// an address.
func splitMCPAddArgs(args []string) (client, server string) {
	if len(args) > 0 {
		if looksLikeURLish(args[0]) {
			server = args[0]
		} else {
			client = args[0]
		}
	}
	if len(args) > 1 {
		server = args[1]
	}
	return client, server
}

func looksLikeURLish(v string) bool {
	v = strings.TrimSpace(v)
	return strings.Contains(v, "://") ||
		strings.HasPrefix(v, "localhost") ||
		strings.HasPrefix(v, "127.") ||
		strings.HasPrefix(v, "[::1]") ||
		strings.HasPrefix(v, "::1") ||
		strings.Contains(v, ".")
}

func normalizeMCPAddURL(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		input = defaultMCPServerURL
	}
	if !strings.Contains(input, "://") {
		input = "http://" + input
	}
	u, err := url.Parse(input)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("missing host")
	}
	u.RawQuery = ""
	u.Fragment = ""
	path := strings.TrimRight(u.EscapedPath(), "/")
	switch {
	case path == "":
		u.Path = routeMCPPath
	case path == "/api/v1":
		u.Path = routeMCPPath
	case path == routeMCPPath:
		u.Path = routeMCPPath
	default:
		u.Path = path
	}
	return u.String(), nil
}

const routeMCPPath = "/api/v1/mcp"

func probeMCPServer(ctx context.Context, mcpURL string) (signIn bool, err error) {
	reqBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"graphjin-cli","version":"0.0.0"}}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(reqBody))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := mcpProbeHTTPClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("could not reach %s: %w\nstart DeepORG and re-run `deeporg mcp add`, or pass the hosted server URL", mcpURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if strings.Contains(strings.ToLower(resp.Header.Get("WWW-Authenticate")), "resource_metadata=") {
			return true, nil
		}
		return false, errors.New("MCP endpoint requires authentication. Enable MCP OAuth on the server or configure the required authorization header in your MCP client.")
	}

	if resp.StatusCode == http.StatusNotFound {
		return false, fmt.Errorf("MCP endpoint not found at %s; DeepORG expects /api/v1/mcp", mcpURL)
	}
	if resp.StatusCode >= 400 {
		return false, fmt.Errorf("MCP endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return false, nil
}

func normalizeInstallClient(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "claude", "codex":
		return v, nil
	case "all", "both":
		return "all", nil
	default:
		return "", fmt.Errorf("invalid --client %q (valid: claude, codex, all)", v)
	}
}

func normalizeInstallScope(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "project", "global", "local":
		return v, nil
	case "user":
		return "global", nil
	default:
		return "", fmt.Errorf("invalid --scope %q (valid: project, global, local)", v)
	}
}

func validateInstallPrereqs(opts mcpInstallOptions) error {
	if usesClaude(opts.Client) {
		if _, err := lookPathFn("claude"); err != nil {
			return errors.New("Claude CLI not found in PATH. Install Claude Code CLI or use --client codex")
		}
	}

	return nil
}

func buildCodexInstallPlan(cmd *cobra.Command, opts mcpInstallOptions) (codexInstallPlan, error) {
	supportsScope, err := detectCodexScopeSupport(cmd)
	if err != nil {
		// For compatibility with older CLIs or unusual output, continue with no-scope fallback.
		log.Infof("Codex scope detection failed, using compatibility mode: %s", err)
		supportsScope = false
	}

	wd, err := os.Getwd()
	if err != nil {
		return codexInstallPlan{}, err
	}

	if supportsScope {
		return codexInstallPlan{
			UseCLI:         true,
			ScopeSupported: supportsScope,
			AddArgs:        buildCodexAddArgs(opts, supportsScope),
		}, nil
	}

	targetPath, err := codexConfigTargetPath(opts.Scope, wd)
	if err != nil {
		return codexInstallPlan{}, err
	}

	return codexInstallPlan{
		UseCLI:         false,
		ScopeSupported: supportsScope,
		ConfigPath:     targetPath,
	}, nil
}

func detectCodexScopeSupport(cmd *cobra.Command) (bool, error) {
	out, err := runExternalCommandOutput(cmd, "codex", "mcp", "add", "--help")
	if err != nil && strings.TrimSpace(out) == "" {
		return false, err
	}
	return codexHelpHasScope(out), nil
}

func codexHelpHasScope(helpText string) bool {
	return strings.Contains(helpText, "--scope")
}

func buildCodexAddArgs(opts mcpInstallOptions, includeScope bool) []string {
	args := []string{"mcp", "add", graphjinMCPName}
	if includeScope {
		args = append(args, "--scope", codexScopeValue(opts.Scope))
	}

	return append(args, "--url", opts.Server)
}

func buildCodexRemoveArgs(opts mcpInstallOptions, includeScope bool) []string {
	return codexRemoveArgs(graphjinMCPName, opts, includeScope)
}

func codexRemoveArgs(name string, opts mcpInstallOptions, includeScope bool) []string {
	args := []string{"mcp", "remove", name}
	if includeScope {
		args = append(args, "--scope", codexScopeValue(opts.Scope))
	}
	return args
}

func codexScopeValue(scope string) string {
	switch scope {
	case "global":
		return "user"
	default:
		return scope
	}
}

func codexConfigTargetPath(scope, wd string) (string, error) {
	switch scope {
	case "project", "local":
		return filepath.Join(wd, ".codex", "config.toml"), nil
	case "global":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".codex", "config.toml"), nil
	default:
		return "", fmt.Errorf("unsupported fallback scope %q", scope)
	}
}

func runClaudeInstall(cmd *cobra.Command, opts mcpInstallOptions) error {
	claudeScope := normalizeClaudeScope(opts.Scope)
	removeClaudeMCPEntries(cmd, claudeScope)
	return runExternalCommand(cmd, "claude", "mcp", "add", "--transport", "http", "--scope", claudeScope, claudeMCPServerName, opts.Server)
}

// removeClaudeMCPEntries removes this server's entry from Claude Code, under
// today's name and the earlier one, so adding it again updates it. Either may
// be absent, and that is not an error.
func removeClaudeMCPEntries(cmd *cobra.Command, claudeScope string) {
	for _, name := range []string{legacyClaudeMCPName, claudeMCPServerName} {
		_ = runExternalCommand(cmd, "claude", "mcp", "remove", "--scope", claudeScope, name)
	}
}

func normalizeClaudeScope(scope string) string {
	switch scope {
	case "global":
		return "user"
	default:
		return scope
	}
}

func runCodexInstall(cmd *cobra.Command, opts mcpInstallOptions, plan codexInstallPlan) error {
	if plan.UseCLI {
		// Best effort: remove existing config entry so re-runs update instead of duplicate.
		_ = runExternalCommand(cmd, "codex", codexRemoveArgs(legacyCodexMCPName, opts, plan.ScopeSupported)...)
		_ = runExternalCommand(cmd, "codex", buildCodexRemoveArgs(opts, plan.ScopeSupported)...)
		return runExternalCommand(cmd, "codex", plan.AddArgs...)
	}

	return writeCodexConfig(plan.ConfigPath, graphjinMCPName, opts.Server)
}

func writeCodexConfig(path, serverName, serverURL string) error {
	var current []byte
	if b, err := os.ReadFile(path); err == nil {
		current = b
	} else if !os.IsNotExist(err) {
		return err
	}

	updated, err := upsertCodexConfig(current, serverName, serverURL)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, updated, 0o600)
}

func upsertCodexConfig(data []byte, serverName, serverURL string) ([]byte, error) {
	root := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := toml.Unmarshal(data, &root); err != nil {
			return nil, err
		}
	}

	mcpServers := toStringAnyMap(root["mcp_servers"])
	if mcpServers == nil {
		mcpServers = map[string]any{}
	}

	// The entry an earlier version wrote under the old name is replaced, not
	// left beside the new one.
	if serverName == graphjinMCPName {
		delete(mcpServers, legacyCodexMCPName)
	}
	mcpServers[serverName] = map[string]any{"url": serverURL}
	root["mcp_servers"] = mcpServers

	return toml.Marshal(root)
}

func toStringAnyMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func usesClaude(client string) bool {
	return client == "claude" || client == "all"
}

func usesCodex(client string) bool {
	return client == "codex" || client == "all"
}

func printInstallPreview(w io.Writer, opts mcpInstallOptions) {
	fmt.Fprintf(w, "Install target: %s\n", opts.Client)
	fmt.Fprintf(w, "Scope: %s\n", opts.Scope)
	fmt.Fprintf(w, "Server: %s\n\n", opts.Server)
}

func printPostInstallGuide(w io.Writer, opts mcpInstallOptions, codexPlan codexInstallPlan) {
	fmt.Fprintf(w, "DeepORG MCP connection added.\n")
	fmt.Fprintf(w, "Server: %s\n", opts.Server)

	if usesClaude(opts.Client) {
		if opts.SignIn {
			fmt.Fprintf(w, "\nClaude Code\n")
			fmt.Fprintf(w, "  1) Start Claude Code and type /mcp.\n")
			fmt.Fprintf(w, "  2) Choose %s, then Authenticate.\n", claudeMCPServerName)
			fmt.Fprintf(w, "  3) Your browser opens on the server. Sign in and choose Allow.\n")
		} else {
			fmt.Fprintf(w, "\nClaude Desktop / Claude Code\n")
			fmt.Fprintf(w, "  1) Restart Claude Desktop.\n")
			fmt.Fprintf(w, "  2) Verify with: claude mcp list\n")
		}
	}

	if usesCodex(opts.Client) {
		fmt.Fprintf(w, "\nOpenAI Codex\n")
		fmt.Fprintf(w, "  1) Start a new Codex session.\n")
		fmt.Fprintf(w, "  2) Verify with: codex mcp list\n")
		if !codexPlan.UseCLI {
			fmt.Fprintf(w, "  3) Config written to: %s\n", codexPlan.ConfigPath)
		}
	}

	fmt.Fprintln(w)
}

type evalSkillInstallResult struct {
	Client    string
	Path      string
	Installed bool
	Err       error
}

// installedSkills are the skills `deeporg mcp add` writes onto a machine.
//
// Names are stable on purpose: writeEvalSkill writes by path and never prunes,
// so renaming one would strand the old copy on every machine that has ever run
// this command, still teaching whatever it said at the time.
//
//go:embed tmpl/skills
var tmpl embed.FS

var installedSkills = []string{"graphjin-eval", "graphjin-env", "graphjin-core", "deeporg-deploy"}

func bundledSkillPath(skill string) string {
	return "tmpl/skills/" + skill + "/SKILL.md"
}

func installGraphJinEvalSkills(opts mcpInstallOptions) []evalSkillInstallResult {
	var results []evalSkillInstallResult
	for _, skill := range installedSkills {
		results = append(results, installOneSkill(opts, skill)...)
	}
	return results
}

func installOneSkill(opts mcpInstallOptions, skill string) []evalSkillInstallResult {
	embedded := bundledSkillPath(skill)
	data, err := tmpl.ReadFile(embedded)
	if err != nil {
		return []evalSkillInstallResult{{Client: opts.Client, Path: "embedded:" + embedded, Err: err}}
	}
	wd, wdErr := os.Getwd()
	home, homeErr := os.UserHomeDir()
	var results []evalSkillInstallResult
	install := func(client, base string, baseErr error) {
		path := "embedded:" + embedded
		if baseErr == nil {
			path = filepath.Join(base, "."+client, "skills", skill, "SKILL.md")
		}
		result := evalSkillInstallResult{Client: client, Path: path, Err: baseErr}
		if result.Err == nil {
			result.Err = writeEvalSkill(path, data)
			result.Installed = result.Err == nil
		}
		results = append(results, result)
	}
	base, baseErr := wd, wdErr
	if opts.Scope == "global" {
		base, baseErr = home, homeErr
	}
	if usesClaude(opts.Client) {
		install("claude", base, baseErr)
	}
	if usesCodex(opts.Client) {
		install("codex", base, baseErr)
	}
	return results
}

func writeEvalSkill(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	existing, err := os.ReadFile(path)
	if err == nil && bytes.Equal(existing, data) {
		return os.Chmod(path, 0o600)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func printEvalSkillInstallResults(w io.Writer, results []evalSkillInstallResult) {
	if len(results) == 0 {
		return
	}
	fmt.Fprintln(w, "DeepORG coding skills")
	for _, result := range results {
		if result.Installed {
			fmt.Fprintf(w, "  %s: installed %s\n", result.Client, result.Path)
		} else {
			fmt.Fprintf(w, "  %s: MCP install succeeded; skill install unavailable (%v)\n", result.Client, result.Err)
			fmt.Fprintf(w, "  bundled skill: %s\n", result.Path)
		}
	}
	fmt.Fprintln(w)
}

func runExternalCommand(cmd *cobra.Command, name string, args ...string) error {
	c := commandContextFn(cmd.Context(), name, args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func runExternalCommandOutput(cmd *cobra.Command, name string, args ...string) (string, error) {
	c := commandContextFn(cmd.Context(), name, args...)
	b, err := c.CombinedOutput()
	return string(b), err
}

type promptIO struct {
	in  *bufio.Reader
	out io.Writer
}

func newPromptIO(in io.Reader, out io.Writer) *promptIO {
	return &promptIO{
		in:  bufio.NewReader(in),
		out: out,
	}
}

func promptChoiceFn(pio *promptIO) func(kind, prompt string, options []string, defaultValue string) (string, error) {
	if pio == nil {
		return nil
	}

	return func(kind, prompt string, options []string, defaultValue string) (string, error) {
		return promptChoice(pio, prompt, options, defaultValue)
	}
}

func promptChoice(pio *promptIO, prompt string, options []string, defaultValue string) (string, error) {
	if len(options) == 0 {
		return "", errors.New("prompt options cannot be empty")
	}

	var defaultIndex int
	for i, option := range options {
		if option == defaultValue {
			defaultIndex = i
			break
		}
	}

	for {
		fmt.Fprintf(pio.out, "%s\n", prompt)
		for i, option := range options {
			marker := " "
			if i == defaultIndex {
				marker = "*"
			}
			fmt.Fprintf(pio.out, "  %d) [%s] %s\n", i+1, marker, option)
		}
		fmt.Fprintf(pio.out, "Select option (default %d): ", defaultIndex+1)

		line, err := pio.in.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return options[defaultIndex], nil
		}

		if index, err := strconv.Atoi(line); err == nil {
			if index > 0 && index <= len(options) {
				return options[index-1], nil
			}
		}

		for _, option := range options {
			if strings.EqualFold(line, option) {
				return option, nil
			}
		}

		fmt.Fprintln(pio.out, "Invalid selection, try again.")
	}
}

func promptConfirm(pio *promptIO, prompt string, defaultYes bool) (bool, error) {
	defaultLabel := "y/N"
	if defaultYes {
		defaultLabel = "Y/n"
	}

	fmt.Fprintf(pio.out, "%s [%s]: ", prompt, defaultLabel)
	line, err := pio.in.ReadString('\n')
	if err != nil {
		return false, err
	}
	line = strings.ToLower(strings.TrimSpace(line))
	if line == "" {
		return defaultYes, nil
	}
	return line == "y" || line == "yes", nil
}

func isInteractiveTTY() bool {
	si, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	so, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (si.Mode()&os.ModeCharDevice) != 0 && (so.Mode()&os.ModeCharDevice) != 0
}

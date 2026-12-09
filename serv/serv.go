package serv

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var version string

const (
	serverName = "GraphJin"
	defaultHP  = "0.0.0.0:8080"
)

// Initialize the watcher for the graphjin config file
func initConfigWatcher(s1 *HttpService) {
	s := s1.Load().(*graphjinService)
	if s.conf().Serv.Production {
		return
	}

	go func() {
		err := startConfigWatcher(s1)
		if err != nil {
			s.log.Fatalf("error in config file watcher: %s", err)
		}
	}()
}

// Initialize the hot deploy watcher
// func initHotDeployWatcher(s1 *HttpService) {
// 	s := s1.Load().(*graphjinService)
// 	go func() {
// 		err := startHotDeployWatcher(s1)
// 		if err != nil {
// 			s.log.Fatalf("error in hot deploy watcher: %s", err)
// 		}
// 	}()
// }

// Start the HTTP server
func startHTTP(s1 *HttpService) {
	s := s1.Load().(*graphjinService)

	r := http.NewServeMux()
	routes, err := routesHandler(s1, r, s.namespace)
	if err != nil {
		s.log.Fatalf("error setting up routes: %s", err)
	}

	srv := &http.Server{
		Addr:              s.conf().hostPort,
		Handler:           routes,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Publish srv under srvMu so a concurrent Shutdown (signal handler or an
	// external caller, e.g. demo mode) observes it safely.
	s.srvMu.Lock()
	s.srv = srv
	s.srvMu.Unlock()

	// Standalone graceful shutdown: catch SIGINT/SIGTERM and stop the server
	// so Serve (below) returns. Callers that manage their own lifecycle
	// (e.g. demo mode) drive this via HttpService.Shutdown instead; running
	// both paths together is safe since Shutdown is idempotent.
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		s.log.Info("shutdown signal received")

		// Bounded shutdown: don't wait forever on lingering connections
		// (e.g. MCP SSE streams or idle keep-alives).
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s1.Shutdown(shutdownCtx) //nolint:errcheck
	}()

	ver := version
	// dep := s.conf.name

	if ver == "" {
		ver = "not-set"
	}

	fields := []zapcore.Field{
		zap.String("version", ver),
		zap.String("host-port", s.conf().hostPort),
		zap.String("app-name", s.conf().AppName),
		zap.String("env", os.Getenv("GO_ENV")),
		// zap.Bool("hot-deploy", s.conf.HotDeploy),
		zap.Bool("production", s.conf().Core.Production),
		zap.String("mcp-mode", mcpMode(s)),
	}

	if s.namespace != nil {
		fields = append(fields, zap.String("namespace", *s.namespace))
	}

	// if s.conf.HotDeploy {
	// 	fields = append(fields, zap.String("deployment-name", dep))
	// }

	s.zlog.Info("DeepORG started", fields...)
	printDevModeInfo(s)
	printMCPInfo(s)
	logSetupLink(s)

	l, err := net.Listen("tcp", s.conf().hostPort)
	if err != nil {
		s.log.Fatalf("failed to init port: %s", err)
	}

	// signal we are open for business.
	s.state = servListening

	if err := srv.Serve(l); err != http.ErrServerClosed {
		s.log.Fatalf("failed to start: %s", err)
	}

	// Serve returned because Shutdown (signal handler above or an external
	// HttpService.Shutdown) was requested. Release the service resources.
	s.closeServResources()
	s.log.Info("shutdown complete")
}

// Set the server header
func setServerHeader(h http.Handler) http.Handler {
	fn := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", serverName)
		h.ServeHTTP(w, r)
	}
	return http.HandlerFunc(fn)
}

// printDevModeInfo prints useful development information on startup
func printDevModeInfo(s *graphjinService) {
	// An install set up from the setup page is told one thing when it starts:
	// where to go in a browser. The CLI prints that.
	if s.conf().Serv.Production || s.conf().storePath != "" {
		return
	}

	// Convert 0.0.0.0 to localhost for display
	hostPort := s.conf().hostPort
	displayHost := hostPort
	if strings.HasPrefix(hostPort, "0.0.0.0:") {
		displayHost = "localhost" + hostPort[7:]
	}

	fmt.Println()
	if effectiveMode(s.conf()) == modeAgentic {
		fmt.Println("Server URLs")
		fmt.Println("───────────")
	} else {
		fmt.Println("Development Server URLs")
		fmt.Println("───────────────────────")
	}

	if s.conf().WebUI && !s.conf().MCP.Only {
		fmt.Printf("  Web UI:      http://%s/\n", displayHost)
	}
	if !s.conf().MCP.Only {
		fmt.Printf("  GraphQL:     http://%s/api/v1/graphql\n", displayHost)
		fmt.Printf("  REST API:    http://%s/api/v1/rest/<name>\n", displayHost)
	}
	if s.conf().legacyDiscoveryEnabled() {
		fmt.Printf("  Workflows:   http://%s/api/v1/workflows/<name>\n", displayHost)
	}
	if !s.conf().mcpDisabled() {
		fmt.Printf("  MCP:         http://%s/api/v1/mcp\n", displayHost)
	}

	if !s.conf().mcpDisabled() {
		fmt.Println()
		fmt.Println("Connect an MCP client")
		fmt.Println("─────────────────────")
		printMCPConnectHint(displayHost)
	}
	fmt.Println()
}

// logSetupLink tells whoever started the server how to create the first admin.
// It is logged as a warning so it shows at the generated config's log level,
// and in JSON logs on a server where nobody is watching a terminal.
func logSetupLink(s *graphjinService) {
	// A start-config install is told the link by the CLI, once.
	if s.conf().storePath != "" {
		return
	}
	if link := setupLink(s); link != "" {
		s.log.Warnf("No admin account exists yet. Finish setup at %s", link)
	}
}

// setupLink is the address that creates the first admin, or "" when there is
// nothing to set up.
func setupLink(s *graphjinService) string {
	if s == nil || s.accounts == nil || !s.setupNeedsAdmin(context.Background()) {
		return ""
	}
	token := s.accounts.pendingSetupToken()
	if token == "" {
		return ""
	}
	displayHost := s.conf().hostPort
	if strings.HasPrefix(displayHost, "0.0.0.0:") {
		displayHost = "localhost" + displayHost[7:]
	}
	return fmt.Sprintf("http://%s/setup?token=%s", displayHost, token)
}

// mcpMode returns a short string describing the MCP server mode
func mcpMode(s *graphjinService) string {
	if s.conf().mcpDisabled() {
		return "disabled"
	}
	if s.conf().MCP.Only {
		return "mcp-only"
	}
	return "enabled"
}

// printMCPInfo prints which MCP tools are registered on startup (debug log level only)
func printMCPInfo(s *graphjinService) {
	if s.conf().mcpDisabled() || s.conf().LogLevel != "debug" {
		return
	}

	mode := "production"
	if !s.conf().Serv.Production {
		mode = "development"
	}

	tools := mcpToolList(s.conf())

	var coreParts, devParts []string
	for _, t := range tools {
		if isConditionalTool(t) {
			devParts = append(devParts, t)
		} else {
			coreParts = append(coreParts, t)
		}
	}

	fmt.Println("MCP Tools")
	fmt.Println("─────────")
	fmt.Printf("  Mode:  %s\n", mode)
	fmt.Printf("  Tools: %d registered\n", len(tools))
	fmt.Printf("  Core:      %s\n", strings.Join(coreParts, ", "))
	if len(devParts) > 0 {
		fmt.Printf("  Dev/Admin: %s\n", strings.Join(devParts, ", "))
	}
	fmt.Println()
}

// isConditionalTool returns true for tools that are conditionally registered
func isConditionalTool(name string) bool {
	switch name {
	case "get_current_config", "update_current_config", "reload_schema",
		"preview_schema_changes", "apply_schema_changes",
		"explain_query", "audit_role_permissions", "discover_databases":
		return true
	}
	return false
}

// printMCPConnectHint prints the commands that register this server with an
// MCP client. They are the supported path; the stdio proxy has no --server flag.
func printMCPConnectHint(displayHost string) {
	serverURL := fmt.Sprintf("http://%s", displayHost)
	fmt.Printf("  deeporg mcp add claude %s\n", serverURL)
	fmt.Printf("  deeporg mcp add codex %s\n", serverURL)
}

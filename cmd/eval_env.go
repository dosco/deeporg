package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
	"github.com/dosco/graphjin/serv/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/spf13/cobra"
)

// evalDataAgentServerCmd exposes an evaluation world on loopback for the
// shell data-accuracy harness. Production serving has its own entry point.
func evalDataAgentServerCmd() *cobra.Command {
	var path string
	var port int
	cmd := &cobra.Command{
		Use:    "serve-data-agent",
		Short:  "Serve the data agent in a local evaluation world",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if port < 1 || port > 65535 {
				return errors.New("port must be between 1 and 65535")
			}
			applyDemoAgentEnvDefaults(os.Stderr)
			handler := &evalSwappableHandler{}
			instance, err := (evalEnvironment{Local: handler, StatusOut: os.Stderr}).Start(cmd.Context(), gjeval.EnvSpec{
				Target: gjeval.TargetDemo, ConfigPath: path, Writable: true,
			})
			if err != nil {
				return err
			}
			defer instance.Close() //nolint:errcheck
			server := &http.Server{
				Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: handler, ReadHeaderTimeout: 15 * time.Second,
			}
			return serveEnvironment(cmd.Context(), server, nil)
		},
	}
	cmd.Flags().StringVar(&path, "path", "examples/saas-ops", "path to the demo")
	cmd.Flags().IntVar(&port, "port", 8083, "loopback port")
	return cmd
}

type evalEnvironment struct {
	// A directory-backed evaluation must enroll its identities before catalog discovery.
	prepareAccount func(base, secret string) error
	// Lead exercises the normal service entry instead of the data-only endpoint.
	Lead          bool
	Local         *evalSwappableHandler
	ClientFactory gjagent.ClientFactory
	HTTPClient    *http.Client
	StatusOut     *os.File
	// BootTimer records where the time went bringing this world up. Optional;
	// a nil timer is inert.
	BootTimer *bootTimer
	// MCPRecorder collects the tool calls made against this instance, so an
	// agent the harness does not host can still be graded on what it did rather
	// than only on what it said.
	MCPRecorder func(serv.MCPToolEvent)
}

func (e evalEnvironment) Start(ctx context.Context, spec gjeval.EnvSpec) (gjeval.Instance, error) {
	switch spec.Target {
	case gjeval.TargetRemote:
		return e.startRemote(ctx)
	case gjeval.TargetDemo, gjeval.TargetLocal:
		return e.startEmbedded(ctx, spec)
	default:
		return nil, fmt.Errorf("unsupported eval target %q", spec.Target)
	}
}

func (e evalEnvironment) startRemote(ctx context.Context) (gjeval.Instance, error) {
	clientConfig, err := LoadClientConfig()
	if err != nil {
		return nil, err
	}
	if clientConfig == nil || strings.TrimSpace(clientConfig.Server) == "" {
		return nil, fmt.Errorf("remote target is not configured; run `deeporg cli setup`")
	}
	token := strings.TrimSpace(os.Getenv("GRAPHJIN_EVAL_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(clientConfig.Token)
	}
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	client := e.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	source := gjeval.HTTPCatalogSource{Client: client, BaseURL: clientConfig.Server, Headers: headers}
	snapshot, err := source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &gjeval.StaticInstance{
		URL:            clientConfig.Server,
		RequestHeaders: headers,
		Dataset:        gjeval.DatasetFingerprint{CatalogHash: snapshot.Fingerprint},
		TargetLabel:    "remote",
	}, nil
}

func (e evalEnvironment) startEmbedded(ctx context.Context, spec gjeval.EnvSpec) (gjeval.Instance, error) {
	configPath, err := filepath.Abs(spec.ConfigPath)
	if err != nil {
		return nil, err
	}
	frozenNow, frozenOK, err := spec.FrozenTime()
	if err != nil {
		return nil, err
	}
	dataAnchor, err := spec.EffectiveDataAnchor()
	if err != nil {
		return nil, err
	}
	loaded, err := demoConfig(configPath)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(os.Getenv("GRAPHJIN_EVAL_TOKEN"))
	if token == "" {
		loaded.Auth.JWT.Secret = newInstallSecret()
		token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "graphjin-eval", "role": "user", "roles": []string{"user"}, "exp": time.Now().Add(24 * time.Hour).Unix()}).SignedString([]byte(loaded.Auth.JWT.Secret))
		if err != nil {
			return nil, err
		}
	}
	cloned := *loaded
	configureEvalInstance(&cloned, spec)
	apiServer := startSaaSOpsEvalAPIMock(&cloned)
	e.BootTimer.mark("config")

	var runtime *DemoRuntime
	restoreDemoGlobals := func() {}
	if spec.Target == gjeval.TargetDemo {
		demoStatePath := filepath.Join(configPath, "demo")
		localStatePath := filepath.Join(configPath, ".graphjin")
		if _, demoErr := os.Stat(demoStatePath); os.IsNotExist(demoErr) {
			if _, localErr := os.Stat(localStatePath); localErr == nil {
				closeEvalAPIServer(apiServer)
				return nil, fmt.Errorf("refusing to provision a fresh demo over existing %s; start or reset the demo explicitly first", localStatePath)
			}
		}
		// StartDemo is existing CLI provisioning code and uses these command
		// globals. Serving does not touch them, so several instances can serve
		// at once, but only one may be provisioned at a time.
		demoBootMu.Lock()
		defer demoBootMu.Unlock()
		previousPath, previousConf, previousDB := cpath, conf, db
		previousAnchor := demoPinnedDataAnchor
		restoreDemoGlobals = func() {
			cpath, conf, db = previousPath, previousConf, previousDB
			demoPinnedDataAnchor = previousAnchor
		}
		cpath = configPath
		conf = &cloned
		demoPinnedDataAnchor = dataAnchor
		runtime, err = StartDemo(ctx, nil, e.StatusOut)
		if err != nil {
			closeEvalAPIServer(apiServer)
			restoreDemoGlobals()
			return nil, err
		}
		e.BootTimer.mark("provision")
	}
	var diskSnapshot *evalSQLiteSnapshot
	if spec.Resettable && spec.Target != gjeval.TargetDemo {
		if runtime != nil {
			cleanupAll(ctx, runtime.Cleanups)
		}
		restoreDemoGlobals()
		closeEvalAPIServer(apiServer)
		return nil, errors.New("resettable evaluation currently requires the SQLite demo target")
	}
	handler := e.Local
	if handler == nil {
		handler = &evalSwappableHandler{}
	}
	var service *serv.HttpService
	startService := func() error {
		fresh, readErr := demoConfig(configPath)
		if readErr != nil {
			return readErr
		}
		fresh.Auth.JWT.Secret = loaded.Auth.JWT.Secret
		configureEvalInstance(fresh, spec)
		applySaaSOpsEvalAPIBaseURL(fresh, apiServer)
		// Each embedded service owns its config for its entire lifetime, so one
		// service can never observe another's being rebuilt.
		//
		// This used to also be load-bearing against a shutdown race: Close
		// returned while workers were still running, and they would read a config
		// the next boot was writing. That is fixed where it belonged — Close now
		// waits for them — and the copy stays because a service owning its own
		// configuration is right regardless.
		serviceConfig := *fresh
		// The isolated evaluation uses a signed session and suppresses
		// named-query learning so an episode cannot mutate benchmark identity.
		options := []serv.Option{demoAssets(fresh), serv.OptionSetLogOutput(os.Stderr)}
		if e.ClientFactory != nil {
			options = append(options, serv.OptionSetAgentClientFactory(e.ClientFactory))
		}
		if e.MCPRecorder != nil {
			options = append(options, serv.OptionSetMCPToolRecorder(e.MCPRecorder))
		}
		if frozenOK {
			// The agent is told what "today" is. Freezing the data without
			// freezing this leaves relative questions drifting against fixed rows.
			options = append(options, serv.OptionSetAgentNow(func() time.Time { return frozenNow }))
		}
		if runtime != nil {
			if e.prepareAccount == nil {
				options = append(options, demoSignInOption(runtime, configPath))
			}
			if len(runtime.Databases) != 0 {
				options = append(options, serv.OptionSetDatabases(runtime.Databases), serv.OptionSetRuntimeSchemaDDLDir(demoRuntimeSchemaDDLDir()))
			}
		}
		created, createErr := serv.NewGraphJinService(&serviceConfig, options...)
		if createErr != nil {
			return createErr
		}
		mux := http.NewServeMux()
		attach := created.AttachForDataAgentEvaluation
		if e.Lead {
			attach = created.Attach
		}
		if attachErr := attach(mux); attachErr != nil {
			_ = created.Close()
			return attachErr
		}
		service = created
		handler.Set(mux)
		return nil
	}
	if err := startService(); err != nil {
		if diskSnapshot != nil {
			_ = diskSnapshot.Close()
		}
		if runtime != nil {
			cleanupAll(ctx, runtime.Cleanups)
		}
		restoreDemoGlobals()
		closeEvalAPIServer(apiServer)
		return nil, err
	}
	e.BootTimer.mark("service")
	if spec.Resettable {
		// The managed control-plane database is created by service startup, not
		// demo provisioning. Close once before copying so the baseline contains
		// both application state and a checkpointed artifact/watch/task store.
		if err := service.Close(); err != nil {
			if runtime != nil {
				cleanupAll(ctx, runtime.Cleanups)
			}
			restoreDemoGlobals()
			closeEvalAPIServer(apiServer)
			return nil, err
		}
		if runtime != nil {
			cleanupAll(ctx, runtime.Cleanups)
		}
		diskSnapshot, err = newEvalSQLiteSnapshot(configPath)
		if err != nil {
			if runtime != nil {
				cleanupAll(ctx, runtime.Cleanups)
			}
			restoreDemoGlobals()
			closeEvalAPIServer(apiServer)
			return nil, err
		}
		e.BootTimer.mark("snapshot")
		cpath = configPath
		conf = &cloned
		runtime, err = StartDemo(ctx, nil, e.StatusOut)
		if err != nil {
			_ = diskSnapshot.Close()
			restoreDemoGlobals()
			closeEvalAPIServer(apiServer)
			return nil, err
		}
		e.BootTimer.mark("reprovision")
		if err := startService(); err != nil {
			_ = diskSnapshot.Close()
			if runtime != nil {
				cleanupAll(ctx, runtime.Cleanups)
			}
			restoreDemoGlobals()
			closeEvalAPIServer(apiServer)
			return nil, err
		}
		e.BootTimer.mark("restart")
	}
	server := httptest.NewServer(handler)
	headers := map[string]string{"Authorization": "Bearer " + token}
	client := e.HTTPClient
	if client == nil {
		client = server.Client()
	}
	source := gjeval.HTTPCatalogSource{Client: client, BaseURL: server.URL, Headers: headers}
	var snapshot gjeval.CatalogSnapshot
	if e.prepareAccount != nil {
		err = e.prepareAccount(server.URL, loaded.Auth.JWT.Secret)
	}
	if err == nil {
		snapshot, err = source.Snapshot(ctx)
	}
	if err != nil {
		server.Close()
		_ = service.Close()
		if runtime != nil {
			cleanupAll(ctx, runtime.Cleanups)
		}
		restoreDemoGlobals()
		closeEvalAPIServer(apiServer)
		return nil, err
	}
	e.BootTimer.mark("catalog")
	dataset := gjeval.DatasetFingerprint{CatalogHash: snapshot.Fingerprint}
	if spec.Target == gjeval.TargetDemo {
		dataset.DataAnchor, dataset.SeedManifestHash = evalDemoManifestFingerprint(configPath)
	}
	closed := false
	var lifecycle sync.Mutex
	closeFn := func() error {
		lifecycle.Lock()
		defer lifecycle.Unlock()
		if closed {
			return nil
		}
		closed = true
		server.Close()
		serviceErr := service.Close()
		if runtime != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cleanupAll(shutdownCtx, runtime.Cleanups)
			cancel()
		}
		if diskSnapshot != nil {
			_ = diskSnapshot.Close()
		}
		closeEvalAPIServer(apiServer)
		restoreDemoGlobals()
		return serviceErr
	}
	base := &gjeval.StaticInstance{
		URL:            server.URL,
		RequestHeaders: headers,
		Dataset:        dataset,
		TargetLabel:    string(spec.Target),
		CloseFunc:      closeFn,
	}
	if diskSnapshot == nil {
		return base, nil
	}
	resetFn := func(resetCtx context.Context) error {
		lifecycle.Lock()
		defer lifecycle.Unlock()
		if closed {
			return errors.New("evaluation instance is closed")
		}
		handler.Set(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "evaluation reset in progress", http.StatusServiceUnavailable)
		}))
		if service != nil {
			_ = service.Close()
		}
		if runtime != nil {
			cleanupAll(resetCtx, runtime.Cleanups)
		}
		if err := diskSnapshot.Restore(); err != nil {
			return err
		}
		// A reset re-provisions, so it contends for the same command globals a
		// boot does.
		demoBootMu.Lock()
		defer demoBootMu.Unlock()
		cpath = configPath
		conf = &cloned
		// A reset re-provisions the demo, which is where the date shift happens.
		// Without the anchor still pinned here, a reset that lands after a UTC
		// midnight would hand the next episode a world dated a day later than
		// every episode before it.
		demoPinnedDataAnchor = dataAnchor
		var restartErr error
		runtime, restartErr = StartDemo(resetCtx, nil, e.StatusOut)
		if restartErr != nil {
			return restartErr
		}
		return startService()
	}
	return &gjeval.ResettableStaticInstance{StaticInstance: base, ResetFunc: resetFn}, nil
}

func configureEvalInstance(config *serv.Config, spec gjeval.EnvSpec) {
	config.Agent.ReadOnly = !spec.Writable
	// Episodes grade the agent's writes as it makes them; nobody is there to
	// approve them.
	config.Agent.WriteApproval = "off"
	// An eval run spends many tokens on one identity by design; a daily cap
	// would stop it partway and change what the board measures.
	budgetsOff := false
	config.Agent.Budgets.Enabled = &budgetsOff
	config.Agent.ReturnTrace = true
	// A sampling run pins how the model draws; a benchmark leaves it alone.
	if spec.Temperature != nil {
		config.Agent.Temperature = spec.Temperature
	}
	if spec.TopP != nil {
		config.Agent.TopP = spec.TopP
	}
	if spec.AgentTimeoutSeconds > 0 {
		config.Agent.TimeoutSeconds = spec.AgentTimeoutSeconds
	}
	if spec.Reactive {
		config.Core.Watches.Runner = "all"
		// Eval owns this isolated instance, so a one-second revision poll and a
		// short subscription poll make delivery tests deterministic without
		// weakening production defaults.
		config.Core.Artifacts.PollSeconds = 1
		config.SubsPollDuration = 100 * time.Millisecond
	} else {
		config.Core.Watches.Runner = "off"
	}
	config.Core.Watches.EnrichmentWorkers = 0

	// No path fixups here: relative source paths (file roots, openapi specs
	// dirs) resolve against config_path in the engine itself now.
}

// startSaaSOpsEvalAPIMock serves the demo's account-health fixture for an
// evaluation instance. The records and the handler are the plain demo's
// (demo_account_health.go); only the listener is the harness's own, because an
// evaluation also runs against targets that never go through demo boot.
func startSaaSOpsEvalAPIMock(config *serv.Config) *httptest.Server {
	if config == nil {
		return nil
	}
	hasAccountHealth := false
	for _, source := range config.Core.Sources {
		if source.Name == demoAccountHealthSource {
			hasAccountHealth = true
			break
		}
	}
	if !hasAccountHealth {
		return nil
	}
	server := httptest.NewServer(demoAccountHealthHandler())
	applySaaSOpsEvalAPIBaseURL(config, server)
	return server
}

func applySaaSOpsEvalAPIBaseURL(config *serv.Config, server *httptest.Server) {
	if config == nil || server == nil {
		return
	}
	setDemoAccountHealthBaseURL(config, server.URL, false)
}

func closeEvalAPIServer(server *httptest.Server) {
	if server != nil {
		server.Close()
	}
}

type evalSwappableHandler struct {
	mu      sync.RWMutex
	handler http.Handler
}

// Do runs the same authenticated service synchronously. The handler inherits
// the episode context, and cancellation cannot return a world while its handler runs.
func (h *evalSwappableHandler) Do(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.Body != nil {
		defer r.Body.Close()
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func (h *evalSwappableHandler) Set(handler http.Handler) {
	h.mu.Lock()
	h.handler = handler
	h.mu.Unlock()
}

func (h *evalSwappableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	handler := h.handler
	h.mu.RUnlock()
	if handler == nil {
		http.Error(w, "evaluation service unavailable", http.StatusServiceUnavailable)
		return
	}
	handler.ServeHTTP(w, r)
}

type evalSQLiteSnapshot struct {
	dir   string
	files map[string]string
}

func newEvalSQLiteSnapshot(configPath string) (*evalSQLiteSnapshot, error) {
	dir, err := os.MkdirTemp("", "graphjin-eval-snapshot-")
	if err != nil {
		return nil, err
	}
	snapshot := &evalSQLiteSnapshot{dir: dir, files: map[string]string{}}
	candidates := []string{filepath.Join(configPath, ".graphjin", "artifacts.sqlite3")}
	_ = filepath.WalkDir(filepath.Join(configPath, "demo", "databases"), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr == nil && !entry.IsDir() {
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
				candidates = append(candidates, path)
			}
		}
		return nil
	})
	for index, source := range candidates {
		if _, statErr := os.Stat(source); statErr != nil {
			continue
		}
		target := filepath.Join(dir, fmt.Sprintf("%03d%s", index, filepath.Ext(source)))
		if err := copyEvalFile(source, target); err != nil {
			_ = snapshot.Close()
			return nil, err
		}
		snapshot.files[source] = target
	}
	if len(snapshot.files) == 0 {
		_ = snapshot.Close()
		return nil, errors.New("resettable SQLite evaluation found no database files to snapshot")
	}
	return snapshot, nil
}

func (s *evalSQLiteSnapshot) Restore() error {
	for target, source := range s.files {
		for _, sidecar := range []string{"-wal", "-shm", "-journal"} {
			if err := os.Remove(target + sidecar); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := copyEvalFile(source, target); err != nil {
			return err
		}
	}
	return nil
}

func (s *evalSQLiteSnapshot) Close() error {
	if s == nil || s.dir == "" {
		return nil
	}
	return os.RemoveAll(s.dir)
}

func copyEvalFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func evalDemoManifestFingerprint(configPath string) (anchor, fingerprint string) {
	data, err := os.ReadFile(filepath.Join(configPath, "demo", "manifest.json"))
	if err != nil {
		return "", ""
	}
	var manifest map[string]any
	if json.Unmarshal(data, &manifest) != nil {
		return "", ""
	}
	anchor, _ = manifest["data_anchor"].(string)
	delete(manifest, "data_anchor")
	delete(manifest, "created_at")
	delete(manifest, "updated_at")
	canonical, _ := json.Marshal(manifest)
	sum := sha256.Sum256(canonical)
	return anchor, hex.EncodeToString(sum[:16])
}

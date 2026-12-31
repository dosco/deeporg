package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dosco/graphjin/serv/v4"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// Installation settings are supplied by the process. All mutable settings live in the store.
const (
	startConfigDirEnv = "DEEPORG_HOME"
	startConfigEnv    = "DEEPORG_CONFIG"

	startStoreEnv     = "DEEPORG_STORE"
	startSecretKeyEnv = "DEEPORG_SECRET_KEY"
	startListenEnv    = "DEEPORG_LISTEN"
	startLogLevelEnv  = "DEEPORG_LOG_LEVEL"

	// A laptop install listens on this machine only. A server sets listen.
	startDefaultListen = "127.0.0.1:8080"
	// Inside a container, this machine only means the container only: nothing
	// outside it could reach the server. The server image listens on every
	// address, and what is published from the container decides who gets in.
	startImageListen = "0.0.0.0:8080"
)

// firstRunListen is the address a new install is given when nobody chose one.
func firstRunListen() string {
	if serverImage {
		return startImageListen
	}
	return startDefaultListen
}

type startConfig struct {
	Store, SecretKey, Listen, LogLevel string
	// listenChosen is true when the address was set for this run through
	// the environment. Then it is used as given, or not at all.
	listenChosen bool
	// portTaken is the port that was wanted when the server had to move to
	// another one because it was in use.
	portTaken string
}

// startConfigHome is the default location for the SQLite store.
func startConfigHome() (string, error) {
	if dir := strings.TrimSpace(os.Getenv(startConfigDirEnv)); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".deeporg"), nil
}

func loadStartConfig() (*startConfig, error) {
	if strings.TrimSpace(os.Getenv(startConfigEnv)) != "" {
		return nil, errors.New("DeepORG 4 does not load DEEPORG_CONFIG. Set DEEPORG_STORE and DEEPORG_SECRET_KEY")
	}
	if mode := strings.ToLower(strings.TrimSpace(os.Getenv("GO_ENV"))); mode != "" && mode != "agentic" {
		return nil, errors.New("DeepORG 4 only supports agentic operation. Remove GO_ENV and use DEEPORG_STORE")
	}
	sc := &startConfig{Store: strings.TrimSpace(os.Getenv(startStoreEnv)), SecretKey: strings.TrimSpace(os.Getenv(startSecretKeyEnv)), Listen: strings.TrimSpace(os.Getenv(startListenEnv)), LogLevel: strings.TrimSpace(os.Getenv(startLogLevelEnv))}
	if len(sc.SecretKey) < 32 {
		return nil, errors.New("Set DEEPORG_SECRET_KEY to a persistent secret of at least 32 characters. Generate it once with openssl rand -hex 32 and keep it in your secret manager")
	}
	sc.listenChosen = sc.Listen != ""
	if !sc.listenChosen {
		sc.Listen = firstRunListen()
	}
	if sc.Store == "" {
		home, err := startConfigHome()
		if err != nil {
			return nil, err
		}
		sc.Store = filepath.Join(home, "store.db")
	}
	if !serv.StoreIsRemote(sc.Store) {
		dir, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		sc.Store, err = startStorePath(sc.Store, dir)
		if err != nil {
			return nil, err
		}
		if sc.Store == dir {
			return nil, errors.New("DEEPORG_STORE must name a SQLite file or a PostgreSQL, MySQL or MariaDB URL")
		}
	}
	return sc, nil
}

// storeWritable makes sure the store's folder can be written before the
// server opens the store. A store that cannot be written fails there with a
// database error that says nothing about folders.
func (sc *startConfig) storeWritable() error {
	if serv.StoreIsRemote(sc.Store) {
		// Nothing of the store is on this machine. A database that cannot
		// be reached or written is reported when it is opened.
		return nil
	}
	dir := filepath.Dir(sc.Store)
	if err := checkWritable(dir); err != nil {
		return homeNotWritableError(dir, err)
	}
	return nil
}

// checkWritable makes sure files can be created in dir, creating it first
// when it is not there.
func checkWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	probe, err := os.CreateTemp(dir, ".deeporg-write-*")
	if err != nil {
		return err
	}
	probe.Close() //nolint:errcheck
	return os.Remove(probe.Name())
}

// homeNotWritableError says which folder could not be written and what to do
// about it. Any other failure is returned as it is.
//
// In the server image this is the first thing most people hit: the image runs
// as an ordinary user, and a volume mounted anywhere but that user's home
// belongs to root.
func homeNotWritableError(dir string, err error) error {
	if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EROFS) {
		return err
	}
	reason := "permission denied"
	if errors.Is(err, syscall.EROFS) {
		reason = "it is read-only"
	}
	who := "the user it runs as"
	if uid := os.Getuid(); uid >= 0 {
		who = fmt.Sprintf("user %d", uid)
	}
	lines := []string{
		fmt.Sprintf("DeepORG cannot write to %s: %s.", dir, reason),
		"It keeps its SQLite database in that folder.",
	}
	home, homeErr := os.UserHomeDir()
	if !serverImage || homeErr != nil || home == "" {
		lines = append(lines, fmt.Sprintf("Make the folder writable for %s, or set %s to a folder that is, and start again.", who, startConfigDirEnv))
		return errors.New(strings.Join(lines, "\n"))
	}
	lines = append(lines,
		fmt.Sprintf("In this image DeepORG runs as %s, and a volume mounted anywhere else belongs to root.", who),
		fmt.Sprintf("Mount the volume at %s itself, which that user owns, and leave %s unset.", home, startConfigDirEnv),
		fmt.Sprintf("If the folder comes from the host or from Kubernetes, make it writable for %s first.", who),
	)
	return errors.New(strings.Join(lines, "\n"))
}

// startPortTries is how many ports after the wanted one are tried.
const startPortTries = 20

// findListen makes sure the server has a port to listen on before anything
// else is started.
//
// On a laptop a taken port is nobody's mistake: something else happens to be
// on 8080. The server moves to the next free port and says so. Where the
// address was chosen on purpose, through the environment or for a server
// that listens beyond this machine, moving would break whatever points at it,
// so the error says what to change.
func (sc *startConfig) findListen() error {
	host, port, err := net.SplitHostPort(sc.Listen)
	if err != nil {
		return fmt.Errorf("the listen address %q in %s is not a host and port, such as 127.0.0.1:8080", sc.Listen, startListenEnv)
	}
	if listenFree(sc.Listen) {
		return nil
	}
	taken := fmt.Errorf("Port %s is already in use.\nStop whatever is using it, or set another address with %s and start again.", port, startListenEnv)
	number, err := net.LookupPort("tcp", port)
	if err != nil || sc.listenChosen || !loopbackHost(host) {
		return taken
	}
	for next := number + 1; next <= number+startPortTries && next < 65536; next++ {
		candidate := net.JoinHostPort(host, fmt.Sprint(next))
		if listenFree(candidate) {
			sc.portTaken, sc.Listen = port, candidate
			// A setup step restarts the server in place. Keep it on the
			// port the browser is already talking to.
			os.Setenv(startListenEnv, candidate) //nolint:errcheck
			return nil
		}
	}
	return taken
}

func listenFree(address string) bool {
	l, err := net.Listen("tcp", address)
	if err != nil {
		return false
	}
	l.Close() //nolint:errcheck
	return true
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// database as the store.
// localDir is the folder on this machine for what sits beside a file store,
// such as the cache of what was found in the connected databases. With the
// store in a database there is no such folder, so the system's temporary
// folder is used and whatever is kept there is rebuilt when it is missing.
func (sc *startConfig) localDir() string {
	if serv.StoreIsRemote(sc.Store) {
		return filepath.Join(os.TempDir(), "deeporg")
	}
	return filepath.Dir(sc.Store)
}

// startStorePath resolves the store setting. It is a local SQLite file, or
// the address of a remote database, which is returned as it was given.
func startStorePath(store, dir string) (string, error) {
	store = strings.TrimSpace(store)
	lower := strings.ToLower(store)
	if serv.StoreIsRemote(store) {
		return store, nil
	}
	if strings.Contains(lower, "://") && !strings.HasPrefix(lower, "sqlite://") {
		return "", errors.New("unsupported installation store scheme")
	}
	for _, prefix := range []string{"sqlite://", "sqlite:"} {
		if strings.HasPrefix(lower, prefix) {
			store = store[len(prefix):]
			break
		}
	}
	if strings.HasPrefix(store, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		store = filepath.Join(home, store[2:])
	}
	if !filepath.IsAbs(store) {
		store = filepath.Join(dir, store)
	}
	return filepath.Clean(store), nil
}

// startLogLevel is the least important kind of log line a start-config
// install prints: warnings and errors unless the start config asks for more.
func startLogLevel(sc *startConfig) string {
	if level := strings.ToLower(strings.TrimSpace(sc.LogLevel)); level != "" {
		return level
	}
	return "warn"
}

// startBaseConfig is the configuration every start-config install runs with
// before the stored document is laid over it. The MCP switches match the
// generated agentic config.
func startBaseConfig(sc *startConfig) string {
	logLevel := startLogLevel(sc)
	base := map[string]any{
		"app_name":        "DeepORG",
		"mode":            "agentic",
		"host_port":       sc.Listen,
		"web_ui":          true,
		"log_level":       logLevel,
		"log_format":      "plain",
		"http_compress":   true,
		"auth_fail_block": true,
		"enable_tracing":  false,
		"auth": map[string]any{
			"type": "jwt",
			"jwt":  map[string]any{"secret": serv.DeriveStoreSecret(sc.SecretKey, "session")},
		},
		"mcp": map[string]any{
			"allow_mutations":   true,
			"allow_raw_queries": false,

			"allow_workflow_updates": false,
			"allow_schema_reload":    false,
			"allow_schema_updates":   false,
			"allow_dev_tools":        false,
		},
		"discovery_cache": map[string]any{"enabled": false},
		"sources":         []any{},
	}
	out, err := yaml.Marshal(base)
	if err != nil {
		log.Fatalf("start config: %s", err)
	}
	return string(out)
}

// agentChoiceEnv are the settings that decide which model provider is called.
var agentChoiceEnv = []string{"AGENT_PROVIDER", "AGENT_MODEL", "AGENT_BASE_URL"}

// dropAgentChoiceFromEnv makes the model chosen on the setup page the one that
// is used. Variables left in a shell from other work would otherwise replace
// it without a word, and the agent would call a provider nobody chose here.
// It returns the variables it removed. With no stored choice it removes
// nothing, so an install can still be pointed at a model from the environment.
func dropAgentChoiceFromEnv(doc string) []string {
	var stored struct {
		Agent struct {
			Provider string `yaml:"provider"`
		} `yaml:"agent"`
	}
	if yaml.Unmarshal([]byte(doc), &stored) != nil || strings.TrimSpace(stored.Agent.Provider) == "" {
		return nil
	}
	var dropped []string
	for _, name := range agentChoiceEnv {
		key := "GJ_" + name
		if _, set := os.LookupEnv(key); set {
			os.Unsetenv(key) //nolint:errcheck
			dropped = append(dropped, key)
		}
	}
	return dropped
}

// Installation identity and storage cannot be redirected by compiler environment overrides.
func installationConfig(sc *startConfig, merged string) (*serv.Config, error) {
	c, err := serv.NewConfig(merged, "yaml")
	if err != nil {
		return nil, err
	}
	if !c.AuthFailBlock || c.Auth.Type != "jwt" || c.Auth.JWT.Secret != serv.DeriveStoreSecret(sc.SecretKey, "session") || !c.UsesManagedArtifactStore() {
		return nil, errors.New("DeepORG requires verified account sign-in and the managed store. Remove overriding authentication or artifact environment settings")
	}
	return c, nil
}

// loadStartFlowConfig builds the running configuration for a start-config
// install: the base, with the document read from the store laid over it.
func loadStartFlowConfig(sc *startConfig) (*serv.Config, error) {
	doc, version, key, err := serv.ReadStoredConfigForStartup(context.Background(), sc.Store, sc.sealKey())
	if err != nil {
		return nil, err
	}
	merged, ignored, err := serv.MergeStoredConfig(startBaseConfig(sc), doc)
	if err != nil {
		return nil, err
	}
	if len(ignored) != 0 {
		log.Warnf("The stored configuration sets %s, which it may not; ignoring.", strings.Join(ignored, ", "))
	}
	if dropped := dropAgentChoiceFromEnv(doc); len(dropped) != 0 {
		log.Warnf("The model chosen during setup is used. Ignoring %s from the environment.", strings.Join(dropped, ", "))
	}
	c, err := installationConfig(sc, merged)
	if err != nil {
		return nil, fmt.Errorf("stored configuration: %w", err)
	}
	// Relative paths, such as the discovery cache, sit beside the store.
	c.Serv.DataDir = sc.localDir()
	c.SetStore(sc.Store, sc.sealKey())
	c.SetStoreVersion(version)

	// The model provider's key is kept encrypted in the store. The agent
	// reads its key from an environment variable, so hand it over in one of
	// its own. The stored configuration names that variable.
	if key != "" {
		if err := os.Setenv(serv.StoredModelKeyEnv, key); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// sealKey is the key the stored configuration is encrypted with. It is
// derived from the secret key, and is not the key that signs sessions.
func (sc *startConfig) sealKey() string {
	return serv.DeriveStoreSecret(sc.SecretKey, "sealing")
}

// restartInPlace replaces this process with a fresh copy of itself, which
// reads the stored configuration again. The address, the store and the
// sessions people hold all stay the same.
func restartInPlace() error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(binary, os.Args, os.Environ())
}

// announceSetup tells whoever started a new install how to finish setting it
// up, and on a laptop opens the page for them once the server is listening.
func announceSetup(gj *serv.HttpService, sc *startConfig) {
	if sc.portTaken != "" {
		_, port, _ := net.SplitHostPort(sc.Listen)
		fmt.Printf("Port %s is in use, so DeepORG is on port %s.\n\n", sc.portTaken, port)
	}
	link := gj.SetupLink()
	if link == "" {
		fmt.Printf("DeepORG is running at http://%s/\n\n", displayListen(sc.Listen))
		return
	}
	fmt.Printf("Finish setup in your browser:\n\n  %s\n\n", link)
	if !opensBrowser(sc) {
		return
	}
	go func() {
		// Wait for the port before opening, or the browser shows an error
		// page that the newcomer has to reload by hand.
		health := "http://" + displayListen(sc.Listen) + "/health"
		client := &http.Client{Timeout: time.Second}
		for i := 0; i < 100; i++ {
			if res, err := client.Get(health); err == nil {
				res.Body.Close() //nolint:errcheck
				_ = tryOpenBrowser(link)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
}

// opensBrowser is true on a laptop: someone is at the terminal and the server
// listens on this machine only.
func opensBrowser(sc *startConfig) bool {
	if os.Getenv("DEEPORG_NO_BROWSER") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(sc.Listen)
	if err != nil || !loopbackHost(host) {
		return false
	}
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func displayListen(listen string) string {
	if strings.HasPrefix(listen, "0.0.0.0:") {
		return "localhost" + listen[len("0.0.0.0"):]
	}
	return listen
}

func existingStartConfig(cmd *cobra.Command) (*startConfig, error) {
	if cmd != nil && cmd.Flags().Changed("path") {
		return nil, errors.New("--path is for demo data and evaluations only. Use DEEPORG_STORE")
	}
	sc, err := loadStartConfig()
	if err != nil {
		return nil, err
	}
	if !serv.StoreIsRemote(sc.Store) {
		if _, err := os.Stat(sc.Store); err != nil {
			return nil, fmt.Errorf("open DeepORG store: %w", err)
		}
	}
	return sc, nil
}

func configCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage the encrypted DeepORG database settings"}
	var expected string
	apply := &cobra.Command{Use: "apply", Short: "Replace settings from standard input with version checking", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		sc, err := existingStartConfig(cmd)
		if err != nil {
			return err
		}
		version := expected
		if cmd.Flags().Changed("expect") {
			if version == "" {
				return errors.New("provide a configuration revision with --expect")
			}
		} else {
			version, err = serv.StoredConfigVersion(cmd.Context(), sc.Store)
			if err != nil {
				return err
			}
		}
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (4<<20)+1))
		if err != nil {
			return err
		}
		if len(raw) > 4<<20 || len(strings.TrimSpace(string(raw))) == 0 {
			return errors.New("expected a settings document on standard input (up to 4 MiB)")
		}
		_, err = importStoredConfig(cmd.Context(), sc, string(raw), version)
		return err
	}}
	apply.Flags().StringVar(&expected, "expect", "", "Require this current revision, or none for a fresh store")
	cmd.AddCommand(configExportCmd(), apply, configHistoryCmd(), configUndoCmd())
	return cmd
}

func importStoredConfig(ctx context.Context, sc *startConfig, doc, expectedVersion string) (string, error) {
	if err := serv.ValidateStoredConfig(doc); err != nil {
		return "", err
	}
	if err := validateConfigForStart(sc, doc); err != nil {
		return "", err
	}
	return serv.WriteStoredConfigIfVersion(ctx, sc.Store, sc.sealKey(), doc, expectedVersion)
}

func validateConfigForStart(sc *startConfig, doc string) error {
	// Load it the way the server will, so a document that cannot
	// start the server is refused here and not at the next restart.
	merged, _, err := serv.MergeStoredConfig(startBaseConfig(sc), doc)
	if err != nil {
		return err
	}
	cfg, err := installationConfig(sc, merged)
	if err != nil {
		return err
	}
	return cfg.NormalizeSources()
}

func configHistoryCmd() *cobra.Command {
	var before string
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List saved settings revisions and their audit metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc, err := existingStartConfig(cmd)
			if err != nil {
				return err
			}
			history, err := serv.ReadStoredConfigHistory(cmd.Context(), sc.Store, before)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(history)
		},
	}
	cmd.Flags().StringVar(&before, "before", "", "List revisions older than this cursor from the previous page")
	return cmd
}

func configUndoCmd() *cobra.Command {
	var expected string
	cmd := &cobra.Command{
		Use:   "undo REVISION",
		Short: "Restore a saved settings snapshot as a new revision",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sc, err := existingStartConfig(cmd)
			if err != nil {
				return err
			}
			version, err := serv.UndoStoredConfig(cmd.Context(), sc.Store, sc.sealKey(), args[0], expected, func(doc string) error {
				return validateConfigForStart(sc, doc)
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), version)
			return err
		},
	}
	cmd.Flags().StringVar(&expected, "expect", "", "Current revision reported by config history")
	_ = cmd.MarkFlagRequired("expect")
	return cmd
}

func configExportCmd() *cobra.Command {
	var withRevision bool
	var historicalRevision string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Print the configuration kept in the store",
		Long:  "Print the configuration document kept in the store, as YAML. Redirect it to a file to keep a copy. Source credentials are opaque references bound to this installation. Protect the store and its key when backing up.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc, err := existingStartConfig(cmd)
			if err != nil {
				return err
			}
			var doc, revision string
			if cmd.Flags().Changed("revision") {
				revision = historicalRevision
				doc, err = serv.ReadStoredConfigAtRevision(cmd.Context(), sc.Store, sc.sealKey(), revision)
			} else {
				doc, revision, err = serv.ReadStoredConfigWithVersion(cmd.Context(), sc.Store, sc.sealKey())
			}
			if err != nil {
				return err
			}
			if withRevision {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "# config_revision: %s\n", revision); err != nil {
					return err
				}
			}
			if doc != "" && !strings.HasSuffix(doc, "\n") {
				doc += "\n"
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), doc)
			return err
		},
	}
	cmd.Flags().BoolVar(&withRevision, "with-revision", false, "Include the exported revision as a YAML comment for config apply --expect")
	cmd.Flags().StringVar(&historicalRevision, "revision", "", "Export a saved revision from config history")
	return cmd
}

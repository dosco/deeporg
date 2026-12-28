package serv

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

// A start-config install keeps its configuration in the store, not in a file.
// The start config says where the store is and holds the secret key; the
// document read from the store says everything else.
//
// The document sits in the store's keyed table beside the accounts. That
// table is read with plain SQL, before there is a config to start the engine
// from, and is never reachable through GraphQL.

const (
	storedConfigKind = "config"
	storedConfigID   = "current"

	// defaultStoreSchema is the schema, or table prefix, the store uses when
	// a config does not name one. A start-config install cannot name one.
	defaultStoreSchema = "_graphjin"
)

// storedConfigRefusedKeys are settings a stored document may not carry. They
// belong to the start config, or describe the store the document is read
// from, or are how the server decides who a caller is.
var storedConfigRefusedKeys = []string{
	"mode", "production", "host", "port", "host_port", "auth", "auth_fail_block", "secrets", "artifacts", "config_path",
	"inherits", "enable_introspection", "enable_schema", "mock_db", "seed_file", "disable_allow_list", "allow_list", "disable_production_security", "reload_on_config_change",
}

// storedConfigRecord atomically stores the encrypted document and its credentials.
type storedConfigRecord struct {
	Sealed            string `json:"sealed"`
	Format            int    `json:"format,omitempty"`
	SourceCount       int    `json:"source_count,omitempty"`
	SourcesPresent    bool   `json:"sources_present,omitempty"`
	sources           []storedSourceDefinition
	CompilerRuleCount int `json:"compiler_rule_count,omitempty"`
	roles             []storedCompilerRule
	accessAudit       *installationAccessAudit
	// The sealed document holds references. Its separately encrypted values
	// travel with the same database version and compare-and-swap.
	Credentials map[string]string `json:"credentials,omitempty"`
}

// SetStore names where a start-config install keeps its store, a file or a
// Postgres address, and the key its stored configuration is encrypted with.
func (c *Config) SetStore(path, sealKey string) {
	if c != nil {
		c.storePath = strings.TrimSpace(path)
		c.storeSealKey = sealKey
	}
}

// sealStoredConfig encrypts a document with AES-256-GCM.
func sealStoredConfig(sealKey, doc string) (string, error) {
	gcm, err := storeCipher(sealKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(doc), nil)), nil
}

func openStoredConfig(sealKey, sealed string) (string, error) {
	gcm, err := storeCipher(sealKey)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", errors.New("the stored configuration is damaged")
	}
	doc, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", errors.New("the stored configuration cannot be read with this secret key; it was written with a different one")
	}
	return string(doc), nil
}

func storeCipher(sealKey string) (cipher.AEAD, error) {
	if strings.TrimSpace(sealKey) == "" {
		return nil, errors.New("no key to encrypt the stored configuration with")
	}
	key := sha256.Sum256([]byte(sealKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ValidateStoredConfig checks that doc is YAML a stored configuration may hold.
func ValidateStoredConfig(doc string) error {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return err
	}
	for key := range settings {
		if refusedStoredKey(key) {
			return fmt.Errorf("%q cannot be set in the stored configuration", key)
		}
	}
	return nil
}

func refusedStoredKey(key string) bool {
	root, _, _ := strings.Cut(strings.ToLower(key), ".")
	for _, k := range storedConfigRefusedKeys {
		if k == strings.TrimSpace(root) {
			return true
		}
	}
	return false
}

func parseStoredConfig(doc string) (map[string]any, error) {
	settings := map[string]any{}
	if strings.TrimSpace(doc) == "" {
		return settings, nil
	}
	decoder := yaml.NewDecoder(strings.NewReader(doc))
	if err := decoder.Decode(&settings); err != nil && err != io.EOF {
		return nil, fmt.Errorf("the stored configuration is not valid YAML: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("expected one configuration document")
	}
	for key := range settings {
		root, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(key)), ".")
		if root == "sources" {
			if key != "sources" {
				return nil, fmt.Errorf("expected a sources list")
			}
			if _, ok := settings[key].([]any); !ok {
				return nil, fmt.Errorf("sources must be a list")
			}
		}
		if err := rejectLegacyBindings(root, settings[key]); err != nil {
			return nil, err
		}
		for _, removed := range removedProviderKeys {
			if root == removed {
				return nil, legacyProviderError(key)
			}
		}
	}
	// Discard obsolete settings when reading an older installation.
	if agent, ok := settings["agent"].(map[string]any); ok {
		delete(agent, "enabled")
		if lead, ok := agent["lead"].(map[string]any); ok {
			for _, key := range []string{"enabled", "max_steps", "max_parallel", "max_questions", "timeout_seconds"} {
				delete(lead, key)
			}
		}
	}
	if mcp, ok := settings["mcp"].(map[string]any); ok {
		delete(mcp, "stdio_user_id")
		delete(mcp, "stdio_user_role")
	}
	return settings, nil
}

// MergeStoredConfig lays the stored document over the base configuration and
// returns the YAML to load. Settings the document may not carry are dropped
// and named in ignored, so an old or hand-edited document cannot move the
// store or change how callers are identified.
func MergeStoredConfig(base, doc string) (merged string, ignored []string, err error) {
	settings := map[string]any{}
	if err := yaml.Unmarshal([]byte(base), &settings); err != nil {
		return "", nil, fmt.Errorf("base configuration: %w", err)
	}
	stored, err := parseStoredConfig(doc)
	if err != nil {
		return "", nil, err
	}
	for key, value := range stored {
		if refusedStoredKey(key) {
			ignored = append(ignored, key)
			continue
		}
		settings[key] = value
	}
	sort.Strings(ignored)
	out, err := yaml.Marshal(settings)
	if err != nil {
		return "", nil, err
	}
	return string(out), ignored, nil
}

// ReadStoredConfig returns the configuration document kept in the store file
// at path, or "" when there is none yet. It creates the store if it is new.
func ReadStoredConfig(ctx context.Context, path, sealKey string) (string, error) {
	st, done, err := openStoreSettings(ctx, path)
	if err != nil {
		return "", err
	}
	defer done()
	return readStoredConfig(ctx, st, sealKey)
}

// WriteStoredConfig replaces the configuration document in the store file at
// path. The server reads it the next time it starts.
func WriteStoredConfig(ctx context.Context, path, sealKey, doc string) error {
	st, done, err := openStoreSettings(ctx, path)
	if err != nil {
		return err
	}
	defer done()
	return writeStoredConfig(ctx, st, sealKey, doc)
}

func readStoredConfig(ctx context.Context, st *sqlAuthStore, sealKey string) (string, error) {
	doc, _, err := readStoredConfigWithVersion(ctx, st, sealKey)
	return doc, err
}

func writeStoredConfig(ctx context.Context, st *sqlAuthStore, sealKey, doc string) error {
	if err := ValidateStoredConfig(doc); err != nil {
		return err
	}
	record, err := prepareStoredConfig(ctx, st, sealKey, doc, nil)
	if err != nil {
		return err
	}
	_, err = commitCompilerConfig(ctx, st, record, func(writer *sqlAuthStore) (string, error) {
		return "", writer.upsert(ctx, storedConfigKind, storedConfigID, record, time.Time{})
	})
	return err
}

// storedSecretKind marks a single secret kept in the store, such as the model
// provider's key. Each is encrypted the same way as the configuration.
const storedSecretKind = "secret"

// StoredModelKey names the model provider's key in the store, and
// StoredModelKeyEnv the environment variable a start-config install hands it
// to the agent in. A name of its own keeps it from being mistaken for, or
// overwritten by, a provider variable already in the environment.
const (
	StoredModelKey    = "model_key"
	StoredModelKeyEnv = "DEEPORG_MODEL_KEY"
)

// ReadStoredSecret returns the named secret from the store file at path, or
// "" when it has not been set.
func ReadStoredSecret(ctx context.Context, path, sealKey, name string) (string, error) {
	st, done, err := openStoreSettings(ctx, path)
	if err != nil {
		return "", err
	}
	defer done()
	return readStoredSecret(ctx, st, sealKey, name)
}

func readStoredSecret(ctx context.Context, st *sqlAuthStore, sealKey, name string) (string, error) {
	row, err := st.get(ctx, storedSecretKind, name)
	if err != nil || row == nil {
		return "", err
	}
	var record storedConfigRecord
	if err := json.Unmarshal(row.data, &record); err != nil {
		return "", err
	}
	if record.Sealed == "" {
		return "", nil
	}
	return openStoredConfig(sealKey, record.Sealed)
}

func writeStoredSecret(ctx context.Context, st *sqlAuthStore, sealKey, name, value string) error {
	sealed, err := sealStoredConfig(sealKey, value)
	if err != nil {
		return err
	}
	return st.upsert(ctx, storedSecretKind, name, &storedConfigRecord{Sealed: sealed}, time.Time{})
}

// StoreIsPostgres reports whether a store setting names a Postgres database
// and not a local file.
func StoreIsPostgres(store string) bool {
	lower := strings.ToLower(strings.TrimSpace(store))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

// storeConnectTimeout bounds the first connection to a store on a database
// server, so a wrong address is reported and not waited on.
const storeConnectTimeout = 10 * time.Second

// openStorePostgres connects to the Postgres database a store is kept in.
func openStorePostgres(store string) (*sql.DB, error) {
	dbConf := core.DatabaseConfig{Type: "postgres", ConnString: strings.TrimSpace(store)}
	conf := configuredDatabaseServiceConfig("postgres", dbConf)
	driver, err := initDBDriver(conf, false, false)
	if err != nil {
		return nil, err
	}
	return connectConfiguredDatabase(driver, conf.DB, storeConnectTimeout)
}

// storeTablesLockKey names the lock copies take while they create or change
// the store's tables. Any number will do as long as every copy uses it.
const storeTablesLockKey = 0x64656570_6f7267 // "deeporg"

// lockStoreTables makes copies of a server take turns creating the store's
// tables. Postgres does not let two sessions create the same schema or table
// at the same moment, even with IF NOT EXISTS: the one that loses fails, and
// a copy starting beside another on an empty store would stop there. The lock
// is held on a connection of its own until unlock is called. A file store has
// one process and needs no lock.
func lockStoreTables(ctx context.Context, db *sql.DB, dbType string) (unlock func(), err error) {
	if dbType != "postgres" {
		return func() {}, nil
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, int64(storeTablesLockKey)); err != nil {
		conn.Close() //nolint:errcheck
		return nil, err
	}
	return func() {
		// Closing the connection would release it too; say so plainly.
		conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(storeTablesLockKey)) //nolint:errcheck
		conn.Close()                                                                                       //nolint:errcheck
	}, nil
}

// ensureStoreSchema avoids CREATE SCHEMA IF NOT EXISTS on every startup.
// Postgres checks CREATE on the database before noticing that the schema
// already exists, so that statement requires database-level rights even
// when no schema creation is needed.
func ensureStoreSchema(ctx context.Context, db *sql.DB, dbType, schema string) error {
	if dbType != "postgres" && dbType != "" {
		return nil
	}
	var exists bool
	if err := db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, schema,
	).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s`, quotePGIdent(schema)))
	return err
}

// storeAddressForError is a store setting with any password taken out, for a
// message someone will read.
func storeAddressForError(store string) string {
	if !StoreIsPostgres(store) {
		return store
	}
	u, err := url.Parse(strings.TrimSpace(store))
	if err != nil || u.Host == "" {
		return "the Postgres store"
	}
	return "the Postgres store at " + u.Host + u.Path
}

// openStoreSettings opens the store directly, for the short reads and writes
// that happen before the server starts and for the commands that work on a
// store. store is a file path or a Postgres address. A file store allows one
// connection, so the caller must call done before the server opens it.
func openStoreSettings(ctx context.Context, store string) (*sqlAuthStore, func(), error) {
	store = strings.TrimSpace(store)
	if store == "" {
		return nil, nil, errors.New("no store path")
	}
	// The server reads the same table once it is running, so this has to be
	// the schema it uses: the store's default.
	const schema = defaultStoreSchema
	dbType := "sqlite"
	var db *sql.DB
	if StoreIsPostgres(store) {
		dbType = "postgres"
		var err error
		if db, err = openStorePostgres(store); err != nil {
			return nil, nil, fmt.Errorf("could not connect to %s: %s", storeAddressForError(store), redactRuntimeError(err))
		}
	} else {
		path := store
		if !filepath.IsAbs(path) {
			abs, err := filepath.Abs(path)
			if err != nil {
				return nil, nil, err
			}
			path = abs
		}
		if err := prepareManagedArtifactPath(path); err != nil {
			return nil, nil, fmt.Errorf("store %s: %w", path, err)
		}
		var err error
		if db, err = openManagedArtifactSQLite(ctx, path); err != nil {
			return nil, nil, fmt.Errorf("store %s: %w", path, err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			db.Close() //nolint:errcheck
			return nil, nil, fmt.Errorf("store %s: set permissions: %w", path, err)
		}
	}
	done := func() { db.Close() } //nolint:errcheck
	where := storeAddressForError(store)
	st, err := initSQLAuthStore(ctx, db, dbType, schema, where)
	if err != nil {
		done()
		return nil, nil, err
	}
	return st, done, nil
}

func initSQLAuthStore(ctx context.Context, db *sql.DB, dbType, schema, where string) (*sqlAuthStore, error) {
	unlock, err := lockStoreTables(ctx, db, dbType)
	if err != nil {
		return nil, fmt.Errorf("store %s: %s", where, redactRuntimeError(err))
	}
	defer unlock()
	dir := workspaceDirectory{db: db, dbType: dbType, schema: schema}
	if err := dir.checkFormat(ctx); err != nil {
		return nil, fmt.Errorf("store %s: %w", where, err)
	}
	if err := ensureStoreSchema(ctx, db, dbType, schema); err != nil {
		return nil, fmt.Errorf("store %s: %s", where, redactRuntimeError(err))
	}
	for _, stmt := range authStoreDDL(dbType, schema) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("store %s: %s", where, redactRuntimeError(err))
		}
	}
	if err := migrateAuthStoreSchema(ctx, db, dbType, schema); err != nil {
		return nil, fmt.Errorf("store %s: %s", where, redactRuntimeError(err))
	}
	if err := createCompilerRules(ctx, db, dbType, schema); err != nil {
		return nil, err
	}
	if err := createStoredSources(ctx, db, dbType, schema); err != nil {
		return nil, err
	}
	return newSQLAuthStore(db, dbType, schema), nil
}

// hasConfigStore reports whether this server keeps its configuration in a
// store, with or without local accounts.
func (s *graphjinService) hasConfigStore() bool {
	return s != nil && s.conf() != nil && strings.TrimSpace(s.conf().storePath) != ""
}

// configStore is the store this server's configuration is kept in: the
// accounts' store when the server holds accounts, otherwise the one
// initConfigStore opened. It is nil when the server is not store-backed.
func (s *graphjinService) configStore() *sqlAuthStore {
	if !s.hasConfigStore() {
		return nil
	}
	if s.accounts != nil && s.accounts.store != nil {
		return s.accounts.store
	}
	return s.configSettings
}

// initConfigStore opens the configuration store of a store-backed server
// that holds no accounts. It is opened once, at start, so the check for a
// newer configuration does not reconnect and rerun the store's DDL every few
// seconds.
func (s *graphjinService) initConfigStore(ctx context.Context) error {
	if !s.hasConfigStore() || s.configStore() != nil {
		return nil
	}
	if db, dbType, _, ok := s.artifactDB(); ok && s.conf().managedArtifactStore {
		// The store is the managed artifact database the server already holds.
		st, err := initSQLAuthStore(ctx, db, dbType, s.conf().Core.EffectiveArtifactsConfig().Schema, storeAddressForError(s.conf().storePath))
		if err != nil {
			return err
		}
		s.configSettings = st
		return nil
	}
	st, done, err := openStoreSettings(ctx, s.conf().storePath)
	if err != nil {
		return err
	}
	s.configSettings, s.configSettingsClose = st, done
	return nil
}

// closeConfigStore releases a store initConfigStore opened itself.
func (s *graphjinService) closeConfigStore() {
	if s.configSettingsClose != nil {
		s.configSettingsClose()
		s.configSettingsClose = nil
	}
	s.configSettings = nil
}

// DeriveStoreSecret turns the start config's one secret key into a key for
// one purpose, so the key that signs sessions is never the key that seals
// stored secrets.
func DeriveStoreSecret(secretKey, purpose string) string {
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte("deeporg/" + purpose + "/v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

// Persist the validated candidate with a version check before publishing it.
// A losing writer must never expose an uncommitted configuration to requests.
func (ms *mcpServer) saveConfigToStore(ctx context.Context, candidate *core.Config, patchArgs, mcpPatch, servPatch map[string]any) error {
	s := ms.service
	st := s.configStore()
	if st == nil {
		return errors.New("the configuration store is not open")
	}
	// Held until this server has recorded the version it wrote, so its own
	// check for a newer stored configuration does not restart it to load a
	// change it is already running.
	s.storeApplyMu.Lock()
	defer s.storeApplyMu.Unlock()
	doc, version, err := readStoredConfigWithVersion(ctx, st, s.conf().storeSealKey)
	if err != nil {
		return err
	}
	if s.storeSeenVersion != "" && version != s.storeSeenVersion {
		return fmt.Errorf("another change was saved to the stored configuration since this server loaded it; apply this one again once the server has reloaded: %w", ErrStoredConfigChanged)
	}
	updated, err := storedConfigWithAppliedChanges(doc, candidate, patchArgs, mcpPatch, servPatch)
	if err != nil {
		return err
	}
	if err := ValidateStoredConfig(updated); err != nil {
		return err
	}
	refs := map[string]string{}
	rec, err := prepareStoredConfig(ctx, st, s.conf().storeSealKey, updated, refs)
	if err != nil {
		return err
	}
	// The live administrative snapshot must carry exactly the same
	// references as the document. Only the staged connectors get values.
	if len(refs) > 0 {
		err = s.transformSources(candidate, func(scope string, path []string, value string) (string, error) {
			if isSecretRef(value) {
				return value, nil
			}
			if ref := refs[credentialSlot(scope, path)]; ref != "" {
				return ref, nil
			}
			return "", fmt.Errorf("missing reference for source credential")
		})
		if err != nil {
			return err
		}
	}
	newVersion, err := commitStoredConfig(ctx, st, rec, version)
	if err != nil {
		if errors.Is(err, ErrStoredConfigChanged) {
			return fmt.Errorf("another change was saved to the stored configuration at the same time; apply this one again once the server has reloaded: %w", err)
		}
		return err
	}
	s.storeSeenVersion = newVersion
	return nil
}

// storedConfigSections names, for each section of the stored document, the
// gj_config arguments that change it. A save writes only the sections the
// change touched: the document stays sparse (only what was set, see
// docs/DESIGN-FIRST-RUN.md 3.4), and a section this change did not touch is
// left as it is in the store.
var storedConfigSections = map[string][]string{
	"sources":       {"sources", "update_sources", "remove_sources", "source_patches"},
	"relationships": {"relationships"},
	"identity":      {"identity"},
	"system":        {"system"},
	"workflows":     {"workflows"},
	"tables":        {"tables", "remove_tables"},
	"roles":         {"roles", "remove_roles"},
	"blocklist":     {"blocklist", "remove_blocklist_items"},
	"functions":     {"functions", "remove_functions"},
	"resolvers":     {"resolvers", "remove_resolvers"},
}

// storedConfigWithAppliedChanges lays an applied gj_config change over the
// stored document: each section the change touched is replaced with its
// running value, and the mcp and serv patches are merged in.
func storedConfigWithAppliedChanges(doc string, conf *core.Config, patchArgs, mcpPatch, servPatch map[string]any) (string, error) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", err
	}
	if conf != nil {
		for section, args := range storedConfigSections {
			touched := false
			for _, arg := range args {
				if _, ok := patchArgs[arg]; ok {
					touched = true
					break
				}
			}
			if !touched {
				continue
			}
			value, ok := storedConfigSectionValue(conf, section)
			if !ok {
				continue
			}
			sparse, err := sparseStoredValue(value)
			if err != nil {
				return "", fmt.Errorf("%s: %w", section, err)
			}
			if sparse == nil {
				delete(settings, section)
			} else {
				settings[section] = sparse
			}
		}
	}
	if len(mcpPatch) > 0 {
		mergeSettingsSection(settings, "mcp", mcpPatch)
	}
	for k, v := range servPatch {
		if m, ok := v.(map[string]any); ok {
			mergeSettingsSection(settings, k, m)
			continue
		}
		settings[k] = v
	}
	for k := range settings {
		if refusedStoredKey(k) {
			delete(settings, k)
		}
	}
	out, err := yaml.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// storedConfigSectionValue is the running value of one section, as it is
// kept, excluding settings derived by source normalization.
func storedConfigSectionValue(conf *core.Config, section string) (value any, ok bool) {
	switch section {
	case "sources":
		return conf.Sources, true
	case "relationships":
		return conf.Relationships, true
	case "identity":
		return conf.Identity, true
	case "system":
		if len(conf.System.Capabilities) == 0 && len(conf.System.RootAccess) == 0 {
			return nil, true
		}
		return conf.System, true
	case "workflows":
		if len(conf.Workflows.Capabilities) == 0 {
			return nil, true
		}
		return conf.Workflows, true
	case "tables":
		return durableSourceTables(conf.Tables), true
	case "roles":
		return durableSourceRoles(conf.Roles), true
	case "blocklist":
		return conf.Blocklist, true
	case "functions":
		return conf.Functions, true
	case "resolvers":
		return conf.Resolvers, true
	}
	return nil, false
}

// sparseStoredValue turns a config value into plain YAML data without the
// fields that are left at their zero value, so a saved section holds what
// was set and not every default spelled out. Booleans are kept: false can
// be a choice. It returns nil when nothing is left.
func sparseStoredValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	var plain any
	if err := yaml.Unmarshal(raw, &plain); err != nil {
		return nil, err
	}
	return pruneZeroValues(plain), nil
}

func pruneZeroValues(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if pruned := pruneZeroValues(item); pruned == nil {
				delete(t, k)
			} else {
				t[k] = pruned
			}
		}
		if len(t) == 0 {
			return nil
		}
		return t
	case []any:
		if len(t) == 0 {
			return nil
		}
		for i, item := range t {
			if pruned := pruneZeroValues(item); pruned != nil {
				t[i] = pruned
			} else if _, isMap := item.(map[string]any); isMap {
				t[i] = map[string]any{}
			}
		}
		return t
	case string:
		if t == "" || t == "0s" {
			return nil
		}
	case int:
		if t == 0 {
			return nil
		}
	case int64:
		if t == 0 {
			return nil
		}
	case uint64:
		if t == 0 {
			return nil
		}
	case float64:
		if t == 0 {
			return nil
		}
	case nil:
		return nil
	}
	return v
}

// durableSourceRoles strips generated RoleTable rules added at runtime so
// serialized roles remain valid when reloaded in sources mode. A role that
// held nothing but generated rules was made at runtime and is dropped.
func durableSourceRoles(roles []core.Role) []core.Role {
	out := make([]core.Role, 0, len(roles))
	for _, role := range roles {
		filtered := role
		filtered.Tables = nil
		for _, rt := range role.Tables {
			if !rt.Generated {
				filtered.Tables = append(filtered.Tables, rt)
			}
		}
		if len(role.Tables) > 0 && len(filtered.Tables) == 0 && role.Comment == "" && role.Match == "" {
			continue
		}
		out = append(out, filtered)
	}
	return out
}

func mergeSettingsSection(settings map[string]any, key string, patch map[string]any) {
	existing, ok := settings[key].(map[string]any)
	if !ok {
		existing = map[string]any{}
	}
	for k, v := range patch {
		if subPatch, ok := v.(map[string]any); ok {
			mergeSettingsSection(existing, k, subPatch)
			continue
		}
		existing[k] = v
	}
	settings[key] = existing
}

// SetupLink returns the address that creates the first admin, or "" once an
// admin exists or this server does not hold accounts.
func (s1 *HttpService) SetupLink() string {
	s, ok := s1.Load().(*graphjinService)
	if !ok || s == nil {
		return ""
	}
	return setupLink(s)
}

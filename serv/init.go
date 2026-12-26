package serv

import (
	// "crypto/sha256"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// initLogLevel initializes the log level
func initLogLevel(s *graphjinService) {
	switch s.conf().LogLevel {
	case "debug":
		s.logLevel = logLevelDebug
	case "error":
		s.logLevel = logLevelError
	case "warn":
		s.logLevel = logLevelWarn
	case "info":
		s.logLevel = logLevelInfo
	default:
		s.logLevel = logLevelNone
	}
}

// initConfig initializes the configuration
func (s *graphjinService) initConfig() error {
	c := s.conf()
	c.dirty = true
	if err := normalizeConfigMode(c); err != nil {
		return err
	}
	if err := normalizeDiscoveryAndSemanticConfig(c); err != nil {
		return err
	}

	if err := validateServiceSources(c); err != nil {
		return err
	}
	if err := validateMCPOAuthConfig(c); err != nil {
		return err
	}
	applySourceCapabilitySourceDefaults(c)
	if err := c.NormalizeSources(); err != nil {
		return err
	}

	// Validate database type early. CodeSQL is a service-level logical type;
	// it is translated to SQLite before core initialization.
	if err := validateServiceDBType(c.Resolved.DBType); err != nil {
		return err
	}

	if c.Auth.Type == "" || c.Auth.Type == "none" {
		c.DefaultBlock = false
	}

	hp := strings.SplitN(s.conf().HostPort, ":", 2)

	if len(hp) == 2 {
		if s.conf().Host != "" {
			hp[0] = s.conf().Host
		}

		if s.conf().Port != "" {
			hp[1] = s.conf().Port
		}

		s.conf().hostPort = fmt.Sprintf("%s:%s", hp[0], hp[1])
	}

	if s.conf().hostPort == "" {
		s.conf().hostPort = defaultHP
	}

	return nil
}

// ErrGraphJinNotInitialized is returned when GraphJin core is not initialized
var ErrGraphJinNotInitialized = errors.New("GraphJin not initialized - no database configured")

// checkGraphJinInitialized returns an error if GraphJin core is not initialized
func (s *graphjinService) checkGraphJinInitialized() error {
	if s.gj() == nil {
		return ErrGraphJinNotInitialized
	}
	return nil
}

// isDatabaseConfigured checks if a database connection is configured
// initDB initializes database connections for all entries in conf.Core.Databases.
func (s *graphjinService) initDB() error {
	runtimeCore := cloneCoreConfig(s.conf().Core)
	if err := s.hydrateCoreConfigSecrets(&runtimeCore); err != nil {
		return err
	}
	s.setRuntimeCore(&runtimeCore)

	// A fresh installation and virtual sources do not open a customer
	// database. The system host is initialized separately in normalStart.
	if !s.hasDatabaseConfigs() {
		return nil
	}
	return s.initAllDBs()
}

// hasDatabaseConfigs returns true if any entry in conf.Core.Databases
// has enough info to create a connection.
func (s *graphjinService) hasDatabaseConfigs() bool {
	for _, dbConf := range s.conf().Core.Resolved.Databases {
		if dbConf.ConnString != "" || dbConf.Host != "" || dbConf.Path != "" {
			return true
		}
	}
	return false
}

// initAllDBs creates connections for every entry in conf.Core.Databases.
func (s *graphjinService) initAllDBs() error {
	dbNames := make([]string, 0, len(s.conf().Core.Resolved.Databases))
	for name := range s.conf().Core.Resolved.Databases {
		dbNames = append(dbNames, name)
	}
	sort.Strings(dbNames)
	for _, name := range dbNames {
		dbConf := s.conf().Core.Resolved.Databases[name]
		runtimeDBConf := dbConf
		if s.runtimeCore() != nil && s.runtimeCore().Resolved.Databases != nil {
			if hydrated, ok := s.runtimeCore().Resolved.Databases[name]; ok {
				runtimeDBConf = hydrated
			}
		}
		if _, ok := s.dbs()[name]; ok {
			s.recordRuntimeEvent(context.Background(), runtimeEvent{
				Phase:        "database",
				Status:       runtimeStatusReady,
				Severity:     "info",
				Summary:      "Database connection established.",
				NextAction:   "Proceed with schema discovery and catalog-guided queries.",
				DatabaseName: name,
				Details:      map[string]any{"database": name, "database_type": dbConf.Type, "provided": true},
			})
			continue
		}
		db, err := s.newDBFromDatabaseConfigInto(name, runtimeDBConf, s.runtimeCore(), s.managedDBs())
		if err != nil {
			s.recordRuntimeEvent(context.Background(), runtimeEvent{
				Phase:        "database",
				Status:       runtimeStatusFailed,
				Severity:     "error",
				Summary:      "Database connection failed.",
				NextAction:   "Fix this database source configuration or choose another active database before application queries.",
				DatabaseName: name,
				ErrorCode:    "database_connect_failed",
				Details:      map[string]any{"database": name, "database_type": dbConf.Type, "error": redactRuntimeStringValue(err.Error())},
			})
			s.log.Warnf("Database '%s' connection failed: %s. Skipping.", name, redactRuntimeStringValue(err.Error()))
			continue
		}
		s.dbs()[name] = db
		s.recordRuntimeEvent(context.Background(), runtimeEvent{
			Phase:        "database",
			Status:       runtimeStatusReady,
			Severity:     "info",
			Summary:      "Database connection established.",
			NextAction:   "Proceed with schema discovery and catalog-guided queries.",
			DatabaseName: name,
			Details:      map[string]any{"database": name, "database_type": dbConf.Type},
		})
	}
	// Project the selected source into the driver settings.
	if len(s.dbs()) > 0 {
		syncRuntimeDBFromDatabases(s.conf(), s.runtimeCore())
	}
	return nil
}

func (s *graphjinService) newDBFromDatabaseConfigInto(name string, dbConf core.DatabaseConfig, runtimeCore *core.Config, managed map[string]managedDB) (*sql.DB, error) {
	dbType := strings.ToLower(dbConf.Type)
	if dbType == "" {
		dbType = "postgres"
	}

	if isCodeSQLType(dbType) {
		db, runtime, handle, stats, err := s.openCodeSQLDatabase(name, dbConf)
		if err != nil {
			return nil, err
		}
		readOnly, watch := s.codeSQLSourcePolicy(name, dbConf)
		if runtimeCore != nil {
			if runtimeCore.Resolved.Databases == nil {
				runtimeCore.Resolved.Databases = make(map[string]core.DatabaseConfig)
			}
			runtimeCore.Resolved.Databases[name] = runtime
			if runtimeCore.Resolved.DBType == "" || isCodeSQLType(runtimeCore.Resolved.DBType) {
				runtimeCore.Resolved.DBType = runtime.Type
			}
		}
		if managed != nil {
			managed[name] = managedDB{handle: handle, watch: watch, readOnly: readOnly}
		}
		if stats != nil {
			s.log.Infof("codesql database %q indexed: added=%d changed=%d deleted=%d skipped=%d cache=%s",
				name, stats.FilesAdded, stats.FilesChanged, stats.FilesDeleted, stats.FilesSkipped, handle.CachePath)
		}
		return db, nil
	}

	// Configured databases must honor the per-database ping_timeout. Fall back
	// to 30s — generous enough for cold cloud-database TLS handshakes without
	// hanging forever on a truly unreachable host.
	pingTimeout := dbConf.PingTimeout
	if pingTimeout <= 0 {
		pingTimeout = 30 * time.Second
	}

	// A raw connection string already defines its database. Preserve it exactly
	// as the previous multi-database path did; openDB only applies DBName when
	// the connection is assembled from individual fields.
	openDB := dbConf.ConnString == ""
	if openDB && dbConf.DBName == "" && dbType != "sqlite" {
		dbConf.DBName = name
	}
	conf := configuredDatabaseServiceConfig(dbType, dbConf)
	driver, err := initDBDriver(conf, openDB, false)
	if err != nil {
		return nil, err
	}
	return connectConfiguredDatabase(driver, conf.DB, pingTimeout)
}

// configuredDatabaseServiceConfig converts the multi-database core shape into
// the service driver shape. Keeping this path on initDBDriver ensures TLS,
// database-specific encryption, key-pair auth, and connector-backed drivers
// behave exactly like the legacy single-database configuration.
func configuredDatabaseServiceConfig(dbType string, dbConf core.DatabaseConfig) *Config {
	poolSize := dbConf.PoolSize
	if poolSize == 0 {
		poolSize = dbConf.MaxIdleConns
	}
	maxConnections := dbConf.MaxConnections
	if maxConnections == 0 {
		maxConnections = dbConf.MaxOpenConns
	}
	return &Config{
		Core: core.Config{Resolved: core.ResolvedSources{DBType: dbType}},
		Serv: Serv{DB: Database{
			Type:                   dbType,
			ConnString:             dbConf.ConnString,
			Host:                   dbConf.Host,
			Port:                   uint16(dbConf.Port),
			DBName:                 dbConf.DBName,
			User:                   dbConf.User,
			Password:               dbConf.Password,
			Schema:                 dbConf.Schema,
			Path:                   dbConf.Path,
			PoolSize:               poolSize,
			MaxConnections:         maxConnections,
			MaxConnIdleTime:        dbConf.MaxConnIdleTime,
			MaxConnLifeTime:        dbConf.MaxConnLifeTime,
			PingTimeout:            dbConf.PingTimeout,
			EnableTLS:              dbConf.EnableTLS,
			ServerName:             dbConf.ServerName,
			ServerCert:             dbConf.ServerCert,
			ClientCert:             dbConf.ClientCert,
			ClientKey:              dbConf.ClientKey,
			Encrypt:                dbConf.Encrypt,
			TrustServerCertificate: dbConf.TrustServerCertificate,
			PrivateKeyPEM:          dbConf.PrivateKeyPEM,
			CredentialsJSON:        dbConf.CredentialsJSON,
			KeyPassphrase:          dbConf.KeyPassphrase,
		}},
	}
}

func connectConfiguredDatabase(driver *dbConf, conf Database, timeout time.Duration) (*sql.DB, error) {
	var (
		db  *sql.DB
		err error
	)
	if driver.connector != nil {
		db = sql.OpenDB(driver.connector)
	} else {
		db, err = sql.Open(driver.driverName, driver.connString)
		if err != nil {
			return nil, err
		}
	}

	db.SetMaxIdleConns(conf.PoolSize)
	db.SetMaxOpenConns(conf.MaxConnections)
	db.SetConnMaxIdleTime(conf.MaxConnIdleTime)
	db.SetConnMaxLifetime(conf.MaxConnLifeTime)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close() //nolint:errcheck
		return nil, err
	}
	return db, nil
}

// driverForType returns the Go SQL driver name for a database type.
func driverForType(dbType string) string {
	switch dbType {
	case "postgres":
		return "pgx"
	case "mysql", "mariadb":
		return "mysql"
	case "mssql":
		return "sqlserver"
	case "oracle":
		return "oracle"
	case "sqlite":
		return "sqlite"
	case "snowflake":
		return "snowflake"
	default:
		return dbType
	}
}

// basePath resolves explicitly configured local data sources.
func (s *graphjinService) basePath() (string, error) {
	if s.conf().DataDir != "" {
		return s.conf().DataDir, nil
	}
	return os.Getwd()
}

// initResponseCache initializes the response cache (Redis or in-memory)
func (s *graphjinService) initResponseCache() error {
	// Caching is enabled by default unless explicitly disabled
	if s.conf().Caching.Disable {
		s.log.Info("Response cache disabled")
		return nil
	}

	if s.conf().Redis.URL != "" {
		// Try to use Redis
		cache, err := NewRedisCache(s.conf().Redis.URL, s.conf().Caching)
		if err != nil {
			s.log.Warnf("Redis unavailable, falling back to in-memory cache: %s", err)
			s.cache, err = NewMemoryCache(s.conf().Caching, defaultMemoryCacheSize)
			if err != nil {
				s.log.Warnf("Failed to initialize memory cache: %s", err)
				return nil
			}
			s.log.Info("Using in-memory response cache (Redis unavailable)")
		} else {
			s.cache = cache
			s.log.Info("Redis response cache enabled")
		}
	} else {
		// No Redis URL - use in-memory cache
		var err error
		s.cache, err = NewMemoryCache(s.conf().Caching, defaultMemoryCacheSize)
		if err != nil {
			s.log.Warnf("Failed to initialize memory cache: %s", err)
			return nil
		}
		s.log.Info("Using in-memory response cache (no Redis URL configured)")
	}

	// Enable cache tracking in qcode compiler (injects __gj_id fields)
	s.conf().CacheTrackingEnabled = true

	return nil
}

// initCursorCache initializes the MCP cursor cache (Redis or in-memory)
// This cache maps short numeric IDs to encrypted cursor strings for LLM-friendly pagination
func (s *graphjinService) initCursorCache() error {
	// Skip if MCP is disabled
	if s.conf().mcpDisabled() {
		return nil
	}

	ttl := time.Duration(s.conf().MCP.CursorCacheTTL) * time.Second
	if ttl == 0 {
		ttl = 30 * time.Minute // Default 30 minutes
	}

	maxEntries := s.conf().MCP.CursorCacheSize
	if maxEntries == 0 {
		maxEntries = 10000 // Default 10k entries
	}

	if s.conf().Redis.URL != "" {
		// Try to use Redis
		cache, err := NewRedisCursorCache(s.conf().Redis.URL, ttl)
		if err != nil {
			s.log.Warnf("Redis unavailable for cursor cache, using in-memory: %s", err)
			s.cursorCache = NewMemoryCursorCache(maxEntries, ttl)
			s.log.Info("MCP cursor cache: in-memory (Redis unavailable)")
		} else {
			s.cursorCache = cache
			s.log.Info("MCP cursor cache: Redis")
		}
	} else {
		s.cursorCache = NewMemoryCursorCache(maxEntries, ttl)
		s.log.Info("MCP cursor cache: in-memory")
	}

	return nil
}

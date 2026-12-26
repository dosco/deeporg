package serv

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"encoding/json"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/go-viper/mapstructure/v2"
)

type (
	Core      = core.Config
	Auth      = auth.Auth
	JWTConfig = auth.JWTConfig
)

//go:generate go run ./internal/tools -o config.schema.json

// Configuration for the GraphJin service
type Config struct {
	// Configuration for the GraphJin compiler core
	Core `mapstructure:",squash" jsonschema:"title=Compiler Configuration"`

	// Configuration for the GraphJin Service
	Serv `mapstructure:",squash" jsonschema:"title=Service Configuration"`

	hostPort string
	dirty    bool

	webUIExplicit bool

	// parsedConfig is true only for configurations created through NewConfig
	// so defaults do not apply to callers
	// that construct Config values directly in Go.
	parsedConfig         bool
	managedArtifactStore bool
	// storePath identifies the SQLite or PostgreSQL installation store.
	storePath string
	// storeVersion is the version of the stored configuration this config
	// was built from, so a running server can tell when it is out of date.
	storeVersion string
	// storeSealKey encrypts the configuration document kept in the store.
	storeSealKey string
	// accountOAuth is set by the service when MCP clients sign in with a
	// local account. It is decided from the rest of the configuration and is
	// never read from a file.
	accountOAuth     bool
	explicitSettings map[string]bool
}

// Serv contains settings owned by the service.
type Serv struct {
	// Application name is used in log and debug messages
	AppName string `mapstructure:"app_name" jsonschema:"title=Application Name"`

	// Stops the catalog from sampling the small value sets of enum-like columns
	// (status, severity, plan, and similar). Those sets let an agent filter on a
	// real value instead of inventing one, so leaving this off is recommended;
	// set it when even low-cardinality values must not appear in catalog cards.
	DisableColumnValueSampling bool `mapstructure:"disable_column_value_sampling" jsonschema:"title=Disable Catalog Column Value Sampling,default=false"`

	// Base directory for local data connectors and evaluation output.
	DataDir string `mapstructure:"-" json:"-" yaml:"-" jsonschema:"-"`

	// Logging level must be one of debug, error, warn, info
	LogLevel string `mapstructure:"log_level" jsonschema:"title=Log Level,enum=debug,enum=error,enum=warn,enum=info"`

	// Use json for structured logs or auto for the console.
	LogFormat string `mapstructure:"log_format" jsonschema:"title=Logging Format,enum=auto,enum=json,enum=simple"`

	// The host and port the service runs on. Example localhost:8080
	HostPort string `mapstructure:"host_port" jsonschema:"title=Host and Port"`

	// Host to run the service on
	Host string `jsonschema:"title=Host"`

	// Port to run the service on
	Port string `jsonschema:"title=Port"`

	// Enables HTTP compression
	HTTPGZip bool `mapstructure:"http_compress" jsonschema:"title=Enable Compression,default=true"`

	// Sets the API rate limits
	RateLimiter RateLimiter `mapstructure:"rate_limiter" jsonschema:"title=Set API Rate Limiting"`

	// Enables the Server-Timing HTTP header
	ServerTiming bool `mapstructure:"server_timing" jsonschema:"title=Server Timing HTTP Header,default=true"`

	// Enable the web UI. Enabled by default.
	WebUI bool `mapstructure:"web_ui" jsonschema:"title=Enable Web UI,default=false"`

	// Evaluation report directory for the Trainer console.
	// Relative paths resolve from the data directory. Set to "off" to disable the API.
	EvalStateDir string `mapstructure:"eval_state_dir" jsonschema:"title=Evaluation Report State Directory"`

	// Enable OpenTrace request tracing
	EnableTracing bool `mapstructure:"enable_tracing" jsonschema:"title=Enable Tracing,default=true"`

	// Enable blocking requests with a HTTP 401 on auth failure
	AuthFailBlock bool `mapstructure:"auth_fail_block" jsonschema:"title=Block Request on Authorization Failure"`

	// Sets the HTTP CORS Access-Control-Allow-Origin header
	AllowedOrigins []string `mapstructure:"cors_allowed_origins" jsonschema:"title=HTTP CORS Allowed Origins"`

	// Sets the HTTP CORS Access-Control-Allow-Headers header
	AllowedHeaders []string `mapstructure:"cors_allowed_headers" jsonschema:"title=HTTP CORS Allowed Headers"`

	// Enables debug logs for CORS
	DebugCORS bool `mapstructure:"cors_debug" jsonschema:"title=Log CORS"`

	// Sets the HTTP Cache-Control header
	CacheControl string `mapstructure:"cache_control" jsonschema:"title=Enable Cache-Control"`

	Auth Auth `jsonschema:"title=Authentication"`

	// Database configuration
	DB Database `mapstructure:"-" json:"-" yaml:"-" jsonschema:"-"`

	// MCP (Model Context Protocol) server configuration
	MCP MCPConfig `mapstructure:"mcp" jsonschema:"title=MCP Configuration"`

	// Server-side GraphJin discovery/answer agent configuration
	Agent AgentConfig `mapstructure:"agent" jsonschema:"title=GraphJin Agent Configuration"`

	// Verified reviewer groups for the shared Inbox.
	ReviewRoutes []ReviewRoute `mapstructure:"review_routes" jsonschema:"title=Human review destinations"`

	// Operator-managed identity bindings for one-off background review reads.
	ReviewDelegations []ReviewDelegation `mapstructure:"review_delegations" jsonschema:"title=External identities eligible for background review reads"`

	// Persistent agent memory recalled into every agent run
	Memory MemoryConfig `mapstructure:"memory" jsonschema:"title=Agent Memory"`

	// Redis configuration
	Redis RedisConfig `mapstructure:"redis" jsonschema:"title=Redis Configuration"`

	// Coordinated database discovery cache in memory.
	DiscoveryCache DiscoveryCacheConfig `mapstructure:"discovery_cache" jsonschema:"title=Discovery Cache Configuration"`

	// Catalog retrieval configuration.
	CatalogSearch CatalogSearchConfig `mapstructure:"catalog_search" jsonschema:"title=Catalog Search Configuration"`

	// Runtime event configuration
	RuntimeEvents RuntimeEventsConfig `mapstructure:"runtime_events" jsonschema:"title=Runtime Events Configuration"`

	// Response caching configuration
	Caching CachingConfig `mapstructure:"caching" jsonschema:"title=Caching Configuration"`

	// Multipart upload configuration (graphql-multipart-request-spec)
	Uploads UploadsConfig `mapstructure:"uploads" jsonschema:"title=Multipart Uploads"`

	// Built-in OIDC login that mints local JWTs for the CLI / MCP client
	AuthLogin AuthLogin `mapstructure:"auth_login" jsonschema:"title=Built-in Login (OIDC)"`
}

// AuthLogin configures the built-in OIDC sign-in flow that issues local JWTs
// for `deeporg cli` / `deeporg mcp` clients. When Enabled, the service
// registers /api/v1/auth/* endpoints implementing RFC 8628 device-code flow
// against a generic OIDC identity provider.
type AuthLogin struct {
	// Enable the built-in login flow
	Enabled bool `jsonschema:"title=Enable Built-in Login,default=false"`

	// TTL of issued local JWTs (default: 720h = 30 days)
	TokenTTL time.Duration `mapstructure:"token_ttl" jsonschema:"title=Issued Token TTL"`

	// Issuer value stamped onto every locally-minted JWT. Must match
	// `auth.jwt.issuer` if that is set.
	Issuer string `jsonschema:"title=JWT Issuer Claim"`

	// Audience value stamped onto every locally-minted JWT. Must match
	// `auth.jwt.audience` if that is set. Defaults to "graphjin-cli".
	Audience string `jsonschema:"title=JWT Audience Claim"`

	// AudienceGraphjin is a convenience shortcut: when true, the issued JWT's
	// `aud` claim is set to the canonical value "graphjin-cli". Saves having
	// to remember / type the magic string. Mutually exclusive with Audience.
	AudienceGraphjin bool `mapstructure:"audience_graphjin" jsonschema:"title=Use GraphJin Default Audience (graphjin-cli)"`

	// OIDC identity provider used to authenticate humans.
	OIDC AuthLoginOIDC `jsonschema:"title=OIDC Provider"`
}

// AuthLoginOIDC configures a generic OIDC identity provider for AuthLogin.
type AuthLoginOIDC struct {
	// OIDC issuer URL — discovery happens at
	// <issuer_url>/.well-known/openid-configuration
	IssuerURL string `mapstructure:"issuer_url" jsonschema:"title=OIDC Issuer URL,example=https://accounts.google.com"`

	// Registered OAuth client ID / secret for this GraphJin deployment.
	ClientID     string `mapstructure:"client_id" jsonschema:"title=OAuth Client ID"`
	ClientSecret string `mapstructure:"client_secret" jsonschema:"title=OAuth Client Secret"`

	// Scopes requested. Defaults to ["openid","email","profile"].
	Scopes []string `jsonschema:"title=Requested Scopes"`

	// Optional post-authentication allow-lists. If both are empty, any verified
	// identity is accepted.
	AllowedEmails  []string `mapstructure:"allowed_emails" jsonschema:"title=Allowed Email Addresses"`
	AllowedDomains []string `mapstructure:"allowed_domains" jsonschema:"title=Allowed Email Domains"`
}

// Database configuration
type Database struct {
	ConnString string `mapstructure:"connection_string" jsonschema:"title=Connection String"`
	Type       string `jsonschema:"title=Type,enum=postgres,enum=mysql,enum=mariadb,enum=mssql,enum=sqlite,enum=oracle,enum=mongodb,enum=snowflake,enum=bigquery,enum=redshift,enum=databricks,enum=cassandra,enum=clickhouse,enum=codesql"`
	Host       string `jsonschema:"title=Host"`
	Port       uint16 `jsonschema:"title=Port"`
	DBName     string `jsonschema:"title=Database Name"`
	User       string `jsonschema:"title=User"`
	Password   string `jsonschema:"title=Password"`
	Schema     string `jsonschema:"title=Postgres Schema"`

	// File path for SQLite databases
	Path string `jsonschema:"title=File Path (SQLite)"`

	// Size of database connection pool
	PoolSize int `mapstructure:"pool_size" jsonschema:"title=Connection Pool Size"`

	// Max number of active database connections allowed
	MaxConnections int `mapstructure:"max_connections" jsonschema:"title=Maximum Connections"`

	// Max time after which idle database connections are closed
	MaxConnIdleTime time.Duration `mapstructure:"max_connection_idle_time" jsonschema:"title=Connection Idel Time"`

	// Max time after which database connections are not reused
	MaxConnLifeTime time.Duration `mapstructure:"max_connection_life_time" jsonschema:"title=Connection Life Time"`

	// Database ping timeout is used for db health checking
	PingTimeout time.Duration `mapstructure:"ping_timeout" jsonschema:"title=Healthcheck Ping Timeout"`

	// Set up an secure TLS encrypted database connection
	EnableTLS bool `mapstructure:"enable_tls" jsonschema:"title=Enable TLS"`

	// Required for TLS. For example with Google Cloud SQL it's
	// <gcp-project-id>:<cloud-sql-instance>
	ServerName string `mapstructure:"server_name" jsonschema:"title=TLS Server Name"`

	// PEM material resolved from the installation database.
	ServerCert string `mapstructure:"server_cert" jsonschema:"title=Server Certificate"`

	// PEM material resolved from the installation database.
	ClientCert string `mapstructure:"client_cert" jsonschema:"title=Client Certificate"`

	// PEM material resolved from the installation database.
	ClientKey string `mapstructure:"client_key" jsonschema:"title=Client Key"`

	// MSSQL: disable TLS encryption (default: true in go-mssqldb)
	Encrypt *bool `mapstructure:"encrypt" jsonschema:"title=MSSQL Encrypt"`

	// MSSQL: trust server certificate without validation
	TrustServerCertificate *bool `mapstructure:"trust_server_certificate" jsonschema:"title=MSSQL Trust Server Certificate"`

	// Snowflake key pair authentication (PKCS#8 PEM format).
	// Generate key: openssl genrsa 2048 | openssl pkcs8 -topk8 -inform PEM -out rsa_key.p8
	PrivateKeyPEM   string `mapstructure:"private_key_pem" jsonschema:"title=Private Key PEM (Snowflake)"`
	CredentialsJSON string `mapstructure:"credentials_json" jsonschema:"title=Service account JSON (BigQuery)"`
	KeyPassphrase   string `mapstructure:"key_passphrase" jsonschema:"title=Key Passphrase (Snowflake)"`

	// Cassandra / Amazon Keyspaces consistency level (default LOCAL_QUORUM).
	Consistency string `mapstructure:"consistency" jsonschema:"title=Cassandra Consistency Level"`
}

// RateLimiter sets the API rate limits
type RateLimiter struct {
	// The number of events per second
	Rate float64 `jsonschema:"title=Connection Rate"`

	// Bucket a burst of at most 'bucket' number of events
	Bucket int `jsonschema:"title=Bucket Size"`

	// The header that contains the client ip
	IPHeader string `mapstructure:"ip_header" jsonschema:"title=IP From HTTP Header,example=X-Forwarded-For"`
}

// MCPConfig configures the Model Context Protocol (MCP) server
// MCP enables AI assistants to interact with GraphJin via function calling
//
// Transport is implicit based on context:
// - CLI (`deeporg mcp`) uses stdio transport for Claude Desktop and CLI clients
// - HTTP service uses SSE/HTTP transport at /api/v1/mcp endpoint
//
// Authentication:
// - HTTP transport uses the same auth as GraphQL/REST (JWT, headers, etc.)
// - Stdio transport uses env vars (GRAPHJIN_USER_ID, GRAPHJIN_USER_ROLE) or config values
type MCPConfig struct {
	// Disable the MCP server.
	Disable bool `mapstructure:"disable" jsonschema:"title=Disable MCP Server,default=false"`

	// OAuth exposes standards-compatible authorization discovery for remote MCP clients.
	OAuth MCPOAuthConfig `mapstructure:"oauth" jsonschema:"title=MCP OAuth Configuration"`

	// Allow mutation operations via raw MCP GraphQL execution.
	AllowMutations bool `mapstructure:"allow_mutations" jsonschema:"title=Allow Mutations,default=false"`

	// Allow dynamic GraphQL queries over MCP subject to source permissions.
	AllowRawQueries bool `mapstructure:"allow_raw_queries" jsonschema:"title=Allow Raw Queries,default=false"`

	// IncludeToolsWithAgent keeps the low-level MCP tools (query_catalog,
	// graphql_help, execute_saved_query, execute_graphql, validate_where_clause,
	// schema tools) registered even when the ask_graphjin_agent tool is enabled.
	// Set false to make the agent the only front-door tool.
	IncludeToolsWithAgent bool `mapstructure:"include_tools_with_agent" jsonschema:"title=Include MCP Tools With Agent,description=DeepORG includes tools by default"`

	// Default user ID for stdio transport (CLI). Can be overridden by GRAPHJIN_USER_ID env var.
	StdioUserID string `mapstructure:"stdio_user_id" jsonschema:"title=Stdio User ID"`

	// Default user role for stdio transport (CLI). Can be overridden by GRAPHJIN_USER_ROLE env var.
	StdioUserRole string `mapstructure:"stdio_user_role" jsonschema:"title=Stdio User Role"`

	// Run in MCP-only mode - disables GraphQL, REST saved-query API, WebUI, and OpenAPI endpoints.
	// Health check and MCP endpoints remain available.
	Only bool `mapstructure:"only" jsonschema:"title=MCP Only Mode,default=false"`

	// CursorCacheTTL in seconds for cursor ID cache (default: 1800 = 30 min)
	// Cursors are cached to allow short numeric IDs for LLM-friendly pagination
	CursorCacheTTL int `mapstructure:"cursor_cache_ttl" jsonschema:"title=Cursor Cache TTL,default=1800"`

	// CursorCacheSize max entries for in-memory cursor cache fallback (default: 10000)
	CursorCacheSize int `mapstructure:"cursor_cache_size" jsonschema:"title=Cursor Cache Size,default=10000"`

	// AllowSchemaReload enables the MCP reload_schema tool for manual schema refresh
	// Useful when user adds tables and wants immediate discovery without waiting for poll
	AllowSchemaReload bool `mapstructure:"allow_schema_reload" jsonschema:"title=Allow Schema Reload,default=false"`

	// AllowSchemaUpdates enables MCP tools to preview and apply database schema changes (DDL)
	// Uses GraphJin DDL (db.ddl) format.
	AllowSchemaUpdates bool `mapstructure:"allow_schema_updates" jsonschema:"title=Allow Schema Updates,default=false"`

	// AllowWorkflowUpdates enables workflow writes through gj_workflow.
	// Saved workflows are discoverable via workflow catalog items. Execution
	// through gj_workflow_execution is controlled by normal read_only table/source
	// configuration because it is an insert-shaped managed mutation.
	AllowWorkflowUpdates bool `mapstructure:"allow_workflow_updates" jsonschema:"title=Allow Workflow Updates,default=false"`

	// AllowDevTools enables advanced introspection MCP tools (explain_query, explore_relationships, audit_role_permissions).
	// These expose SQL, relationship graphs, and role permissions — useful for development/debugging.
	AllowDevTools bool `mapstructure:"allow_dev_tools" jsonschema:"title=Allow Dev Tools,default=false"`

	// DefaultDBAllowed when true allows configuring and discovering system/default
	// databases (e.g. postgres, mysql, master). Default: false
	DefaultDBAllowed bool `mapstructure:"default_db_allowed" jsonschema:"title=Allow Default Databases,default=false"`

	// WorkflowTimeout in seconds for JavaScript workflow execution.
	// Workflows that exceed this duration are interrupted. Default: 5
	WorkflowTimeout int `mapstructure:"workflow_timeout" jsonschema:"title=Workflow Timeout (seconds),default=5"`

	// ConfigUpdateTimeout in seconds bounds a gj_config mutation or an
	// update_current_config call. An update that changes an API source
	// rediscovers every database source, which on a large schema takes as
	// long as a restart. Default: 3600
	ConfigUpdateTimeout int `mapstructure:"config_update_timeout" jsonschema:"title=Config Update Timeout (seconds),default=3600"`
}

type AgentConfig = gjagent.Config

// MCPOAuthConfig configures standards-compatible OAuth discovery and token
// handling for hosted MCP HTTP clients.
type MCPOAuthConfig struct {
	// Enable OAuth metadata/challenge support for the MCP HTTP endpoint.
	Enabled bool `mapstructure:"enabled" jsonschema:"title=Enable MCP OAuth,default=false"`

	// Mode selects the authorization-server strategy: builtin uses auth_login
	// to run an authorization-code + PKCE flow; external advertises the
	// configured AuthorizationServers and validates bearer tokens via auth.jwt.
	Mode string `mapstructure:"mode" jsonschema:"title=MCP OAuth Mode,enum=builtin,enum=external"`

	// Resource is the expected OAuth audience/resource value. Defaults to the
	// public /api/v1/mcp URL for the incoming request.
	Resource string `mapstructure:"resource" jsonschema:"title=MCP OAuth Resource"`

	// Issuer is the authorization server issuer. In builtin mode it defaults to
	// the public origin of the incoming request.
	Issuer string `mapstructure:"issuer" jsonschema:"title=MCP OAuth Issuer"`

	// AuthorizationServers are advertised by protected-resource metadata in
	// external mode. Defaults to Issuer when empty.
	AuthorizationServers []string `mapstructure:"authorization_servers" jsonschema:"title=MCP OAuth Authorization Servers"`

	// Scopes advertised and accepted by the MCP authorization server.
	Scopes []string `mapstructure:"scopes" jsonschema:"title=MCP OAuth Scopes"`

	// DynamicClientRegistration exposes RFC 7591 registration in builtin mode.
	DynamicClientRegistration bool `mapstructure:"dynamic_client_registration" jsonschema:"title=Enable MCP OAuth Dynamic Client Registration,default=true"`

	// ClientIDMetadataDocuments lets clients use CIMD URLs instead of DCR.
	ClientIDMetadataDocuments bool `mapstructure:"client_id_metadata_documents" jsonschema:"title=Enable MCP OAuth Client ID Metadata Documents,default=true"`

	// AccessTokenTTL controls builtin-mode access token lifetime.
	AccessTokenTTL time.Duration `mapstructure:"access_token_ttl" jsonschema:"title=MCP OAuth Access Token TTL"`

	// RefreshTokenTTL controls builtin-mode refresh token lifetime.
	RefreshTokenTTL time.Duration `mapstructure:"refresh_token_ttl" jsonschema:"title=MCP OAuth Refresh Token TTL"`
}

// RedisConfig configures Redis connection
type RedisConfig struct {
	// Redis connection URL (e.g., redis://localhost:6379/0)
	URL string `mapstructure:"url" jsonschema:"title=Redis URL"`
}

// DiscoveryCacheConfig configures service-owned schema discovery generations.
// Enabled is a pointer so an embedded Go configuration can distinguish an
// omitted value (enabled) from an explicit false.
type DiscoveryCacheConfig struct {
	// Enabled starts GraphJin Service from validated schema snapshots and
	// moves schema refreshes onto the coordinated generation path.
	Enabled *bool `mapstructure:"enabled" jsonschema:"title=Enable Discovery Cache,default=true"`

	// Path stores immutable full schema snapshots, manifests, activation
	// receipts, and semantic indexes. The namespace is process-local.
	Path string `mapstructure:"path" jsonschema:"title=Discovery Cache Path,default=.graphjin/discovery"`

	// RefreshInterval controls background live-schema checks after startup.
	RefreshInterval time.Duration `mapstructure:"refresh_interval" jsonschema:"title=Discovery Refresh Interval,default=5m"`

	// StartupWait bounds cold follower and explicit refresh activation waits.
	StartupWait time.Duration `mapstructure:"startup_wait" jsonschema:"title=Discovery Startup Wait,default=2m"`

	// RetainGenerations is the number of activated generations kept when the
	// cache supports deletion.
	RetainGenerations int `mapstructure:"retain_generations" jsonschema:"title=Retained Discovery Generations,default=2"`
}

func (c DiscoveryCacheConfig) enabled() bool {
	return c.Enabled == nil || *c.Enabled
}

// OrganizationMetricConfig defines the approval scope, never a calculation.
type OrganizationMetricConfig struct {
	Name  string   `mapstructure:"name" jsonschema:"title=Shared metric name,required"`
	Teams []string `mapstructure:"teams" jsonschema:"title=Teams whose publishers must agree,required,minItems=2"`
}

// MemoryConfig configures agent memory: short personal or team facts stored as
// memory artifacts and recalled into each agent run. Recall ranks with the
// catalog_search.semantic embedder when it is enabled and falls back to
// keyword overlap otherwise.
type MemoryConfig struct {
	OrganizationMetrics       []OrganizationMetricConfig `mapstructure:"organization_metrics" jsonschema:"title=Metrics eligible for organization defaults"`
	MetricPublishers          []MetricPublisherConfig    `mapstructure:"metric_publishers" jsonschema:"title=Groups allowed to publish metric defaults for their teams"`
	MetricSuggestionThreshold int                        `mapstructure:"metric_suggestion_threshold" jsonschema:"title=Independent contributors per team suggestion,default=3,minimum=2"`
	MetricTeams               []string                   `mapstructure:"metric_teams" jsonschema:"title=Eligible group claims for metric contributions,description=An empty list allows all verified groups"`
	Enabled                   bool                       `mapstructure:"enabled" jsonschema:"title=Enable Agent Memory,description=Enabled when artifacts are enabled"`
	RecallLimit               int                        `mapstructure:"recall_limit" jsonschema:"title=Recalled Memories Per Run,default=5"`
	MaxPerOwner               int                        `mapstructure:"max_per_owner" jsonschema:"title=Max Memories Per Owner,default=200"`
}

// A publisher must belong to both groups. A business role or a matching
// account alone is never an endorsement grant.
type MetricPublisherConfig struct {
	Team  string `mapstructure:"team" jsonschema:"title=Team whose defaults may be published,required"`
	Group string `mapstructure:"group" jsonschema:"title=Verified publisher group,required"`
}

func (c MemoryConfig) effectiveMaxPerOwner() int {
	if c.MaxPerOwner <= 0 {
		return 200
	}
	return c.MaxPerOwner
}

// CatalogSearchConfig configures catalog retrieval extensions.
type CatalogSearchConfig struct {
	Semantic SemanticCatalogSearchConfig `mapstructure:"semantic" jsonschema:"title=Semantic Catalog Search"`
}

// SemanticCatalogSearchConfig configures the service-owned Ax embedding layer.
type SemanticCatalogSearchConfig struct {
	// Enabled adds Ax-backed semantic recall to the lexical catalog baseline.
	Enabled bool `mapstructure:"enabled" jsonschema:"title=Enable Semantic Catalog Search,default=false"`

	// Provider is the Ax embedding provider name.
	Provider string `mapstructure:"provider" jsonschema:"title=Embedding Provider,default=openai"`

	// EmbeddingModel is required when semantic search is enabled and forms part
	// of the persisted embedding-space fingerprint.
	EmbeddingModel string `mapstructure:"embedding_model" jsonschema:"title=Embedding Model"`

	// APIKeyEnv names the environment variable containing the provider key.
	APIKeyEnv string `mapstructure:"api_key_env" jsonschema:"title=Embedding API Key Environment Variable,default=OPENAI_API_KEY"`

	// BaseURL optionally overrides the provider endpoint and forms part of the
	// persisted embedding-space fingerprint.
	BaseURL string `mapstructure:"base_url" jsonschema:"title=Embedding Provider Base URL"`

	// Dimensions selects tiny (768), small (1536), medium (3072), or the
	// provider-native default. Named sizes are validated strictly.
	Dimensions string `mapstructure:"dimensions" jsonschema:"title=Embedding Dimensions,default=small,enum=tiny,enum=small,enum=medium,enum=default"`
}

func (c SemanticCatalogSearchConfig) dimensionCount() (int, bool, error) {
	switch strings.ToLower(strings.TrimSpace(c.Dimensions)) {
	case "", "small":
		return 1536, true, nil
	case "tiny":
		return 768, true, nil
	case "medium":
		return 3072, true, nil
	case "default":
		return 0, false, nil
	default:
		return 0, false, fmt.Errorf("catalog_search.semantic.dimensions must be tiny, small, medium, or default")
	}
}

func normalizeDiscoveryAndSemanticConfig(c *Config) error {
	if c == nil {
		return nil
	}
	d := &c.DiscoveryCache
	if strings.TrimSpace(d.Path) == "" {
		d.Path = ".graphjin/discovery"
	}
	if d.RefreshInterval <= 0 {
		d.RefreshInterval = 5 * time.Minute
	}
	if d.StartupWait <= 0 {
		d.StartupWait = 2 * time.Minute
	}
	if d.RetainGenerations <= 0 {
		d.RetainGenerations = 2
	}

	sem := &c.CatalogSearch.Semantic
	if strings.TrimSpace(sem.Provider) == "" {
		sem.Provider = "openai"
	}
	if strings.TrimSpace(sem.APIKeyEnv) == "" {
		sem.APIKeyEnv = "OPENAI_API_KEY"
	}
	if strings.TrimSpace(sem.Dimensions) == "" {
		sem.Dimensions = "tiny"
	}
	if _, _, err := sem.dimensionCount(); err != nil {
		return err
	}
	if sem.Enabled && strings.TrimSpace(sem.EmbeddingModel) == "" {
		return fmt.Errorf("catalog_search.semantic.embedding_model is required when semantic search is enabled")
	}
	return nil
}

// RuntimeEventsConfig configures bounded agentic runtime observability rows.
type RuntimeEventsConfig struct {
	// MaxEvents is the maximum number of recent event rows retained.
	MaxEvents int `mapstructure:"max_events" jsonschema:"title=Runtime Event Limit,default=1000"`

	// TTLSeconds controls how long event rows are retained.
	TTLSeconds int `mapstructure:"ttl_seconds" jsonschema:"title=Runtime Event TTL Seconds,default=86400"`
}

// UploadsConfig configures the multipart-form upload endpoint following
// the graphql-multipart-request-spec
// (https://github.com/jaydenseric/graphql-multipart-request-spec).
//
// When Enabled, /api/v1/graphql accepts multipart/form-data POSTs in
// addition to application/json. Files are then either:
//
//  1. Inlined as base64 into the variable at its declared path
//     (default — Storage is empty):
//
//     { filename, content_type, size, data (base64) }
//
//  2. Streamed to a configured filesystem table (Storage="avatars"),
//     with the variable replaced by the resulting object metadata:
//
//     { key, content_type, size, url, etag, modified_at }
//
// Mode 2 keeps large bodies out of the GraphQL request/response and
// lets mutations write a single JSONB column whose value is a stable,
// queryable file reference.
type UploadsConfig struct {
	// Enable multipart/form-data parsing on /api/v1/graphql
	Enabled bool `mapstructure:"enabled" jsonschema:"title=Enable Uploads,default=false"`

	// MaxSize is the per-request multipart body limit in bytes.
	// Defaults to 25 MB when zero.
	MaxSize int64 `mapstructure:"max_size" jsonschema:"title=Max Upload Size (bytes),default=26214400"`

	// AllowedMIME, when non-empty, restricts the accepted content types.
	// Glob patterns are supported: "image/*", "application/pdf".
	AllowedMIME []string `mapstructure:"allowed_mime" jsonschema:"title=Allowed MIME Types"`

	// Storage names a file source to stream uploads into. When
	// empty, uploads use inline base64. When set, files
	// are written to the backend and the variable becomes the object
	// metadata instead of inlined data.
	Storage string `mapstructure:"storage" jsonschema:"title=Filesystem Table for Streaming"`

	// StorageKeyPrefix is prepended to the backend key for every
	// uploaded file. Useful for namespacing by tenant or role.
	// Example: "avatars/{date}/" — the {date} marker is substituted
	// at request time with YYYY/MM/DD.
	StorageKeyPrefix string `mapstructure:"storage_key_prefix" jsonschema:"title=Storage Key Prefix"`
}

// CachingConfig configures response caching
// Caching is enabled by default using in-memory LRU cache
// Configure redis.url to use Redis for distributed caching
// Responses are cached with automatic invalidation when mutations modify related tables
type CachingConfig struct {
	// Disable response caching (caching is enabled by default)
	Disable bool `mapstructure:"disable" jsonschema:"title=Disable Caching,default=false"`

	// Default TTL for cached responses in seconds (hard TTL)
	TTL int `mapstructure:"ttl" jsonschema:"title=Cache TTL,default=3600"`

	// Soft TTL for stale-while-revalidate in seconds (0 = disabled)
	FreshTTL int `mapstructure:"fresh_ttl" jsonschema:"title=Fresh TTL for SWR,default=300"`

	// Tables to exclude from caching
	ExcludeTables []string `mapstructure:"exclude_tables" jsonschema:"title=Exclude Tables"`
}

// NewConfig decodes one in-memory YAML or JSON settings document. Files and
// arbitrary environment keys cannot contribute configuration.
func NewConfig(config, format string) (*Config, error) {
	switch strings.ToLower(format) {
	case "", "yaml", "yml":
	case "json":
		if !json.Valid([]byte(config)) {
			return nil, fmt.Errorf("invalid JSON configuration")
		}
	default:
		return nil, fmt.Errorf("unsupported configuration format %q", format)
	}
	settings, err := parseStoredConfig(config)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		return nil, fmt.Errorf("expected a settings object")
	}
	if mode := os.Getenv("GJ_MODE"); mode != "" && mode != modeAgentic {
		return nil, fmt.Errorf("unsupported mode %q", mode)
	}
	if err := rejectLegacyEnvironment(); err != nil {
		return nil, err
	}
	if err := applyConfigEnv(settings); err != nil {
		return nil, err
	}
	c := &Config{parsedConfig: true, explicitSettings: map[string]bool{}}
	for key := range settings {
		if strings.Contains(key, ".") || strings.ToLower(key) != key {
			return nil, fmt.Errorf("expected a lowercase settings section, got %q", key)
		}
	}
	c.markExplicit("", settings)
	if err := validateRemovedMCPSettings(c); err != nil {
		return nil, err
	}
	if err := rejectRemovedProductionSettings(c); err != nil {
		return nil, err
	}
	for _, key := range []string{"env", "inherits", "mock_db", "enable_schema", "enable_introspection", "seed_file", "config_path", "artifacts.globals_path", "workflows.path", "disable_allow_list", "allow_list", "reload_on_config_change", "secrets.keystore", "update_saved_queries", "remove_saved_queries", "agent.api_key_file", "agent.response_format", "mcp.allow_config_updates", "artifacts.source", "auth.development"} {
		if c.settingExplicit(key) || removedSettingEnvPresent(strings.ToUpper(strings.ReplaceAll(key, ".", "_"))) {
			return nil, fmt.Errorf("%s was removed in DeepORG 4. Use database settings and account permissions", key)
		}
	}
	c.applyDefaults()
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result: c, ErrorUnused: true, WeaklyTypedInput: true,
		MatchName:  func(key, field string) bool { return key == strings.ToLower(field) },
		DecodeHook: mapstructure.ComposeDecodeHookFunc(mapstructure.StringToTimeDurationHookFunc(), mapstructure.DecodeHookFuncType(strictCapabilityMap)),
	})
	if err != nil {
		return nil, err
	}
	if err := decoder.Decode(settings); err != nil {
		return nil, fmt.Errorf("failed to decode config: %w", err)
	}
	if _, ok := c.Core.System.Capabilities["config.write"]; ok {
		return nil, fmt.Errorf("system.capabilities.config.write was removed")
	}
	if err := normalizeConfigMode(c); err != nil {
		return nil, err
	}
	applyRuntimeModeDefaults(c)
	if err := normalizeAgentConfig(c); err != nil {
		return nil, err
	}
	if err := normalizeDiscoveryAndSemanticConfig(c); err != nil {
		return nil, err
	}
	c.webUIExplicit = c.settingExplicit("web_ui")
	return c, nil
}

func validateRemovedMCPSettings(v *Config) error {
	if v == nil {
		return nil
	}
	if v.settingExplicit("agent.sampling") || removedSettingEnvPresent("AGENT_SAMPLING") {
		return fmt.Errorf("agent.sampling was removed: configure GraphJin-owned agent.provider, agent.model, and agent.api_key_env credentials")
	}
	if v.settingExplicit("artifacts.auto_init") || removedSettingEnvPresent("ARTIFACTS_AUTO_INIT") {
		return fmt.Errorf("artifacts.auto_init was removed. DeepORG creates its store tables automatically")
	}
	if v.settingExplicit("mcp.allow_workflow_execution") || removedSettingEnvPresent("MCP_ALLOW_WORKFLOW_EXECUTION") {
		return fmt.Errorf("mcp.allow_workflow_execution was removed. Use workflows.capabilities.execute")
	}
	if v.settingExplicit("mcp.legacy_discovery") || removedSettingEnvPresent("MCP_LEGACY_DISCOVERY") {
		return fmt.Errorf("mcp.legacy_discovery was removed. Use gj_catalog and gj_workflow_execution")
	}
	if v.settingExplicit("mcp.http_stateful") || removedSettingEnvPresent("MCP_HTTP_STATEFUL") {
		return fmt.Errorf("mcp.http_stateful was removed: GraphJin now serves modern stateless and legacy stateful MCP automatically at the same endpoint")
	}
	return nil
}

func removedSettingEnvPresent(suffix string) bool {
	_, ok := os.LookupEnv("GJ_" + suffix)
	return ok
}

func (c *Config) markExplicit(prefix string, settings map[string]any) {
	for key, value := range settings {
		name := prefix + strings.ToLower(key)
		c.explicitSettings[name] = true
		if section, ok := value.(map[string]any); ok {
			c.markExplicit(name+".", section)
		}
	}
}

// Capability names such as catalog.read are literal map keys. Reject
// ambiguous nested spellings and non-boolean values.
func strictCapabilityMap(from, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeOf(map[string]bool{}) {
		return data, nil
	}
	if fields, ok := data.(map[string]any); ok {
		for name, value := range fields {
			if _, ok := value.(bool); !ok || strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("capability %q must be true or false", name)
			}
		}
	}
	return data, nil
}

func (c *Config) settingExplicit(key string) bool {
	return c != nil && c.explicitSettings[key]
}

// UsesManagedArtifactStore reports whether user data will be kept in the installation store.
func (c *Config) UsesManagedArtifactStore() bool {
	return c.managedArtifactStore && c.Core.Artifacts.Enabled && c.Core.Artifacts.Source == ""
}

// Parsed DeepORG configs enable the agent and its store unless explicitly disabled.
// Directly constructed Go configs retain literal feature settings.
func applyRuntimeModeDefaults(c *Config) {
	if c == nil || !c.parsedConfig {
		return
	}

	if !c.settingExplicit("artifacts.enabled") {
		c.Core.Artifacts.Enabled = true
	}
	c.managedArtifactStore = c.Core.Artifacts.Enabled && c.Core.Artifacts.Source == ""

	if !c.settingExplicit("watches.enabled") {
		c.Core.Watches.Enabled = c.Core.Artifacts.Enabled
	}
	if c.Core.Watches.Enabled && !c.settingExplicit("watches.runner") {
		c.Core.Watches.Runner = "all"
	}
	if !c.settingExplicit("tasks.enabled") {
		c.Core.Tasks.Enabled = c.Core.Artifacts.Enabled
	}
	if !c.settingExplicit("threads.enabled") {
		c.Core.Threads.Enabled = c.Core.Artifacts.Enabled
	}
	if !c.settingExplicit("memory.enabled") {
		c.Memory.Enabled = c.Core.Artifacts.Enabled
	}

	if !c.settingExplicit("agent.enabled") {
		c.Agent.Enabled = true
	}
	if !c.settingExplicit("agent.lead.enabled") {
		c.Agent.Lead.Enabled = c.Agent.Enabled
	}
	if !c.settingExplicit("mcp.include_tools_with_agent") {
		c.MCP.IncludeToolsWithAgent = true
	}
}

func rejectRemovedProductionSettings(v *Config) error {
	if v.settingExplicit("production") || removedSettingEnvPresent("PRODUCTION") {
		return fmt.Errorf("DeepORG 4 removed the production switch. Remove production and configure sources and access rules")
	}
	if v.settingExplicit("disable_production_security") || removedSettingEnvPresent("DISABLE_PRODUCTION_SECURITY") {
		return fmt.Errorf("DeepORG 4 removed disable_production_security. Configure access on each source")
	}
	return nil
}

func normalizeConfigMode(c *Config) error {
	if c == nil {
		return nil
	}
	if c.Core.Sources == nil {
		c.Core.Sources = []core.SourceConfig{}
	}
	switch strings.ToLower(strings.TrimSpace(c.Core.Mode)) {
	case "", modeAgentic:
		c.Core.Mode = modeAgentic
	default:
		return fmt.Errorf("unsupported mode %q: DeepORG 4 only runs in agentic mode. Review source access", c.Core.Mode)
	}
	if c.parsedConfig && (c.Core.Artifacts.Source != "" || removedSettingEnvPresent("ARTIFACTS_SOURCE")) {
		return fmt.Errorf("artifacts.source was removed. DeepORG keeps artifacts in the installation database")
	}
	return nil
}

func normalizeAgentConfig(c *Config) error {
	if c == nil {
		return nil
	}
	if err := validateReviewDelegations(c); err != nil {
		return err
	}
	if err := validateReviewRoutes(c.ReviewRoutes); err != nil {
		return err
	}
	if c.Memory.MetricSuggestionThreshold < 2 {
		return fmt.Errorf("memory.metric_suggestion_threshold must be at least 2")
	}
	for i, grant := range c.Memory.MetricPublishers {
		if !validMetricGroup(grant.Team) || !validMetricGroup(grant.Group) || strings.EqualFold(grant.Team, grant.Group) {
			return fmt.Errorf("memory.metric_publishers[%d] needs distinct team and group names", i)
		}
	}
	if err := validateOrganizationMetrics(c.Memory); err != nil {
		return err
	}
	if err := gjagent.ValidateStructuredOutputMode(c.Agent.StructuredOutputMode); err != nil {
		return err
	}
	if err := gjagent.ValidateServiceTier(c.Agent.ServiceTier); err != nil {
		return err
	}
	if err := gjagent.ValidateSampling(c.Agent.Temperature, c.Agent.TopP); err != nil {
		return err
	}
	if err := c.Agent.RateLimit.Validate(); err != nil {
		return err
	}
	if err := c.Agent.Selection.Validate(); err != nil {
		return err
	}
	if err := c.Agent.ValidateLead(); err != nil {
		return err
	}
	if err := gjagent.ValidateWriteApproval(c.Agent.WriteApproval); err != nil {
		return err
	}
	if err := gjagent.ValidateAutonomy(c.Agent.Autonomy); err != nil {
		return err
	}
	if err := c.Agent.Budgets.Validate(); err != nil {
		return err
	}
	if err := validateServiceIdentity(c); err != nil {
		return err
	}
	if ttl := strings.TrimSpace(c.Agent.WriteApprovalTTL); ttl != "" {
		if d, err := time.ParseDuration(ttl); err != nil || d <= 0 {
			return fmt.Errorf("agent.write_approval_ttl must be a positive duration such as 24h, got %q", ttl)
		}
	}
	if strings.TrimSpace(c.Agent.WriteApproval) == gjagent.WriteApprovalRequired && c.Agent.Enabled && !c.Core.Artifacts.Enabled {
		return fmt.Errorf("agent.write_approval: required needs the artifact store (artifacts.enabled) to hold proposals")
	}
	// Conversations and what they carry are lead features: with the lead off
	// the worker answers single questions and nothing else.
	if !c.Agent.Lead.Enabled {
		for _, key := range []string{"threads.enabled", "memory.enabled"} {
			if c.settingExplicit(key) && ((key == "threads.enabled" && c.Core.Threads.Enabled) || (key == "memory.enabled" && c.Memory.Enabled)) {
				return fmt.Errorf("%s requires agent.lead.enabled", key)
			}
		}
	}
	c.Agent.StructuredOutputMode = gjagent.EffectiveStructuredOutputMode(c.Agent.StructuredOutputMode)
	c.Agent.ServiceTier = gjagent.EffectiveServiceTier(c.Agent.ServiceTier)
	return nil
}

func (c *Config) applyDefaults() {
	c.HostPort = "0.0.0.0:8080"
	c.WebUI = true
	c.LogLevel, c.LogFormat = "info", "auto"
	c.DefaultBlock = true
	c.CatalogSearch.Semantic.Dimensions = "small"
	c.MCP.CursorCacheTTL, c.MCP.CursorCacheSize = 1800, 10000
	oauth := &c.MCP.OAuth
	oauth.Mode = "external"
	oauth.Scopes = []string{"mcp"}
	oauth.DynamicClientRegistration, oauth.ClientIDMetadataDocuments = true, true
	oauth.AccessTokenTTL, oauth.RefreshTokenTTL = time.Hour, 720*time.Hour
	c.Memory.MetricSuggestionThreshold = defaultMetricSuggestionThreshold
	c.Agent.Provider, c.Agent.APIKeyEnv, c.Agent.ServiceTier = "openai", "OPENAI_API_KEY", "auto"
	c.Agent.MaxSteps, c.Agent.TimeoutSeconds = 8, 50
	c.Agent.SeedLimit, c.Agent.CatalogDefaultLimit = 40, 20
	c.Agent.Selection = gjagent.SelectionConfig{Mode: "both", StartupBudgetMS: 2000, Concurrency: 4, ContextBytes: 98304}
	c.Core.Artifacts.Schema, c.Core.Artifacts.PollSeconds = "_graphjin", 15
	c.Caching.TTL, c.Caching.FreshTTL = 3600, 300
	c.AuthLogin.TokenTTL, c.AuthLogin.Audience = 720*time.Hour, "graphjin-cli"
}

// Only these operational overrides can affect a parsed document. In particular
// a process environment cannot add sources or grant access to a table.
var configEnvKeys = []string{
	"agent.api_key_env",
	"agent.base_url",
	"agent.enabled",
	"agent.lead.api_key_env",
	"agent.lead.base_url",
	"agent.lead.enabled",
	"agent.lead.model",
	"agent.lead.provider",
	"agent.lead.reasoning",
	"agent.max_steps",
	"agent.model",
	"agent.provider",
	"agent.rate_limit.requests_per_minute",
	"agent.rate_limit.tokens_per_minute",
	"agent.reasoning",
	"agent.selection.api_key_env",
	"agent.selection.base_url",
	"agent.selection.concurrency",
	"agent.selection.context_bytes",
	"agent.selection.enabled",
	"agent.selection.mode",
	"agent.selection.model",
	"agent.selection.provider",
	"agent.selection.reviews",
	"agent.selection.startup_budget_ms",
	"agent.service_tier",
	"agent.show_thoughts",
	"agent.structured_output_mode",
	"agent.temperature",
	"agent.timeout_seconds",
	"agent.top_p",
	"agent.write_approval",
	"agent.write_approval_ttl",
	"artifacts.enabled",
	"catalog_search.semantic.api_key_env",
	"catalog_search.semantic.base_url",
	"catalog_search.semantic.dimensions",
	"catalog_search.semantic.embedding_model",
	"catalog_search.semantic.enabled",
	"catalog_search.semantic.provider",
	"default_limit",
	"discovery_cache.enabled",
	"discovery_cache.path",
	"discovery_cache.refresh_interval",
	"discovery_cache.retain_generations",
	"discovery_cache.startup_wait",
	"mcp.include_tools_with_agent",
	"tasks.enabled",
	"watches.enabled",
	"watches.runner",
	"web_ui",
}

func applyConfigEnv(settings map[string]any) error {
	for _, key := range configEnvKeys {
		value := os.Getenv("GJ_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_")))
		if value == "" {
			continue
		}
		current := settings
		parts := strings.Split(key, ".")
		for _, part := range parts[:len(parts)-1] {
			if _, exists := current[part]; !exists {
				current[part] = map[string]any{}
			}
			child, ok := current[part].(map[string]any)
			if !ok {
				return fmt.Errorf("expected an object for %s", part)
			}
			current = child
		}
		current[parts[len(parts)-1]] = value
	}
	return nil
}

// AbsolutePath returns the absolute path of the file
func (c *Config) AbsolutePath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.DataDir, p)
}

func (c *Config) rateLimiterEnable() bool {
	return c.RateLimiter.Rate > 0 && c.RateLimiter.Bucket > 0
}

// ShouldUseJSONLogs returns true if logs should be in JSON format.
func (c *Config) ShouldUseJSONLogs() bool {
	return c.LogFormat == "json"
}

func validateServiceIdentity(c *Config) error {
	id := c.Agent.ServiceIdentity
	userID, role := strings.TrimSpace(id.UserID), strings.TrimSpace(id.Role)
	if userID == "" && role == "" {
		return nil
	}
	if userID == "" || role == "" {
		return fmt.Errorf("agent.service_identity needs both user_id and role")
	}
	if strings.EqualFold(role, "anon") {
		return fmt.Errorf("agent.service_identity.role cannot be anon")
	}
	if !configuredBackgroundRole(c, role) {
		return fmt.Errorf("agent.service_identity.role %q is not a configured role", role)
	}
	return nil
}

func configuredBackgroundRole(c *Config, role string) bool {
	if strings.EqualFold(role, "anon") || trustedWatchOwnerRole(role, true) != role {
		return false
	}
	if strings.EqualFold(role, "user") {
		return true
	}
	for _, configured := range c.Core.Roles {
		if strings.EqualFold(strings.TrimSpace(configured.Name), role) {
			return true
		}
	}
	admins := c.Core.EffectiveIdentityConfig().AdminRoles
	if len(admins) == 0 {
		admins = []string{"admin"}
	}
	for _, admin := range admins {
		if strings.EqualFold(strings.TrimSpace(admin), role) {
			return true
		}
	}
	return false
}

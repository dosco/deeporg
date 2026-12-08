package serv

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// DatabaseConnection represents a single database server connection for list_databases
type DatabaseConnection struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Host      string   `json:"host"`
	Databases []string `json:"databases"`
	Active    bool     `json:"active"`
	Error     string   `json:"error,omitempty"`
}

// ListDatabasesResult is the response from list_databases
type ListDatabasesResult struct {
	Connections    []DatabaseConnection `json:"connections"`
	TotalDatabases int                  `json:"total_databases"`
}

// DiscoveredDatabase represents a database found during discovery
type DiscoveredDatabase struct {
	Type          string         `json:"type"`
	Host          string         `json:"host,omitempty"`
	Port          int            `json:"port,omitempty"`
	FilePath      string         `json:"file_path,omitempty"`
	CandidateID   string         `json:"candidate_id,omitempty"`
	Rank          int            `json:"rank,omitempty"`
	Confidence    string         `json:"confidence,omitempty"`
	Reasons       []string       `json:"reasons,omitempty"`
	NextActions   []string       `json:"next_actions,omitempty"`
	ProbeStatus   string         `json:"probe_status_code,omitempty"`
	Source        string         `json:"source"`
	Status        string         `json:"status"`
	Databases     []string       `json:"databases,omitempty"`
	AuthStatus    string         `json:"auth_status,omitempty"`
	AuthUser      string         `json:"auth_user,omitempty"`
	AuthError     string         `json:"auth_error,omitempty"`
	DockerInfo    *DockerDBInfo  `json:"docker_info,omitempty"`
	ConfigSnippet map[string]any `json:"config_snippet"`
}

// DockerDBInfo holds Docker container details for a discovered database
type DockerDBInfo struct {
	ContainerID   string `json:"container_id"`
	ContainerName string `json:"container_name"`
	Image         string `json:"image"`
	Ports         string `json:"ports"`
}

// DiscoverResult is the top-level response structure
type DiscoverResult struct {
	Databases    []DiscoveredDatabase `json:"databases"`
	Summary      DiscoverSummary      `json:"summary"`
	DockerStatus string               `json:"docker_status"`
	Next         *NextGuidance        `json:"next,omitempty"`
}

// DiscoverSummary summarizes the discovery scan
type DiscoverSummary struct {
	TotalFound     int      `json:"total_found"`
	DatabaseTypes  []string `json:"database_types"`
	ScanDurationMs int64    `json:"scan_duration_ms"`
}

// DiscoverTarget is an explicit host target to probe (local or remote).
type DiscoverTarget struct {
	Type             string `json:"type,omitempty"`
	Host             string `json:"host"`
	Port             int    `json:"port,omitempty"`
	SourceLabel      string `json:"source_label,omitempty"`
	User             string `json:"user,omitempty"`
	Password         string `json:"password,omitempty"`
	DBName           string `json:"dbname,omitempty"`
	ConnectionString string `json:"connection_string,omitempty"`
}

// =============================================================================
// Connection Probing
// =============================================================================

// probeMongoDB connects to MongoDB and lists database names
func probeMongoDB(connString string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(connString))
	if err != nil {
		return nil, err
	}
	defer client.Disconnect(ctx) //nolint:errcheck

	if err := client.Ping(ctx, nil); err != nil {
		return nil, err
	}

	names, err := client.ListDatabaseNames(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	return names, nil
}

// buildProbeConnString builds a driver name and connection string for probing
func buildProbeConnString(dbType, host string, port int, filePath, user, password, source, dbName string) (string, string) {
	switch dbType {
	case "postgres":
		return buildPostgresProbeConn(host, port, user, password, source, dbName)
	case "mysql", "mariadb":
		return buildMySQLProbeConn(host, port, user, password, source, dbName)
	case "mssql":
		if port == 0 {
			port = 1433
		}
		connString := fmt.Sprintf("sqlserver://%s:%s@%s:%d?encrypt=disable",
			url.PathEscape(user), url.PathEscape(password), host, port)
		if dbName != "" {
			connString += "&database=" + url.QueryEscape(dbName)
		}
		return "sqlserver", connString
	case "oracle":
		if port == 0 {
			port = 1521
		}
		dbPath := "/"
		if dbName != "" {
			dbPath = "/" + dbName
		}
		connString := fmt.Sprintf("oracle://%s:%s@%s:%d%s",
			user, password, host, port, dbPath)
		return "oracle", connString
	case "sqlite":
		return "sqlite", filePath
	default:
		return "", ""
	}
}

// buildPostgresProbeConn builds a pgx connection for probing
func buildPostgresProbeConn(host string, port int, user, password, source, dbName string) (string, string) {
	if port == 0 {
		port = 5432
	}

	dbPath := "/"
	if dbName != "" {
		dbPath = "/" + url.PathEscape(dbName)
	}

	var connStr string
	if source == "unix_socket" {
		// host is the socket path; extract directory
		socketDir := filepath.Dir(host)
		connStr = fmt.Sprintf("postgres://%s:%s@%s?host=%s&port=%d&sslmode=disable",
			url.PathEscape(user), url.PathEscape(password), dbPath, url.PathEscape(socketDir), port)
	} else {
		connStr = fmt.Sprintf("postgres://%s:%s@%s:%d%s?sslmode=disable",
			url.PathEscape(user), url.PathEscape(password), host, port, dbPath)
	}

	config, err := pgx.ParseConfig(connStr)
	if err != nil {
		return "", ""
	}

	return "pgx", stdlib.RegisterConnConfig(config)
}

// buildMySQLProbeConn builds a MySQL connection string for probing
func buildMySQLProbeConn(host string, port int, user, password, source, dbName string) (string, string) {
	if port == 0 {
		port = 3306
	}

	var connString string
	if source == "unix_socket" {
		connString = fmt.Sprintf("%s:%s@unix(%s)/%s", user, password, host, dbName)
	} else {
		connString = fmt.Sprintf("%s:%s@tcp(%s:%d)/%s", user, password, host, port, dbName)
	}
	return "mysql", connString
}

// tryConnect opens a database connection and pings it with the given timeout.
// Probe/discovery callers pass a tight budget (e.g. 2s); configured-database
// callers should pass dbConf.PingTimeout (or a cloud-safe default) so cold TLS
// handshakes against remote cloud databases are not cut off prematurely.
func tryConnect(driverName, connString string, timeout time.Duration) (*sql.DB, error) {
	db, err := sql.Open(driverName, connString)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// listDatabaseNames runs the appropriate query to list databases/schemas/tables
func listDatabaseNames(db *sql.DB, dbType string) ([]string, error) {
	var query string
	switch dbType {
	case "postgres":
		query = "SELECT datname FROM pg_database WHERE datistemplate = false"
	case "mysql", "mariadb":
		query = "SELECT schema_name FROM information_schema.schemata"
	case "mssql":
		query = "SELECT name FROM sys.databases WHERE database_id > 4"
	case "oracle":
		query = "SELECT username FROM all_users WHERE oracle_maintained = 'N'"
	case "sqlite":
		query = "SELECT name FROM sqlite_master WHERE type='table'"
	case "snowflake":
		query = "SELECT database_name FROM information_schema.databases"
	default:
		return nil, fmt.Errorf("unsupported database type: %s", dbType)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		// For Oracle, fall back to alternate query
		if dbType == "oracle" {
			return listOracleFallback(db)
		}
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// listOracleFallback tries an alternate query for Oracle
func listOracleFallback(db *sql.DB) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	rows, err := db.QueryContext(ctx, "SELECT DISTINCT owner FROM all_tables")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

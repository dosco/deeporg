package serv

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// =============================================================================
// Registration Gating Tests
// =============================================================================

// =============================================================================
// Handler Tests
// =============================================================================

// =============================================================================
// Helper Function Tests
// =============================================================================

// =============================================================================
// Deduplication Tests
// =============================================================================

// =============================================================================
// Response Structure Tests
// =============================================================================

func TestDiscoverResult_JSONStructure(t *testing.T) {
	result := DiscoverResult{
		Databases: []DiscoveredDatabase{
			{
				Type:   "postgres",
				Host:   "localhost",
				Port:   5432,
				Source: "tcp",
				Status: "listening",
				ConfigSnippet: map[string]any{
					"type":     "postgres",
					"host":     "localhost",
					"port":     5432,
					"user":     "postgres",
					"password": "",
					"dbname":   "",
				},
			},
		},
		Summary: DiscoverSummary{
			TotalFound:     1,
			DatabaseTypes:  []string{"postgres"},
			ScanDurationMs: 512,
		},
		DockerStatus: "available",
	}

	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	// Verify it contains expected fields
	text := string(data)
	for _, expected := range []string{
		`"type":"postgres"`,
		`"host":"localhost"`,
		`"port":5432`,
		`"source":"tcp"`,
		`"status":"listening"`,
		`"total_found":1`,
		`"docker_status":"available"`,
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("Expected JSON to contain %s, got: %s", expected, text)
		}
	}
}

// =============================================================================
// Connection Probing Tests
// =============================================================================

func TestBuildProbeConnString_AllTypes(t *testing.T) {
	tests := []struct {
		dbType         string
		host           string
		port           int
		filePath       string
		user           string
		password       string
		source         string
		expectDriver   string
		expectNonEmpty bool
	}{
		{"postgres", "localhost", 5432, "", "postgres", "", "tcp", "pgx", true},
		{"mysql", "localhost", 3306, "", "root", "", "tcp", "mysql", true},
		{"mariadb", "localhost", 3306, "", "root", "", "tcp", "mysql", true},
		{"mssql", "localhost", 1433, "", "sa", "", "tcp", "sqlserver", true},
		{"oracle", "localhost", 1521, "", "system", "", "tcp", "oracle", true},
		{"sqlite", "", 0, "/tmp/test.db", "", "", "file", "sqlite", true},
		{"snowflake", "localhost", 0, "", "", "", "tcp", "", false},
		{"unknown", "localhost", 1234, "", "user", "", "tcp", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.dbType, func(t *testing.T) {
			driver, connStr := buildProbeConnString(tt.dbType, tt.host, tt.port, tt.filePath, tt.user, tt.password, tt.source, "")
			if tt.expectNonEmpty {
				if driver != tt.expectDriver {
					t.Errorf("Expected driver %q, got %q", tt.expectDriver, driver)
				}
				if connStr == "" {
					t.Error("Expected non-empty connection string")
				}
			} else {
				if driver != "" || connStr != "" {
					t.Errorf("Expected empty driver/connStr for %s, got %q/%q", tt.dbType, driver, connStr)
				}
			}
		})
	}
}

func TestBuildProbeConnString_UnixSocket(t *testing.T) {
	t.Run("postgres unix socket", func(t *testing.T) {
		driver, connStr := buildProbeConnString("postgres", "/tmp/.s.PGSQL.5432", 5432, "", "postgres", "", "unix_socket", "")
		if driver != "pgx" {
			t.Errorf("Expected driver pgx, got %q", driver)
		}
		if connStr == "" {
			t.Error("Expected non-empty connection string for postgres unix socket")
		}
	})

	t.Run("mysql unix socket", func(t *testing.T) {
		driver, connStr := buildProbeConnString("mysql", "/tmp/mysql.sock", 3306, "", "root", "", "unix_socket", "")
		if driver != "mysql" {
			t.Errorf("Expected driver mysql, got %q", driver)
		}
		if !strings.Contains(connStr, "unix(/tmp/mysql.sock)") {
			t.Errorf("Expected unix socket path in conn string, got %q", connStr)
		}
	})
}

func TestBuildProbeConnString_MSSQLSpecialChars(t *testing.T) {
	driver, connStr := buildProbeConnString("mssql", "localhost", 1433, "", "sa", "P@ss!word", "tcp", "")
	if driver != "sqlserver" {
		t.Errorf("Expected driver sqlserver, got %q", driver)
	}
	// url.PathEscape encodes ! but not @
	if !strings.Contains(connStr, "P@ss%21word") {
		t.Errorf("Expected URL-encoded password in conn string, got %q", connStr)
	}
}

func TestListDatabaseNames_SQLite(t *testing.T) {
	// Create a temp SQLite database with tables
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.sqlite3")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open SQLite: %v", err)
	}

	_, err = db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)")
	if err != nil {
		db.Close()
		t.Fatalf("Failed to create table: %v", err)
	}
	_, err = db.Exec("CREATE TABLE orders (id INTEGER PRIMARY KEY, total REAL)")
	if err != nil {
		db.Close()
		t.Fatalf("Failed to create table: %v", err)
	}

	names, err := listDatabaseNames(db, "sqlite")
	db.Close()

	if err != nil {
		t.Fatalf("listDatabaseNames failed: %v", err)
	}

	if len(names) < 2 {
		t.Fatalf("Expected at least 2 tables, got %d: %v", len(names), names)
	}

	found := make(map[string]bool)
	for _, n := range names {
		found[n] = true
	}
	if !found["users"] {
		t.Error("Expected 'users' table in results")
	}
	if !found["orders"] {
		t.Error("Expected 'orders' table in results")
	}
}

func TestDiscoverResult_JSONWithProbeFields(t *testing.T) {
	result := DiscoverResult{
		Databases: []DiscoveredDatabase{
			{
				Type:       "postgres",
				Host:       "localhost",
				Port:       5432,
				Source:     "tcp",
				Status:     "listening",
				AuthStatus: "ok",
				AuthUser:   "postgres",
				Databases:  []string{"myapp", "myapp_test"},
				ConfigSnippet: map[string]any{
					"type": "postgres",
					"host": "localhost",
					"port": 5432,
					"user": "postgres",
				},
			},
		},
		Summary: DiscoverSummary{
			TotalFound:     1,
			DatabaseTypes:  []string{"postgres"},
			ScanDurationMs: 100,
		},
		DockerStatus: "available",
	}

	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("Failed to marshal: %v", err)
	}

	text := string(data)
	for _, expected := range []string{
		`"auth_status":"ok"`,
		`"auth_user":"postgres"`,
		`"databases":["myapp","myapp_test"]`,
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("Expected JSON to contain %s, got: %s", expected, text)
		}
	}

	// Verify omitempty works - auth_error should not be present
	if strings.Contains(text, "auth_error") {
		t.Error("Expected auth_error to be omitted when empty")
	}
}

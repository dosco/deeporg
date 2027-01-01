package serv

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// The ordinary package suite uses SQLite. Remote tests start their own
// disposable server. Never accept a database URL here, since some tests
// deliberately damage the destination.
type testStoreServer struct {
	kind, addr string
	admin      *sql.DB
	container  string
}

func startTestStoreServer(t *testing.T) testStoreServer {
	t.Helper()
	return startTestStoreServerFor(t, os.Getenv("GJ_TEST_CHAT_DB"))
}

func startTestStoreServerFor(t *testing.T, kind string) testStoreServer {
	t.Helper()
	s := testStoreServer{kind: kind}
	var image, port, catalog, password string
	switch s.kind {
	case "", "sqlite":
		return testStoreServer{kind: "sqlite"}
	case "postgres":
		image, port, catalog, password = "postgres:15", "5432", "postgres", "POSTGRES_PASSWORD"
	case "mysql", "mariadb":
		image = map[string]string{"mysql": "mysql:8.0", "mariadb": "mariadb:10.11"}[s.kind]
		port, catalog, password = "3306", "mysql", "MYSQL_ROOT_PASSWORD"
	default:
		t.Fatalf("unknown GJ_TEST_CHAT_DB %q", s.kind)
	}
	out, err := exec.CommandContext(t.Context(), "docker", "run", "-d", "--rm",
		"-p", "127.0.0.1::"+port, "-e", password+"=crash-test", image).Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("starting %s: %v: %s", image, err, exit.Stderr)
		}
		t.Fatalf("starting %s: %v", image, err)
	}
	id := strings.TrimSpace(string(out))
	s.container = id
	t.Cleanup(func() {
		// Forced removal also needs -v to delete the image's anonymous data volume.
		if out, err := exec.Command("docker", "rm", "-f", "-v", id).CombinedOutput(); err != nil {
			t.Errorf("remove %s: %v: %s", image, err, out)
		}
	})
	out, err = exec.CommandContext(t.Context(), "docker", "port", id, port+"/tcp").CombinedOutput()
	if err != nil {
		t.Fatalf("port of %s: %v: %s", image, err, out)
	}
	s.addr = strings.TrimSpace(string(out))
	s.admin = s.open(t, s.dsn(catalog, false))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for {
		if err = s.admin.PingContext(ctx); err == nil {
			break
		}
		if ctx.Err() != nil {
			log, _ := exec.Command("docker", "logs", "--tail", "25", id).CombinedOutput()
			t.Fatalf("%s not ready: %v\n%s", image, err, log)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return s
}

func (s testStoreServer) dsn(name string, restricted bool) string {
	switch s.kind {
	case "sqlite":
		return "file:" + name + ".db?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	case "postgres":
		user := "postgres"
		if restricted {
			user = "sales_writer"
		}
		return "postgres://" + user + ":crash-test@" + s.addr + "/" + name + "?sslmode=disable"
	default:
		user := "root"
		if restricted {
			user = "sales_writer"
		}
		return user + ":crash-test@tcp(" + s.addr + ")/" + name
	}
}

func (s testStoreServer) open(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	driverName := s.kind
	if driverName == "mariadb" {
		driverName = "mysql"
	}
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func crashExec(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, q := range statements {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func (s testStoreServer) create(t *testing.T, name string) *sql.DB {
	t.Helper()
	if s.kind != "sqlite" {
		crashExec(t, s.admin, "CREATE DATABASE "+name)
	}
	return s.open(t, s.dsn(name, false))
}

// Parent and child processes use the same pair of databases. Only
// store-receipt puts the order in the installation transaction itself.
type crashDatabases struct {
	testStoreServer
	store, sales string
}

func (s testStoreServer) databases(dir, window string) crashDatabases {
	suffix := strings.ReplaceAll(window, "-", "_")
	d := crashDatabases{s, "inst_" + suffix, "sales_" + suffix}
	if s.kind == "sqlite" {
		d.store, d.sales = filepath.Join(dir, "installation"), filepath.Join(dir, "sales")
	}
	if window == "store-receipt" {
		d.sales = d.store
	}
	return d
}

func (d crashDatabases) provision(t *testing.T, window string) (*sql.DB, *sql.DB) {
	t.Helper()
	db := d.create(t, d.store)
	sales := db
	if d.sales != d.store {
		sales = d.create(t, d.sales)
	}
	id := map[string]string{"sqlite": "INTEGER", "postgres": "SERIAL", "mysql": "INTEGER AUTO_INCREMENT", "mariadb": "INTEGER AUTO_INCREMENT"}[d.kind]
	field := "status TEXT"
	if window == liveLoadWindow {
		// Distinct references are inputs, not new values of an enum-like status.
		field = "order_ref INTEGER"
	}
	crashExec(t, sales, "CREATE TABLE sales_orders(id "+id+" PRIMARY KEY,"+field+" NOT NULL)")
	if window == "unconfirmed-write" {
		// The source permits the order but cannot provision a receipt.
		switch d.kind {
		case "sqlite":
			crashExec(t, sales, "CREATE VIEW _graphjin_chat_receipts AS SELECT 1 AS unrelated")
		case "postgres":
			crashExec(t, sales, "CREATE ROLE sales_writer LOGIN PASSWORD 'crash-test'",
				"GRANT SELECT,INSERT ON sales_orders TO sales_writer",
				"GRANT USAGE,SELECT ON SEQUENCE sales_orders_id_seq TO sales_writer")
		default:
			crashExec(t, sales, "CREATE USER 'sales_writer'@'%' IDENTIFIED BY 'crash-test'",
				"GRANT SELECT,INSERT ON "+d.sales+".sales_orders TO 'sales_writer'@'%'")
		}
	}
	return db, sales
}

func (d crashDatabases) source(name, dsn string) core.SourceConfig {
	src := core.SourceConfig{Name: name, Kind: "database", Type: d.kind, Access: core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated}}
	if d.kind == "sqlite" {
		src.Path = dsn
	} else {
		src.ConnString = dsn
	}
	return src
}

func (d crashDatabases) query(q string) string {
	for _, name := range []string{"threads", "runs", "messages", "run_events", "agent_usage", "auth_sessions", chatCleanupTable, "chat_receipts"} {
		q = strings.ReplaceAll(q, "{"+name+"}", artifactTableName(d.kind, defaultStoreSchema, name))
	}
	return (&sqlAuthStore{dbType: d.kind}).q(q)
}

// A server can finish a statement even after its client dies. Pause before
// handing the acknowledgement to the installation driver, after the source
// DELETE has committed. The parent independently checks both databases.
// Only the cleanup child uses this connector. SQLite uses a real trigger.
type crashAckConnector struct {
	base    driver.Driver
	dsn     string
	fixture crashFixture
}

func (c crashAckConnector) Driver() driver.Driver { return c.base }
func (c crashAckConnector) Connect(_ context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return crashAckConn{conn, c.fixture}, nil
}

type crashAckConn struct {
	driver.Conn
	fixture crashFixture
}

func (c crashAckConn) before(q string) {
	if strings.Contains(q, chatCleanupTable) && strings.Contains(strings.ToUpper(q), "DELETE FROM") {
		c.fixture.beforeCleanupAck()
	}
}
func (c crashAckConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.before(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
func (c crashAckConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.before(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

// Interrupt the source after the installation database stages the exact
// response, before the driver receives COMMIT. The server rolls back both
// the order and the receipt transition on disconnect.
type crashSourceTx struct {
	driver.Tx
	fixture crashFixture
}

func (c crashAckConn) Begin() (driver.Tx, error) {
	tx, err := c.Conn.Begin()
	if err != nil || c.fixture.window != "before-commit" {
		return tx, err
	}
	return crashSourceTx{tx, c.fixture}, nil
}

func (tx crashSourceTx) Commit() error {
	tx.fixture.block("before-commit")
	return tx.Tx.Commit()
}

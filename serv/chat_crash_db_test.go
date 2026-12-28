package serv

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The ordinary package suite uses SQLite. Remote tests start their own
// disposable server. Never accept a database URL here, since some tests
// deliberately damage the destination.
type testStoreServer struct {
	kind, addr string
	admin      *sql.DB
}

func startTestStoreServer(t *testing.T) testStoreServer {
	t.Helper()
	s := testStoreServer{kind: os.Getenv("GJ_TEST_CHAT_DB")}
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
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-f", id).CombinedOutput(); err != nil {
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

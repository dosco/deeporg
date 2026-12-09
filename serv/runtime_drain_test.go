package serv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func replaceMainDatabase(t *testing.T, ms *mcpServer, path string) {
	t.Helper()
	res, err := ms.handleUpdateCurrentConfig(context.Background(), newToolRequest(map[string]any{
		"databases": map[string]any{
			"main": map[string]any{"type": "sqlite", "path": path},
		},
	}))
	if err != nil {
		t.Fatalf("update config: %v", err)
	}
	assertToolSuccess(t, res)
}

func waitUntilClosed(t *testing.T, ping func() error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for ping() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the replaced connection was not closed after its last request finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConfigApplyKeepsReplacedConnectionOpenForRequestsStillRunning(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)

	// A request that started before the apply and read the connection.
	release := ms.service.useRuntime()
	oldDB := ms.service.dbs()["main"]

	replaceMainDatabase(t, ms, replacementPath)

	if ms.service.dbs()["main"] == oldDB {
		t.Fatal("the apply did not replace the connection")
	}
	if err := oldDB.Ping(); err != nil {
		t.Fatalf("the connection a running request uses was closed under it: %v", err)
	}
	var one int
	if err := oldDB.QueryRow("SELECT 1").Scan(&one); err != nil {
		t.Fatalf("a running request could not query its connection after the apply: %v", err)
	}

	release()
	waitUntilClosed(t, oldDB.Ping)
}

func TestShutdownClosesConnectionsKeptForRunningRequests(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)

	release := ms.service.useRuntime()
	defer release()
	oldDB := ms.service.dbs()["main"]
	replaceMainDatabase(t, ms, replacementPath)

	ms.service.flushRetiredRuntimes()
	if err := oldDB.Ping(); err == nil {
		t.Fatal("shutdown left a replaced connection open")
	}
}

func TestEveryRequestCountsAsARuntimeUser(t *testing.T) {
	svc := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: &Config{}})
	hs := &HttpService{}
	hs.Store(svc)
	users := svc.runtime().users

	var during int
	handler := withRuntimeUse(hs, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		users.mu.Lock()
		during = users.n
		users.mu.Unlock()
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	users.mu.Lock()
	after := users.n
	users.mu.Unlock()
	if during != 1 || after != 0 {
		t.Fatalf("users during the request = %d, after = %d; want 1 and 0", during, after)
	}
}

func TestRetiredRuntimeWithNoUsersClosesAtOnce(t *testing.T) {
	svc := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: &Config{}})
	closed := false
	svc.closeWhenIdle(svc.runtime(), func() { closed = true })
	if !closed {
		t.Fatal("a runtime nothing is using was not closed right away")
	}
}

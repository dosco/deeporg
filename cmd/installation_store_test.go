package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.uber.org/zap/zapcore"
)

func installationStoreURL(t *testing.T, kind string) string {
	t.Helper()
	if kind == "sqlite" {
		return filepath.Join(t.TempDir(), "store.db")
	}
	if testing.Short() {
		t.Skip("needs Docker")
	}
	if kind == "postgres" {
		u, _ := startStorePostgres(t)
		return u
	}
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx := t.Context()
	req := testcontainers.ContainerRequest{
		Image:        map[string]string{"mysql": "mysql:8.0", "mariadb": "mariadb:10.11"}[kind],
		ExposedPorts: []string{"3306/tcp"},
		Env:          map[string]string{"MYSQL_ROOT_PASSWORD": "temporary-root", "MYSQL_DATABASE": "installation", "MYSQL_USER": "deeporg", "MYSQL_PASSWORD": "p@ss:word"},
		WaitingFor:   wait.ForLog("port: 3306").WithStartupTimeout(2 * time.Minute),
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{ContainerRequest: req, Started: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Terminate(context.Background()) })
	host, err := c.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := c.MappedPort(ctx, "3306/tcp")
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s://deeporg:p%%40ss%%3Aword@%s/installation?tls=false", kind, net.JoinHostPort(host, port.Port()))
}

func TestInstallationStoreBackends(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres", "mysql", "mariadb"} {
		t.Run(kind, func(t *testing.T) {
			store := installationStoreURL(t, kind)
			t.Setenv(startStoreEnv, store)
			t.Setenv(startSecretKeyEnv, "installation-store-test-secret-0123456789")
			t.Setenv("DEEPORG_SETUP_TOKEN", "store-setup-test")
			sc, err := loadStartConfig()
			if err != nil {
				t.Fatal(err)
			}
			if sc.Store != store {
				t.Fatal("database address was changed")
			}
			if err := sc.storeWritable(); err != nil {
				t.Fatal(err)
			}
			if kind != "sqlite" {
				var wg sync.WaitGroup
				for range 3 {
					wg.Go(func() {
						if _, err := serv.StoredConfigVersion(t.Context(), store); err != nil {
							t.Error(err)
						}
					})
				}
				wg.Wait()
				if t.Failed() {
					return
				}
			}
			boot := func() (string, func()) {
				t.Helper()
				conf, err := loadStartFlowConfig(sc)
				if err != nil {
					t.Fatal(err)
				}
				hs, err := serv.NewGraphJinService(conf, serv.OptionSetLogOutput(zapcore.AddSync(&lockedBuffer{})))
				if err != nil {
					t.Fatal(err)
				}
				mux := http.NewServeMux()
				if err := hs.Attach(mux); err != nil {
					hs.Close()
					t.Fatal(err)
				}
				server := httptest.NewServer(mux)
				stop := sync.OnceFunc(func() { server.Close(); hs.Close() })
				t.Cleanup(stop)
				return server.URL, stop
			}
			base, stop := boot()
			status, body, cookie := accountsPost(t, base+"/api/v1/setup/admin", "", map[string]any{"token": "store-setup-test", "email": "owner@example.com", "password": "strong test password"})
			if status != http.StatusOK || cookie == "" {
				t.Fatalf("setup: %d %s", status, body)
			}
			stop()
			version, err := serv.StoredConfigVersion(t.Context(), store)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := serv.ReadStoredConfig(t.Context(), store, sc.sealKey())
			if err != nil {
				t.Fatal(err)
			}
			if doc == "" {
				doc = "{}"
			}
			current, err := serv.WriteStoredConfigIfVersion(t.Context(), store, sc.sealKey(), doc, version)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = serv.WriteStoredConfigIfVersion(t.Context(), store, sc.sealKey(), doc, version); err != serv.ErrStoredConfigChanged {
				t.Fatalf("stale revision: %v", err)
			}
			// Two clients applying changes to the same version must have
			// exactly one winner, including on stores with no RETURNING clause.
			results := make(chan error, 2)
			start := make(chan struct{})
			for range 2 {
				go func() {
					<-start
					_, err := serv.WriteStoredConfigIfVersion(t.Context(), store, sc.sealKey(), doc, current)
					results <- err
				}()
			}
			close(start)
			a, b := <-results, <-results
			if !((a == nil && b == serv.ErrStoredConfigChanged) || (b == nil && a == serv.ErrStoredConfigChanged)) {
				t.Fatalf("competing config writes: %v, %v", a, b)
			}
			base, stop = boot()
			if body := accountsGraphQL(t, base, cookie, `mutation { gj_task(insert:{goal:"survive a restart"}) {id status} }`); !strings.Contains(body, `"status":"open"`) {
				t.Fatal(clip(body))
			}
			stop()
			base, stop = boot()
			defer stop()
			if body := accountsGraphQL(t, base, cookie, `query { gj_task {goal} }`); !strings.Contains(body, "survive a restart") {
				t.Fatal(clip(body))
			}
			// Probe valid columns on the physical tables. An unknown field or
			// a SQLite-style prefix on PostgreSQL would also cause an error.
			for _, table := range []struct{ name, fields string }{
				{"auth_sessions", "kind id data"},
				{"workspace_members", "id account_id user_id"},
				{"installation_sources", "source_name sealed_source"},
				{"compiler_permission_rules", "source_name sealed_rule"},
				{"chat_receipt_cleanup", "id proof"},
			} {
				root := "_graphjin_" + table.name
				if kind == "postgres" {
					root = table.name + ` @schema(name: "_graphjin")`
				}
				body := accountsGraphQL(t, base, cookie, `query { `+root+` { `+table.fields+` } }`)
				var result struct {
					Data   map[string]json.RawMessage `json:"data"`
					Errors []json.RawMessage          `json:"errors"`
				}
				if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Errors) == 0 {
					t.Fatalf("expected a GraphQL refusal for %s", root)
				}
				for _, value := range result.Data {
					if string(value) != "null" {
						t.Fatalf("private root %s returned data", root)
					}
				}
			}
		})
	}
}

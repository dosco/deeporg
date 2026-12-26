package serv

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/auth/v4"
	core "github.com/dosco/graphjin/core/v4"
	"go.uber.org/zap"
	_ "modernc.org/sqlite"
)

func newSecuredTestHandler(t *testing.T) http.Handler {
	t.Helper()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.sqlite3")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
	})

	for _, stmt := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)`,
		`INSERT INTO users (id, name) VALUES (1, 'Ada')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	logger := zap.NewNop()
	fs := &fixtureAssets{}
	coreConf := core.Config{
		Sources: []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "authenticated"}}},
	}
	gj, err := core.NewGraphJin(&coreConf, db,
		core.OptionSetSchemaCache(fs),
		core.OptionSetDatabases(map[string]*sql.DB{core.DefaultDBName: db}))
	if err != nil {
		t.Fatalf("create test GraphJin: %v", err)
	}

	t.Cleanup(func() { gj.Close() })
	svc := seedRuntime(&graphjinService{

		log:  logger.Sugar(),
		zlog: logger,
	}, runtimeSnapshot{gj: gj, conf: &Config{
		Serv: Serv{
			WebUI:         true,
			Auth:          auth.Auth{Type: "jwt", JWT: auth.JWTConfig{Secret: consoleTestSecret}},
			AuthFailBlock: true,
		},
	}})

	hs := &HttpService{}
	hs.Store(svc)

	router := http.NewServeMux()
	handler, err := routesHandler(hs, router, nil)
	if err != nil {
		t.Fatalf("routes handler: %v", err)
	}

	return handler
}

func TestOpenAPIRouteRequiresAuth(t *testing.T) {
	handler := newSecuredTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth for openapi route, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer "+consoleTestToken(t, map[string]any{"sub": "tester"}))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with auth for openapi route, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPUpgradesDoNotBypassSignIn(t *testing.T) {
	handler := newSecuredTestHandler(t)
	for _, path := range []string{routeGraphQL, routeREST + "someQuery", routeOpenAPI} {
		for _, signed := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("X-Test-Auth", "secret")
			want := http.StatusUnauthorized
			if signed {
				req.Header.Set("Authorization", "Bearer "+consoleTestToken(t, map[string]any{"sub": "tester"}))
				want = http.StatusBadRequest
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("path %s signed %t: got %d, want %d", path, signed, rec.Code, want)
			}
		}
	}
}

func TestMissingVerifierCannotOpenProtectedRoute(t *testing.T) {
	hs := &HttpService{}
	hs.Store(seedRuntime(&graphjinService{}, runtimeSnapshot{conf: &Config{Serv: Serv{AuthFailBlock: true}}}))
	handler := hs.GraphQL(nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, routeGraphQL, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d without a verifier", rec.Code)
	}
}

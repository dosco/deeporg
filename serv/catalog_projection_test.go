package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/openapi"
	jwt "github.com/golang-jwt/jwt/v5"
)

var catalogProjectionQueries = []struct{ name, query string }{
	{"revision", `query { gj_config(id: "current") { catalog_revision } }`},
	{"tables", `query { gj_catalog(where: { kind: { eq: "table" } }, limit: 500) { id name summary } }`},
	{"relationships", `query { gj_catalog(where: { kind: { eq: "relationship" } }, limit: 1000) { id name summary } }`},
	{"count", `query { gj_catalog { count_id } }`},
}

func newCatalogProjectionService(t testing.TB, tables int, enabled bool) *graphjinService {
	t.Helper()
	svc := newArtifactOverlayTestServiceWithOptions(t, nil, core.ArtifactsConfig{
		Enabled: enabled, Source: "main",
	}, func(conf *Config) {
		// Keep connections open so a store probe doesn't reparse the entire
		// SQLite schema on a new connection for each query.
		conf.Core.Sources[0].MaxIdleConns = 2
		db, err := sql.Open("sqlite", conf.Core.Sources[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		columns := []string{"id INTEGER PRIMARY KEY", "user_id INTEGER REFERENCES users(id)"}
		for i := 0; i < 123; i++ {
			columns = append(columns, fmt.Sprintf("field_%03d TEXT", i))
		}
		schema := strings.Join(columns, ", ")
		for i := 0; i < tables; i++ {
			if _, err := tx.Exec(fmt.Sprintf("CREATE TABLE demo_%04d (%s)", i, schema)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	})
	ctx := sourceModeAdminTestContext()
	if svc.artifactStoreForUser(ctx) != enabled {
		t.Fatalf("expected artifacts enabled=%t for caller", enabled)
	}
	if rows, err := svc.userArtifactRows(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("expected empty store, rows=%d err=%v", len(rows), err)
	}
	if rows, ok := svc.systemNanoDB().Snapshot().Rows("main", "gj_catalog"); !ok || len(rows) < tables*125 {
		t.Fatalf("unexpected catalog size %d", len(rows))
	}
	return svc
}

func runCatalogProjectionQuery(t testing.TB, svc *graphjinService, ctx context.Context, query string) json.RawMessage {
	t.Helper()
	res, err := svc.gj().GraphQL(ctx, query, nil, &core.RequestConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("%s: %v", query, res.Errors)
	}
	return res.Data
}

func TestCatalogProjectionEmptyArtifactStore(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("artifacts=%t", enabled), func(t *testing.T) {
			svc := newCatalogProjectionService(t, 8, enabled)
			ctx := sourceModeAdminTestContext()
			snap := svc.systemNanoDB().Snapshot()
			config, _ := snap.Rows("main", "gj_config")
			cards, _ := snap.Rows("main", "gj_catalog")
			svc.invalidateCatalogCache()
			for _, tc := range catalogProjectionQueries {
				t.Run(tc.name, func(t *testing.T) {
					data := runCatalogProjectionQuery(t, svc, ctx, tc.query)
					var got struct {
						Config struct {
							Revision string `json:"catalog_revision"`
						} `json:"gj_config"`
						Catalog []struct {
							ID, Name, Summary string
							Count             int `json:"count_id"`
						} `json:"gj_catalog"`
					}
					if err := json.Unmarshal(data, &got); err != nil {
						t.Fatalf("unexpected result %s: %v", data, err)
					}
					switch tc.name {
					case "revision":
						if got.Config.Revision == "" || got.Config.Revision != config[0]["catalog_revision"] {
							t.Fatalf("unexpected revision %s", data)
						}
					case "count":
						if len(got.Catalog) != 1 || got.Catalog[0].Count != len(cards) {
							t.Fatalf("got %s, want %d cards", data, len(cards))
						}
					default:
						kind := strings.TrimSuffix(tc.name, "s")
						n := 0
						for _, row := range cards {
							if row["kind"] != kind {
								continue
							}
							if n >= len(got.Catalog) || got.Catalog[n].ID != row["id"] || got.Catalog[n].Name != row["name"] || got.Catalog[n].Summary != row["summary"] {
								t.Fatalf("unexpected %s at row %d: %s", kind, n, data)
							}
							n++
						}
						if n == 0 || len(got.Catalog) != n {
							t.Fatalf("expected %d %s rows, got %s", n, kind, data)
						}
					}
				})
			}
			// Detect a full rebuild even when it returns identical JSON.
			svc.catalogMu.Lock()
			defer svc.catalogMu.Unlock()
			if svc.catalogCache != nil || len(svc.contextCatalogCache) != 0 {
				t.Error("empty-store reads rebuilt a catalog snapshot")
			}
		})
	}
}

func TestCatalogProjectionTracksCallerArtifacts(t *testing.T) {
	svc := newArtifactOverlayTestService(t, nil)
	owner := artifactUserCtx("owner")
	other := artifactUserCtx("other")
	check := func(ctx context.Context, want bool) {
		t.Helper()
		data := runCatalogProjectionQuery(t, svc, ctx, `query {
			gj_catalog(where: { kind: { eq: "saved_query" } }) { id }
		}`)
		if strings.Contains(string(data), "saved_query:private_query") != want {
			t.Fatalf("expected visible=%t, got %s", want, data)
		}
	}
	check(owner, false)
	if _, err := svc.saveUserArtifact(owner, artifactKindSavedQuery, "private_query", `query private_query { users { id } }`, nil); err != nil {
		t.Fatal(err)
	}
	check(owner, true)
	check(other, false)
	if err := svc.deleteUserArtifact(owner, artifactKindSavedQuery, "private_query"); err != nil {
		t.Fatal(err)
	}
	check(owner, false)
}

func TestWorkspaceCatalogUsesActiveMembershipWithWarmCache(t *testing.T) {
	svc := newArtifactOverlayTestServiceWithOptions(t, nil, core.ArtifactsConfig{}, func(conf *Config) {
		conf.Core.Roles = []core.Role{{Name: "directory_reader"}}
		conf.Core.Sources[0].Access.Grants = []core.SourceAccessGrant{{
			Role: "directory_reader", Tables: []core.SourceAccessGrantTable{{Name: "users", Columns: []string{"id"}}},
		}}
	})
	authService := testWorkspaceDirectory(t)
	svc.workspaceDirectory = authService.workspaceDirectory
	ctx := externalWorkspaceContext(t, authService, jwt.MapClaims{"iss": "https://id.example", "sub": "casey"})
	principal, _, err := svc.workspaceMemberships(ctx)
	if err != nil || principal.id == 0 {
		t.Fatalf("verified identity: %+v, %v", principal, err)
	}
	directory := svc.workspaceDirectory
	enroll := func(name, role string) int64 {
		t.Helper()
		id, err := directory.create(ctx, principal, name)
		if err != nil {
			t.Fatal(err)
		}
		members, err := directory.memberships(ctx, principal)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := directory.currentPolicy(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		policy.SourceCeiling = map[string]bool{"main": false}
		policy.LabelRoles = []string{role}
		policy.Labels = []workspaceAccessLabel{{ID: "reader", Name: "Reader", Role: role, Sources: map[string]bool{"main": false}}}
		for _, member := range members {
			if member.ID == id {
				policy.Assignments[member.owner()] = "reader"
			}
		}
		if _, err := directory.savePolicy(ctx, id, 0, policy); err != nil {
			t.Fatal(err)
		}
		return id
	}
	limited, full := enroll("Directory", "directory_reader"), enroll("Operations", "user")
	request := func(account int64) (*http.Request, int, bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, routeGraphQL, nil)
		req = req.WithContext(context.WithValue(ctx, workspaceRequestedKey{}, account))
		w := httptest.NewRecorder()
		scoped, ok := svc.authorizeWorkspaceRequest(w, req)
		return scoped, w.Code, ok
	}
	const query = `query { gj_catalog(where: {table_name: {eq: "users"}}, limit: 30) { id column_name } }`
	check := func(account int64, hasTable, hasName bool) context.Context {
		t.Helper()
		req, status, ok := request(account)
		if !ok {
			t.Fatalf("account %d returned HTTP %d", account, status)
		}
		out := string(runCatalogProjectionQuery(t, svc, req.Context(), query))
		if strings.Contains(out, "table:main") != hasTable || strings.Contains(out, `"column_name":"name"`) != hasName {
			role, allowed := svc.gj().DiscoveryRole(req.Context())
			var visibility core.CatalogBuildOptions
			svc.gj().ApplyCatalogVisibility(req.Context(), &visibility)
			t.Fatalf("unexpected catalog for account %d, role %q, allowed %t, hidden columns %v: %s", account, role, allowed, visibility.HiddenColumns, out)
		}
		return req.Context()
	}
	check(full, true, true)
	stale := check(limited, true, false)
	check(full, true, true)
	if ok, err := directory.setMember(ctx, limited, principal.id, "", 0); !ok || err != nil {
		t.Fatalf("revocation: %v", err)
	}
	if _, status, ok := request(limited); ok || status != http.StatusNotFound {
		t.Fatalf("revoked account still reachable: HTTP %d", status)
	}
	if _, err := svc.gj().GraphQL(stale, query, nil, nil); err == nil {
		t.Fatal("a request authorized before revocation could read the warm catalog")
	}
	ms := &mcpServer{service: svc}
	if rows, err := ms.queryCatalogRows(stale, catalogGraphQLQuery{Explain: true}); err != errCatalogAccessChanged || len(rows) != 0 {
		t.Fatalf("MCP discovery accepted a previously authorized request: %v, %v", rows, err)
	}
	check(full, true, true)
	if ok, err := directory.setMember(ctx, limited, principal.id, "member", 0); !ok || err != nil {
		t.Fatalf("re-enrollment: %v", err)
	}
	check(limited, false, false)
	check(full, true, true)
}

func TestCatalogProjectionRespectsCallerVisibility(t *testing.T) {
	svc := newArtifactOverlayTestServiceWithOptions(t, nil, core.ArtifactsConfig{
		Enabled: true, Source: "main",
	}, func(conf *Config) {
		conf.Core.Roles = []core.Role{{Name: "restricted"}}
		conf.Core.Sources = append(conf.Core.Sources, core.SourceConfig{
			Name: "staff", Kind: "api", Access: core.SourceAccessConfig{Read: core.AccessModeAdmin},
			Specs: map[string]openapi.SpecConfig{"staff": {
				BaseURL: "http://127.0.0.1:1",
				Document: `openapi: 3.0.0
info: { title: Staff, version: "1.0" }
paths:
  /reports:
    get:
      operationId: listReports
      responses:
        "200": { description: ok, content: { application/json: { schema: { type: object } } } }
`,
				Operations: map[string]openapi.OperationOverride{"listReports": {ExposeTopLevel: true, ExposeAs: "staff_reports"}},
			}},
		})
		conf.Core.Sources[0].Access.Grants = []core.SourceAccessGrant{{
			Role: "restricted", Tables: []core.SourceAccessGrantTable{{Name: "users", Block: true}},
		}}
	})
	admin := sourceModeAdminTestContext()
	user := sourceModeUserTestContext()
	restricted := context.WithValue(user, core.IdentityRolesKey, []string{"restricted"})
	for _, tc := range []struct {
		ctx               context.Context
		tables, adminOnly bool
	}{{admin, true, true}, {user, true, false}, {restricted, false, false}} {
		// Counts must apply all caller restrictions before folding rows.
		data := runCatalogProjectionQuery(t, svc, tc.ctx, `query {
			tables: gj_catalog(where: {kind: {eq: "table"}, name: {eq: "users"}}) { count_id }
			config: gj_catalog(where: {kind: {eq: "config"}}) { count_id }
			api: gj_catalog(where: {kind: {eq: "api_operation"}}) { count_id }
		}`)
		var got map[string][]struct {
			Count int `json:"count_id"`
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		for root, want := range map[string]bool{"tables": tc.tables, "config": tc.adminOnly, "api": tc.adminOnly} {
			if rows := got[root]; len(rows) != 1 || (rows[0].Count > 0) != want {
				t.Errorf("want %s visible=%t, got %s", root, want, data)
			}
		}
	}

	// Even a visible source may have edges to private operations.
	const edges = `query { gj_catalog(where: {kind: {eq: "source"}}) { id edges_json } }`
	for _, ctx := range []context.Context{admin, user} {
		data := runCatalogProjectionQuery(t, svc, ctx, edges)
		if strings.Contains(string(data), "source-api-operation:") != (ctx == admin) {
			t.Errorf("unexpected source edges for caller: %s", data)
		}
	}
}

func BenchmarkCatalogProjectionEmptyArtifactStore(b *testing.B) {
	for _, tables := range []int{80, 1000} {
		for _, enabled := range []bool{false, true} {
			b.Run(fmt.Sprintf("columns=%d/artifacts=%t", tables*125, enabled), func(b *testing.B) {
				svc := newCatalogProjectionService(b, tables, enabled)
				ctx := sourceModeAdminTestContext()
				for _, tc := range catalogProjectionQueries {
					b.Run(tc.name, func(b *testing.B) {
						runCatalogProjectionQuery(b, svc, ctx, tc.query)
						b.ReportAllocs()
						for b.Loop() {
							runCatalogProjectionQuery(b, svc, ctx, tc.query)
						}
					})
				}
			})
		}
	}
}

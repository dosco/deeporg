package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap"
)

func TestQueryDependencyPilotMatrix(t *testing.T) {
	kinds := []string{"sqlite"}
	if os.Getenv("GJ_TEST_DEPENDENCY_DATABASES") == "1" {
		kinds = append(kinds, "postgres", "mysql", "mariadb")
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			server := startTestStoreServerFor(t, kind)
			for _, backend := range []string{"memory", "redis"} {
				t.Run(backend, func(t *testing.T) { testQueryDependencyPilot(t, server, backend) })
			}
		})
	}
}

func testQueryDependencyPilot(t *testing.T, server testStoreServer, backend string) {
	t.Helper()
	kind := server.kind
	name := "dependency_" + backend
	if kind == "sqlite" {
		name = filepath.Join(t.TempDir(), name)
	}
	db := server.create(t, name)
	crashExec(t, db, "CREATE TABLE orders (id INTEGER PRIMARY KEY, status VARCHAR(32) NOT NULL)",
		"CREATE TABLE inventory (id INTEGER PRIMARY KEY, units INTEGER NOT NULL)",
		"INSERT INTO orders VALUES (1, 'open')", "INSERT INTO inventory VALUES (1, 10)")
	source := core.SourceConfig{Name: "app", Kind: "database", Type: kind, Default: true,
		Access: core.SourceAccessConfig{Read: core.AccessModeAuthenticated, Write: core.AccessModeAuthenticated}}
	if kind == "sqlite" {
		source.Path = name + ".db"
	} else {
		host, port, err := net.SplitHostPort(server.addr)
		if err != nil {
			t.Fatal(err)
		}
		source.Host, source.DBName, source.User, source.Password = host, name, "root", "crash-test"
		source.Port, _ = strconv.Atoi(port)
		if kind == "postgres" {
			source.User = "postgres"
		}
	}
	conf := &Config{Core: core.Config{
		Sources:              []core.SourceConfig{source},
		Artifacts:            core.ArtifactsConfig{Enabled: true, Source: "app"},
		Watches:              core.WatchesConfig{Enabled: true, Runner: "off"},
		CacheTrackingEnabled: true,
	}}
	conf.DataDir = t.TempDir()
	if err := conf.Core.NormalizeSources(); err != nil {
		t.Fatal(err)
	}
	pilot := newDependencyWatchPilot("set-after-insert")
	logger := zap.NewNop()
	s := seedRuntime(&graphjinService{dependencyPilot: pilot, fs: &fixtureAssets{}, configPreviews: newConfigPreviewStore(),
		zlog: logger, log: logger.Sugar(), tracer: otel.Tracer("dependency-pilot-test")},
		runtimeSnapshot{conf: conf, dbs: map[string]*sql.DB{"app": db}})
	if kind == "sqlite" && backend == "memory" {
		if err := migrateStore(t.Context(), db, kind, conf.Core.EffectiveArtifactsConfig().Schema, "workspace"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	var err error
	caching := CachingConfig{TTL: 3600, FreshTTL: 3600}
	if backend == "redis" {
		s.cache, err = NewRedisCache("unix://"+startRedisUnixForTest(t).Options().Addr, caching)
	} else {
		s.cache, err = NewMemoryCache(caching, 128)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.cache.Close() })
	if err := s.initSystemNanoDBBeforeCore(); err != nil {
		t.Fatal(err)
	}
	s.injectInternalStoreRole()
	opts := append(s.buildCoreOptionsFor(s.dbs(), nil), core.OptionSetDBSchemaWatcherDisabled(true))
	gj, err := core.NewGraphJin(s.runtimeCore(), db, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	s.setGJ(gj)

	ctx := artifactUserCtx("user_1")
	const query = `query OpenOrders { orders(where:{status:{eq:"open"}}) { count_id } }`
	const privateName = "private_open_order_count"
	watch, err := insertMetricWatch(t, s, ctx, "dependency_watch", map[string]any{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(watch, "id")
	pilot.watchID = id
	other, err := insertMetricWatch(t, s, ctx, "ordinary_watch", map[string]any{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	loadWatch := func(id string) map[string]any {
		t.Helper()
		row, err := s.internalWatchStoreRow(ctx, id)
		if err != nil || row == nil {
			t.Fatalf("watch %s: %+v, %v", id, row, err)
		}
		return row
	}
	work := metricWatchDependencyWork(loadWatch(id))
	record := func() map[string]any {
		t.Helper()
		row, err := s.dependencyIndexRow(ctx, work)
		if err != nil || row == nil {
			t.Fatalf("watch dependencies: %+v, %v", row, err)
		}
		return row
	}
	now := time.Now().UTC().Truncate(time.Second)
	refresh := func(offset time.Duration) {
		t.Helper()
		if err := s.refreshDependencyWatch(t.Context(), pilot, now.Add(offset)); err != nil {
			t.Fatal(err)
		}
	}
	refresh(0)
	if row := record(); !strings.Contains(stringMapValue(row, "plan_json"), `"table":"orders"`) || stringMapValue(row, "last_probe_at") != "" {
		t.Fatalf("expected the selected watch's initial plan: %+v", row)
	}
	if row, err := s.dependencyIndexRow(ctx, metricWatchDependencyWork(loadWatch(stringMapValue(other, "id")))); err != nil || row != nil {
		t.Fatalf("ordinary watch was indexed: %+v, %v", row, err)
	}

	saved, err := s.saveUserArtifact(ctx, artifactKindSavedQuery, privateName, query, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.executeSavedQueryByName(ctx, privateName, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rawSaved, err := s.internalArtifactStoreRow(ctx, stringMapValue(saved, "id"))
	if err != nil || rawSaved == nil {
		t.Fatalf("saved query storage: %+v, %v", rawSaved, err)
	}
	savedRow, err := s.dependencyIndexRow(ctx, savedQueryDependencyWork(rawSaved, "user"))
	if err != nil || savedRow == nil {
		t.Fatalf("saved query was not indexed: %+v, %v", savedRow, err)
	}
	cacheQuery := func(wantHit bool, wantCount string) {
		t.Helper()
		data, hit := cacheRequestContext(t, ctx, gj, query, nil)
		if hit != wantHit || !strings.Contains(data, wantCount) {
			t.Fatalf("order count: %s, cache hit %t, expected %s and hit %t", data, hit, wantCount, wantHit)
		}
	}
	cacheQuery(false, `"count_id":1`)
	cacheQuery(true, `"count_id":1`)
	if _, err := gj.GraphQL(ctx, `mutation { inventory(id:1, update:{units:12}) { id } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	refresh(time.Second)
	if row := record(); stringMapValue(row, "last_probe_at") != "" {
		t.Fatalf("unrelated table triggered a measurement: %+v", row)
	}

	if _, err := gj.GraphQL(ctx, `mutation { orders(insert:{id:2,status:"open"}) { id } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	cacheQuery(false, `"count_id":2`)
	crashExec(t, db, "DELETE FROM orders WHERE id = 2")
	refresh(2 * time.Second)
	if row := record(); stringMapValue(row, "last_probe_at") == "" || boolMapValue(row, "last_probe_crossed") {
		t.Fatalf("fresh measurement missed the external delete: %+v", row)
	}
	cacheQuery(true, `"count_id":2`)
	if _, err := gj.GraphQL(ctx, `mutation { orders(insert:{id:2,status:"open"}) { id } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	refresh(3 * time.Second)
	if row := record(); !boolMapValue(row, "last_probe_crossed") {
		t.Fatalf("write did not trigger a crossing observation: %+v", row)
	}
	if row := loadWatch(id); stringMapValue(row, "last_fired_at") != "" ||
		parseWatchMetricState(jsonMapString(row, "metric_state_json")).LastValue != float64(1) {
		t.Fatalf("observation advanced the real watch: %+v", row)
	}

	ms := &mcpServer{service: s}
	catalog := ms.currentConfigCatalogRevision(ctx)
	preview := func(previewer context.Context) string {
		t.Helper()
		res, err := ms.handleUpdateCurrentConfig(previewer, newToolRequest(map[string]any{
			"mode": "preview", "expected_catalog_revision": catalog,
			"update_sources": []any{map[string]any{"name": "app", "access": map[string]any{"read": "public"}}},
		}))
		if err != nil {
			t.Fatal(err)
		}
		return assertToolSuccess(t, res)
	}
	checkImpact := func(raw string, want configDependencyImpact) {
		t.Helper()
		var result ConfigUpdateResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil || !result.Valid || result.Applied ||
			result.DependencyImpact == nil || *result.DependencyImpact != want ||
			strings.Contains(raw, privateName) || strings.Contains(raw, "dependency_watch") {
			t.Fatalf("preview: %s, %v", raw, err)
		}
	}
	checkImpact(preview(ctx), configDependencyImpact{Indexed: 2, Affected: 2})
	otherAccount := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "different_account"})
	checkImpact(preview(otherAccount), configDependencyImpact{})

	if _, err := s.internalStoreRows(ctx, s.storeQuery("artifacts", "id").Where(gql.Eq("id", stringMapValue(saved, "id"))).
		Update(map[string]any{"revision": 2})); err != nil {
		t.Fatal(err)
	}
	checkImpact(preview(ctx), configDependencyImpact{Indexed: 2, Affected: 1, Unknown: 1})
	if _, err := gj.GraphQL(ctx, `{ _graphjin_query_dependencies { plan_json } }`, nil, nil); err == nil && kind != "postgres" {
		t.Fatal("business query could select the private index")
	}
	if kind == "sqlite" && backend == "memory" {
		testDependencyWatchRevocation(t, s, pilot)
	}
}

func testDependencyWatchRevocation(t *testing.T, s *graphjinService, pilot *dependencyWatchPilot) {
	t.Helper()
	ctx := t.Context()
	dir := &workspaceDirectory{db: s.dbs()["app"], dbType: "sqlite", schema: s.conf().Core.EffectiveArtifactsConfig().Schema}
	if err := dir.init(ctx); err != nil {
		t.Fatal(err)
	}
	s.workspaceDirectory = dir
	creator, err := dir.register(ctx, workspacePrincipal{key: "dependency_admin"})
	if err != nil {
		t.Fatal(err)
	}
	account, err := dir.create(ctx, creator, "Dependency pilot")
	if err != nil {
		t.Fatal(err)
	}
	person, err := dir.register(ctx, workspacePrincipal{key: "dependency_member"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := dir.setMember(ctx, account, person.id, "member", 0); err != nil || !ok {
		t.Fatalf("enroll member: %v, %v", ok, err)
	}
	members, err := dir.memberships(ctx, person)
	if err != nil || len(members) != 1 {
		t.Fatalf("get member grant: %+v, %v", members, err)
	}
	member := members[0]
	grantFixtureWorkspaceLabel(t, s, account, member.owner())
	owner := s.workspaceContext(ctx, person, member)
	row, err := insertMetricWatch(t, s, owner, "permission_bound_watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	pilot.watchID = stringMapValue(row, "id")
	realWatch, err := s.internalWatchStoreRow(ctx, pilot.watchID)
	if err != nil || realWatch == nil {
		t.Fatalf("watch storage: %+v, %v", realWatch, err)
	}
	work := metricWatchDependencyWork(realWatch)
	probeAt := time.Now().UTC()
	if err := s.refreshDependencyWatch(ctx, pilot, probeAt); err != nil {
		t.Fatal(err)
	}
	before, err := s.dependencyIndexRow(ctx, work)
	if err != nil || before == nil {
		t.Fatalf("owner had no dependency plan: %+v, %v", before, err)
	}
	if ok, err := dir.setMember(ctx, account, person.id, "", 0); err != nil || !ok {
		t.Fatalf("remove member: %v, %v", ok, err)
	}
	if ok, err := dir.setMember(ctx, account, person.id, "member", 0); err != nil || !ok {
		t.Fatalf("re-enroll member: %v, %v", ok, err)
	}
	pilot.note([]core.RowRef{core.DBTableRef("app", "orders")})
	if err := s.refreshDependencyWatch(ctx, pilot, probeAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	after, err := s.dependencyIndexRow(ctx, work)
	if err != nil || after == nil || stringMapValue(after, "last_probe_at") != "" {
		t.Fatalf("a new membership inherited the old watch: %+v, %v", after, err)
	}
}

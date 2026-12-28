package serv

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap/zaptest"
	_ "modernc.org/sqlite"
)

func startRedisUnixForTest(t *testing.T) *redis.Client {
	t.Helper()
	return testredis.Start(t)
}

func newCoordinationTestService(t *testing.T, fs assetStore, db *sql.DB) *graphjinService {
	t.Helper()
	conf := &Config{Core: core.Config{Sources: []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}}}, Serv: Serv{
		DiscoveryCache: DiscoveryCacheConfig{Path: ".graphjin/discovery", StartupWait: 3 * time.Second, RetainGenerations: 2},
	}}
	return seedRuntime(&graphjinService{

		fs:     fs,
		log:    zaptest.NewLogger(t).Sugar(),
		tracer: otel.Tracer("discovery-coordination-test"),
	}, runtimeSnapshot{conf: conf, dbs: map[string]*sql.DB{core.DefaultDBName: db}})
}

func newCoordinationTestManager(t *testing.T, service *graphjinService, client redis.UniversalClient, node, prefix string) *discoveryGenerationManager {
	t.Helper()
	fingerprint, err := discoveryConfigFingerprint(service.conf())
	if err != nil {
		t.Fatal(err)
	}
	return &discoveryGenerationManager{
		service: service, conf: service.conf().DiscoveryCache,
		base: service.conf().DiscoveryCache.Path, fingerprint: fingerprint,
		prefix: prefix, nodeID: node, redis: client,
	}
}

func TestDiscoveryRedisCoordinatesColdBuilderWarmFollowersAndFencing(t *testing.T) {
	client := startRedisUnixForTest(t)
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "coordination.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	serviceA := newCoordinationTestService(t, fs, db)
	serviceB := newCoordinationTestService(t, &fixtureAssets{}, db)
	prefix := "gj:test:discovery:" + strings.ReplaceAll(t.Name(), "/", ":")
	managerA := newCoordinationTestManager(t, serviceA, client, "node-a", prefix)
	managerB := newCoordinationTestManager(t, serviceB, client, "node-b", prefix)
	options := func(s *graphjinService) []core.Option {
		return []core.Option{core.OptionSetSchemaCache(s.fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	}

	type result struct {
		dir string
		err error
	}
	results := make(chan result, 2)
	var start sync.WaitGroup
	start.Add(1)
	for _, item := range []struct {
		manager *discoveryGenerationManager
		service *graphjinService
	}{{managerA, serviceA}, {managerB, serviceB}} {
		go func(item struct {
			manager *discoveryGenerationManager
			service *graphjinService
		}) {
			start.Wait()
			dir, err := item.manager.InitialGeneration(context.Background(), &item.service.conf().Core, options(item.service))
			results <- result{dir: dir, err: err}
		}(item)
	}
	start.Done()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("cold coordinated start: first=%v second=%v", first.err, second.err)
	}
	if first.dir != second.dir {
		t.Fatalf("followers selected different generations: %q != %q", first.dir, second.dir)
	}
	receipts, err := fs.List(filepath.Join(serviceA.conf().DiscoveryCache.Path, "activations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != 1 {
		t.Fatalf("cold start activated %d generations, want one: %v", len(receipts), receipts)
	}

	warmStart := time.Now()
	managerC := newCoordinationTestManager(t, newCoordinationTestService(t, &fixtureAssets{}, db), client, "node-c", prefix)
	warmDir, err := managerC.InitialGeneration(context.Background(), &managerC.service.conf().Core, options(managerC.service))
	if err != nil || warmDir != first.dir {
		t.Fatalf("warm follower: dir=%q err=%v", warmDir, err)
	}
	if elapsed := time.Since(warmStart); elapsed > time.Second {
		t.Fatalf("warm follower took %s", elapsed)
	}

	stalePrefix := prefix + ":stale"
	staleA := newCoordinationTestManager(t, serviceA, client, "stale-a", stalePrefix)
	staleB := newCoordinationTestManager(t, serviceB, client, "stale-b", stalePrefix)
	leaseA, won, err := staleA.acquire(context.Background(), 40*time.Millisecond)
	if err != nil || !won {
		t.Fatalf("first stale lease: won=%v err=%v", won, err)
	}
	time.Sleep(80 * time.Millisecond)
	leaseB, won, err := staleB.acquire(context.Background(), time.Second)
	if err != nil || !won {
		t.Fatalf("replacement lease: won=%v err=%v", won, err)
	}
	manifestA := discoveryGenerationManifest{FormatVersion: discoveryGenerationFormatVersion, GenerationID: "stale-generation", Fingerprint: staleA.fingerprint}
	if err := staleA.activate(context.Background(), leaseA, manifestA); err == nil {
		t.Fatal("stale writer activation unexpectedly succeeded")
	}
	manifestB := discoveryGenerationManifest{FormatVersion: discoveryGenerationFormatVersion, GenerationID: "current-generation", Fingerprint: staleB.fingerprint}
	if err := staleB.activate(context.Background(), leaseB, manifestB); err != nil {
		t.Fatalf("current writer activation: %v", err)
	}
	active, err := staleB.redisActive(context.Background())
	if err != nil || active != manifestB.GenerationID {
		t.Fatalf("active generation=%q err=%v", active, err)
	}
}

func TestDiscoveryRedisOutageUsesValidFilesystemGenerationAndRejectsColdStampede(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "outage.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	local := newCoordinationTestManager(t, service, nil, "local", "gj:test:local")
	options := []core.Option{core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	dir, err := local.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	outage := newCoordinationTestManager(t, service, nil, "outage", "gj:test:outage")
	outage.redisErr = errors.New("redis unavailable")
	staleDir, err := outage.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil || staleDir != dir || !outage.degraded {
		t.Fatalf("stale startup: dir=%q degraded=%v err=%v", staleDir, outage.degraded, err)
	}
	service.setGJ(&core.GraphJin{})
	if err := outage.RefreshNow(context.Background()); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("Redis outage refresh error = %v, want suspended coordinated rebuild", err)
	}

	emptyFS := &fixtureAssets{}
	coldService := newCoordinationTestService(t, emptyFS, db)
	coldService.conf().DiscoveryCache.StartupWait = time.Millisecond
	cold := newCoordinationTestManager(t, coldService, nil, "cold", "gj:test:cold")
	cold.redisErr = errors.New("redis unavailable")
	if _, err := cold.InitialGeneration(context.Background(), &coldService.conf().Core, []core.Option{core.OptionSetSchemaCache(emptyFS)}); err == nil {
		t.Fatal("cold startup without Redis or a filesystem generation unexpectedly succeeded")
	}
}

func TestSingleNodeDiscoveryAndSemanticWorkWithoutRedis(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "single-node.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	service.conf().CatalogSearch.Semantic = SemanticCatalogSearchConfig{
		Enabled: true, Provider: "openai", EmbeddingModel: "fake", Dimensions: "tiny",
	}
	client := &deterministicEmbeddingClient{dimension: 128}
	service.semanticEmbedder = client
	manager, err := newDiscoveryGenerationManager(service)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if manager.redis != nil || manager.redisErr != nil {
		t.Fatalf("single-node coordinator unexpectedly requires Redis: client=%v err=%v", manager.redis != nil, manager.redisErr)
	}
	options := []core.Option{core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	dir, err := manager.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	gj, err := core.NewGraphJin(&service.conf().Core, db,
		core.OptionSetSchemaCache(fs),
		core.OptionSetDBSchemaWatcherDisabled(true),
		core.OptionSetRuntimeSchemaDDLDir(dir),
		core.OptionSetRuntimeSchemaCacheFirst(true),
		core.OptionSetRuntimeSchemaCacheRequired(true),
	)
	if err != nil {
		t.Fatal(err)
	}
	service.setGJ(gj)
	defer service.gj().Close()
	service.discovery = manager
	initialID := manager.currentDiscoveryID()

	if _, err := db.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers(id))`); err != nil {
		t.Fatal(err)
	}
	if err := manager.RefreshNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if manager.currentDiscoveryID() == initialID || !tableNamedForService(service.gj().GetTables(), "orders") {
		t.Fatalf("single-node refresh did not activate the new schema: initial=%q active=%q", initialID, manager.currentDiscoveryID())
	}

	semantic, err := newSemanticCatalogIndex(service)
	if err != nil {
		t.Fatal(err)
	}
	if semantic.redis != nil || semantic.redisErr != nil {
		t.Fatalf("single-node semantic index unexpectedly requires Redis: client=%v err=%v", semantic.redis != nil, semantic.redisErr)
	}
	semantic.ensureCurrent(context.Background())
	if semantic.current() == nil {
		t.Fatal("single-node semantic index was not built")
	}
	if calls, texts, _ := client.stats(); calls == 0 || texts == 0 {
		t.Fatalf("single-node semantic build made no embedding calls: calls=%d texts=%d", calls, texts)
	}

	client.reset()
	warmSemantic, err := newSemanticCatalogIndex(service)
	if err != nil {
		t.Fatal(err)
	}
	warmSemantic.Start()
	defer warmSemantic.Close()
	if warmSemantic.current() == nil {
		t.Fatal("single-node warm semantic startup did not load the filesystem index")
	}
	warmSemantic.ensureCurrent(context.Background())
	if calls, texts, _ := client.stats(); calls != 0 || texts != 0 {
		t.Fatalf("single-node warm startup embedded documents: calls=%d texts=%d", calls, texts)
	}
}

func TestDiscoveryUnchangedRefreshProducesNoNewGeneration(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "unchanged.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	manager := newCoordinationTestManager(t, service, nil, "local", "gj:test:unchanged")
	options := []core.Option{core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	dir, err := manager.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	before := len(fs.values.data)
	candidate, err := manager.buildGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.values.data) != before {
		t.Fatal("unchanged refresh leaked temporary snapshot files")
	}
	if !candidate.unchanged || manager.generationDir(candidate.GenerationID) != dir {
		t.Fatalf("unchanged candidate created a new generation: %+v", candidate)
	}
	receipts, err := fs.List(filepath.Join(service.conf().DiscoveryCache.Path, "activations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != 1 {
		t.Fatalf("unchanged refresh activated %d generations, want one", len(receipts))
	}
}

func TestDiscoveryConfigChangeRotatesCoordinatorAndActivatesGeneration(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "config-change.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	manager := newCoordinationTestManager(t, service, nil, "local", "gj:test:config-change")
	options := []core.Option{core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	dir, err := manager.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	gj, err := core.NewGraphJin(&service.conf().Core, db,
		core.OptionSetSchemaCache(fs),
		core.OptionSetDBSchemaWatcherDisabled(true),
		core.OptionSetRuntimeSchemaDDLDir(dir),
		core.OptionSetRuntimeSchemaCacheFirst(true),
		core.OptionSetRuntimeSchemaCacheRequired(true),
	)
	if err != nil {
		t.Fatal(err)
	}
	service.setGJ(gj)
	service.discovery = manager
	oldFingerprint := manager.fingerprint
	service.conf().Core.Blocklist = []string{"audit_.*"}
	service.gj().Close()
	gj, err = core.NewGraphJin(&service.conf().Core, db,
		core.OptionSetSchemaCache(fs),
		core.OptionSetDBSchemaWatcherDisabled(true),
		core.OptionSetRuntimeSchemaDDLDir("staged-config-validation"),
	)
	if err != nil {
		t.Fatal(err)
	}
	service.setGJ(gj)
	defer service.gj().Close()
	stable := service.gj()

	if err := service.reconfigureDiscoveryAfterConfigChange(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer service.discovery.Close()
	if service.gj() != stable {
		t.Fatal("config-coordinated activation replaced the stable GraphJin pointer")
	}
	if service.discovery.fingerprint == oldFingerprint || service.discovery.currentDiscoveryID() == "" {
		t.Fatalf("coordinator did not rotate and activate: old=%s new=%s active=%q",
			oldFingerprint, service.discovery.fingerprint, service.discovery.currentDiscoveryID())
	}
	if !tableNamedForService(service.gj().GetTables(), "customers") {
		t.Fatal("config-coordinated cache activation lost the discovered schema")
	}
}

func tableNamedForService(tables []core.TableInfo, name string) bool {
	for _, table := range tables {
		if table.Name == name {
			return true
		}
	}
	return false
}

func TestDiscoveryRedisMissingBundleRebuildsUnderFence(t *testing.T) {
	client := startRedisUnixForTest(t)
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "missing-shared.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	service.conf().DiscoveryCache.StartupWait = 20 * time.Millisecond
	prefix := "gj:test:missing-shared:" + strings.ReplaceAll(t.Name(), "/", ":")
	manager := newCoordinationTestManager(t, service, client, "isolated-node", prefix)
	if err := client.Set(context.Background(), prefix+":active", "remote-generation", 0).Err(); err != nil {
		t.Fatal(err)
	}
	dir, err := manager.InitialGeneration(context.Background(), &service.conf().Core, []core.Option{core.OptionSetSchemaCache(fs)})
	if err != nil {
		t.Fatal(err)
	}
	active, err := manager.redisActive(context.Background())
	if err != nil || active == "remote-generation" || active == "" || dir != manager.generationDir(active) {
		t.Fatalf("unrepaired active generation %q dir %q: %v", active, dir, err)
	}
	if _, err := client.HGet(context.Background(), prefix+":bundle", active+":manifest").Result(); err != nil {
		t.Fatal(err)
	}
}

func TestSemanticRedisGenerationHandoffBuildsDocumentsOnce(t *testing.T) {
	client := startRedisUnixForTest(t)
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "semantic-handoff.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE metrics (id INTEGER PRIMARY KEY, revenue NUMERIC, recorded_at TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	coreConf := core.Config{Sources: []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}}}
	gj, err := core.NewGraphJin(&coreConf, db, core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	conf := &Config{Core: coreConf, Serv: Serv{
		DiscoveryCache: DiscoveryCacheConfig{Path: ".graphjin/discovery", RetainGenerations: 2},
		CatalogSearch: CatalogSearchConfig{Semantic: SemanticCatalogSearchConfig{
			Enabled: true, Provider: "fake", EmbeddingModel: "fake-v1", Dimensions: "tiny",
		}},
	}}
	embedder := &deterministicEmbeddingClient{dimension: 128}
	serviceA := seedRuntime(&graphjinService{fs: fs, log: zaptest.NewLogger(t).Sugar(), semanticEmbedder: embedder}, runtimeSnapshot{conf: conf, gj: gj, dbs: map[string]*sql.DB{core.DefaultDBName: db}})
	serviceB := seedRuntime(&graphjinService{fs: &fixtureAssets{}, log: zaptest.NewLogger(t).Sugar(), semanticEmbedder: embedder}, runtimeSnapshot{conf: conf, gj: gj, dbs: map[string]*sql.DB{core.DefaultDBName: db}})
	indexA, err := newSemanticCatalogIndex(serviceA)
	if err != nil {
		t.Fatal(err)
	}
	indexB, err := newSemanticCatalogIndex(serviceB)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "gj:test:semantic:" + strings.ReplaceAll(t.Name(), "/", ":")
	indexA.redis, indexA.prefix = client, prefix
	indexB.redis, indexB.prefix = client, prefix
	indexA.Start()
	indexB.Start()
	defer indexA.Close()
	defer indexB.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		activeA, activeB := indexA.current(), indexB.current()
		if activeA != nil && activeB != nil && activeA.manifest.GenerationID == activeB.manifest.GenerationID {
			_, embeddedTexts, _ := embedder.stats()
			if embeddedTexts != activeA.manifest.DocumentCount {
				t.Fatalf("semantic handoff embedded %d documents for a %d-document index", embeddedTexts, activeA.manifest.DocumentCount)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("semantic generation was not handed to both followers: a=%v b=%v", activeA != nil, activeB != nil)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDiscoveryRefreshRecompilesChangedColumns(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "refresh.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO customers VALUES (1, 'Ada')`); err != nil {
		t.Fatal(err)
	}
	fs := &fixtureAssets{}
	service := newCoordinationTestService(t, fs, db)
	manager := newCoordinationTestManager(t, service, nil, "local", "gj:test:columns")
	options := []core.Option{core.OptionSetSchemaCache(fs), core.OptionSetDBSchemaWatcherDisabled(true)}
	dir, err := manager.InitialGeneration(context.Background(), &service.conf().Core, options)
	if err != nil {
		t.Fatal(err)
	}
	gj, err := core.NewGraphJin(&service.conf().Core, db, append(options, core.OptionSetRuntimeSchemaDDLDir(dir), core.OptionSetRuntimeSchemaCacheFirst(true), core.OptionSetRuntimeSchemaCacheRequired(true))...)
	if err != nil {
		t.Fatal(err)
	}
	service.setGJ(gj)
	defer service.gj().Close()
	for _, step := range []struct{ ddl, query, want string }{
		{`ALTER TABLE customers ADD COLUMN email TEXT DEFAULT 'ada@example.test'`, `query { customers { email } }`, `ada@example.test`},
		{`ALTER TABLE customers RENAME COLUMN name TO full_name`, `query { customers { full_name } }`, `Ada`},
	} {
		previous := manager.currentDiscoveryID()
		if _, err = db.Exec(step.ddl); err != nil {
			t.Fatal(err)
		}
		manager.refreshOnce(context.Background())
		if manager.currentDiscoveryID() == previous {
			t.Fatal("changed schema did not activate a new generation")
		}
		result, err := service.gj().GraphQL(context.Background(), step.query, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(result.Data), step.want) {
			t.Fatalf("compiler remained stale: %s", result.Data)
		}
		stable := manager.currentDiscoveryID()
		manager.refreshOnce(context.Background())
		if manager.currentDiscoveryID() != stable {
			t.Fatal("unchanged schema activated another generation")
		}
	}
}

func TestDiscoveryRedisRejectsDamagedTransfer(t *testing.T) {
	c := startRedisUnixForTest(t)
	ctx := context.Background()
	prefix := "test:bundle"
	manager := func(node string) *discoveryGenerationManager {
		return newCoordinationTestManager(t, newCoordinationTestService(t, &fixtureAssets{}, nil), c, node, prefix)
	}
	builder := manager("publisher")
	const id = "generation"
	payload := strings.Repeat("abc", generationPartSize/2)
	file := discoveryGenerationFile{Name: "orders.schema.json", Size: len(payload), SHA256: hashString(payload)}
	if err := builder.service.fs.Put(filepath.Join(builder.generationDir(id), file.Name), []byte(payload)); err != nil {
		t.Fatal(err)
	}
	lease, won, err := builder.acquire(ctx, time.Minute)
	if err != nil || !won {
		t.Fatalf("acquire: %v %v", won, err)
	}
	manifest := discoveryGenerationManifest{FormatVersion: discoveryGenerationFormatVersion, GenerationID: id, Fingerprint: builder.fingerprint, Files: []discoveryGenerationFile{file}, SourceRevisions: map[string]string{"orders": file.SHA256}}
	if err := builder.activate(ctx, lease, manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := manager("follower").loadGeneration(id); err != nil {
		t.Fatal(err)
	}
	if err := c.HSet(ctx, prefix+":bundle", id+":"+file.Name+":1048576", "broken").Err(); err != nil {
		t.Fatal(err)
	}
	fresh := manager("cold")
	if _, err := fresh.loadGeneration(id); err == nil {
		t.Fatal("loaded damaged chunk")
	}
	if ok, _ := fresh.service.fs.Exists(fresh.receiptPath(id)); ok {
		t.Fatal("damaged generation received an activation receipt")
	}
}

// A follower can receive every generation without ever running a build.
// The last publisher can have an earlier clock, so retain the active ID
// even when it sorts behind the older local generations.
func TestDiscoveryRedisFollowerRetention(t *testing.T) {
	ctx := t.Context()
	c := startRedisUnixForTest(t)
	manager := func(node string) *discoveryGenerationManager {
		s := newCoordinationTestService(t, &runtimeAssets{}, nil)
		return newCoordinationTestManager(t, s, c, node, "test:retention")
	}
	a, b := manager("publisher"), manager("follower")
	lease, won, err := a.acquire(ctx, time.Minute)
	if err != nil || !won {
		t.Fatalf("acquire: %v %v", won, err)
	}
	for _, id := range []string{"03", "02", "01"} {
		file := discoveryGenerationFile{Name: "orders.schema.json", Size: len(id), SHA256: hashString(id)}
		if err := a.service.fs.Put(filepath.Join(a.generationDir(id), file.Name), []byte(id)); err != nil {
			t.Fatal(err)
		}
		manifest := discoveryGenerationManifest{
			FormatVersion: discoveryGenerationFormatVersion, GenerationID: id, Fingerprint: a.fingerprint,
			Files: []discoveryGenerationFile{file}, SourceRevisions: map[string]string{"orders": file.SHA256},
		}
		if err := a.activate(ctx, lease, manifest); err != nil {
			t.Fatal(err)
		}
		if _, err := b.InitialGeneration(ctx, &b.service.conf().Core, nil); err != nil {
			t.Fatal(err)
		}
		if b.currentDiscoveryID() != id {
			t.Fatalf("follower did not activate %q", id)
		}
	}
	if _, err := b.loadLocalGeneration("01"); err != nil {
		t.Fatalf("active generation was evicted: %v", err)
	}
	if entries, _ := b.service.fs.List(filepath.Join(b.base, "activations")); len(entries) != 2 {
		t.Fatalf("unexpected receipts %v", entries)
	}
	if files, _ := b.service.fs.List(b.generationDir("02")); len(files) != 0 {
		t.Fatalf("retired generation still has files: %v", files)
	}
}

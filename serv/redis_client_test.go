package serv

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisConnectionModes(t *testing.T) {
	for _, tc := range []struct {
		mode, address    string
		clustered, valid bool
	}{
		{"", "redis://localhost:6379/1", false, true},
		{"true", "rediss://localhost:6379/0", true, true},
		{"true", "redis://localhost:6379/1", false, false},
		{"true", "redis://localhost:6379?read_only=true", false, false},
		{"invalid", "redis://localhost:6379", false, false},
	} {
		t.Setenv("DEEPORG_REDIS_CLUSTER", tc.mode)
		c, err := openRedisClient(tc.address)
		if (err == nil) != tc.valid {
			t.Fatalf("%s %s: %v", tc.mode, tc.address, err)
		}
		if c == nil {
			continue
		}
		_, clustered := c.(*redis.ClusterClient)
		if clustered != tc.clustered {
			t.Fatalf("unexpected client %T", c)
		}
		_ = c.Close()
	}
}

func TestRedisClusterCoordinatesServiceReplicas(t *testing.T) {
	addr := os.Getenv("DEEPORG_TEST_QUEUE_CLUSTER")
	if addr == "" {
		t.Skip("set DEEPORG_TEST_QUEUE_CLUSTER to a disposable cluster seed URL")
	}
	t.Setenv("DEEPORG_REDIS_CLUSTER", "true")
	s := newCoordinationTestService(t, &fixtureAssets{}, nil)
	s.conf().Redis.URL, s.conf().AppName = addr, fmt.Sprintf("test-%d", time.Now().UnixNano())
	ctx := context.Background()
	w, err := newRedisWatchCoordinator(addr, s.conf(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	lease, won, err := w.Acquire(ctx, "watch-1", "revision", time.Minute)
	if err != nil || !won {
		t.Fatalf("watch claim: %v %v", won, err)
	}
	defer w.client.Del(ctx, w.leaseKey("watch-1"), w.fenceKey("watch-1"))
	if _, won, err := w.Acquire(ctx, "watch-1", "revision", time.Minute); err != nil || won {
		t.Fatalf("second watch claim: %v %v", won, err)
	}
	if err := w.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}

	m, err := newDiscoveryGenerationManager(s)
	if err != nil || m.redisErr != nil {
		t.Fatalf("discovery: %v %+v", err, m)
	}
	defer m.redis.Close()
	defer m.redis.Del(ctx, m.prefix+":fence", m.prefix+":lease", m.prefix+":active", m.prefix+":status", m.prefix+":bundle")
	claim, won, err := m.acquire(ctx, time.Minute)
	if err != nil || !won {
		t.Fatalf("discovery claim: %v %v", won, err)
	}
	if err := m.activate(ctx, claim, discoveryGenerationManifest{GenerationID: "test-gen"}); err != nil {
		t.Fatal(err)
	}

	idx, err := newSemanticCatalogIndex(s)
	if err != nil || idx.redisErr != nil {
		t.Fatalf("semantic index: %v %+v", err, idx)
	}
	defer idx.redis.Close()
	defer idx.redis.Del(ctx, idx.prefix+":fence", idx.prefix+":lease", idx.prefix+":active", idx.prefix+":status", idx.prefix+":bundle")
	claim, won, err = idx.acquire(ctx, time.Minute)
	if err != nil || !won {
		t.Fatalf("semantic claim: %v %v", won, err)
	}
	docs, vectors := "[{}]", string(encodeSemanticVectors([]float32{1}))
	manifest := semanticIndexManifest{GenerationID: "test-index", FormatVersion: semanticIndexFormatVersion, DocumentFormatVersion: semanticDocumentFormatVersion, Fingerprint: idx.fingerprint, ActualDimension: 1, DocumentCount: 1, MapSize: len(docs), MapSHA256: hashString(docs), VectorsSize: len(vectors), VectorsSHA256: hashString(vectors)}
	for name, payload := range map[string]string{"documents.json": docs, "vectors.f32": vectors, "manifest.json": mustMarshalString(manifest)} {
		if err := s.fs.Put(path.Join(idx.generationDir("test-index"), name), []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.activate(ctx, claim, "test-index"); err != nil {
		t.Fatal(err)
	}

	follower := newCoordinationTestService(t, &fixtureAssets{}, nil)
	follower.conf().Redis.URL, follower.conf().AppName = addr, s.conf().AppName
	other, err := newSemanticCatalogIndex(follower)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.load("test-index"); err != nil {
		t.Fatalf("cluster bundle handoff: %v", err)
	}
	// Each replica's status key shares a slot. SCAN must visit its primary.
	for _, node := range []string{"one", "two"} {
		status, err := newRedisRuntimeEventStore(addr, runtimeEventOptions{Scope: s.conf().AppName, NodeID: node})
		if err != nil {
			t.Fatal(err)
		}
		defer status.Close()
		defer w.client.Del(ctx, status.keys.Statuses+node)
		if err := status.writeStatus(ctx, runtimeStatus{}); err != nil {
			t.Fatal(err)
		}
		if node == "two" {
			rows, err := status.readStatusRows(ctx)
			if err != nil || len(rows) != 2 {
				t.Fatalf("cross-node status: %d %v", len(rows), err)
			}
		}
	}
}

func TestTaskDispatchConfiguration(t *testing.T) {
	conf := &Config{}
	conf.Redis.URL = "redis://localhost:6379"
	for _, k := range []string{"DEEPORG_TASK_QUEUE_URL", "DEEPORG_TASK_QUEUE_TARGET", "DEEPORG_TASK_QUEUE_HTTP_KEY", "DEEPORG_TASK_QUEUE_OIDC_AUDIENCE"} {
		t.Setenv(k, "")
	}
	t.Setenv("DEEPORG_TASK_QUEUE", "prod")
	t.Setenv("DEEPORG_TASK_QUEUE_WORKERS", "0")
	t.Setenv("DEEPORG_REDIS_CLUSTER", "true")
	d, err := configuredTaskDispatch(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer d.redis.Close()
	if _, ok := d.redis.(*redis.ClusterClient); !ok || d.workers != 0 {
		t.Fatalf("unexpected queue config: %T, %d workers", d.redis, d.workers)
	}
	t.Setenv("DEEPORG_TASK_QUEUE_TARGET", "http://receiver.example")
	t.Setenv("DEEPORG_TASK_QUEUE_HTTP_KEY", strings.Repeat("s", 32))
	if _, err := configuredTaskDispatch(conf); err == nil {
		t.Fatal("insecure HTTP target accepted")
	}
}

package serv

import (
	"strings"
	"testing"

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

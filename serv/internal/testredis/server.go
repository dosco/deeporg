// Package testredis starts an isolated Redis for integration tests.
package testredis

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func Start(t *testing.T) *redis.Client {
	t.Helper()
	return start(t, false)
}

// Require starts an isolated server and fails if no local binary is installed.
// Use it for dedicated integration runs where skipping would hide a setup error.
func Require(t *testing.T) *redis.Client {
	t.Helper()
	return start(t, true)
}

func start(t *testing.T, required bool) *redis.Client {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		binary, err = exec.LookPath("valkey-server")
		if err != nil {
			if required {
				t.Fatal("integration run requires redis-server or valkey-server")
			}
			t.Skip("install redis-server or valkey-server for the integration test")
		}
	}
	dir, err := os.MkdirTemp("/tmp", "gjr-")
	if err != nil {
		t.Fatalf("create short Redis socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "redis.sock")
	cmd := exec.Command(binary,
		"--port", "0",
		"--unixsocket", socket,
		"--unixsocketperm", "700",
		"--save", "",
		"--appendonly", "no",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start Redis: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket})
	deadline := time.Now().Add(3 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		err = client.Ping(ctx).Err()
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			client.Close() //nolint:errcheck
			t.Fatalf("Redis did not become ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

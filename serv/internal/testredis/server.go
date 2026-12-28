// Package testredis starts an isolated Redis for integration tests.
package testredis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func Start(t *testing.T) *redis.Client {
	t.Helper()
	return start(t, false, false).Client
}

// Require starts an isolated server and fails if no local binary is installed.
// Use it for dedicated integration runs where skipping would hide a setup error.
func Require(t *testing.T) *redis.Client {
	t.Helper()
	return start(t, true, false).Client
}

// StartTCP lets replicas use separate working directories without a shared
// socket. A unique credential also prevents using an unrelated Redis if
// another process grabs the chosen port before our server starts.
func StartTCP(t *testing.T, required bool) *redis.Client {
	t.Helper()
	return StartRestartableTCP(t, required).Client
}

// Server keeps its address, credentials and client across cold restarts.
// Both RDB and AOF are disabled. No keys survive a kill.
type Server struct {
	*redis.Client
	binary string
	args   []string
	cmd    *exec.Cmd
}

func StartRestartableTCP(t *testing.T, required bool) *Server {
	t.Helper()
	return start(t, required, true)
}

func start(t *testing.T, required, tcp bool) *Server {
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
	opts := &redis.Options{Network: "unix", Addr: socket}
	listen := []string{"--port", "0", "--unixsocket", socket, "--unixsocketperm", "700"}
	if tcp {
		reserved, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		opts.Network, opts.Addr = "tcp", reserved.Addr().String()
		_, port, _ := net.SplitHostPort(opts.Addr)
		var key [24]byte
		rand.Read(key[:])
		opts.Password = hex.EncodeToString(key[:])
		listen = []string{"--bind", "127.0.0.1", "--port", port, "--requirepass", opts.Password}
		_ = reserved.Close()
	}
	s := &Server{Client: redis.NewClient(opts), binary: binary, args: append(listen, "--dir", dir, "--save", "", "--appendonly", "no")}
	t.Cleanup(func() {
		_ = s.Close()
		if s.cmd != nil {
			s.Kill(t)
		}
	})
	s.Start(t)
	return s
}

func (s *Server) Kill(t *testing.T) {
	t.Helper()
	if err := s.cmd.Process.Kill(); err != nil {
		t.Errorf("kill Redis: %v", err)
	}
	_ = s.cmd.Wait()
	s.cmd = nil
}

func (s *Server) Start(t *testing.T) {
	t.Helper()
	if s.cmd != nil {
		t.Fatal("Redis already started")
	}
	cmd := exec.Command(s.binary, s.args...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start Redis: %v", err)
	}
	s.cmd = cmd
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		err := s.Ping(ctx).Err()
		cancel()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Redis did not become ready: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

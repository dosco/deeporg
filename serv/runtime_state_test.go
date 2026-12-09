package serv

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

// readRuntimeLikeARequest reads what request handlers read from the service:
// the config (core settings through it), the engine, the connections and the
// system databases.
func readRuntimeLikeARequest(s *graphjinService) int {
	n := 0
	if conf := s.conf(); conf != nil {
		n += len(conf.Core.Databases) + len(conf.Core.Tables) + len(conf.DB.Path) + len(conf.DBType)
		if conf.MCP.AllowRawQueries {
			n++
		}
	}
	if s.gj() != nil {
		n++
	}
	for name, db := range s.dbs() {
		if db != nil {
			n += len(name)
		}
	}
	n += len(s.managedDBs()) + len(s.metadataDB()) + len(s.managedArtifactDB())
	if rc := s.runtimeCore(); rc != nil {
		n += len(rc.Databases)
	}
	if s.systemNanoDB() != nil {
		n++
	}
	return n
}

// readWhileApplying runs readers that act like requests until apply returns.
// Run with -race: a commit that writes the live runtime in place is reported.
func readWhileApplying(t *testing.T, s *graphjinService, apply func()) {
	t.Helper()
	var stop atomic.Bool
	var reads atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				readRuntimeLikeARequest(s)
				reads.Add(1)
			}
		}()
	}
	for reads.Load() == 0 {
	}
	apply()
	stop.Store(true)
	wg.Wait()
}

func TestFullConfigApplyWhileRequestsRead(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)
	before := ms.service.conf()

	readWhileApplying(t, ms.service, func() {
		res, err := ms.handleUpdateCurrentConfig(context.Background(), newToolRequest(map[string]any{
			"databases": map[string]any{
				"main": map[string]any{"type": "sqlite", "path": replacementPath},
			},
		}))
		if err != nil {
			t.Fatalf("update config: %v", err)
		}
		assertToolSuccess(t, res)
	})

	if got := ms.service.conf().Core.Databases["main"].Path; got != replacementPath {
		t.Fatalf("live config path = %q, want %q", got, replacementPath)
	}
	if got := before.Core.Databases["main"].Path; got != livePath {
		t.Fatalf("the config a request already held changed under it: path = %q, want %q", got, livePath)
	}
}

func TestSourceScopedConfigApplyWhileRequestsRead(t *testing.T) {
	mainPath := createSQLiteDBFile(t, "main.sqlite3", true)
	analyticsPath := createSQLiteDBFile(t, "analytics.sqlite3", true)
	replacementPath := createSQLiteDBFile(t, "replacement.sqlite3", true)
	ms := newSourceModeConfigMCPServer(t, map[string]string{
		"main":      mainPath,
		"analytics": analyticsPath,
	})

	readWhileApplying(t, ms.service, func() {
		out := applySourceModeConfigUpdate(t, ms, map[string]any{
			"update_sources": []any{map[string]any{"name": "main", "path": replacementPath}},
		})
		assertSourceScopedConfigResult(t, out, "main")
	})

	if got := ms.service.conf().Core.Databases["main"].Path; got != replacementPath {
		t.Fatalf("live config path = %q, want %q", got, replacementPath)
	}
}

func TestMCPSettingChangeWhileRequestsRead(t *testing.T) {
	livePath := createSQLiteDBFile(t, "live.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, livePath)
	ms.service.conf().MCP.AllowConfigUpdates = true
	want := !ms.service.conf().MCP.AllowRawQueries

	readWhileApplying(t, ms.service, func() {
		res, err := ms.handleUpdateCurrentConfig(context.Background(), newToolRequest(map[string]any{
			"mcp": map[string]any{"allow_raw_queries": want},
		}))
		if err != nil {
			t.Fatalf("update config: %v", err)
		}
		assertToolSuccess(t, res)
	})

	if got := ms.service.conf().MCP.AllowRawQueries; got != want {
		t.Fatalf("allow_raw_queries = %v, want %v", got, want)
	}
}

package serv

// Test handles for live code. Production reaches these through other
// entry points; tests use the short forms.

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"time"

	"github.com/dosco/graphjin/core/v3"
	"github.com/spf13/afero"
)

type aferoFS struct {
	fs afero.Fs
}

// newAferoFS creates a new aferoFS instance
func newAferoFS(fs afero.Fs, basePath string) *aferoFS {
	return &aferoFS{fs: afero.NewBasePathFs(fs, basePath)}
}

// Get reads a file from the file system
func (f *aferoFS) Get(path string) ([]byte, error) {
	return afero.ReadFile(f.fs, path)
}

// Put writes a file to the file system
func (f *aferoFS) Put(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	ok, err := f.Exists(dir)
	if !ok {
		err = f.fs.MkdirAll(dir, os.ModePerm)
	}
	if err != nil {
		return
	}

	return afero.WriteFile(f.fs, path, data, os.ModePerm)
}

func (f *aferoFS) Stat(path string) (os.FileInfo, error) {
	return f.fs.Stat(path)
}

func (f *aferoFS) Delete(path string) error {
	return f.fs.Remove(path)
}

// Exists checks if a file exists in the file system
func (f *aferoFS) Exists(path string) (exists bool, err error) {
	return afero.Exists(f.fs, path)
}

// List returns all files in the directory
func (f *aferoFS) List(path string) (entries []string, err error) {
	dirEntries, err := afero.ReadDir(f.fs, path)
	if err != nil {
		return nil, err
	}

	for _, entry := range dirEntries {
		if !entry.IsDir() {
			entries = append(entries, entry.Name())
		}
	}
	return entries, nil
}

func newAuthLoginService(ctx context.Context, conf *Config) (*authLoginService, error) {
	return newAuthLoginServiceWithStore(ctx, conf, nil)
}

func (s *graphjinService) runtimeCurrentStatus() runtimeStatus {
	if s == nil {
		return (*graphjinService)(nil).runtimeCurrentStatusLocked()
	}
	s.runtimeEventsMu.RLock()
	defer s.runtimeEventsMu.RUnlock()
	return s.runtimeCurrentStatusLocked()
}

func (c MemoryConfig) effectiveRecallLimit() int {
	if c.RecallLimit <= 0 {
		return 5
	}
	return c.RecallLimit
}

func systemNanoSnapshot(_ string, codeDB string, rows map[string][]core.NanoRow) core.NanoSnapshot {
	return systemNanoSnapshotForRoots(codeDB, rows, []string{
		"gj_catalog", "gj_security", "gj_artifacts", "gj_watch", "gj_watch_event", "gj_task", "gj_task_entry",
		"gj_workflow", "gj_workflow_execution", "gj_config",
	})
}

func securityPolicyEvaluations(conf *Config, mode string) []securityPolicyEval {
	return securityPolicyEvaluationsForContext(securityReportContext{
		Conf:         conf,
		Scope:        securityScopeRuntime,
		ConfigID:     "active",
		ConfigName:   securityConfigDisplayName(conf, "active"),
		ConfigFile:   securityActiveConfigFile(conf),
		ConfigPath:   securityConfigPath(conf),
		ConfigActive: true,
		Mode:         mode,
		Runtime:      true,
	})
}

func (s *graphjinService) newDBFromDatabaseConfig(name string, dbConf core.DatabaseConfig) (*sql.DB, error) {
	return s.newDBFromDatabaseConfigInto(name, dbConf, &s.conf().Core, s.managedDBs())
}

func (s *graphjinService) projectionPollLoopWithRecovery(
	ctx context.Context,
	interval time.Duration,
	recoveryInterval time.Duration,
) {
	s.projectionPollLoopWithRecoveryForDomain(ctx, interval, recoveryInterval, "artifacts", s.refreshArtifactProjection)
}

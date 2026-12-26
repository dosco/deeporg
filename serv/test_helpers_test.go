package serv

// Test handles for live code. Production reaches these through other
// entry points; tests use the short forms.

import (
	"context"
	"database/sql"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Fixture assets may include demo queries and workflows, which are immutable
// once the production service starts. Use the same lookup and listing code.
type fixtureAssets struct{ runtimeAssets }

func (a *fixtureAssets) Put(name string, data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.values.data == nil {
		a.values.data = make(map[string][]byte)
	}
	a.values.data[artifactFSKey(name)] = append([]byte(nil), data...)
	return nil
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
		Conf:       conf,
		Scope:      securityScopeRuntime,
		ConfigID:   "active",
		ConfigName: securityConfigDisplayName(conf, "active"),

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

func withFixtureAssets(fs assetStore) Option {
	return func(s *graphjinService) error { s.fs = fs; return nil }
}

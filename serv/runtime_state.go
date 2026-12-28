package serv

import (
	"database/sql"
	"fmt"

	"github.com/dosco/graphjin/core/v4"
)

// runtimeSnapshot is what a config apply swaps while the server runs: the
// config, the engine, the connections and the system databases.
//
// The service keeps it behind an atomic pointer. Requests, background loops
// and the engine's own goroutines read it through the accessors below, and a
// commit publishes the next snapshot in one store, so a reader sees either
// the old runtime or the new one and never a field being written. Before
// this, a commit wrote these fields in place (conf.Core among them) while
// requests read them.
//
// A published snapshot is never changed: every change publishes a copy (see
// updateRuntime and patchConf). TestRuntimeSnapshotIsNotWrittenInPlace keeps
// it that way.
type runtimeSnapshot struct {
	conf              *Config
	gj                *core.GraphJin
	dbs               map[string]*sql.DB // named database connections (all equal)
	managedDBs        map[string]managedDB
	runtimeCore       *core.Config
	metadataDB        string
	managedArtifactDB string
	systemNanoDB      *core.NanoDB

	// users counts the requests and agent runs that started while this was
	// the live runtime. Snapshots that only change a setting share it; a
	// config apply starts a new count. See useRuntime.
	users *runtimeUsers
}

var emptyRuntime = &runtimeSnapshot{}

// runtime returns the current snapshot. Read it once when several fields
// must come from the same runtime.
func (s *graphjinService) runtime() *runtimeSnapshot {
	if r := s.rt.Load(); r != nil {
		return r
	}
	return emptyRuntime
}

func (s *graphjinService) conf() *Config                    { return s.runtime().conf }
func (s *graphjinService) gj() *core.GraphJin               { return s.runtime().gj }
func (s *graphjinService) dbs() map[string]*sql.DB          { return s.runtime().dbs }
func (s *graphjinService) managedDBs() map[string]managedDB { return s.runtime().managedDBs }
func (s *graphjinService) runtimeCore() *core.Config        { return s.runtime().runtimeCore }
func (s *graphjinService) metadataDB() string               { return s.runtime().metadataDB }
func (s *graphjinService) managedArtifactDB() string        { return s.runtime().managedArtifactDB }
func (s *graphjinService) systemNanoDB() *core.NanoDB       { return s.runtime().systemNanoDB }

// updateRuntime publishes a copy of the current snapshot with change
// applied. The setters below use it while the service is set up; a commit
// publishes a whole snapshot with publishRuntime.
func (s *graphjinService) updateRuntime(change func(*runtimeSnapshot)) {
	s.rtWriteMu.Lock()
	defer s.rtWriteMu.Unlock()
	next := *s.runtime()
	change(&next)
	if next.users == nil {
		next.users = &runtimeUsers{}
	}
	s.rt.Store(&next)
}

// publishRuntime makes next the service's runtime.
func (s *graphjinService) publishRuntime(next *runtimeSnapshot) {
	if next.users == nil {
		next.users = &runtimeUsers{}
	}
	s.rtWriteMu.Lock()
	defer s.rtWriteMu.Unlock()
	s.rt.Store(next)
	s.revisions.runtimeChanged()
}

func (s *graphjinService) setConf(v *Config) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.conf = v })
}
func (s *graphjinService) setGJ(v *core.GraphJin) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.gj = v })
}
func (s *graphjinService) setDBs(v map[string]*sql.DB) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.dbs = v })
}
func (s *graphjinService) setManagedDBs(v map[string]managedDB) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.managedDBs = v })
}
func (s *graphjinService) setRuntimeCore(v *core.Config) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.runtimeCore = v })
}
func (s *graphjinService) setMetadataDB(v string) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.metadataDB = v })
}
func (s *graphjinService) setManagedArtifactDB(v string) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.managedArtifactDB = v })
}
func (s *graphjinService) setSystemNanoDB(v *core.NanoDB) {
	s.updateRuntime(func(r *runtimeSnapshot) { r.systemNanoDB = v })
}

// patchConf changes a copy of the live config and publishes it if patch
// succeeds. Requests may be reading the live config, so a change made while
// the server runs never writes it in place. The copy is shallow: patch must
// replace a map or slice it changes, not write into it.
func (s *graphjinService) patchConf(patch func(*Config) ([]string, error)) ([]string, error) {
	var changes []string
	var err error
	s.updateRuntime(func(r *runtimeSnapshot) {
		if r.conf == nil {
			err = fmt.Errorf("config is not loaded")
			return
		}
		next := *r.conf
		if changes, err = patch(&next); err == nil {
			r.conf = &next
		}
	})
	return changes, err
}

// seedRuntime gives a service built as a struct literal its first runtime.
func seedRuntime(s *graphjinService, r runtimeSnapshot) *graphjinService {
	if r.users == nil {
		r.users = &runtimeUsers{}
	}
	s.rt.Store(&r)
	return s
}

// runtimeFor returns the runtime a staged config apply would commit, with
// conf as its config. A stage without an engine of its own (a source-scoped
// reload keeps the live engine) uses gj.
func (stage *stagedRuntimeState) runtimeFor(conf *Config, gj *core.GraphJin) *runtimeSnapshot {
	if stage.gj != nil {
		gj = stage.gj
	}
	return &runtimeSnapshot{
		conf:              conf,
		gj:                gj,
		dbs:               stage.dbs,
		managedDBs:        stage.managedDBs,
		runtimeCore:       stage.runtimeCore,
		metadataDB:        stage.metadataDB,
		managedArtifactDB: stage.managedArtifactDB,
		systemNanoDB:      stage.systemNanoDB,
	}
}

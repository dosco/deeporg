package serv

// stagedView returns a service that sees a staged runtime: the engine,
// connections and config a config apply is about to commit. It builds core
// options and the system catalog for that runtime before the live service
// switches to it.
//
// The view is built field by field and never by copying the live service
// (`*s`). The live service is in use while a config is applied: requests and
// background loops lock its mutexes and write the fields those mutexes guard,
// so a struct copy reads them unsynchronized, and a mutex copied while held
// stays held in the copy for good.
//
// What the view gets:
//   - settings and shared services fixed when the server starts, by reference;
//   - fields guarded by a lock, read under that lock;
//   - empty caches, locks and wait groups of its own;
//   - the live service as its root and the live config lock, so handlers built
//     from the view act on the service that serves requests (see liveService
//     and configLocker).
//
// TestStagedViewCoversEveryField fails when a field is added to
// graphjinService without saying here how a view gets it.
func (s *graphjinService) stagedView() *graphjinService {
	if s == nil {
		return nil
	}
	view := &graphjinService{
		log:                    s.log,
		zlog:                   s.zlog,
		logLevel:               s.logLevel,
		conf:                   s.conf,
		dbs:                    s.dbs,
		managedDBs:             s.managedDBs,
		startupReadOnlyDBs:     s.startupReadOnlyDBs,
		startupReadOnlySources: s.startupReadOnlySources,
		runtimeCore:            s.runtimeCore,
		secretStore:            s.secretStore,
		metadataDB:             s.metadataDB,
		managedArtifactDB:      s.managedArtifactDB,
		systemNanoDB:           s.systemNanoDB,
		gj:                     s.gj,
		disc:                   s.disc,
		discovery:              s.discovery,
		semantic:               s.semantic,
		semanticEmbedder:       s.semanticEmbedder,
		agentClientFactory:     s.agentClientFactory,
		mcpToolRecorder:        s.mcpToolRecorder,
		agentNow:               s.agentNow,
		watchSubscribeForTest:  s.watchSubscribeForTest,
		operatorSeed:           s.operatorSeed,
		demoSignIn:             s.demoSignIn,
		fs:                     s.fs,
		coreOptions:            s.coreOptions,
		closeFn:                s.closeFn,
		chash:                  s.chash,
		state:                  s.state,
		hook:                   s.hook,
		prod:                   s.prod,
		namespace:              s.namespace,
		tracer:                 s.tracer,
		cache:                  s.cache,
		cursorCache:            s.cursorCache,
		configPreviews:         s.configPreviews,
		configLock:             s.configLocker(),
		root:                   s.liveService(),
		authLogin:              s.authLogin,
		accounts:               s.accounts,
		accountOAuth:           s.accountOAuth,
		configApplier:          s.configApplier,
		sampleData:             s.sampleData,
	}

	// Column values feed the catalog. Without them the view would sample the
	// databases again and build a different catalog.
	s.columnValuesMu.Lock()
	view.columnValuesSampled = s.columnValuesSampled
	view.columnValues = s.columnValues
	s.columnValuesMu.Unlock()

	s.runtimeEventsMu.RLock()
	view.runtimeEvents = s.runtimeEvents
	s.runtimeEventsMu.RUnlock()

	s.agentRateLimiterMu.Lock()
	view.agentRateLimiter = s.agentRateLimiter
	s.agentRateLimiterMu.Unlock()

	s.watchCoordMu.Lock()
	view.watchCoord = s.watchCoord
	s.watchCoordMu.Unlock()

	s.onboardingMu.RLock()
	view.onboardingCandidates = s.onboardingCandidates
	s.onboardingMu.RUnlock()

	return view
}

// stagedViewOf returns a view of the staged runtime in stage, with conf as
// its config.
func (s *graphjinService) stagedViewOf(conf *Config, stage *stagedRuntimeState) *graphjinService {
	view := s.stagedView()
	view.conf = conf
	view.runtimeCore = stage.runtimeCore
	view.metadataDB = stage.metadataDB
	view.systemNanoDB = stage.systemNanoDB
	view.dbs = stage.dbs
	view.managedDBs = stage.managedDBs
	view.managedArtifactDB = stage.managedArtifactDB
	if stage.gj != nil {
		view.gj = stage.gj
	}
	return view
}

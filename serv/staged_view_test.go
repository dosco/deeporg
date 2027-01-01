package serv

import (
	"reflect"
	"sort"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

// stagedViewFields says how stagedView gets each field of graphjinService:
// "copy" (by reference, or under its lock) or "fresh" (the view's own empty
// value: locks, wait groups, caches, and state that belongs to the running
// server alone).
var stagedViewFields = map[string]string{
	"artifactProjectionRefreshes": "fresh",
	"log":                         "copy",
	"zlog":                        "copy",
	"logLevel":                    "copy",
	"columnValuesMu":              "fresh",
	"columnValuesSampled":         "copy",
	"columnValues":                "copy",
	"startupReadOnlySources":      "copy",
	"disc":                        "copy",
	"discovery":                   "copy",
	"semantic":                    "copy",
	"semanticEmbedder":            "copy",
	"agentClientFactory":          "copy",
	"mcpToolRecorder":             "copy",
	"agentNow":                    "copy",
	"agentRateLimiterMu":          "fresh",
	"agentRateLimiter":            "copy",
	"blueprintProofKey":           "fresh", // Proofs use the key on liveService.
	"watchSubscribeForTest":       "copy",
	"operatorSeed":                "copy",
	"demoSignIn":                  "copy",
	"srv":                         "fresh",
	"srvMu":                       "fresh",
	"fs":                          "copy",
	"coreOptions":                 "copy",
	"closeFn":                     "copy",
	"state":                       "copy",
	"hook":                        "copy",

	"namespace":            "copy",
	"tracer":               "copy",
	"cache":                "copy",
	"cursorCache":          "copy",
	"runtimeEvents":        "copy",
	"runtimeEventsMu":      "fresh",
	"runtimeSwapMu":        "fresh",
	"rt":                   "copy",
	"rtWriteMu":            "fresh",
	"retiredMu":            "fresh",
	"retiredStopCh":        "fresh",
	"retiredWG":            "fresh",
	"configPreviews":       "copy",
	"configMu":             "fresh",
	"configLock":           "copy",
	"root":                 "copy",
	"workflowMu":           "fresh",
	"workflowCache":        "fresh",
	"mcpHTTPMu":            "fresh",
	"mcpHTTP":              "fresh",
	"scheduler":            "fresh", // Outcome checks use liveService().scheduler. Never copy the tick mutex.
	"watchCoordMu":         "fresh",
	"watchCoord":           "copy",
	"dispatch":             "fresh", // Only the live service owns the workers and Redis client.
	"watchSnoozeMu":        "fresh",
	"watchSnoozeLastSweep": "fresh",
	"discoveryBgMu":        "fresh",
	"discoveryBgCancel":    "fresh",
	"revisions":            "fresh",

	"conversationWake":         "fresh", // Workers and room notifications belong to liveService.
	"conversationSignals":      "fresh",
	"conversationSQLiteWrites": "fresh", // Writers serialize on liveService.

	"revisionSignalWG":     "fresh",
	"revisionConsumerWG":   "fresh",
	"catalogMu":            "fresh",
	"agentCatalogViews":    "fresh",
	"hiddenRootCatalogs":   "fresh",
	"catalogCache":         "fresh",
	"contextCatalogCache":  "fresh",
	"onboardingMu":         "fresh",
	"onboardingCandidates": "copy",
	"authLogin":            "copy",
	"accounts":             "copy",
	"workspaceDirectory":   "copy",
	"accountOAuth":         "copy",
	"configApplier":        "copy",
	"storeApplyMu":         "fresh",
	"documentRooms":        "fresh", // Cursor sessions belong to the serving instance.
	"knowledgeSends":       "fresh", // Send coordination always uses liveService.
	"goalPreparations":     "fresh", // Duplicate requests coordinate on liveService.
	"documentSubmissions":  "fresh", // Only the serving instance coordinates live submissions.
	"documentCache":        "fresh", // Cached rows belong to one live runtime.
	"storeReads":           "fresh", // Prepared queries belong to one engine.
	"storeSeenVersion":     "fresh",
	"storeWatchStop":       "fresh",
	"configSettings":       "fresh",
	"configSettingsClose":  "fresh",
	"storeWatchWG":         "fresh",
	"sampleData":           "copy",
}

// Every field of graphjinService must say how a staged view gets it, so a new
// field cannot be left out of the view, or copied without its lock, unnoticed.
func TestStagedViewCoversEveryField(t *testing.T) {
	typ := reflect.TypeOf(graphjinService{})
	seen := map[string]bool{}
	var missing []string
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		seen[name] = true
		if _, ok := stagedViewFields[name]; !ok {
			missing = append(missing, name)
		}
	}
	var stale []string
	for name := range stagedViewFields {
		if !seen[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) != 0 {
		t.Errorf("stagedView does not say how it gets these graphjinService fields; copy them in stagedView (under their lock if they have one) or leave them fresh, and list them in stagedViewFields: %v", missing)
	}
	if len(stale) != 0 {
		t.Errorf("stagedViewFields lists fields graphjinService no longer has: %v", stale)
	}
}

func TestStagedViewSignalsLiveConversationWorkers(t *testing.T) {
	live := seedRuntime(&graphjinService{
		conversationWake:    make(chan struct{}, 1),
		conversationSignals: make(chan string, 1),
	}, runtimeSnapshot{conf: &Config{}})
	view := live.stagedView()
	if view.conversationWake != nil || view.conversationSignals != nil {
		t.Fatal("a staged view must leave worker channels on the live service")
	}
	view.signalConversationWork()
	view.signalConversationRoom("account", "room")
	select {
	case <-live.conversationWake:
	default:
		t.Fatal("live workers were not signalled")
	}
	select {
	case key := <-live.conversationSignals:
		if key != conversationRevisionKey("account", "room") {
			t.Fatal("unexpected room signal", key)
		}
	default:
		t.Fatal("live room was not signalled")
	}
}

// A view copies what it lists as copied and starts the rest empty.
func TestStagedViewCopiesSettingsAndStartsCachesEmpty(t *testing.T) {
	conf := &Config{}
	live := seedRuntime(&graphjinService{
		columnValuesSampled: true,
		columnValues:        map[string][]string{"main.deals.region": {"EMEA"}},
		storeSeenVersion:    "v9",
		storeReads:          storeReadCache{engine: &core.GraphJin{}},
		documentRooms:       documentHub{rooms: make(map[documentRoomKey]map[string]*documentPeer)},
		documentCache:       documentCache{entries: []documentCacheEntry{{key: "private"}}},
		catalogCache:        &catalogCacheEntry{revision: "r1"},
	}, runtimeSnapshot{conf: conf, metadataDB: "main"})
	view := live.stagedView()
	if view.conf() != conf || view.metadataDB() != "main" || !view.columnValuesSampled || view.columnValues["main.deals.region"][0] != "EMEA" {
		t.Fatalf("view did not copy the live settings: %+v", view)
	}
	view.setMetadataDB("staged")
	if live.metadataDB() != "main" {
		t.Fatal("changing the view's runtime changed the live service's")
	}
	if view.documentRooms.rooms != nil || len(view.documentCache.entries) != 0 || view.catalogCache != nil || view.storeSeenVersion != "" || view.storeReads.engine != nil || view.storeReads.cache != nil {
		t.Fatal("view must start its caches and the store apply state empty")
	}
	if view.liveService() != live || view.configLocker() != &live.configMu {
		t.Fatal("view must act on the live service and share its config lock")
	}
}

func TestStagedViewUsesLiveBlueprintProofKey(t *testing.T) {
	live := seedRuntime(&graphjinService{}, runtimeSnapshot{conf: &Config{}})
	view := live.stagedView()
	ctx := t.Context()
	proof := view.blueprintProof(ctx, "ops", "install", "reviewed")
	if proof == "" || view.blueprintProofKey.Load() != nil || live.blueprintProofKey.Load() == nil {
		t.Fatal("the live service must own the preview key")
	}
	if proof != live.blueprintProof(ctx, "ops", "install", "reviewed") || proof == live.blueprintProof(ctx, "ops", "install", "changed") {
		t.Fatal("the preview must verify only the reviewed change on the live service")
	}
	// Construct another view after the live key has been initialized.
	// An atomic key copied here would have been empty in the first view.
	next := live.stagedView()
	if next.blueprintProofKey.Load() != nil || next.blueprintProof(ctx, "ops", "install", "reviewed") != proof || next.blueprintProofKey.Load() != nil {
		t.Fatal("later staged previews must keep using the original live key without copying it")
	}
}

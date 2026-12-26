package serv

import (
	"reflect"
	"sort"
	"testing"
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
	"startupReadOnlyDBs":          "copy",
	"startupReadOnlySources":      "copy",
	"secretStore":                 "copy",
	"disc":                        "copy",
	"discovery":                   "copy",
	"semantic":                    "copy",
	"semanticEmbedder":            "copy",
	"agentClientFactory":          "copy",
	"mcpToolRecorder":             "copy",
	"agentNow":                    "copy",
	"agentRateLimiterMu":          "fresh",
	"agentRateLimiter":            "copy",
	"watchSubscribeForTest":       "copy",
	"operatorSeed":                "copy",
	"demoSignIn":                  "copy",
	"srv":                         "fresh",
	"srvMu":                       "fresh",
	"fs":                          "copy",
	"coreOptions":                 "copy",
	"closeFn":                     "copy",
	"chash":                       "copy",
	"state":                       "copy",
	"hook":                        "copy",
	"prod":                        "copy",
	"namespace":                   "copy",
	"tracer":                      "copy",
	"cache":                       "copy",
	"cursorCache":                 "copy",
	"runtimeEvents":               "copy",
	"runtimeEventsMu":             "fresh",
	"runtimeSwapMu":               "fresh",
	"rt":                          "copy",
	"rtWriteMu":                   "fresh",
	"retiredMu":                   "fresh",
	"retiredStopCh":               "fresh",
	"retiredWG":                   "fresh",
	"configPreviews":              "copy",
	"configMu":                    "fresh",
	"configLock":                  "copy",
	"root":                        "copy",
	"workflowMu":                  "fresh",
	"workflowCache":               "fresh",
	"mcpHTTPMu":                   "fresh",
	"mcpHTTP":                     "fresh",
	"watchCoordMu":                "fresh",
	"watchCoord":                  "copy",
	"watchSnoozeMu":               "fresh",
	"watchSnoozeLastSweep":        "fresh",
	"discoveryBgMu":               "fresh",
	"discoveryBgCancel":           "fresh",
	"revisionSignalWG":            "fresh",
	"revisionConsumerWG":          "fresh",
	"catalogMu":                   "fresh",
	"agentCatalogViews":           "fresh",
	"hiddenRootCatalogs":          "fresh",
	"catalogCache":                "fresh",
	"contextCatalogCache":         "fresh",
	"onboardingMu":                "fresh",
	"onboardingCandidates":        "copy",
	"authLogin":                   "copy",
	"accounts":                    "copy",
	"workspaceDirectory":          "copy",
	"accountOAuth":                "copy",
	"configApplier":               "copy",
	"storeApplyMu":                "fresh",
	"storeSeenVersion":            "fresh",
	"storeWatchStop":              "fresh",
	"configSettings":              "fresh",
	"configSettingsClose":         "fresh",
	"storeWatchWG":                "fresh",
	"sampleData":                  "copy",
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

// A view copies what it lists as copied and starts the rest empty.
func TestStagedViewCopiesSettingsAndStartsCachesEmpty(t *testing.T) {
	conf := &Config{}
	live := seedRuntime(&graphjinService{
		columnValuesSampled: true,
		columnValues:        map[string][]string{"main.deals.region": {"EMEA"}},
		storeSeenVersion:    "v9",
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
	if view.catalogCache != nil || view.storeSeenVersion != "" {
		t.Fatal("view must start its caches and the store apply state empty")
	}
	if view.liveService() != live || view.configLocker() != &live.configMu {
		t.Fatal("view must act on the live service and share its config lock")
	}
}

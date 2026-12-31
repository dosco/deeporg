package agent

import (
	"strings"
	"testing"
)

func TestGuideHelpWorker(t *testing.T) {
	// A documentation search must not need an engine or count as evidence.
	rt := newProtocolRuntime(&coreRuntime{}, "test", "", 4, nil, nil, CatalogSearchFeatures{})
	args := map[string]any{"search": "retry a lost write"}
	list, err := rt.GraphQLHelp(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	result := list.(*GuideResult)
	if len(result.Matches) == 0 || len(result.Matches) > 4 || result.Matches[0].ID != "language:directive.receipt" || result.Guide != nil {
		t.Fatalf("search %+v", result)
	}
	detail, err := rt.GraphQLHelp(t.Context(), map[string]any{"id": result.Matches[0].ID})
	if err != nil || detail.(*GuideResult).Guide == nil {
		t.Fatalf("detail %+v %v", detail, err)
	}
	if rt.state.modelDiscoveryAction || len(rt.state.helpTopics) != 0 {
		t.Fatal("help satisfied schema discovery")
	}
	for _, bad := range []map[string]any{
		{"for": "query", "search": "a"}, {"id": "go:planning", "search": "a"}, {"id": "table:orders"}, {"search": "    "}, {"id": true}, {"search": strings.Repeat("x", 513)},
	} {
		if _, err := GuideHelp(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if out, err := GuideHelp(map[string]any{"for": "query"}); out != nil || err != nil {
		t.Fatal("old topic intercepted")
	}
}

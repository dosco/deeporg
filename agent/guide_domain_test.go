package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

// Several guides may be relevant. The worker must find the intended one
// within its four results and be able to open a usable example.
func TestWorkerGuideDomains(t *testing.T) {
	for _, tc := range []struct{ domain, guide, question string }{
		{"Research", "language:directive.history", "What did the audited study report say last Friday?"},
		{"Research", "language:directive.goal", "What steps are allowed to move this study report from draft to reviewed?"},
		{"Research", "go:scenarios", "Which review assignment clears the backlog without exceeding the reviewers' available hours?"},
		{"Roastery", "language:directive.history", "What was the recorded weight of this roast batch before yesterday’s correction?"},
		{"Roastery", "language:directive.goal", "How can we get this roast order packed and ready to ship?"},
		{"Roastery", "go:scenarios", "Which roasting schedule meets demand while staying under the daily capacity limit?"},
		{"PCB", "language:directive.history", "What was the original inspection result on this board before the last edit?"},
		{"PCB", "language:directive.goal", "What permitted actions move a rejected panel through rework and inspection?"},
		{"PCB", "go:scenarios", "Which rework option keeps the scrap rate below our limit without delaying shipment?"},
		{"Accounting", "language:directive.history", "What value did this ledger entry have at the end of last month?"},
		{"Accounting", "language:directive.goal", "Can we get this invoice from disputed to settled using the allowed steps?"},
		{"Accounting", "go:scenarios", "Which combination of adjustments balances the ledger without exceeding the approved amount?"},
	} {
		t.Run(tc.domain+"/"+tc.guide, func(t *testing.T) {
			rt := newProtocolRuntime(&coreRuntime{}, "help", "", 4, nil, nil, CatalogSearchFeatures{})
			out, err := rt.GraphQLHelp(t.Context(), map[string]any{"search": tc.question})
			if err != nil {
				t.Fatal(err)
			}
			hits := out.(*GuideResult).Matches
			i := slices.IndexFunc(hits, func(g core.GuideSummary) bool { return g.ID == tc.guide })
			if i < 0 || len(hits) > 4 {
				t.Fatalf("want %q among the first four for %q, got %v", tc.guide, tc.question, hits)
			}
			t.Logf("%s ranked %d", tc.guide, i+1)
			detail, err := rt.GraphQLHelp(t.Context(), map[string]any{"id": hits[i].ID})
			if err != nil {
				t.Fatal(err)
			}
			guide := detail.(*GuideResult).Guide
			if guide == nil || guide.ID != tc.guide || len(guide.Examples) == 0 || guide.Examples[0].Code == "" || guide.Outcome == "" {
				t.Fatalf("missing guidance for %q: %+v", tc.question, guide)
			}
			if guide.ID == "go:scenarios" {
				text := guide.Markdown()
				if !strings.Contains(text, "GraphQL identifier") || !strings.Contains(text, "option_1") || !strings.Contains(text, "baseline") {
					t.Fatal("the worker needs the option naming rule, a valid example and the reserved name")
				}
			}
			if rt.state.modelDiscoveryAction || rt.state.hasCatalogDetailEvidence() {
				t.Fatal("documentation supplied schema evidence")
			}
		})
	}
}

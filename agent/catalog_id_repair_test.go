package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The ids here are the ones models actually asked for in benchmark generation
// 2028.1, matched against the card ids that run published.
var publishedIDs = []string{
	"table:app:main.accounts",
	"table:app:main.support_tickets",
	"table:app:main.invoices",
	"table:app:main.usage_events",
	"table:app:main.users",
	"table:app:main.account_health",
	"column:app:main.support_tickets.severity",
	"saved_query:open_critical_ticket_count",
	"saved_query:ticket_sla_context",
	"workflow:account_health_report",
	"mutation_pattern:update_row",
}

func TestSuggestCatalogIDsNamesClosestCards(t *testing.T) {
	// table:tickets cannot be resolved, but support_tickets is the card meant.
	got := suggestCatalogIDs("table:tickets", publishedIDs, catalogIDSuggestionLimit)
	if len(got) == 0 {
		t.Fatal("expected candidates for table:tickets")
	}
	if got[0] != "table:app:main.support_tickets" {
		t.Fatalf("leading candidate = %q, want the support_tickets table; all = %v", got[0], got)
	}
	if len(got) > catalogIDSuggestionLimit {
		t.Fatalf("candidates must stay bounded, got %d", len(got))
	}

	// A saved-query miss should prefer saved queries over same-named tables.
	saved := suggestCatalogIDs("saved_query:ticket_count", publishedIDs, catalogIDSuggestionLimit)
	if len(saved) == 0 || !strings.HasPrefix(saved[0], "saved_query:") {
		t.Fatalf("saved-query miss should lead with a saved query, got %v", saved)
	}

	// Nothing plausible must produce nothing rather than noise.
	if got := suggestCatalogIDs("table:zzzz", publishedIDs, catalogIDSuggestionLimit); len(got) != 0 {
		t.Fatalf("unrelated name must yield no candidates, got %v", got)
	}
}

// qualifiedOnlyRuntime serves a card only when asked by its canonical id, which is
// how the real catalog behaves and what makes the retry observable.
type qualifiedOnlyRuntime struct {
	requested []string
}

func (r *qualifiedOnlyRuntime) QueryCatalog(_ context.Context, args map[string]any) (any, error) {
	id, _ := args["id"].(string)
	r.requested = append(r.requested, id)
	for _, published := range publishedIDs {
		if published == id {
			return map[string]any{"cards": []any{map[string]any{"id": id, "summary": "served"}}}, nil
		}
	}
	return map[string]any{"cards": []any{}}, nil
}

func (r *qualifiedOnlyRuntime) GraphQLHelp(context.Context, map[string]any) (any, error) {
	return map[string]any{"cards": []any{}}, nil
}

func (r *qualifiedOnlyRuntime) ValidateWhereClause(context.Context, map[string]any) (any, error) {
	return map[string]any{}, nil
}

func (r *qualifiedOnlyRuntime) ExecuteGraphQL(context.Context, map[string]any) (any, error) {
	return map[string]any{}, nil
}

// TestQueryCatalogNamesTheQualifiedIDAfterShortMiss: a short id is reported
// as a miss, and its full id leads the candidates, so the model's next lookup
// can use it.
func TestQueryCatalogNamesTheQualifiedIDAfterShortMiss(t *testing.T) {
	base := &qualifiedOnlyRuntime{}
	runtime := newProtocolRuntime(base, "Show me the accounts table.", "", 0, nil, nil, CatalogSearchFeatures{})
	for _, id := range publishedIDs {
		runtime.state.catalogIDs[id] = true
	}

	out, err := runtime.QueryCatalog(context.Background(), map[string]any{"id": "table:accounts"})
	if err != nil {
		t.Fatalf("query_catalog returned an error: %v", err)
	}
	result := mapValue(out)
	if len(catalogCards(result)) != 0 {
		t.Fatal("a short id must not be served a card")
	}
	recovery := mapValue(result["recovery"])
	if kind, _ := recovery["kind"].(string); kind != "empty_detail" {
		t.Fatalf("expected an empty_detail recovery, got %v", recovery["kind"])
	}
	payload, _ := json.Marshal(recovery["did_you_mean"])
	var named map[string][]string
	if err := json.Unmarshal(payload, &named); err != nil || len(named["table:accounts"]) == 0 || named["table:accounts"][0] != "table:app:main.accounts" {
		t.Fatalf("the full id must lead the candidates: %s", payload)
	}
	if len(base.requested) != 1 {
		t.Fatalf("a miss must not trigger a retry, got %v", base.requested)
	}
}

// TestQueryCatalogReportsInventedIDWithCandidates keeps the unresolvable case
// honest: no card is invented, and the caller is handed named candidates.
func TestQueryCatalogReportsInventedIDWithCandidates(t *testing.T) {
	base := &qualifiedOnlyRuntime{}
	runtime := newProtocolRuntime(base, "How many open tickets are there?", "", 0, nil, nil, CatalogSearchFeatures{})
	for _, id := range publishedIDs {
		runtime.state.catalogIDs[id] = true
	}

	out, err := runtime.QueryCatalog(context.Background(), map[string]any{"id": "table:tickets"})
	if err != nil {
		t.Fatalf("query_catalog returned an error: %v", err)
	}
	result := mapValue(out)
	if len(catalogCards(result)) != 0 {
		t.Fatal("an invented id must not be served a card")
	}
	recovery := mapValue(result["recovery"])
	if kind, _ := recovery["kind"].(string); kind != "empty_detail" {
		t.Fatalf("expected an empty_detail recovery, got %v", recovery["kind"])
	}
	payload, _ := json.Marshal(recovery["did_you_mean"])
	if !strings.Contains(string(payload), "table:app:main.support_tickets") {
		t.Fatalf("candidates must name the closest published card: %s", payload)
	}
	if len(base.requested) != 1 {
		t.Fatalf("an unresolvable id must not trigger a retry, got %v", base.requested)
	}
}

// TestRecoveryEvidenceCapturesWhatTheModelReceived closes a diagnostic gap that has
// repeatedly forced conclusions to be drawn from source rather than trajectories.
// Action summaries carry recovery codes but not the payload, so whether the
// candidates or the resolved subject actually reached the model was unanswerable.
func TestRecoveryEvidenceCapturesWhatTheModelReceived(t *testing.T) {
	base := &qualifiedOnlyRuntime{}
	runtime := newProtocolRuntime(base, "How many open tickets are there?", "", 0, nil, nil, CatalogSearchFeatures{})
	for _, id := range publishedIDs {
		runtime.state.catalogIDs[id] = true
	}

	if _, err := runtime.QueryCatalog(context.Background(), map[string]any{"id": "table:tickets"}); err != nil {
		t.Fatal(err)
	}
	last := runtime.state.actions[len(runtime.state.actions)-1]
	payload, _ := json.Marshal(last.Evidence)
	for _, want := range []string{"recovery", "did_you_mean", "table:app:main.support_tickets"} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("action evidence must record %q: %s", want, payload)
		}
	}
}

// TestRecoveryEvidenceStaysAbsentWithoutARecovery keeps clean actions clean.
func TestRecoveryEvidenceStaysAbsentWithoutARecovery(t *testing.T) {
	if got := recoveryEvidence(map[string]any{"cards": []any{}}); got != nil {
		t.Fatalf("a call with no recovery must record nothing, got %v", got)
	}
	// Oversized payloads are truncated rather than dropped or stored whole.
	long := strings.Repeat("x", catalogEvidenceFieldLimit*2)
	captured := recoveryEvidence(map[string]any{"recovery": map[string]any{"kind": "empty_detail", "instruction": long}})
	recovery := mapValue(captured["recovery"])
	text, _ := recovery["instruction"].(string)
	if len(text) > catalogEvidenceFieldLimit+8 || !strings.HasSuffix(text, "…") {
		t.Fatalf("oversized payload must be truncated, got %d bytes", len(text))
	}
}

package agent

import (
	"context"
	"os"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestReviewScoresNative(t *testing.T) {
	cfg := Config{Selection: SelectionConfig{Reviews: true, Provider: "typesafe", APIKeyEnv: "TYPESAFE_API_KEY", Model: "jev-latest"}}
	answers := map[string]ax.Value{}
	for key, value := range map[string]float64{"slot0": 2.9, "slot1": 0.1} {
		answers[key] = map[string]ax.Value{"type": "score", "score": value, "confidence": 0.9, "probabilities": map[string]ax.Value{"0": 0.1, "1": 0.0, "2": 0.0, "3": 0.9}, "legend": map[string]ax.Value{"0": "Unrelated", "1": "Tangential", "2": "Plausible", "3": "Direct owner"}}
	}
	transport := ax.NewScriptedTransport([]ax.Value{map[string]ax.Value{"model": "jev-latest", "answers": answers, "usage": map[string]ax.Value{"input_tokens": 22, "output_tokens": 3}}})
	scores, usage, err := ReviewScores(context.Background(), cfg, "Refunds?", "", []string{"Payments", "Support"}, WithClientFactory(func(c Config) (ax.AIClient, error) {
		if c.Provider != "typesafe" || c.Model != "jev-latest" || c.APIKeyEnv != "TYPESAFE_API_KEY" {
			t.Fatal(c.Provider, c.Model)
		}
		return ax.NewAI("typesafe", map[string]ax.Value{"api_key": "scripted-key", "transport": transport}), nil
	}))
	if err != nil || len(transport.Requests) != 1 || len(scores) != 2 || scores[0] != 2.9 || scores[1] != 0.1 || SummarizeUsage(usage).PromptTokens == 0 {
		t.Fatalf("scores %v usage %v err %v", scores, usage, err)
	}
}

func liveSelection() SelectionConfig {
	return SelectionConfig{Provider: os.Getenv("GJ_AGENT_SELECTION_PROVIDER"), Model: os.Getenv("GJ_AGENT_SELECTION_MODEL"), APIKeyEnv: os.Getenv("GJ_AGENT_SELECTION_API_KEY_ENV"), BaseURL: os.Getenv("GJ_AGENT_SELECTION_BASE_URL")}
}

func TestLiveReviewDecision(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("run scripts/agent-review-eval.sh")
	}
	cfg := Config{Provider: "openai", Model: os.Getenv("GJ_REVIEW_MODEL"), APIKeyEnv: "OPENAI_API_KEY"}
	if os.Getenv("GJ_AGENT_SELECTION_REVIEWS") == "true" {
		cfg.Selection = liveSelection()
		cfg.Selection.Reviews = true
		cfg.Selection.StartupBudgetMS = 8000
	}
	start := time.Now()
	scores, usage, err := ReviewScores(context.Background(), cfg, "How should we handle late payment on recurring subscriptions?", "", []string{"Support ticket escalation and response deadlines", "Billing policy for invoices, renewals and collections"})
	t.Logf("selector=%s elapsed=%s scores=%v usage=%+v", cfg.Selection.Model, time.Since(start), scores, SummarizeUsage(usage))
	if err != nil {
		t.Fatalf("provider error (%T): %v", err, err)
	}
	if len(scores) != 2 || scores[1] < 2 || scores[1]-scores[0] < 0.5 {
		t.Fatal("did not distinguish payments from ticket deadlines")
	}
}

// A second native Ax profile exercises the same ranking entry point. A
// provider-name switch to plain numbers would fail before the transport.
func TestReviewScoresAcrossAxProfiles(t *testing.T) {
	cfg := Config{Selection: SelectionConfig{Reviews: true, Provider: "openai-decisions", Model: "gpt-6-luna", APIKeyEnv: "TEST_SELECTOR"}}
	probabilities := []ax.Value{}
	for n, label := range []string{"Unrelated", "Tangential", "Plausible", "Direct owner"} {
		probabilities = append(probabilities, ax.Object("value", n, "label", label, "probability", []float64{0, 0, 0.25, 0.75}[n]))
	}
	transport := ax.NewScriptedTransport([]ax.Value{ax.Object("model", cfg.Selection.Model,
		"answers", ax.Array(ax.Object("name", "slot0", "type", "score", "score", 2.75, "confidence", 0.75, "probabilities", probabilities)),
		"usage", ax.Object("input_tokens", 21, "output_tokens", 3, "total_tokens", 24, "input_tokens_details", ax.Object("cached_tokens", 0, "cache_write_tokens", 0), "output_tokens_details", ax.Object("reasoning_tokens", 0)))})
	scores, usage, err := ReviewScores(t.Context(), cfg, "Who tracks collections?", "", []string{"Finance"}, WithClientFactory(func(c Config) (ax.AIClient, error) {
		return ax.NewAI(c.Provider, ax.Object("api_key", "scripted", "model", c.Model, "transport", transport)), nil
	}))
	if err != nil || len(transport.Requests) != 1 || len(scores) != 1 || scores[0] != 2.75 || SummarizeUsage(usage).TotalTokens != 24 {
		t.Fatal(scores, usage, err)
	}
}

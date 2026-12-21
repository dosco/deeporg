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

func TestLiveReviewDecision(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("run scripts/agent-review-eval.sh")
	}
	cfg := Config{Provider: "openai", Model: os.Getenv("GJ_REVIEW_MODEL"), APIKeyEnv: "OPENAI_API_KEY"}
	if model := os.Getenv("GJ_REVIEW_SELECTOR"); model != "lead" {
		cfg.Selection = SelectionConfig{Reviews: true, Provider: "typesafe", APIKeyEnv: "TYPESAFE_API_KEY", Model: model, StartupBudgetMS: 8000}
	}
	start := time.Now()
	scores, usage, err := ReviewScores(context.Background(), cfg, "How should we handle late payment on recurring subscriptions?", "", []string{"Support ticket escalation and response deadlines", "Billing policy for invoices, renewals and collections"})
	t.Logf("selector=%s elapsed=%s scores=%v usage=%+v", os.Getenv("GJ_REVIEW_SELECTOR"), time.Since(start), scores, SummarizeUsage(usage))
	if err != nil {
		t.Fatalf("provider error (%T): %v", err, err)
	}
	if len(scores) != 2 || scores[1] < 2 || scores[1]-scores[0] < 0.5 {
		t.Fatal("did not distinguish payments from ticket deadlines")
	}
}

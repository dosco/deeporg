package agent

import (
	"fmt"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestBlueprintScoresBatches(t *testing.T) {
	cfg := Config{Selection: SelectionConfig{Enabled: true, Provider: "typesafe", APIKeyEnv: "TEST_KEY", Model: "jev-latest", ContextBytes: 1024}}
	reply := func(n int, score float64) ax.Value {
		answers := map[string]ax.Value{}
		for i := 0; i < n; i++ {
			answers[fmt.Sprintf("slot%d", i)] = ax.Object("type", "score", "score", score, "confidence", 0.9,
				"probabilities", ax.Object("0", 1-score/3, "1", 0.0, "2", 0.0, "3", score/3),
				"legend", ax.Object("0", "Unrelated", "1", "Tangential", "2", "Plausible", "3", "Direct match"))
		}
		return ax.Object("model", "jev-latest", "answers", answers, "usage", ax.Object("input_tokens", 22, "output_tokens", 3))
	}
	transport := ax.NewScriptedTransport([]ax.Value{reply(16, 0.1), reply(1, 2.9), reply(16, 2.9), reply(0, 0.1)})
	opt := WithClientFactory(func(c Config) (ax.AIClient, error) {
		if c.Model != cfg.Selection.Model || c.APIKeyEnv != cfg.Selection.APIKeyEnv {
			t.Fatal("unexpected profile", c.Model)
		}
		return ax.NewAI("typesafe", map[string]ax.Value{"api_key": "scripted", "transport": transport}), nil
	})
	var names []string
	for i := 0; i < 17; i++ {
		names = append(names, fmt.Sprintf("Published count: Queue %d", i))
	}
	scores, usage, err := BlueprintScores(t.Context(), cfg, "open tickets", names, opt)
	if err != nil || len(scores) != 17 || scores[0] != 0.1 || scores[16] != 2.9 || SummarizeUsage(usage).PromptTokens != 44 || len(transport.Requests) != 2 {
		t.Fatal(scores, usage, err)
	}
	scores, usage, err = BlueprintScores(t.Context(), cfg, "open tickets", names, opt)
	if err == nil || len(scores) != 0 || SummarizeUsage(usage).PromptTokens < 22 {
		t.Fatal("incomplete ranking or lost usage", scores, usage, err)
	}
	calls := len(transport.Requests)
	for _, invalid := range [][]string{nil, make([]string, 65), {strings.Repeat("X", 1024)}} {
		if _, _, err = BlueprintScores(t.Context(), cfg, "open tickets", invalid, opt); err == nil {
			t.Fatal("missing size limit")
		}
	}
	cfg.Selection.Enabled = false
	if _, _, err = BlueprintScores(t.Context(), cfg, "open tickets", names, opt); err == nil || len(transport.Requests) != calls {
		t.Fatal("unexpected decision call")
	}
}

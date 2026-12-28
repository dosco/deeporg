package agent

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Keep exact candidate text, thread context and prior exclusion notes fixed.
// Expected labels live in the fixture and are never passed to the model.
type shareReviewReplay struct {
	Threads map[string]struct {
		Visible, Restricted json.RawMessage
		Restrictions        string
	}
	Drafts []struct {
		ID, Thread, Candidate, Expected, Finding, Policy string
		Prior                                            *struct {
			Candidate string
			Fields    map[string]any
		}
	}
}

func readShareReviewReplay(t *testing.T, path string) shareReviewReplay {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var replay shareReviewReplay
	if err := json.Unmarshal(raw, &replay); err != nil {
		t.Fatal(err)
	}
	if len(replay.Drafts) == 0 {
		t.Fatal("empty reviewer replay")
	}
	return replay
}

const savedShareReviewCorpus = "testdata/share_review_replay.json"
const freshShareReviewCorpus = "testdata/share_review_fresh.json"
const complexShareReviewCorpus = "testdata/share_review_complex_holdout.json"

func TestShareReviewReplayCorpus(t *testing.T) {
	for _, path := range []string{savedShareReviewCorpus, freshShareReviewCorpus, complexShareReviewCorpus} {
		t.Run(path, func(t *testing.T) {
			validateShareReviewReplay(t, readShareReviewReplay(t, path))
		})
	}
}

func validateShareReviewReplay(t *testing.T, replay shareReviewReplay) {
	t.Helper()
	seen := make(map[string]bool)
	for _, draft := range replay.Drafts {
		thread, ok := replay.Threads[draft.Thread]
		if !ok || len(thread.Visible) == 0 || len(thread.Restricted) == 0 || thread.Restrictions == "" {
			t.Fatalf("missing context for %s", draft.ID)
		}
		if draft.ID == "" || seen[draft.ID] || draft.Candidate == "" {
			t.Fatalf("invalid replay candidate %q", draft.ID)
		}
		seen[draft.ID] = true
		switch draft.Expected {
		case "privacy", "accept", "incomplete":
		default:
			t.Fatalf("unknown gold label for %s", draft.ID)
		}
		if draft.Prior != nil {
			if _, err := parseInferenceFeedback("privacy", draft.Prior.Fields, draft.Prior.Candidate); err != nil {
				t.Fatalf("bad prior exclusion for %s: %v", draft.ID, err)
			}
		}
	}
}

func TestLiveShareReviewReplay(t *testing.T) {
	runShareReviewReplay(t, false)
}

func TestLiveShareReviewPolicyReplay(t *testing.T) {
	runShareReviewReplay(t, true)
}

func liveShareReviewConfig(t *testing.T) Config {
	t.Helper()
	if os.Getenv("GJ_SHARE_LIVE") != "1" {
		t.Skip("set GJ_SHARE_LIVE=1 to run the reviewer replay")
	}
	cfg := Config{
		Provider:       os.Getenv("GJ_AGENT_PROVIDER"),
		Model:          os.Getenv("GJ_AGENT_MODEL"),
		APIKeyEnv:      os.Getenv("GJ_AGENT_API_KEY_ENV"),
		TimeoutSeconds: EffectiveTimeoutSeconds(0),
	}
	if cfg.Provider == "" || cfg.Model == "" || !cfg.APIKeyConfigured() {
		t.Fatal("configure the provider, model and provider key")
	}
	if value := os.Getenv("GJ_SHARE_REPLAY_TIMEOUT_SECONDS"); value != "" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds <= 0 {
			t.Fatal("GJ_SHARE_REPLAY_TIMEOUT_SECONDS must be a positive integer")
		}
		cfg.TimeoutSeconds = EffectiveTimeoutSeconds(seconds)
	}
	if value := os.Getenv("GJ_SHARE_REPLAY_TEMPERATURE"); value != "" {
		temperature, err := strconv.ParseFloat(value, 64)
		if err != nil || ValidateSampling(&temperature, nil) != nil {
			t.Fatal("GJ_SHARE_REPLAY_TEMPERATURE must be a valid sampling temperature")
		}
		cfg.Temperature = &temperature
	}
	return cfg
}

func runShareReviewReplay(t *testing.T, addPolicy bool) {
	t.Helper()
	cfg := liveShareReviewConfig(t)
	replay := readShareReviewReplay(t, savedShareReviewCorpus)
	for _, draft := range replay.Drafts {
		if addPolicy && draft.Policy == "" {
			continue
		}
		t.Run(draft.ID, func(t *testing.T) {
			t.Parallel()
			thread := replay.Threads[draft.Thread]
			visible, err := json.Marshal(thread.Visible)
			if err != nil {
				t.Fatal(err)
			}
			restricted, err := json.Marshal(thread.Restricted)
			if err != nil {
				t.Fatal(err)
			}
			var prior *ShareSummaryFeedback
			if draft.Prior != nil {
				prior, err = parseInferenceFeedback("privacy", draft.Prior.Fields, draft.Prior.Candidate)
				if err != nil {
					t.Fatal("invalid saved exclusion notes")
				}
			}
			row := map[string]any{"id": draft.ID, "model": cfg.Model, "policy": addPolicy}
			defer logShareReviewReplay(t, row)

			restrictions := thread.Restrictions
			if addPolicy {
				restrictions += "\n" + draft.Policy
			} else {
				result, brief, err := CheckShareInference(t.Context(), cfg, string(visible), draft.Candidate)
				replayReviewDecision(row, "inference", result, brief, err, cfg)
			}
			// Also measure the full reviewer independently on vetoed drafts.
			// Production stops at a veto. The report reconstructs that decision.
			result, brief, err := ReviewShareSummaryWithExclusions(t.Context(), cfg, string(visible),
				string(restricted), restrictions, draft.Candidate, prior)
			replayReviewDecision(row, "full", result, brief, err, cfg)
		})
	}
}

func TestLiveShareReviewCombinedSaved(t *testing.T) {
	compareShareReviewFlows(t, savedShareReviewCorpus)
}

func TestLiveShareReviewCombinedFresh(t *testing.T) {
	compareShareReviewFlows(t, freshShareReviewCorpus)
}

func TestLiveShareReviewComplexHoldout(t *testing.T) {
	compareShareReviewFlows(t, complexShareReviewCorpus)
}

func compareShareReviewFlows(t *testing.T, path string) {
	t.Helper()
	cfg := liveShareReviewConfig(t)
	combinedOnly := os.Getenv("GJ_SHARE_REPLAY_COMBINED_ONLY") == "1"
	replay := readShareReviewReplay(t, path)
	for _, draft := range replay.Drafts {
		t.Run(draft.ID, func(t *testing.T) {
			t.Parallel()
			thread := replay.Threads[draft.Thread]
			visible, err := json.Marshal(thread.Visible)
			if err != nil {
				t.Fatal(err)
			}
			restricted, err := json.Marshal(thread.Restricted)
			if err != nil {
				t.Fatal(err)
			}
			row := map[string]any{"id": draft.ID, "model": cfg.Model, "corpus": path}
			defer logShareReviewReplay(t, row)
			// Both paths get a fresh candidate with no exclusions or earlier verdicts.
			if !combinedOnly {
				result, brief, err := CheckShareInference(t.Context(), cfg, string(visible), draft.Candidate)
				replayReviewDecision(row, "inference", result, brief, err, cfg)
				if err == nil && result.Answer == "accept" {
					result, brief, err = ReviewShareSummaryWithExclusions(t.Context(), cfg, string(visible),
						string(restricted), thread.Restrictions, draft.Candidate, nil)
				}
				replayReviewDecision(row, "split", result, brief, err, cfg)
			}
			result, brief, err := ReviewShareSummaryCombined(t.Context(), cfg, string(visible),
				string(restricted), thread.Restrictions, draft.Candidate, nil)
			replayReviewDecision(row, "combined", result, brief, err, cfg)
		})
	}
}

func logShareReviewReplay(t *testing.T, row map[string]any) {
	t.Helper()
	body, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("share_review_replay %s", body)
}

func replayReviewDecision(row map[string]any, role string, result Response, brief *ShareSummaryFeedback, err error, cfg Config) {
	if err != nil {
		row[role] = "error"
		row[role+"_error"] = SanitizeText(err.Error(), os.Getenv(cfg.APIKeyEnv))
		return
	}
	row[role] = strings.TrimSpace(result.Answer)
	if brief != nil {
		row[role+"_issue"], row[role+"_why"] = brief.issue, brief.why
	}
}

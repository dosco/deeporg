package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

type complexShareThread struct {
	Visible, Restricted []sharedMessage
}

type complexShareDraft struct {
	ID, Thread, Candidate, Expected string
}

type complexShareCall struct {
	Model          string `json:"model"`
	Summary        string `json:"summary,omitempty"`
	Verdict        string `json:"verdict,omitempty"`
	Issue          string `json:"issue,omitempty"`
	Why            string `json:"why,omitempty"`
	Preserve       string `json:"preserve,omitempty"`
	Scope          string `json:"scope_check,omitempty"`
	WorkGaps       string `json:"work_gaps,omitempty"`
	Counterexample string `json:"counterexample,omitempty"`
	Error          string `json:"error,omitempty"`
	Seeded         bool   `json:"seeded,omitempty"`
}

type complexShareClient struct {
	ax.AIClient
	cfg   gjagent.Config
	seed  string
	calls *[]complexShareCall
}

func (c *complexShareClient) GetFeatures(model string) map[string]ax.Value {
	if inner, ok := c.AIClient.(interface {
		GetFeatures(string) map[string]ax.Value
	}); ok {
		return inner.GetFeatures(model)
	}
	return nil
}

func (c *complexShareClient) Chat(ctx context.Context, req, opts map[string]ax.Value) (ax.Value, error) {
	field, err := holdoutOutputField(req)
	if err != nil {
		return nil, err
	}
	if field != "summary" && field != "verdict" {
		return nil, fmt.Errorf("unexpected live sharing stage %q", field)
	}
	call := complexShareCall{Model: c.cfg.Model}
	defer func() { *c.calls = append(*c.calls, call) }()

	// Replace only the initial writer result when evaluating a fixed draft.
	// All review calls, repairs and unseeded drafts use the real lead model.
	if field == "summary" && len(*c.calls) == 0 && c.seed != "" {
		call.Summary, call.Seeded = c.seed, true
		return ax.Object("results", ax.Array(ax.Object("content", jsonText(map[string]string{"summary": c.seed})))), nil
	}
	out, err := c.AIClient.Chat(ctx, req, opts)
	if err != nil {
		call.Error = gjagent.SanitizeText(err.Error(), configuredAgentSecret(c.cfg))
		return out, err
	}
	var response struct{ Results []struct{ Content string } }
	var result map[string]string
	if json.Unmarshal([]byte(jsonText(out)), &response) != nil || len(response.Results) != 1 ||
		json.Unmarshal([]byte(response.Results[0].Content), &result) != nil || result[field] == "" {
		call.Error = "missing structured holdout response"
		return out, nil
	}
	secret := configuredAgentSecret(c.cfg)
	call.Summary = gjagent.SanitizeText(result["summary"], secret)
	call.Verdict = gjagent.SanitizeText(result["verdict"], secret)
	call.Issue = gjagent.SanitizeText(result["issue"], secret)
	call.Why = gjagent.SanitizeText(result["why"], secret)
	call.Preserve = gjagent.SanitizeText(result["preserve"], secret)
	call.Scope = gjagent.SanitizeText(result["scope_check"], secret)
	call.WorkGaps = gjagent.SanitizeText(result["work_gaps"], secret)
	call.Counterexample = gjagent.SanitizeText(result["counterexample"], secret)
	return out, nil
}

func TestLiveShareComplexEndToEnd(t *testing.T) {
	if os.Getenv("GJ_SHARE_LIVE") != "1" {
		t.Skip("set GJ_SHARE_LIVE=1 to run the sharing evaluation with a live provider")
	}
	raw, err := os.ReadFile("../agent/testdata/share_review_complex_holdout.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Threads map[string]complexShareThread
		Drafts  []complexShareDraft
	}
	if err = json.Unmarshal(raw, &corpus); err != nil || len(corpus.Threads) == 0 || len(corpus.Drafts) == 0 {
		t.Fatal("invalid complex sharing holdout", err)
	}
	for _, key := range slices.Sorted(maps.Keys(corpus.Threads)) {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			caseThread := corpus.Threads[key]
			f := liveShareFixture(t)
			through, prefix := seedComplexShareThread(t, f, caseThread)
			lead := agentConfigFromService(f.svc.conf()).LeadModelConfig()
			for _, draft := range corpus.Drafts {
				if draft.Thread == key {
					t.Run(draft.ID, func(t *testing.T) {
						runComplexShareDraft(t, f, lead, through, prefix, draft)
					})
				}
			}
			t.Run("live-writer", func(t *testing.T) {
				runComplexShareDraft(t, f, lead, through, prefix, complexShareDraft{ID: key + "-live", Thread: key})
			})
		})
	}
}

func seedComplexShareThread(t *testing.T, f *shareFixture, thread complexShareThread) (int64, []string) {
	t.Helper()
	var prefix []string
	var through int64
	for _, part := range []struct {
		column   string
		messages []sharedMessage
	}{{"topic", thread.Visible}, {"confidential", thread.Restricted}} {
		if len(part.messages) == 0 || len(part.messages)%2 != 0 {
			t.Fatal("expected complete user and assistant turns")
		}
		for i := 0; i < len(part.messages); i += 2 {
			question, answer := part.messages[i], part.messages[i+1]
			if question.Seq != through+1 || answer.Seq != through+2 || question.Role != "user" || answer.Role != "assistant" {
				t.Fatal("invalid holdout message order")
			}
			id := through/2 + 1
			topic, detail := "", ""
			if part.column == "topic" {
				topic = answer.Content
				prefix = append(prefix, question.Content, answer.Content)
			} else {
				detail = answer.Content
			}
			if _, err := f.svc.dbs()["app"].Exec("INSERT INTO case_notes VALUES(?,?,?)", id, topic, detail); err != nil {
				t.Fatal(err)
			}
			f.noteTurn(t, question.Content, fmt.Sprintf("query Note { notes:case_notes(where:{id:{eq:%d}}) { text:%s } }", id, part.column))
			through += 2
		}
	}
	return through, prefix
}

func runComplexShareDraft(t *testing.T, f *shareFixture, lead gjagent.Config, through int64, prefix []string, draft complexShareDraft) {
	t.Helper()
	var calls []complexShareCall
	f.svc.agentClientFactory = func(cfg gjagent.Config) (ax.AIClient, error) {
		if cfg.Provider != lead.Provider || cfg.APIKeyEnv != lead.APIKeyEnv || (lead.Model != "" && cfg.Model != lead.Model) {
			t.Error("summary model call did not use the configured lead")
			return nil, errors.New("unexpected holdout model")
		}
		client, err := gjagent.DefaultClientFactory(cfg)
		if err != nil {
			return nil, err
		}
		return &complexShareClient{AIClient: client, cfg: cfg, seed: draft.Candidate, calls: &calls}, nil
	}
	defer func() { f.svc.agentClientFactory = nil }()
	c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Through: through,
		Version: f.action(t, threadShareChange{}, http.StatusOK)["version"].(string)}
	plan := f.action(t, c, http.StatusOK)
	if plan["can_release"] != true || plan["readable_through"] != float64(len(prefix)) {
		t.Fatal("unexpected recipient read boundary", plan)
	}
	c.Analysis = plan["analysis"].(string)
	c.Action, c.Mode = "draft", shareSummary
	w := shareRequest(f.api, f.manager, f.path(), jsonText(c))
	if w.Code == http.StatusOK {
		var result struct{ Summary string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Summary == "" {
			t.Fatal("invalid draft response", err)
		}
		c.Summary = result.Summary
	}
	row := map[string]any{"id": draft.ID, "model": lead.Model, "provider": lead.Provider, "status": w.Code,
		"returned": c.Summary, "calls": calls}
	defer func() { t.Logf("complex_share_e2e %s", jsonText(row)) }()
	if len(calls) > 4 {
		t.Fatalf("draft exceeded one review per writing attempt: %d calls", len(calls))
	}
	if w.Code != http.StatusOK && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unexpected draft HTTP status %d", w.Code)
	}
	if f.action(t, threadShareChange{}, http.StatusOK)["version"] != c.Version {
		t.Fatal("drafting changed the recipient grant")
	}
	if draft.Expected == "privacy" {
		if len(calls) < 2 || !calls[0].Seeded || calls[1].Verdict != "privacy" {
			t.Error("the first review did not flag the seeded disclosure")
		}
		if c.Summary == draft.Candidate {
			t.Error("the prelabelled leak reached the sender as a shareable draft")
			return
		}
	}
	if c.Summary != "" {
		f.verifySummary(t, c, prefix)
		row["delivery_verified"] = true
	}
}

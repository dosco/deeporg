package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

// keyRecordingProvider is an OpenAI-compatible endpoint that records the
// bearer token each request carries.
type keyRecordingProvider struct {
	mu     sync.Mutex
	tokens []string
}

func newKeyRecordingProvider(t *testing.T) (*keyRecordingProvider, *httptest.Server) {
	t.Helper()
	p := &keyRecordingProvider{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.tokens = append(p.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(srv.Close)
	return p, srv
}

func (p *keyRecordingProvider) received() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.tokens...)
}

// Acceptance (#655): change the provider, base URL and key source through
// gj_config, then send an agent request. The request builds its client from
// the new values and reaches the new provider with the new key, and the
// schema does not reload.
func TestGJConfigSwitchesAgentModelSourceWithoutReload(t *testing.T) {
	oldProvider, oldSrv := newKeyRecordingProvider(t)
	newProvider, newSrv := newKeyRecordingProvider(t)
	t.Setenv("OLD_API_KEY", "sk-old")
	t.Setenv("NEW_API_KEY", "sk-new")
	dbPath := createSQLiteDBFile(t, "agent-key.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, dbPath)
	ms.service.conf().Agent = AgentConfig{Enabled: true, Provider: "anthropic", Model: "gpt-4.1-mini", BaseURL: oldSrv.URL, APIKeyEnv: "OLD_API_KEY"}

	// Every client the agent builds is recorded, then probed with one chat
	// call so the test sees where that client sends requests and with what key.
	var built []gjagent.Config
	ms.service.agentClientFactory = func(cfg gjagent.Config) (ax.AIClient, error) {
		built = append(built, cfg)
		client, err := gjagent.DefaultClientFactory(cfg)
		if err == nil {
			_, _ = client.Chat(context.Background(), map[string]ax.Value{
				"chat_prompt": []ax.Value{map[string]ax.Value{"role": "user", "content": "probe"}},
			}, nil)
		}
		return client, err
	}
	gjBefore := ms.service.gj()

	res, err := previewAndApply(t, ms, newToolRequest(map[string]any{
		"serv": map[string]any{"agent": map[string]any{
			"provider": "openai", "base_url": newSrv.URL, "api_key_env": "NEW_API_KEY",
		}},
	}))
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	var out ConfigUpdateResult
	if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Success || out.ReloadMode != servReloadHot || out.ReloadStrategy != "" {
		t.Fatalf("expected a hot serv-only change with no core reload, got %+v", out)
	}
	if ms.service.gj() != gjBefore {
		t.Fatal("the agent model-source change reloaded the GraphJin schema")
	}
	agent := ms.service.conf().Agent
	if agent.Provider != "openai" || agent.BaseURL != newSrv.URL || agent.APIKeyEnv != "NEW_API_KEY" {
		t.Fatalf("live agent config = provider %q base %q env %q", agent.Provider, agent.BaseURL, agent.APIKeyEnv)
	}

	runner, err := ms.service.agentEntryRunner(agentConfigFromService(ms.service.conf()))
	if err != nil {
		t.Fatalf("agent runner: %v", err)
	}
	_, _ = runner.Run(context.Background(), gjagent.Request{Instruction: "how many accounts are there?"})
	if len(built) == 0 {
		t.Fatal("the agent request built no model client")
	}
	if got := built[0]; got.Provider != "openai" || got.BaseURL != newSrv.URL {
		t.Fatalf("request client built for provider %q at %q, want openai at the new base URL", got.Provider, got.BaseURL)
	}
	if got := newProvider.received(); len(got) == 0 || got[0] != "sk-new" {
		t.Fatalf("new provider received keys %v, want sk-new", got)
	}
	if got := oldProvider.received(); len(got) != 0 {
		t.Fatalf("old provider still received requests after the switch: %v", got)
	}

	t.Setenv("NEW_API_KEY", "sk-rotated")
	built = nil
	_, _ = runner.Run(context.Background(), gjagent.Request{Instruction: "how many accounts are there?"})
	if got := newProvider.received(); got[len(got)-1] != "sk-rotated" {
		t.Fatalf("request after rotating the key carried %q, want sk-rotated", got[len(got)-1])
	}
}

// A bad provider or a missing key fails the next request closed.
func TestGJConfigBadModelSourceFailsRequestClosed(t *testing.T) {
	t.Setenv("LIVE_API_KEY", "sk-live")
	t.Setenv("ABSENT_API_KEY", "")
	dbPath := createSQLiteDBFile(t, "agent-bad.sqlite3", true)
	ms := newTransactionalConfigMCPServer(t, dbPath)
	ms.service.conf().Agent = AgentConfig{Enabled: true, Provider: "openai", APIKeyEnv: "LIVE_API_KEY"}

	apply := func(agent map[string]any) {
		t.Helper()
		res, err := previewAndApply(t, ms, newToolRequest(map[string]any{"serv": map[string]any{"agent": agent}}))
		if err != nil {
			t.Fatalf("update: %v", err)
		}
		var out ConfigUpdateResult
		if err := json.Unmarshal([]byte(assertToolSuccess(t, res)), &out); err != nil || !out.Success {
			t.Fatalf("update %v failed: %+v err=%v", agent, out, err)
		}
	}
	run := func() error {
		t.Helper()
		runner, err := ms.service.agentEntryRunner(agentConfigFromService(ms.service.conf()))
		if err != nil {
			return err
		}
		_, err = runner.Run(context.Background(), gjagent.Request{Instruction: "how many accounts are there?"})
		return err
	}

	apply(map[string]any{"provider": "no-such-profile"})
	if err := run(); err == nil || !strings.Contains(err.Error(), "no-such-profile") {
		t.Fatalf("bad provider: err = %v, want the request refused naming the provider", err)
	}

	apply(map[string]any{"provider": "openai", "api_key_env": "ABSENT_API_KEY"})
	if err := run(); !errors.Is(err, gjagent.ErrMissingAPIKey) {
		t.Fatalf("missing key: err = %v, want ErrMissingAPIKey", err)
	}
}

// A runtime write may switch key sources but never widen which secrets the
// agent can send out.
func TestValidateAgentModelSourcePatch(t *testing.T) {
	conf := &Config{}
	conf.Agent = AgentConfig{Provider: "openai", APIKeyEnv: "OPENAI_API_KEY"}
	ok := []map[string]any{
		{"provider": "anthropic", "api_key_env": "ANTHROPIC_API_KEY"},
		{"base_url": "https://llm.internal.example/v1"},
		{"base_url": ""},
	}
	for _, patch := range ok {
		if _, _, err := validateServConfigPatchFor(conf, map[string]any{"agent": patch}); err != nil {
			t.Errorf("patch %v refused: %v", patch, err)
		}
	}
	refused := map[string]map[string]any{
		"both key sources":         {"api_key_env": "OPENAI_API_KEY", "api_key_file": "agent.key"},
		"key file outside the dir": {"api_key_file": "/etc/passwd"},
		"key file escaping":        {"api_key_file": "../agent.key"},
		"non-key variable":         {"api_key_env": "DATABASE_PASSWORD"},
		"empty provider":           {"provider": ""},
		"non-http base url":        {"base_url": "file:///etc/passwd"},
		"credentials in base url":  {"base_url": "https://user:pass@llm.example/v1"},
		"non-string provider":      {"provider": float64(1)},
	}
	for name, patch := range refused {
		if _, _, err := validateServConfigPatchFor(conf, map[string]any{"agent": patch}); err == nil {
			t.Errorf("%s: patch %v accepted", name, patch)
		}
	}
	// A provider switch must still satisfy the lead's own-key rule.
	withLead := &Config{}
	withLead.Agent = AgentConfig{Provider: "openai", APIKeyEnv: "OPENAI_API_KEY", Lead: gjagent.LeadConfig{Provider: "openai"}}
	if _, _, err := validateServConfigPatchFor(withLead, map[string]any{"agent": map[string]any{"provider": "anthropic", "api_key_env": "ANTHROPIC_API_KEY"}}); err == nil {
		t.Error("a provider switch that strands the lead without its own key was accepted")
	}

	// Writing one source clears the other.
	a := conf.Agent
	applyAgentConfigPatch(&a, map[string]any{"api_key_env": "ANTHROPIC_API_KEY"}, conf)
	if a.APIKeyEnv != "ANTHROPIC_API_KEY" {
		t.Fatalf("switch to env left env %q", a.APIKeyEnv)
	}
}

func TestConfigRejectsAgentKeyFile(t *testing.T) {
	if _, err := NewConfig("agent:\n  api_key_file: /run/secrets/agent.key\n", "yaml"); err == nil || !strings.Contains(err.Error(), "api_key_file") {
		t.Fatalf("unexpected result for a key file: %v", err)
	}
}

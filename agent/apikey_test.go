package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

// recordingProvider is an OpenAI-compatible endpoint that records the bearer
// token of every request it receives.
type recordingProvider struct {
	mu     sync.Mutex
	tokens []string
	paths  []string
}

func (p *recordingProvider) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.tokens = append(p.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		p.paths = append(p.paths, r.URL.Path)
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (p *recordingProvider) lastToken(t *testing.T) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tokens) == 0 {
		t.Fatal("the provider received no request")
	}
	return p.tokens[len(p.tokens)-1]
}

func chatOnce(t *testing.T, cfg Config) {
	t.Helper()
	client, err := DefaultClientFactory(cfg)
	if err != nil {
		t.Fatalf("build client: %v", err)
	}
	_, _ = client.Chat(context.Background(), map[string]ax.Value{
		"chat_prompt": []ax.Value{map[string]ax.Value{"role": "user", "content": "hi"}},
	}, nil)
}

func TestDefaultClientFactoryReadsCurrentKey(t *testing.T) {
	provider := &recordingProvider{}
	srv := provider.server(t)
	cfg := Config{Provider: "openai", Model: "gpt-4.1-mini", BaseURL: srv.URL, APIKeyEnv: "DEEPORG_TEST_TOKEN"}
	for _, key := range []string{"sk-first", "sk-rotated"} {
		t.Setenv(cfg.APIKeyEnv, key+"\n")
		chatOnce(t, cfg)
		if provider.lastToken(t) != key {
			t.Fatal("provider did not receive the current key")
		}
	}
	t.Setenv(cfg.APIKeyEnv, "")
	if _, err := cfg.ResolveAPIKey(); !errors.Is(err, ErrMissingAPIKey) || cfg.APIKeyConfigured() {
		t.Fatal("missing credential accepted")
	}
	cfg.Lead = LeadConfig{Provider: "anthropic", APIKeyEnv: "ANTHROPIC_API_KEY"}
	if cfg.LeadModelConfig().KeySource() != "ANTHROPIC_API_KEY" {
		t.Fatal("lead shared a key across providers")
	}
	if (Config{}).KeySource() != defaultAPIKeyEnv {
		t.Fatal("wrong default credential")
	}
}

func TestUnnamedModelGetsACurrentOne(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"openai with no model", Config{Provider: "openai"}, "gpt-6-luna"},
		{"no provider at all", Config{}, "gpt-6-luna"},
		{"provider in capitals", Config{Provider: "OpenAI"}, "gpt-6-luna"},
		{"a named model is kept", Config{Provider: "openai", Model: "gpt-6-astra"}, "gpt-6-astra"},
		{"another server keeps its own names", Config{Provider: "openai", BaseURL: "http://localhost:11434/v1"}, ""},
		{"a provider not measured keeps the library's choice", Config{Provider: "anthropic"}, ""},
	} {
		if got := tc.cfg.withDefaults().Model; got != tc.want {
			t.Errorf("%s: model = %q, want %q", tc.name, got, tc.want)
		}
	}
	// The lead on another provider must not inherit the data agent's default.
	lead := Config{Provider: "openai", Lead: LeadConfig{Provider: "anthropic"}}.LeadModelConfig()
	if got := lead.withDefaults().Model; got != "" {
		t.Errorf("a lead on another provider got the model %q", got)
	}
}

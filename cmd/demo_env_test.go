package main

import (
	"bytes"
	"fmt"
	"github.com/subosito/gotenv"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Explicit opt-in environment loading for live model tests only.
func loadDemoEnvFile(envPath string, out io.Writer) error {
	if abs, err := filepath.Abs(envPath); err == nil {
		envPath = abs
	}

	info, err := os.Stat(envPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("demo env path is a directory: %s", envPath)
	}

	if err := gotenv.Load(envPath); err != nil {
		return err
	}
	if out != nil {
		fmt.Fprintf(out, "demo env %-18s loaded %s\n", ".env", envPath)
	}
	return nil
}

func TestLoadDemoEnvInfersAgentFromOpenAIKey(t *testing.T) {
	unsetEnv(t, "GO_ENV", "GOOGLE_APIKEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GJ_AGENT_ENABLED", "GJ_AGENT_API_KEY_ENV", "GJ_AGENT_PROVIDER", "GJ_AGENT_MAX_STEPS", "GJ_AGENT_TIMEOUT_SECONDS")
	t.Setenv("OPENAI_API_KEY", "from-openai")

	var out bytes.Buffer
	applyDemoAgentEnvDefaults(&out)
	if _, ok := os.LookupEnv("GJ_AGENT_ENABLED"); ok {
		t.Fatalf("GJ_AGENT_ENABLED should be omitted; mode defaults enable the agent")
	}
	if got := os.Getenv("GJ_AGENT_API_KEY_ENV"); got != "OPENAI_API_KEY" {
		t.Fatalf("GJ_AGENT_API_KEY_ENV = %q, want OPENAI_API_KEY", got)
	}
	if got := os.Getenv("GJ_AGENT_PROVIDER"); got != "openai" {
		t.Fatalf("GJ_AGENT_PROVIDER = %q, want openai", got)
	}
	if got := os.Getenv("GO_ENV"); got != "agentic" {
		t.Fatalf("GO_ENV = %q, want agentic", got)
	}
	if got := os.Getenv("GJ_AGENT_MAX_STEPS"); got != "8" {
		t.Fatalf("GJ_AGENT_MAX_STEPS = %q, want 8", got)
	}
	if got := os.Getenv("GJ_AGENT_TIMEOUT_SECONDS"); got != "300" {
		t.Fatalf("GJ_AGENT_TIMEOUT_SECONDS = %q, want 300", got)
	}
	if !strings.Contains(out.String(), "enabled agentic mode with OPENAI_API_KEY") {
		t.Fatalf("expected agent inference message, got %q", out.String())
	}
}

func TestLoadDemoEnvDoesNotOverrideExplicitAgentEnv(t *testing.T) {
	unsetEnv(t, "GO_ENV", "GOOGLE_APIKEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GJ_AGENT_ENABLED", "GJ_AGENT_API_KEY_ENV", "GJ_AGENT_PROVIDER", "GJ_AGENT_MAX_STEPS", "GJ_AGENT_TIMEOUT_SECONDS")
	t.Setenv("GO_ENV", "agentic")
	t.Setenv("OPENAI_API_KEY", "from-openai")
	t.Setenv("GJ_AGENT_ENABLED", "false")
	t.Setenv("GJ_AGENT_API_KEY_ENV", "CUSTOM_AGENT_KEY")
	t.Setenv("GJ_AGENT_PROVIDER", "custom")
	t.Setenv("GJ_AGENT_MAX_STEPS", "4")
	t.Setenv("GJ_AGENT_TIMEOUT_SECONDS", "45")

	applyDemoAgentEnvDefaults(nil)
	if got := os.Getenv("GJ_AGENT_ENABLED"); got != "false" {
		t.Fatalf("GJ_AGENT_ENABLED = %q, want false", got)
	}
	if got := os.Getenv("GJ_AGENT_API_KEY_ENV"); got != "CUSTOM_AGENT_KEY" {
		t.Fatalf("GJ_AGENT_API_KEY_ENV = %q, want CUSTOM_AGENT_KEY", got)
	}
	if got := os.Getenv("GJ_AGENT_PROVIDER"); got != "custom" {
		t.Fatalf("GJ_AGENT_PROVIDER = %q, want custom", got)
	}
	if got := os.Getenv("GO_ENV"); got != "agentic" {
		t.Fatalf("GO_ENV = %q, want agentic", got)
	}
	if got := os.Getenv("GJ_AGENT_MAX_STEPS"); got != "4" {
		t.Fatalf("GJ_AGENT_MAX_STEPS = %q, want 4", got)
	}
	if got := os.Getenv("GJ_AGENT_TIMEOUT_SECONDS"); got != "45" {
		t.Fatalf("GJ_AGENT_TIMEOUT_SECONDS = %q, want 45", got)
	}
}

func TestLoadDemoEnvPinnedProviderSelectsItsOwnKey(t *testing.T) {
	unsetEnv(t, "GO_ENV", "GOOGLE_APIKEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GJ_AGENT_ENABLED", "GJ_AGENT_API_KEY_ENV", "GJ_AGENT_MAX_STEPS", "GJ_AGENT_TIMEOUT_SECONDS")
	t.Setenv("OPENAI_API_KEY", "from-openai")
	t.Setenv("GOOGLE_API_KEY", "from-google")
	t.Setenv("GJ_AGENT_PROVIDER", "gemini")

	var out bytes.Buffer
	applyDemoAgentEnvDefaults(&out)
	if got := os.Getenv("GJ_AGENT_API_KEY_ENV"); got != "GOOGLE_API_KEY" {
		t.Fatalf("GJ_AGENT_API_KEY_ENV = %q, want GOOGLE_API_KEY; a pinned provider must not inherit the OpenAI key", got)
	}
	if got := os.Getenv("GJ_AGENT_PROVIDER"); got != "gemini" {
		t.Fatalf("GJ_AGENT_PROVIDER = %q, want gemini", got)
	}
	if strings.Contains(out.String(), "warning") {
		t.Fatalf("unexpected warning when a matching key exists: %q", out.String())
	}
}

func TestLoadDemoEnvPinnedProviderResolvesUnlistedKey(t *testing.T) {
	unsetEnv(t, "GO_ENV", "GOOGLE_APIKEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY", "GJ_AGENT_ENABLED", "GJ_AGENT_API_KEY_ENV", "GJ_AGENT_MAX_STEPS", "GJ_AGENT_TIMEOUT_SECONDS")
	t.Setenv("DEEPSEEK_API_KEY", "from-deepseek")
	t.Setenv("GJ_AGENT_PROVIDER", "deepseek")

	applyDemoAgentEnvDefaults(nil)
	if got := os.Getenv("GJ_AGENT_API_KEY_ENV"); got != "DEEPSEEK_API_KEY" {
		t.Fatalf("GJ_AGENT_API_KEY_ENV = %q, want DEEPSEEK_API_KEY", got)
	}
	if got := os.Getenv("GO_ENV"); got != "agentic" {
		t.Fatalf("GO_ENV = %q, want agentic; a provider-only key must still enable the agent", got)
	}
}

func TestLoadDemoEnvPinnedProviderWithoutKeyWarns(t *testing.T) {
	unsetEnv(t, "GO_ENV", "GOOGLE_APIKEY", "GOOGLE_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GJ_AGENT_ENABLED", "GJ_AGENT_API_KEY_ENV", "GJ_AGENT_MAX_STEPS", "GJ_AGENT_TIMEOUT_SECONDS")
	t.Setenv("OPENAI_API_KEY", "from-openai")
	t.Setenv("GJ_AGENT_PROVIDER", "gemini")

	var out bytes.Buffer
	applyDemoAgentEnvDefaults(&out)
	if !strings.Contains(out.String(), "gemini is pinned but no matching key variable is set") {
		t.Fatalf("expected a pinned-provider warning, got %q", out.String())
	}
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
}

func unsetEnv(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
}

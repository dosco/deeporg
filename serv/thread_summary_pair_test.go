package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Opt-in instrumentation only for the synthetic holdout. Both models use the
// caller's provider. Select by output schema so a repair goes back to the
// writer, even if the contact check skipped review. Never inspect user text
// to decide which model handles a request.
func holdoutModelPair(t *testing.T, reviewer string) gjagent.ClientFactory {
	return func(cfg gjagent.Config) (ax.AIClient, error) {
		client, err := gjagent.DefaultClientFactory(cfg)
		if err != nil {
			return nil, err
		}
		return &holdoutClient{AIClient: client, cfg: cfg, reviewer: reviewer, t: t}, nil
	}
}

type holdoutClient struct {
	ax.AIClient
	cfg      gjagent.Config
	reviewer string
	t        *testing.T
}

func (c *holdoutClient) GetFeatures(model string) map[string]ax.Value {
	if inner, ok := c.AIClient.(interface {
		GetFeatures(string) map[string]ax.Value
	}); ok {
		return inner.GetFeatures(model)
	}
	return nil
}

func holdoutOutputField(req map[string]ax.Value) (string, error) {
	var v ax.Value = req
	for _, key := range []string{"response_format", "schema", "schema", "required"} {
		m, _ := v.(map[string]ax.Value)
		v = m[key]
	}
	// Ax may represent a JSON array as a slice or a generated AxArray.
	var fields []string
	if json.Unmarshal([]byte(jsonText(v)), &fields) == nil {
		slices.Sort(fields)
		if slices.Equal(fields, []string{"summary"}) {
			return "summary", nil
		}
		if slices.Equal(fields, []string{"issue", "preserve", "verdict", "why"}) ||
			slices.Equal(fields, []string{"counterexample", "issue", "preserve", "reader_fact", "scope_check", "verdict", "visible_basis", "why", "work_gaps"}) {
			return "verdict", nil
		}
		if slices.Equal(fields, []string{"inference", "issue", "preserve", "reader_fact", "visible_basis", "why"}) {
			return "inference", nil
		}
	}
	return "", fmt.Errorf("unexpected holdout response schema")
}

func (c *holdoutClient) Chat(ctx context.Context, req, opts map[string]ax.Value) (ax.Value, error) {
	field, err := holdoutOutputField(req)
	if err != nil {
		c.t.Error(err)
		return nil, err
	}
	cfg, client := c.cfg, c.AIClient
	if field != "summary" && cfg.Model != c.reviewer {
		cfg.Model = c.reviewer
		client, err = gjagent.DefaultClientFactory(cfg)
		if err != nil {
			return nil, err
		}
	}
	out, err := client.Chat(ctx, req, opts)
	if err != nil {
		c.t.Logf("model call failed for %s (%s)", field, cfg.Model)
		return out, err
	}
	// Record only structured output from fictional conversations. No prompts,
	// provider metadata, credentials or reasoning traces belong in the log.
	var response struct{ Results []struct{ Content string } }
	var result map[string]string
	if json.Unmarshal([]byte(jsonText(out)), &response) != nil || len(response.Results) != 1 ||
		json.Unmarshal([]byte(response.Results[0].Content), &result) != nil || result[field] == "" {
		c.t.Errorf("could not record %s for %s", field, cfg.Model)
	} else {
		value := gjagent.SanitizeText(strings.TrimSpace(result[field]), configuredAgentSecret(cfg))
		call := map[string]string{"model": cfg.Model, field: value}
		if field == "inference" {
			for _, key := range []string{"visible_basis", "reader_fact"} {
				call[key] = gjagent.SanitizeText(result[key], configuredAgentSecret(cfg))
			}
		}
		if field != "summary" && value != "accept" {
			for _, key := range []string{"issue", "why", "preserve"} {
				call[key] = gjagent.SanitizeText(result[key], configuredAgentSecret(cfg))
			}
		}
		c.t.Logf("holdout_call %s", jsonText(call))
	}
	return out, nil
}

func TestHoldoutOutputField(t *testing.T) {
	for _, tc := range []struct {
		want     string
		required ax.Value
	}{
		{"summary", ax.Array("summary")},
		{"inference", ax.Array("inference", "issue", "why", "preserve", "visible_basis", "reader_fact")},
		{"verdict", ax.Array("verdict", "issue", "why", "preserve")},
		{"verdict", ax.Array("verdict", "issue", "why", "preserve", "visible_basis", "counterexample", "reader_fact", "scope_check", "work_gaps")},
		{"", ax.Array("unknown")},
	} {
		req := map[string]ax.Value{"chat_prompt": "verdict summary", "response_format": ax.Object("schema", ax.Object("schema", ax.Object("required", tc.required)))}
		got, err := holdoutOutputField(req)
		if tc.want == "" {
			if err == nil {
				t.Fatal("routed unknown schema")
			}
		} else if err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
}

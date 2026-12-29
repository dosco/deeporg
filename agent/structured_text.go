package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

// structuredTextCall runs a single tool-free program for draft and review
// requests. The caller supplies the allowed inputs and accounts for usage.
func structuredTextCall(ctx context.Context, cfg Config, signature, field string, input map[string]ax.Value, opts ...Option) (Response, map[string]any, error) {
	a := newAgent(cfg, nil, opts...)
	cfg = a.config
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	client, err := a.newClient(cfg)
	if err != nil {
		return Response{}, nil, err
	}
	if client == nil {
		return Response{}, nil, errors.New("no model available")
	}
	client = wrapServiceTierAIClient(client, cfg.ServiceTier)
	client = a.rateLimiter.WrapAIClient(client, cfg.Provider, cfg.Model)
	options := modelForwardOptions(cfg, nil)
	options["maxRetries"], options["max_retries"] = 0, 0
	program := a.newFinalizer(signature, options)
	out, err := program.Forward(ctx, client, input, options)
	resp := Response{Usage: usageSummary(program)}
	if err != nil {
		return resp, nil, err
	}
	fields := mapValue(normalizeValue(out))
	value, ok := fields[field].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return resp, nil, errors.New("missing response field")
	}
	resp.Answer = strings.TrimSpace(value)
	resp.Status = StatusAnswered
	return resp, fields, nil
}

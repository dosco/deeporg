package agent

import (
	"context"
	"errors"
	"slices"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

// BlueprintScores rates display names only. Each pinned pair is a single
// candidate, so a decision cannot combine a bot with someone else's skill.
// Keep decision calls independent of the lead and discard partial rankings.
func BlueprintScores(ctx context.Context, cfg Config, request string, names []string, opts ...Option) ([]float64, any, error) {
	c := cfg.Selection.withDefaults()
	if !c.Enabled || c.Validate() != nil || len(names) == 0 || len(names) > 64 || len(request)+len(stringify(names)) > c.ContextBytes {
		return nil, nil, errors.New("Blueprint selection unavailable")
	}
	model := c.modelConfig()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.StartupBudgetMS)*time.Millisecond)
	defer cancel()
	var scores []float64
	var usage any
	for batch := range slices.Chunk(names, 16) {
		if ctx.Err() != nil {
			return nil, usage, ctx.Err()
		}
		values, u, err := scoreCandidates(ctx, cfg, model,
			"Match a recurring monitoring request. Rate a published count by the quantity being watched, not the records that would change. Rate a bot and pinned skill together by their fit for the requested work. Honor specific names and exclusions. Multiple alternatives can fit equally well. Rate unrelated or insufficiently specified choices low.",
			"Unrelated, Tangential, Plausible, Direct match", "request:string, candidates:string",
			map[string]ax.Value{"request": request, "candidates": stringify(batch)}, batch, opts...)
		usage = mergedUsage(usage, u)
		if err != nil {
			return nil, usage, err
		}
		scores = append(scores, values...)
	}
	return scores, usage, ctx.Err()
}

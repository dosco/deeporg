package core

import (
	"context"
	"encoding/json"
	"errors"
)

// ImpactPreview holds a private, process-local review proof. Only the trusted
// host may retain it for confirmation. The exported report is for display.
type ImpactPreview struct {
	unmet    bool
	Impact   OutcomeReport   `json:"impact"`
	Mutation json.RawMessage `json:"mutation"`
	preview  MutationPreview
	limits   dataDirectives
}

// PreviewImpact measures one @outcome selection on both sides of a rolled
// back local mutation. Use only with fully transactional effects. A trigger
// calling an external system cannot be rolled back. Sequence values may advance.
func (g *GraphJin) PreviewImpact(ctx context.Context, measure ReviewQuery, mutation string, vars json.RawMessage, rc *RequestConfig) (ImpactPreview, error) {
	var empty ImpactPreview
	engine, err := g.getEngine()
	if err != nil {
		return empty, err
	}
	doc, err := ParseDocument(measure.Query)
	if err != nil {
		return empty, err
	}
	req, err := engine.documentRequest(doc, measure.Variables, rc)
	if err != nil {
		return empty, err
	}
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return empty, err
	}
	d, err := s.dataDirectives()
	if err != nil {
		return empty, err
	}
	if !d.outcome {
		return empty, errOutcomeShape
	}
	ctx, cancel, err := d.goalContext(ctx)
	if err != nil {
		return empty, err
	}
	defer cancel()
	ctx = WithoutDataCache(ctx)
	spec, err := s.resolveOutcome(ctx, false, d)
	if err != nil {
		return empty, err
	}
	if len(spec.labels) != 1 || spec.want != nil {
		return empty, errors.New("impact requires one @outcome root without want")
	}
	preview, err := g.PreviewMutation(ctx, spec.read, mutation, vars, rc)
	if err != nil {
		return empty, err
	}
	if preview.proof.generation.Value() != engine || preview.proof.source != spec.source || g.Load() != engine || !SourceAccessStillCurrent(ctx) {
		return empty, ErrReviewedDataChanged
	}
	before, err := spec.decode(preview.Before, 0)
	if err != nil {
		return empty, err
	}
	after, err := spec.decode(preview.After, 0)
	if err != nil {
		return empty, err
	}
	before.reading.Label = "before"
	after.reading.Label = "after"
	preview.proof.after = receiptHash(preview.After)
	impact := spec.reconcile(&before, after)
	return ImpactPreview{Impact: impact, unmet: impact.Check != nil && !impact.Check.Met, Mutation: cloneBytes(preview.Mutation), preview: preview, limits: d}, nil
}

// ErrOutcomeUnmet means the preview failed its required bound.
var ErrOutcomeUnmet = errors.New("preview did not meet the required outcome")

// ApplyReviewedImpact commits only if both the baseline and the resulting
// contributions still match the approved preview. The host must separately
// authorize, expire and claim the decision once.
func (g *GraphJin) ApplyReviewedImpact(ctx context.Context, reviewed ImpactPreview) (*Result, error) {
	if reviewed.preview.proof == nil || reviewed.preview.proof.after == "" {
		return nil, ErrReviewedDataChanged
	}
	if reviewed.unmet {
		return nil, ErrOutcomeUnmet
	}
	ctx, cancel, err := reviewed.limits.goalContext(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	return g.ApplyReviewedMutation(WithoutDataCache(ctx), reviewed.preview)
}

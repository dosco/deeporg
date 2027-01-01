package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// WithOutcome adds an exact, same-source outcome check to a durable row
// review. Use the returned review for PreviewRowsTx and rebuild it from
// trusted inputs for ApplyReviewedRowsTx or GraphQLWithReviewedReceipt.
// Preview fills report, if non-nil, after the rollback. Keep the digest,
// never a client-supplied report, with the decision. A missed bound cannot
// be confirmed. The host must authorize the decision and its lifetime.
func (r RowReview) WithOutcome(measure ReviewQuery, report *OutcomeReport) RowReview {
	r.impact = &rowImpact{measure: ReviewQuery{Query: measure.Query, Variables: cloneBytes(measure.Variables)}, report: report}
	return r
}

type rowImpact struct {
	scenarios *scenarioReview
	measure   ReviewQuery
	report    *OutcomeReport
}

// The target rows and measure share the existing serializable transaction.
// Compare the baseline before dispatch and the exact contributions after
// dispatch. Returning an error also rolls back a pending receipt.
func (g *GraphJin) reviewImpactTx(ctx context.Context, tx *sql.Tx, r RowReview, rows, expected string, write func(context.Context) error) (string, OutcomeReport, error) {
	if r.impact.scenarios != nil {
		return g.scenariosTx(ctx, tx, r, *r.impact.scenarios, expected, write)
	}
	var empty OutcomeReport
	engine, err := g.getEngine()
	if err != nil {
		return "", empty, err
	}
	measure := r.impact.measure
	doc, err := ParseDocument(measure.Query)
	if err != nil {
		return "", empty, err
	}
	rc := &RequestConfig{Tx: tx}
	if r.Namespace != "" {
		rc.SetNamespace(r.Namespace)
	}
	req, err := engine.documentRequest(doc, measure.Variables, rc)
	if err != nil {
		return "", empty, err
	}
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return "", empty, err
	}
	d, err := s.dataDirectives()
	if err != nil {
		return "", empty, err
	}
	if !d.outcome {
		return "", empty, errOutcomeShape
	}
	ctx, cancel, err := d.goalContext(WithoutDataCache(ctx))
	if err != nil {
		return "", empty, err
	}
	defer cancel()
	spec, err := s.resolveOutcomeOn(ctx, false, d, tx)
	if err != nil {
		return "", empty, err
	}
	if len(spec.labels) != 1 || spec.want != nil || spec.source != r.Source {
		return "", empty, ErrMutationPreviewUnavailable
	}
	db, ok := engine.GetDatabase(r.Source)
	if !ok {
		return "", empty, ErrMutationPreviewUnavailable
	}
	proof := &reviewProof{review: spec.read, namespace: &s.r.namespace}
	read := func() (outcomeSet, string, error) {
		data, err := engine.readReviewedData(ctx, db, tx, proof)
		if err != nil {
			return outcomeSet{}, "", err
		}
		set, err := spec.decode(data, 0)
		if err != nil {
			return outcomeSet{}, "", err
		}
		if g.Load() != engine || !SourceAccessStillCurrent(ctx) {
			return outcomeSet{}, "", ErrReviewedDataChanged
		}
		if err := ctx.Err(); err != nil {
			return outcomeSet{}, "", err
		}
		return set, receiptHash(data), nil
	}
	scope, err := mutationReviewScope(ctx, nil)
	if err != nil {
		return "", empty, err
	}
	before, b, err := read()
	if err != nil {
		return "", empty, err
	}
	binding, err := json.Marshal([]any{"row-impact-v1", rows, s.role, scope, measure.Query, string(measure.Variables), b})
	if err != nil {
		return "", empty, err
	}
	base := receiptHash(binding)
	if expected != "" {
		prior, after, ok := strings.Cut(expected, ".")
		if !ok || prior != base || len(after) != len(base) {
			return "", empty, ErrReviewedDataChanged
		}
	}
	if err := write(ctx); err != nil {
		return "", empty, err
	}
	after, a, err := read()
	if err != nil {
		return "", empty, err
	}
	digest := base + "." + a
	before.reading.Label, after.reading.Label = "before", "after"
	report := spec.reconcile(&before, after)
	if expected != "" && (expected != digest || report.Check != nil && !report.Check.Met) {
		return "", empty, ErrReviewedDataChanged
	}
	if report.Check != nil && !report.Check.Met {
		// A preview may explain the miss, but cannot authorize it.
		return "", report, nil
	}
	return digest, report, nil
}

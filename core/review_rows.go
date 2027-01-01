package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
)

// RowReview selects the entire visible target set for a durable approval.
// Derive Count and Rows from the same gql.MutationTargets predicate. Count
// selects count_<first key>. Rows includes all keys and reviewed columns.
// The trusted host binds the exact write, source identity and permissions to
// its approval. A digest alone never authorizes a write.
type RowReview struct {
	Source, Root, Namespace string
	Keys                    []string
	Count, Rows             Document
	Variables               json.RawMessage
	impact                  *rowImpact
}

// PreviewRowsTx checks completeness before running a trusted preview callback
// and always rolls back tx. The host supplies a serializable transaction and
// uses that same transaction for the callback's mutation and access checks.
func (g *GraphJin) PreviewRowsTx(ctx context.Context, tx *sql.Tx, review RowReview, preview func(context.Context, []map[string]any) error) (string, error) {
	var digest string
	var report OutcomeReport
	var scenarios ScenarioReport
	var destination *ScenarioReport
	if review.impact != nil && review.impact.scenarios != nil {
		bound := *review.impact.scenarios
		destination = bound.report
		bound.report = &scenarios
		review.impact = &rowImpact{scenarios: &bound}
	}
	err := RollbackCacheTransaction(ctx, tx, func(ctx context.Context) error {
		rows, observed, err := g.reviewRows(ctx, tx, review)
		if err != nil {
			return err
		}
		if review.impact == nil {
			digest = observed
			return preview(ctx, rows)
		}
		digest, report, err = g.reviewImpactTx(ctx, tx, review, observed, "", func(c context.Context) error { return preview(c, rows) })
		return err
	})
	if err != nil {
		return "", err
	}
	if review.impact != nil && review.impact.report != nil {
		*review.impact.report = report
	}
	if destination != nil {
		*destination = scenarios
	}
	return digest, nil
}

// ApplyReviewedRowsTx rechecks a persisted preview in the caller's serializable
// transaction. The host must run the approved write on tx and roll back on
// any error. Use RunCacheTransaction to publish effects only after commit.
func (g *GraphJin) ApplyReviewedRowsTx(ctx context.Context, tx *sql.Tx, review RowReview, expected string, apply func(context.Context) error) error {
	if expected == "" {
		return ErrReviewedDataChanged
	}
	_, observed, err := g.reviewRows(ctx, tx, review)
	if err != nil {
		return err
	}
	if review.impact != nil {
		_, _, err = g.reviewImpactTx(ctx, tx, review, observed, expected, apply)
		return err
	}
	return applyIfReviewed(ctx, observed, expected, apply)
}

func applyIfReviewed(ctx context.Context, observed, expected string, apply func(context.Context) error) error {
	if observed != expected || !SourceAccessStillCurrent(ctx) {
		return ErrReviewedDataChanged
	}
	if err := apply(ctx); err != nil {
		return err
	}
	if !SourceAccessStillCurrent(ctx) {
		return ErrReviewedDataChanged
	}
	return nil
}

func (g *GraphJin) reviewRows(ctx context.Context, tx *sql.Tx, r RowReview) ([]map[string]any, string, error) {
	if tx == nil || len(r.Keys) == 0 || r.Root == "" || r.Source == "" || !r.Count.IsQuery() || !r.Rows.IsQuery() {
		return nil, "", ErrMutationPreviewUnavailable
	}
	rc := &RequestConfig{Tx: tx}
	if r.Namespace != "" {
		rc.SetNamespace(r.Namespace)
	}
	read := func(doc Document) ([]map[string]any, error) {
		res, err := g.Execute(WithReportRead(ctx, r.Source), doc, r.Variables, rc)
		if err != nil {
			return nil, err
		}
		if res == nil || len(res.Errors) != 0 {
			return nil, ErrMutationPreviewUnavailable
		}
		var data map[string][]map[string]any
		dec := json.NewDecoder(bytes.NewReader(res.Data))
		dec.UseNumber()
		if dec.Decode(&data) != nil || len(data) != 1 || data[r.Root] == nil {
			return nil, ErrMutationPreviewUnavailable
		}
		return data[r.Root], nil
	}
	count, err := read(r.Count)
	if err != nil {
		return nil, "", err
	}
	if len(count) != 1 {
		return nil, "", ErrMutationPreviewUnavailable
	}
	n, ok := count[0]["count_"+r.Keys[0]].(json.Number)
	size, err := n.Int64()
	if !ok || err != nil || size < 0 || size > 500 {
		return nil, "", ErrMutationPreviewUnavailable
	}
	rows, err := read(r.Rows)
	if err != nil {
		return nil, "", err
	}
	// A full page can be complete. An independent count also detects tighter
	// role limits, even when the mutation changes its own filter.
	if int64(len(rows)) != size {
		return nil, "", ErrMutationPreviewUnavailable
	}
	digests := make([]string, len(rows))
	for i, row := range rows {
		for _, key := range r.Keys {
			if row[key] == nil {
				return nil, "", ErrMutationPreviewUnavailable
			}
		}
		// Retain the original persisted representation, including the
		// one-element array around each row. JSON numbers stay lossless.
		b, err := json.Marshal([]any{row})
		if err != nil {
			return nil, "", err
		}
		digests[i] = receiptHash(b)
	}
	slices.Sort(digests)
	b, err := json.Marshal([]any{r.Source, r.Root, r.Namespace, r.Keys, digests})
	if err != nil {
		return nil, "", err
	}
	return rows, receiptHash(b), nil
}

package serv

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

const workflowReceipts = "workflow_receipts"

var errStepClaimed = errors.New("workflow step already started or its outcome is unknown; inspect the receipt before starting new work")

// A receipt is independent of both the queue lease and the lifetime of
// the private thread. Never infer from a timeout that code did not run.
func (s *graphjinService) workflowReceipt(ctx context.Context, review, step string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery(workflowReceipts, "id fingerprint state started_at finished_at result_hash").
		Where(gql.Eq("id", reviewKey(review, step))).
		Limit(1))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (s *graphjinService) claimWorkflowStep(ctx context.Context, review, step, fingerprint string) error {
	_, _, ok := s.threadDB()
	if !ok || s.conf().artifactSourceReadOnly() {
		return errReviewAccess
	}
	err := s.insertStoreRow(ctx, workflowReceipts, map[string]any{
		"id": reviewKey(review, step), "fingerprint": fingerprint, "state": "running", "started_at": storeNow(),
	})
	if err != nil {
		if receipt, _ := s.workflowReceipt(ctx, review, step); receipt != nil {
			return errStepClaimed
		}
		return fmt.Errorf("reserve workflow step: %w", err)
	}
	return nil
}

func (s *graphjinService) finishWorkflowStep(parent context.Context, review, step string, result []byte, success bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	db, kind, ok := s.threadDB()
	if !ok || s.conf().artifactSourceReadOnly() {
		return errReviewAccess
	}
	status, digest := "failed", ""
	if success {
		status, digest = "completed", hashString(string(result))
	}
	sql := `mutation { workflow_receipts(
    where: {id: {eq: $v4}, state: {eq: "running"}},
    update: {state: $v1, finished_at: $v2, result_hash: $v3}
  ) { affected_rows } }`
	r, err := s.internalStoreExec(ctx, db, kind, sql, status, storeNow(), digest, reviewKey(review, step))
	if err != nil {
		return fmt.Errorf("finish workflow step: %w", err)
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errStepClaimed
	}
	return nil
}

func (s *graphjinService) workflowReviewDetail(ctx context.Context, q humanReview) map[string]any {
	w := q.Workflow
	out := map[string]any{"name": w.Name, "next": w.Next}
	var receipts []map[string]any
	for _, step := range []string{"prepare", "resume"} {
		r, err := s.workflowReceipt(ctx, q.ID, step)
		if err != nil {
			out["receipts_unavailable"] = true
			continue
		}
		if r == nil {
			continue
		}
		delete(r, "fingerprint")
		r["step"], r["source_hash"] = step, w.SourceHash
		if step == "resume" {
			r["source_hash"] = w.NextHash
		}
		receipts = append(receipts, r)
	}
	out["receipts"] = receipts
	return out
}

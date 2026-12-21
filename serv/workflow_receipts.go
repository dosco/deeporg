package serv

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const workflowReceipts = "workflow_receipts"

var errStepClaimed = errors.New("workflow step already started or its outcome is unknown; inspect the receipt before starting new work")

// A receipt is independent of both the queue lease and the lifetime of
// the private thread. Never infer from a timeout that code did not run.
func (s *graphjinService) workflowReceipt(ctx context.Context, review, step string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, workflowReceipts, `where:{id:{eq:$id}},limit:1`, "id fingerprint state started_at finished_at result_hash", map[string]any{"id": reviewKey(review, step)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (s *graphjinService) claimWorkflowStep(ctx context.Context, review, step, fingerprint string) error {
	db, kind, ok := s.threadDB()
	if !ok || s.conf().artifactSourceReadOnly() {
		return errReviewAccess
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, workflowReceipts)
	arg := func(i int) string { return taskVerifySQLPlaceholder(kind, i) }
	sql := fmt.Sprintf("INSERT INTO %s (id,fingerprint,state,started_at) VALUES (%s,%s,'running',%s)", table, arg(1), arg(2), arg(3))
	_, err := s.internalStoreExec(ctx, db, kind, sql, reviewKey(review, step), fingerprint, storeNow())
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
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, workflowReceipts)
	arg := func(i int) string { return taskVerifySQLPlaceholder(kind, i) }
	sql := fmt.Sprintf("UPDATE %s SET state=%s,finished_at=%s,result_hash=%s WHERE id=%s AND state='running'", table, arg(1), arg(2), arg(3), arg(4))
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

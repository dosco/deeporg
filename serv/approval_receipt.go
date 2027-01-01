package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const approvalReceiptPending = `{"receipt_pending":true}`

var errApprovalCommitUnconfirmed = errors.New("the destination has not confirmed this commit; check again before proposing another change")

func approvalCanCheckCommit(row map[string]any) bool {
	return stringMapValue(row, "status") == approvalStatusApproved &&
		stringMapValue(row, "result_json") == approvalReceiptPending
}

func approvalReceiptRequest(row map[string]any) (key, query string, vars json.RawMessage, rc *core.RequestConfig) {
	key = "approval:" + stringMapValue(row, "id") + ":" + stringMapValue(row, "hash")
	query = stringMapValue(row, "query")
	vars = json.RawMessage(stringMapValue(row, "variables_json"))
	rc = goalRequestConfig(stringMapValue(row, "namespace"))
	return
}

// Enrol ordinary single-source writes when the operator has provisioned
// Core's receipt table. Reviewed writes also require the stored row digest.
func (s *graphjinService) canReceiptApproval(ctx context.Context, row map[string]any) bool {
	id := stringMapValue(row, "id")
	if isDocumentApproval(id) || isConfigApproval(row) ||
		strings.HasPrefix(id, connectorApprovalPrefix) {
		return false
	}
	query, vars := stringMapValue(row, "query"), stringMapValue(row, "variables_json")
	actions := gjagent.MutationActionsWith(query, s.apiRootActions())
	if len(actions) != 1 || len(gjagent.MutationRootFields(query)) != 1 {
		return false
	}
	reviewed := approvalDigest(row) != ""
	if reviewed && !changesExistingRows(actions) || !reviewed && actions[0] != gjagent.CapabilityActionDataInsert {
		return false
	}
	database, table, reason, failures := s.approvalDryRunTarget(ctx, query, vars, stringMapValue(row, "namespace"))
	if reason != "" || len(failures) > 0 || strings.HasPrefix(table, "gj_") {
		return false
	}
	switch kind, _ := s.dryRunDatabaseKind(database); kind {
	case "sqlite", "sqlite3", "postgres", "postgresql", "mysql", "mariadb":
	default:
		return false
	}
	_, err := s.inspectApprovalReceipt(ctx, row)
	return err == nil
}

func (s *graphjinService) runReceiptedApproval(ctx, execCtx context.Context, row map[string]any) (map[string]any, error) {
	expiry, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at"))
	if err != nil {
		return nil, errApprovalStale
	}
	attempt, cancel := context.WithDeadline(execCtx, expiry)
	defer cancel()
	claimCtx, stop := context.WithDeadline(ctx, expiry)
	defer stop()
	if _, err := s.transitionApproval(claimCtx, row, approvalChange{
		from: approvalStatusPending, status: approvalStatusApproved, result: approvalReceiptPending,
	}); err != nil {
		return nil, err
	}
	result, receipt, err := s.applyReceiptedApproval(attempt, row)
	if errors.Is(err, errTargetChanged) || errors.Is(err, core.ErrReviewedDataChanged) {
		return s.transitionApproval(ctx, row, approvalChange{
			from: approvalStatusApproved, status: approvalStatusFailed, message: errTargetChanged.Error(),
		})
	}
	if err != nil || receipt.ID == "" {
		return nil, errApprovalCommitUnconfirmed
	}
	if receipt.Replay {
		return s.settleApprovalReceipt(ctx, row, map[string]any{"receipt": receipt})
	}
	if storedScenario(row) != nil {
		return s.settleApprovalReceipt(ctx, row, struct {
			*core.Result
			Receipt core.MutationReceipt `json:"receipt"`
		}{result, receipt})
	}
	return s.settleApprovalReceipt(ctx, row, result)
}

func (s *graphjinService) applyReceiptedApproval(ctx context.Context, row map[string]any) (*core.Result, core.MutationReceipt, error) {
	key, query, vars, rc := approvalReceiptRequest(row)
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	digest := stringMapValue(details, "target_digest")
	if digest == "" {
		return s.gj().GraphQLWithReceipt(ctx, key, query, vars, rc)
	}
	target, err := s.reviewedApprovalTargets(ctx, row, details, query, string(vars), stringMapValue(row, "namespace"))
	if err != nil {
		return nil, core.MutationReceipt{}, err
	}
	result, receipt, err := s.gj().GraphQLWithReviewedReceipt(core.WithSourceUsage(ctx, nil), key, query, vars, rc, target.review, digest)
	if err == nil && receipt.ID != "" && !receipt.Replay {
		s.recordReviewedApprovalUsage(ctx, row, target.review.Source, result)
	}
	return result, receipt, err
}

func (s *graphjinService) inspectApprovalReceipt(ctx context.Context, row map[string]any) (core.MutationReceipt, error) {
	key, query, vars, rc := approvalReceiptRequest(row)
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	if digest := stringMapValue(details, "target_digest"); digest != "" {
		return s.gj().InspectReviewedMutationReceipt(ctx, key, query, vars, rc, stringMapValue(details, "database"), digest)
	}
	return s.gj().InspectMutationReceipt(ctx, key, query, vars, rc)
}

func (s *graphjinService) checkApprovalCommit(ctx, execCtx context.Context, row map[string]any) (map[string]any, error) {
	receipt, err := s.inspectApprovalReceipt(execCtx, row)
	if err != nil || receipt.ID == "" {
		return nil, errApprovalCommitUnconfirmed
	}
	return s.settleApprovalReceipt(ctx, row, map[string]any{"receipt": receipt})
}

func (s *graphjinService) settleApprovalReceipt(ctx context.Context, row map[string]any, result any) (map[string]any, error) {
	settled, err := s.transitionApproval(ctx, row, approvalChange{
		from: approvalStatusApproved, status: approvalStatusExecuted, result: mustMarshalString(result),
	})
	if err == nil {
		id := stringMapValue(row, "id")
		s.continueAfterDecision(ctx, id)
	}
	return settled, err
}

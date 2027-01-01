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

// Enrol ordinary single-source inserts when the operator has provisioned
// Core's receipt table. Reviewed updates and deletes own a different target
// snapshot transaction. Managed writes and document forms have distinct
// settlement contracts.
func (s *graphjinService) canReceiptApproval(ctx context.Context, row map[string]any) bool {
	id := stringMapValue(row, "id")
	if isDocumentApproval(id) || isConfigApproval(row) || approvalDigest(row) != "" ||
		strings.HasPrefix(id, connectorApprovalPrefix) {
		return false
	}
	key, query, vars, rc := approvalReceiptRequest(row)
	actions := gjagent.MutationActionsWith(query, s.apiRootActions())
	if len(actions) != 1 || actions[0] != gjagent.CapabilityActionDataInsert ||
		len(gjagent.MutationRootFields(query)) != 1 {
		return false
	}
	database, table, reason, failures := s.approvalDryRunTarget(ctx, query, string(vars), stringMapValue(row, "namespace"))
	if reason != "" || len(failures) > 0 || strings.HasPrefix(table, "gj_") {
		return false
	}
	switch kind, _ := s.dryRunDatabaseKind(database); kind {
	case "sqlite", "sqlite3", "postgres", "postgresql", "mysql", "mariadb":
	default:
		return false
	}
	_, err := s.gj().InspectMutationReceipt(ctx, key, query, vars, rc)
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
	key, query, vars, rc := approvalReceiptRequest(row)
	result, receipt, err := s.gj().GraphQLWithReceipt(attempt, key, query, vars, rc)
	if err != nil || receipt.ID == "" {
		return nil, errApprovalCommitUnconfirmed
	}
	if receipt.Replay {
		return s.settleApprovalReceipt(ctx, row, map[string]any{"receipt": receipt})
	}
	return s.settleApprovalReceipt(ctx, row, result)
}

func (s *graphjinService) checkApprovalCommit(ctx, execCtx context.Context, row map[string]any) (map[string]any, error) {
	key, query, vars, rc := approvalReceiptRequest(row)
	receipt, err := s.gj().InspectMutationReceipt(execCtx, key, query, vars, rc)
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
		s.scheduleOutcomeCheck(ctx, id)
		s.continueAfterDecision(ctx, id)
	}
	return settled, err
}

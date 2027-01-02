package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Settled goals keep their private run alongside the execution result. The
// result stays readable by older consumers and only public fields leave the store.
type goalApprovalResult struct {
	core.GoalExecution
	Run      *core.GoalRun `json:"run,omitempty"`
	RepairID string        `json:"repairId,omitempty"`
	Retired  bool          `json:"retired,omitempty"`
}

func repairableGoal(row map[string]any) (goalApprovalResult, bool) {
	status := stringMapValue(row, "status")
	if isObjectiveApproval(row) || !isGoalApproval(row) || (status != approvalStatusFailed && status != approvalStatusExpired) {
		return goalApprovalResult{}, false
	}
	var stored goalApprovalResult
	err := json.Unmarshal([]byte(stringMapValue(row, "result_json")), &stored)
	return stored, err == nil && !stored.Retired && stored.Run != nil &&
		stored.Run.ID == stringMapValue(row, "id") && stored.Run.Fingerprint == approvalDigest(row)
}

func canRetryBlueprint(row map[string]any) bool {
	if stringMapValue(row, "origin") != "blueprint" || stringMapValue(row, "status") != approvalStatusFailed {
		return false
	}
	lease := storedApprovalWatchLease(row)
	stored, ok := repairableGoal(row)
	return ok && stored.RepairID == "" && lease != nil && (lease.Blueprint != nil || lease.policyGoal())
}

func goalRepairParentID(row map[string]any) string {
	return stringMapValue(mapFromAny(parseJSONValue(stringMapValue(row, "summary_json"))), "goal_repair_parent")
}

func (s *graphjinService) goalApprovalAtResult(row map[string]any, alias string) gql.Query {
	return s.storeQuery("approvals", "id").As(alias).Where(gql.Eq("id", row["id"])).
		Require(gql.Eq("account_id", row["account_id"]), gql.Eq("owner_id", row["owner_id"]),
			gql.Eq("hash", row["hash"]), gql.Eq("status", row["status"]),
			gql.Eq("decided_at", row["decided_at"]), gql.Eq("result_json", row["result_json"]))
}

func (s *graphjinService) reviewGoalRepair(ctx, execCtx context.Context, row map[string]any) (map[string]any, error) {
	stored, ok := repairableGoal(row)
	if !ok {
		return nil, errApprovalDecided
	}
	query := stringMapValue(row, "query")
	vars := json.RawMessage(stringMapValue(row, "variables_json"))
	rc := goalRequestConfig(stringMapValue(row, "namespace"))
	repair, err := s.gj().PlanGoalRepair(s.goalContext(execCtx), query, vars, rc, *stored.Run)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	response := approvalAPIRow(row, now)
	completed := goalPreview(core.GoalPlan{Steps: repair.Completed})["steps"]
	detail := map[string]any{
		"status": repair.Status, "reason": repair.Reason, "completed": completed,
		"previousCost": repair.PreviousCost, "removed": repair.Removed, "added": repair.Added,
	}
	response["repair"] = detail
	if repair.Status == "resume" && canRetryBlueprint(row) {
		detail["canResume"] = true
	}
	if repair.Status != "review" || repair.Plan == nil {
		return response, nil
	}
	lease := storedApprovalWatchLease(row)
	expiry := now.Add(s.approvalTTL())
	if lease != nil {
		if lease.Blueprint == nil || !lease.Blueprint.allowsRoute(append(append([]core.GoalStep{}, repair.Completed...), repair.Plan.Steps...), false) {
			return nil, errBlueprintRoute
		}
		original, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at"))
		if err != nil {
			return nil, errApprovalStale
		}
		if original.Before(expiry) {
			expiry = original
		}
		if lease.Expires.Before(expiry) {
			expiry = lease.Expires
		}
		if !now.Before(expiry) {
			return nil, errPermissionEnded
		}
	}
	if stored.RepairID != "" {
		existing, err := s.approvalRow(ctx, stored.RepairID)
		if err != nil {
			return nil, err
		}
		if goalRepairParentID(existing) == stored.Run.ID &&
			approvalStatus(existing, now) == approvalStatusPending && approvalDigest(existing) == repair.Plan.Fingerprint {
			detail["replacement"] = approvalAPIRow(existing, now)
			return response, nil
		}
	}

	id := goalApprovalPrefix + taskRandomHex()
	if isDocumentApproval(stringMapValue(row, "id")) {
		id = documentApprovalPrefix + "goal_" + taskRandomHex()
	}
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	summary := goalSummary(*repair.Plan)
	details["text"] = summary
	details["target_digest"] = repair.Plan.Fingerprint
	details["goal_repair_parent"] = stored.Run.ID
	preview := goalPreview(*repair.Plan)
	if exp := expectationFromRow(row); exp != nil && exp.Metric != nil {
		view, message, err := exp.metricPreview(nil)
		if err != nil {
			return nil, err
		}
		preview["impact"] = view
		details["text"] = summary + ". " + message
	}
	removed := make([]core.GoalStep, 0, len(repair.Removed))
	for _, position := range repair.Removed {
		removed = append(removed, stored.Run.Steps[position-1])
	}
	preview["repair"] = map[string]any{
		"completed": completed, "previousCost": repair.PreviousCost,
		"removed": goalPreview(core.GoalPlan{Steps: removed})["steps"], "added": repair.Added,
	}
	input := map[string]any{
		"id": id, "summary_json": mustMarshalString(details), "preview_json": mustMarshalString(preview),
		"status": approvalStatusPending, "created_at": now.Format(time.RFC3339Nano),
		"expires_at": expiry.Format(time.RFC3339Nano),
	}
	for _, field := range strings.Fields("thread_id run_id query variables_json namespace actions account_id owner_id owner_role origin watch_id event_id profile delegated_by run_as_id run_as_role expect_json") {
		input[field] = row[field]
	}
	input["hash"] = approvalHash(query, string(vars), stringMapValue(row, "namespace"),
		stringMapValue(row, "owner_id"), stringMapValue(row, "owner_role"), metricDecisionDigest(reviewedEffectDigest(repair.Plan.Fingerprint, lease), approvalExpectationText(row)))
	stored.RepairID = id
	link := s.goalApprovalAtResult(row, "predecessor").Update(map[string]any{"result_json": mustMarshalString(stored)})
	inheritedApprovalSource(row).stamp(input)
	insert := s.approvalInsert(ctx, input).As("replacement")
	if _, err := s.internalStoreResult(ctx, gql.ChangeSet(link, insert)); err != nil {
		if errors.Is(err, core.ErrMatchCount) {
			return nil, errApprovalStale
		}
		return nil, err
	}
	s.notify(ctx, approvalPendingNotification(input, summary))
	detail["replacement"] = approvalAPIRow(input, now)
	return response, nil
}

func (s *graphjinService) prepareGoalReplacement(ctx, execCtx context.Context, row map[string]any, parentID string) (core.GoalRun, map[string]any, goalApprovalResult, error) {
	parent, err := s.approvalRow(ctx, parentID)
	if err != nil {
		return core.GoalRun{}, nil, goalApprovalResult{}, err
	}
	stored, ok := repairableGoal(parent)
	if !ok || stored.RepairID != stringMapValue(row, "id") ||
		parent["account_id"] != row["account_id"] || parent["owner_id"] != row["owner_id"] {
		return core.GoalRun{}, nil, goalApprovalResult{}, errApprovalStale
	}
	run, err := s.gj().PrepareGoalRepair(execCtx, stringMapValue(row, "query"),
		json.RawMessage(stringMapValue(row, "variables_json")), goalRequestConfig(stringMapValue(row, "namespace")),
		*stored.Run, approvalDigest(row), stringMapValue(row, "id"))
	return run, parent, stored, err
}

func (s *graphjinService) claimGoalReplacement(ctx context.Context, row, parent map[string]any, stored goalApprovalResult, claim approvalChange) error {
	stored.Retired = true
	retire := s.goalApprovalAtResult(parent, "predecessor").Update(map[string]any{"result_json": mustMarshalString(stored)})
	until, end := approvalWaitEnd(row, claim.status, claim.claimed)
	start := s.goalApprovalAtResult(row, "replacement").Update(map[string]any{
		"wait_until_us": until, "wait_end": end,
		"status": claim.status, "decided_at": claim.claimed, "result_json": claim.result,
	})
	_, err := s.internalStoreResult(ctx, gql.ChangeSet(retire, start))
	if errors.Is(err, core.ErrMatchCount) {
		return errApprovalDecided
	}
	return err
}

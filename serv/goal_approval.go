package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const goalApprovalPrefix = "apr_goal_"

type goalProposalOnlyKey struct{}

// Document submissions share one request-ID namespace. Recognize their plan
// by the server-generated query, which the approval hash binds to the decision.
func isGoalApproval(row map[string]any) bool {
	id := stringMapValue(row, "id")
	if strings.HasPrefix(id, goalApprovalPrefix) {
		return true
	}
	if !strings.HasPrefix(id, documentApprovalPrefix) || strings.HasPrefix(id, maintenanceApprovalPrefix) {
		return false
	}
	_, err := core.GoalTargets(stringMapValue(row, "query"))
	return err == nil
}

// OptionSetGoalPlanning registers application actions and state machines with
// Core on startup and reload. Pass nil for definitions already registered.
func OptionSetGoalPlanning(actions []core.Action, machines []core.StateMachine, costs map[string]int) Option {
	register := []core.Option{core.OptionSetActions(actions...), core.OptionSetStateMachines(machines...), core.OptionSetGoalCosts(costs)}
	return func(s *graphjinService) error {
		s.coreOptions = append(s.coreOptions, register...)
		return nil
	}
}

func goalRequestConfig(ns string) *core.RequestConfig {
	var rc core.RequestConfig
	if ns != "" {
		rc.SetNamespace(ns)
	}
	return &rc
}

func goalSummary(plan core.GoalPlan) string {
	steps := make([]string, len(plan.Steps))
	for i, step := range plan.Steps {
		steps[i] = fmt.Sprintf("%s on %s.%s (%s)", step.Action, step.Source, step.Table, step.ID)
	}
	return "Apply in order — " + strings.Join(steps, ", ")
}

// Approval cards pass through generic JSON decoders and the browser. Preserve
// the exact spelling of large numeric IDs and distinguish strings from numbers.
func goalPreview(plan core.GoalPlan) map[string]any {
	literals := func(values map[string]json.RawMessage) map[string]string {
		out := make(map[string]string, len(values))
		for k, v := range values {
			out[k] = string(v)
		}
		return out
	}
	steps := make([]map[string]any, len(plan.Steps))
	for i, step := range plan.Steps {
		steps[i] = map[string]any{
			"action": step.Action, "target": step.Target, "source": step.Source,
			"schema": step.Schema, "table": step.Table, "id": string(step.ID),
			"before": literals(step.Before), "after": literals(step.After), "cost": strconv.Itoa(step.Cost),
		}
	}
	return map[string]any{"kind": "goal", "available": true, "steps": steps, "cost": strconv.Itoa(plan.Cost)}
}

// Recheck the required action independently of any stored or model-provided
// action list. A goal is always a held data update, even with autonomy enabled.
func (s *graphjinService) goalPermitted(ctx context.Context) error {
	actions, _ := json.Marshal([]string{gjagent.CapabilityActionDataUpdate})
	return s.approvalStillPermitted(ctx, map[string]any{"actions": string(actions)})
}

func goalOutcome(result core.GoalExecution, err error) (string, string, string) {
	raw, _ := json.Marshal(result)
	if err != nil {
		message := fmt.Sprintf("Stopped after %d confirmed steps. ", len(result.Completed))
		switch {
		case result.Unconfirmed != nil:
			message += "The last commit is unconfirmed. Check the source before taking further action."
		case errors.Is(err, context.DeadlineExceeded):
			message += "The execution window closed. Earlier changes remain committed. Review a new plan before continuing."
		case errors.Is(err, core.ErrReviewedDataChanged) && result.Replan != nil:
			message += "The reviewed route changed. A fresh plan is in the result and needs its own review."
		default:
			message += "The goal could not be verified. Check the rows and permissions before proposing another change."
		}
		return approvalStatusFailed, string(raw), message
	}
	return approvalStatusExecuted, string(raw), ""
}

func goalFailureMessage(row map[string]any) string {
	if isGoalApproval(row) && stringMapValue(row, "status") == approvalStatusFailed {
		return stringMapValue(row, "error")
	}
	return ""
}

// A crashed process leaves an approved goal with a durable run in result_json.
// Use the existing guarded approval timestamp as an attempt lease. Retry of
// the store claim is safe. A new route always requires a separate approval.
const goalAttemptLease = time.Minute

func goalResumeAfter(row map[string]any) (time.Time, bool) {
	if !isGoalApproval(row) || stringMapValue(row, "status") != approvalStatusApproved || stringMapValue(row, "result_json") == "" {
		return time.Time{}, false
	}
	claimed, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "decided_at"))
	return claimed.Add(goalAttemptLease), err == nil
}

func approvalPublicResult(row map[string]any) any {
	if approvalCanCheckCommit(row) {
		return map[string]any{"canCheckCommit": true}
	}
	if !isGoalApproval(row) {
		return parseJSONValue(stringMapValue(row, "result_json"))
	}
	if stringMapValue(row, "status") == approvalStatusApproved {
		after, ok := goalResumeAfter(row)
		if !ok {
			return nil
		}
		return map[string]any{"resumeAfter": after.Format(time.RFC3339Nano)}
	}
	result := mapFromAny(parseJSONValue(stringMapValue(row, "result_json")))
	if result != nil {
		delete(result, "run")
		delete(result, "repairId")
		delete(result, "retired")
		if storedApprovalWatchLease(row).policyGoal() {
			if canRetryBlueprint(row) {
				result["canResume"] = true
			}
		} else if _, ok := repairableGoal(row); ok {
			result["canRepair"] = true
		}
	}
	return result
}

// The installation already has a private receipt adapter for transactional
// agent writes. Goal proofs use a distinct key space and are kept for the
// lifetime of the approval. SQL Server uses Core's mutation receipt table.
func (s *graphjinService) goalReceipts(ctx context.Context, db *sql.DB, source, kind string, prepare bool) (core.GoalReceipts, error) {
	if chatReceiptTable(kind) == "" {
		return core.GoalReceipts{}, nil
	}
	var access chatReceiptAccess
	var err error
	if prepare {
		access, err = s.ensureChatReceiptTable(ctx, db, source, kind)
	} else {
		access, err = inspectChatReceiptTable(ctx, db, kind)
	}
	if err != nil {
		return core.GoalReceipts{}, err
	}
	if !access.readable || !access.updatable || prepare && !access.writable {
		return core.GoalReceipts{}, core.ErrGoalRecovery
	}
	lookup := storeStatement(kind, defaultStoreSchema, privateReadReceipt)
	return core.GoalReceipts{
		Insert: func(ctx context.Context, tx *sql.Tx, id, proof string) error {
			_, err := storeStatement(kind, defaultStoreSchema, privateWriteReceipt).Exec(ctx, tx, id, proof, storeNow())
			return err
		},
		Read: func(ctx context.Context, id string) (string, error) {
			var got, proof string
			if err := lookup.Row(ctx, db, id).Scan(&got, &proof); err != nil {
				return "", err
			}
			if got != id {
				return "", core.ErrGoalRecovery
			}
			return proof, nil
		},
		Advance: func(ctx context.Context, tx *sql.Tx, id, prior, next string) error {
			if err := advanceChatReceipt(ctx, tx, kind, id, prior, next); err != nil {
				return err
			}
			var got, proof string
			if err := lookup.Row(ctx, tx, id).Scan(&got, &proof); err != nil {
				return err
			}
			if got != id || proof != next {
				return core.ErrGoalRecovery
			}
			return nil
		},
	}, nil
}

func (s *graphjinService) goalContext(ctx context.Context) context.Context {
	return core.WithGoalReceipts(core.WithGoalTransactionScope(ctx, withAccessTx), s.goalReceipts)
}

func (s *graphjinService) decideGoalApproval(ctx, execCtx context.Context, row map[string]any, resume, inspectOnly bool) (map[string]any, error) {
	id := stringMapValue(row, "id")
	expiry, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at"))
	if err != nil {
		return nil, errApprovalStale
	}
	query, vars := stringMapValue(row, "query"), json.RawMessage(stringMapValue(row, "variables_json"))
	rc := goalRequestConfig(stringMapValue(row, "namespace"))
	execCtx = s.goalContext(execCtx)
	lease := storedApprovalWatchLease(row)
	if isObjectiveApproval(row) {
		if lease != nil {
			return nil, errApprovalStale
		}
		execCtx, err = s.objectiveApprovalContext(execCtx, row)
		if err != nil {
			return nil, err
		}
	}
	if lease != nil {
		if lease.Blueprint == nil && !lease.policyGoal() {
			return nil, errApprovalWatchLease
		}
		if lease.Blueprint != nil && lease.Blueprint.Handoff != nil {
			execCtx = s.blueprintGoalHandoffContext(ctx, execCtx, *lease.Blueprint)
		}
		execCtx = core.WithGoalStepCheck(execCtx, s.blueprintStepCheck(row, lease))
	}
	var run core.GoalRun
	var parent map[string]any
	var predecessor goalApprovalResult
	claim := approvalChange{from: approvalStatusPending, status: approvalStatusApproved}
	retry := resume && canRetryBlueprint(row)
	if retry {
		stored, _ := repairableGoal(row)
		run = *stored.Run
		claim.result = mustMarshalString(run)
	} else if resume {
		claim.prior = stringMapValue(row, "decided_at")
		after, ok := goalResumeAfter(row)
		if !ok || time.Now().Before(after) {
			return nil, errApprovalDecided
		}
		claim.from = approvalStatusApproved
		claim.result = stringMapValue(row, "result_json")
		if json.Unmarshal([]byte(claim.result), &run) != nil || run.ID != id || run.Fingerprint != approvalDigest(row) {
			return nil, core.ErrGoalRecovery
		}
	} else {
		prepare, cancel := context.WithDeadline(execCtx, expiry)
		defer cancel()
		if parentID := goalRepairParentID(row); parentID != "" {
			run, parent, predecessor, err = s.prepareGoalReplacement(ctx, prepare, row, parentID)
		} else {
			run, err = s.gj().PrepareGoalRun(prepare, query, vars, rc, approvalDigest(row), id)
		}
		if errors.Is(err, core.ErrReviewedDataChanged) {
			result := core.GoalExecution{Completed: []core.GoalStep{}}
			if parent == nil && lease == nil && !isObjectiveApproval(row) {
				if fresh, e := s.gj().PlanGoal(prepare, query, vars, rc); e == nil {
					result.Replan = &fresh
				}
			}
			status, raw, msg := goalOutcome(result, err)
			if parent != nil {
				msg = "The replacement changed before approval. Find a current replacement plan from the previous approval."
			}
			return s.settleGoal(ctx, row, approvalChange{from: approvalStatusPending, status: status, result: raw, message: msg})
		}
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(run)
		if err != nil {
			return nil, err
		}
		claim.result = string(raw)
	}
	if lease != nil && !lease.allowsGoal(run.Steps, goalRepairParentID(row) == "") {
		return nil, errBlueprintRoute
	}
	claimed := time.Now().UTC()
	claim.claimed = claimed.Format(time.RFC3339Nano)
	if retry {
		// Include the saved result in the claim. A concurrent repair may
		// have linked a different approval without changing the status.
		_, err = s.internalStoreResult(ctx, s.goalApprovalAtResult(row, "retry").Update(map[string]any{"status": claim.status, "decided_at": claim.claimed, "result_json": claim.result, "error": ""}))
		if errors.Is(err, core.ErrMatchCount) {
			return nil, errApprovalDecided
		}
	} else if parent != nil {
		claimCtx, cancel := context.WithDeadline(ctx, expiry)
		defer cancel()
		err = s.claimGoalReplacement(claimCtx, row, parent, predecessor, claim)
	} else {
		_, err = s.transitionApproval(ctx, row, claim)
	}
	if err != nil {
		return nil, err
	}
	// The authorization or lease may expire while another writer holds a lock.
	limit := claimed.Add(goalAttemptLease)
	if !time.Now().Before(limit) {
		return nil, errApprovalDecided
	}
	expired := inspectOnly || !time.Now().Before(expiry)
	if !expired && expiry.Before(limit) {
		limit = expiry
	}
	attempt, cancel := context.WithDeadline(execCtx, limit)
	defer cancel()
	var result core.GoalExecution
	if expired {
		result, err = s.gj().InspectGoalRun(attempt, query, vars, rc, run)
	} else {
		result, err = s.gj().ResumeGoal(attempt, query, vars, rc, run)
	}
	// Preserve the durable ticket until the ambiguous result can be read
	// from its original destination. No handler guesses or resends a write.
	if result.Unconfirmed != nil || errors.Is(err, core.ErrGoalRecovery) || attempt.Err() != nil {
		return nil, fmt.Errorf("%w. Check the original approval and resume it after %s", core.ErrGoalRecovery, claimed.Add(goalAttemptLease).Format(time.RFC3339Nano))
	}
	if expired && err == nil && !result.Verified {
		if len(result.Completed) == 0 {
			return s.settleGoal(ctx, row, approvalChange{from: approvalStatusApproved, status: approvalStatusExpired, prior: claim.claimed,
				result: mustMarshalString(goalApprovalResult{GoalExecution: result, Run: &run})})
		}
		err = context.DeadlineExceeded
	}
	status, _, msg := goalOutcome(result, err)
	// Core's ordinary replan does not exclude committed actions. Offer only
	// receipt-backed repair for an interrupted durable run.
	result.Replan = nil
	if errors.Is(err, core.ErrReviewedDataChanged) {
		msg = fmt.Sprintf("Stopped after %d confirmed steps. The reviewed route changed. Find a replacement plan from this approval.", len(result.Completed))
	}
	if err != nil && isObjectiveApproval(row) {
		msg = "The proposed change could not be verified. Check the current objective before considering a new proposal."
	}
	raw := mustMarshalString(goalApprovalResult{GoalExecution: result, Run: &run})
	return s.settleGoal(ctx, row, approvalChange{from: approvalStatusApproved, status: status, prior: claim.claimed, result: raw, message: msg})
}

func (s *graphjinService) settleGoal(ctx context.Context, row map[string]any, change approvalChange) (map[string]any, error) {
	settled, err := s.transitionApproval(ctx, row, change)
	if err == nil && change.status != approvalStatusExpired {
		s.recordTaskGoal(context.WithoutCancel(ctx), row, change)
		id := stringMapValue(row, "id")
		s.continueAfterDecision(ctx, id)
	}
	return settled, err
}

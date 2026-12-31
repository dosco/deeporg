package serv

import (
	"context"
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

func (s *graphjinService) applyGoalApproval(ctx context.Context, row map[string]any) (string, string, string) {
	expiry, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at"))
	if err != nil || !time.Now().Before(expiry) {
		return approvalStatusExpired, "", ""
	}
	ctx, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	ctx = core.WithGoalTransactionScope(ctx, withAccessTx)
	result, err := s.gj().ApplyReviewedGoal(ctx, stringMapValue(row, "query"), json.RawMessage(stringMapValue(row, "variables_json")), goalRequestConfig(stringMapValue(row, "namespace")), approvalDigest(row))
	raw, _ := json.Marshal(result)
	if err != nil {
		message := fmt.Sprintf("Stopped after %d confirmed steps. ", len(result.Completed))
		switch {
		case result.Unconfirmed != nil:
			message += "The last commit is unconfirmed. Check the source before taking further action."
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
	if strings.HasPrefix(stringMapValue(row, "id"), goalApprovalPrefix) && stringMapValue(row, "status") == approvalStatusFailed {
		return stringMapValue(row, "error")
	}
	return ""
}

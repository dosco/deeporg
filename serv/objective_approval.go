package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const objectiveApprovalPrefix = goalApprovalPrefix + "obj_"

func isObjectiveApproval(row map[string]any) bool {
	return strings.HasPrefix(stringMapValue(row, "id"), objectiveApprovalPrefix)
}

type objectiveBinding struct {
	Watch    string `json:"watch"`
	Pin      string `json:"pin"`
	Evidence string `json:"evidence"`
	Action   string `json:"action"`
}

func (b objectiveBinding) policy(ctx context.Context) (context.Context, error) {
	if b.Watch == "" || b.Pin == "" || b.Evidence == "" || b.Action == "" {
		return ctx, errApprovalStale
	}
	return core.WithGoalPolicy(ctx, core.GoalPolicy{ReviewKey: documentHash(b), AllowedActions: []string{b.Action}})
}

// Bounds are in stored units. Use the same label convention as metric reads.
func objectiveAmount(value, unit string) string {
	return (metricDefinition{Unit: unit}).display(value, "")
}

// Build the existing pending goal row without writing it. The schedule's
// guarded transaction owns the insert. No autonomy rule is consulted.
func (s *graphjinService) objectiveProposal(ctx context.Context, row map[string]any, def watchRuntimeDefinition, eventID string, r core.ObjectiveReport) (map[string]any, error) {
	choice := r.Recommendation
	if choice == nil || !s.approvalsEnabled() || s.goalPermitted(ctx) != nil {
		return nil, errObjectiveUnavailable
	}
	step := choice.Step
	binding := objectiveBinding{Watch: def.ID, Pin: objectivePin(row), Evidence: r.Fingerprint, Action: step.Action}
	ctx, err := binding.policy(ctx)
	if err != nil {
		return nil, err
	}
	want := gql.Values{}
	for k, v := range step.After {
		want[k] = v
	}
	doc, vars, err := gql.Goal(gql.From(step.Table).Database(step.Source).Schema(step.Schema).ByID(gql.Bind(step.ID)).Want(want)).Build()
	if err != nil {
		return nil, err
	}
	plan, err := s.gj().PlanGoal(ctx, doc.String(), vars, nil)
	if err != nil {
		return nil, err
	}
	if len(plan.Steps) != 1 || !choice.Matches(plan.Steps[0]) || plan.Fingerprint == "" {
		return nil, errObjectiveUnavailable
	}
	metrics := make([]string, len(r.Current.Metrics))
	for i, m := range r.Current.Metrics {
		bound := "at most"
		if m.Check.Operator == "at_least" {
			bound = "at least"
		}
		metrics[i] = fmt.Sprintf("%s would change from %s to %s (target %s %s)", m.Label, objectiveAmount(m.Total, m.Unit), objectiveAmount(choice.Projected.Metrics[i].Total, m.Unit), bound, objectiveAmount(m.Check.Target, m.Unit))
	}
	summary := fmt.Sprintf("%s. %s. Review this simulation before approving the change.", goalSummary(plan), strings.Join(metrics, ". "))
	actions := []string{gjagent.CapabilityActionDataUpdate}
	details := map[string]any{"text": summary, "objective": binding, "target_digest": plan.Fingerprint, "actions": actions, "table": step.Table, "database": step.Source}
	preview := goalPreview(plan)
	preview["objective"] = map[string]any{"status": r.Status, "current": r.Current.Metrics, "projected": choice.Projected.Metrics, "trials": r.Trials, "rejected": r.Rejected}
	now := time.Now().UTC()
	return map[string]any{
		"id": objectiveApprovalPrefix + taskRandomHex(), "summary_json": mustMarshalString(details), "preview_json": mustMarshalString(preview),
		"origin": "objective", "watch_id": def.ID, "event_id": eventID, "query": doc.String(), "variables_json": string(vars), "namespace": "", "actions": mustMarshalString(actions),
		"hash":       approvalHash(doc.String(), string(vars), "", def.OwnerID, def.OwnerRole, plan.Fingerprint),
		"account_id": def.AccountID, "owner_id": def.OwnerID, "owner_role": def.OwnerRole,
		"created_at": now.Format(time.RFC3339Nano), "expires_at": now.Add(s.approvalTTL()).Format(time.RFC3339Nano), "status": approvalStatusPending,
	}, nil
}

// Plan against just the reviewed action, but repeat discovery with the
// original caller's scope so a newly better alternative also invalidates it.
func (s *graphjinService) objectiveApprovalContext(exec context.Context, row map[string]any) (context.Context, error) {
	var detail struct {
		Objective objectiveBinding `json:"objective"`
	}
	if json.Unmarshal([]byte(jsonMapString(row, "summary_json")), &detail) != nil || detail.Objective.Watch != stringMapValue(row, "watch_id") {
		return exec, errApprovalStale
	}
	b := detail.Objective
	narrowed, err := b.policy(exec)
	if err != nil {
		return exec, err
	}
	return core.WithGoalStepCheck(narrowed, func(stepCtx context.Context, db *sql.DB, tx *sql.Tx, step core.GoalStep) error {
		if step.Action != b.Action || db != s.dbs()[step.Source] || !s.watchesEnabled() {
			return errApprovalStale
		}
		ctx := s.blueprintTxContext(exec, db, tx)
		if end, ok := stepCtx.Deadline(); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, end)
			defer cancel()
		}
		current, err := s.internalWatchStoreRow(ctx, b.Watch)
		if err != nil {
			return err
		}
		if !b.matchesWatch(row, current) {
			return core.ErrReviewedDataChanged
		}
		m, ok := parseWatchMetricJSON(jsonMapString(current, "metric_json"))
		if !ok || m.Objective == nil {
			return errApprovalStale
		}
		ctx, err = s.watchOperatingContext(ctx, true)
		if err != nil {
			return err
		}
		o, err := s.resolveObjective(ctx, m)
		if err != nil {
			return err
		}
		return s.gj().VerifyOpportunityTx(ctx, db, tx, o, b.Evidence, step)
	}), nil
}

func (b objectiveBinding) matchesWatch(row, current map[string]any) bool {
	if current == nil || b.Watch != stringMapValue(current, "id") || b.Watch != stringMapValue(row, "watch_id") || !watchRowRunnable(current) || !matchesThreadOwner(current, stringMapValue(row, "owner_id"), stringMapValue(row, "account_id")) || objectivePin(current) != b.Pin {
		return false
	}
	state := parseWatchMetricState(jsonMapString(current, "metric_state_json")).Objective
	return state != nil && state.Status != "unavailable" && state.ApprovalID == stringMapValue(row, "id") && state.Fingerprint == reviewKey(b.Pin, b.Evidence)
}

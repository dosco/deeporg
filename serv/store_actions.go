package serv

import (
	"context"
	"errors"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	completeWorkflowStepAction = "storeCompleteWorkflowStep"
	failWorkflowStepAction     = "storeFailWorkflowStep"
	deleteWatchAction          = "storeDeleteWatch"
)

// Resolve against the engine being built. A staged config may use a different
// installation source or table prefix from the live engine.
func (s *graphjinService) storeOperationOptions() []core.Option {
	if !s.threadsEnabled() && !s.watchesEnabled() && !s.approvalsEnabled() {
		return nil
	}
	source := s.conf().Core.EffectiveArtifactsConfig().Source
	if s.conf().managedArtifactStore && s.managedArtifactDB() != "" {
		source = s.managedArtifactDB()
	}
	var opts []core.Option
	if s.threadsEnabled() {
		table, schema, _ := s.internalStoreRoot(workflowReceipts)
		fields := []string{"finished_at", "result_hash"}
		opts = append(opts, core.OptionSetStateMachines(core.StateMachine{
			Source: source, Schema: schema, Table: table, Column: "state", Initial: "running",
			ReservedRole: graphjinInternalStoreRole,
			Transitions: []core.StateTransition{
				{Name: completeWorkflowStepAction, From: "running", To: "completed", Fields: fields},
				{Name: failWorkflowStepAction, From: "running", To: "failed", Fields: fields},
			},
		}))
	}
	if s.threadsEnabled() || s.approvalsEnabled() {
		for _, to := range []string{approvalStatusApproved, approvalStatusExecuted, approvalStatusFailed, approvalStatusExpired} {
			opts = append(opts, core.OptionSetAction(s.approvalAction(source, approvalMove{approvalStatusApproved, to}, false, true, false)))
		}
		for _, move := range approvalMoves {
			opts = append(opts, core.OptionSetAction(s.approvalAction(source, move, false, false, false)))
			if move.from == approvalStatusPending && (move.to == approvalStatusApproved || move.to == approvalStatusRejected) {
				opts = append(opts, core.OptionSetAction(s.approvalAction(source, move, false, false, true)))
			}
			if move.from == approvalStatusApproved && (move.to == approvalStatusExecuted || move.to == approvalStatusFailed) {
				opts = append(opts, core.OptionSetAction(s.approvalAction(source, move, true, false, false)))
			}
		}
	}
	if s.watchesEnabled() {
		opts = append(opts, core.OptionSetAction(s.watchRemovalAction(source)))
	}
	return opts
}

func (s *graphjinService) watchRemovalAction(source string) (core.Action, error) {
	id := gql.Param("watchID")
	watch := s.storeQuery("watches", "id").Database(source).Where(gql.Eq("id", id))
	events := s.storeQuery("watch_events", "id").Database(source).Where(gql.Eq("watch_id", id))
	action, err := gql.Action(deleteWatchAction, gql.ChangeSet(watch.Delete(), events.Delete()), "watchID")
	if err != nil {
		return core.Action{}, err
	}
	action.ReservedRole = graphjinInternalStoreRole
	// A trigger can silently suppress a deletion. Check both tables before
	// committing, including when the watch had no events.
	for _, query := range []gql.Query{watch, events} {
		check, err := gql.ActionCheck(query.As("remaining").Limit(1), "remaining", true, true)
		if err != nil {
			return core.Action{}, err
		}
		action.Checks = append(action.Checks, check)
	}
	return action, nil
}

func (s *graphjinService) runStoreAction(ctx context.Context, name string, args gql.Vars) error {
	return s.runStoreActionWithLimit(ctx, name, args, internalStoreSQLiteBusyMaxAttempts)
}

func (s *graphjinService) runStoreActionWithLimit(ctx context.Context, name string, args gql.Vars, limit int) error {
	_, kind, _, ok := s.artifactDB()
	engine := s.gj()
	if !ok || engine == nil || ctx.Value(internalStoreTxKey{}) != nil {
		return errors.New("store action requires an initialized store and its own transaction")
	}
	result, err := storeBusyAttempts(ctx, kind, limit, func() (*core.Result, error) {
		return gql.Call(s.internalStoreContext(ctx), engine, name, args)
	})
	if err == nil && len(result.Errors) != 0 {
		return errors.New(result.Errors[0].Message)
	}
	return err
}

// Autonomous writes can create completed audit records directly. Only
// decisions on existing proposals go through these guarded actions.
type approvalMove struct{ from, to string }

var approvalMoves = []approvalMove{
	{approvalStatusPending, approvalStatusApproved},
	{approvalStatusPending, approvalStatusRejected},
	{approvalStatusPending, approvalStatusExpired},
	{approvalStatusPending, approvalStatusFailed},
	{approvalStatusApproved, approvalStatusExpired},
	{approvalStatusApproved, approvalStatusExecuted},
	{approvalStatusApproved, approvalStatusFailed},
}

func (m approvalMove) action(activity bool) string {
	name := "storeApproval_" + m.from + "_" + m.to
	if activity {
		name += "_activity"
	}
	return name
}

var activityFields = []string{"id", "account_id", "actor", "capability_id", "scope", "connection", "event"}

func (s *graphjinService) approvalAction(source string, move approvalMove, activity, fenced, scenario bool) (core.Action, error) {
	params := []string{"id", "hash", "owner", "account", "decided", "result", "message", "pending"}
	name := move.action(activity)
	terms := []gql.Predicate{gql.Eq("status", move.from), gql.Eq("hash", gql.Param("hash")),
		gql.Eq("owner_id", gql.Param("owner")), gql.Eq("account_id", gql.Param("account"))}
	if fenced {
		name += "_goal"
		params = append(params, "prior")
		terms = append(terms, gql.Eq("decided_at", gql.Param("prior")))
	}
	values := gql.Values{
		"status": move.to, "decided_at": gql.Param("decided"), "result_json": gql.Param("result"),
		"error": gql.Param("message"), "continuation_pending": gql.Param("pending"),
	}
	if move.from == approvalStatusPending {
		params = append(params, "waitUntil", "waitEnd")
		values["wait_until_us"], values["wait_end"] = gql.Param("waitUntil"), gql.Param("waitEnd")
	}
	if scenario {
		name += "_scenario"
		params = append(params, "scenarioSummary")
		values["summary_json"] = gql.Param("scenarioSummary")
	}
	if move.to == approvalStatusExecuted && !activity {
		params = append(params, "outcome_status", "outcome_due_at")
		values["outcome_status"] = gql.Param("outcome_status")
		values["outcome_due_at"] = gql.Param("outcome_due_at")
	}
	write := s.storeQuery("approvals", "id").Database(source).ByID(gql.Param("id")).
		Require(terms...).Update(values)
	var checks []core.MutationCheck
	if activity {
		input := gql.Bindings{}
		for _, col := range activityFields {
			param := "activity_" + col
			params = append(params, param)
			input[col] = gql.Param(param)
		}
		events := s.storeQuery("capability_activity", "id").Database(source)
		write = gql.ChangeSet(write, events.Insert(input))
		// A silent insert suppression must leave the provider outcome
		// unconfirmed, just like an explicit activity write failure.
		recorded := events.As("recorded").Where(gql.Eq("id", input["id"])).Limit(1)
		check, err := gql.ActionCheck(recorded, "recorded", true, false)
		if err != nil {
			return core.Action{}, err
		}
		checks = append(checks, check)
	}
	action, err := gql.Action(name, write, params...)
	action.ReservedRole = graphjinInternalStoreRole
	action.Checks = checks
	return action, err
}

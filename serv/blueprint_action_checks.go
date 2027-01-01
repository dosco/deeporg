package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The count covers the authorized queue, including non-south dispatches.
// It is deliberately separate from the narrower eligibility predicate.
func (s *graphjinService) dispatchQueueHigh(ctx context.Context, b blueprintAction, tx *sql.Tx) (bool, error) {
	q := gql.From("dispatches").Database(b.Source).Where(gql.Eq("status", "queued")).
		Select(gql.Field("count").As("total").Arg("column", gql.Enum("id"))).Fresh()
	res, err := q.RunWith(core.WithoutDataCache(ctx), s.gj(), nil, &core.RequestConfig{Tx: tx})
	var result struct{ Dispatches []struct{ Total *int64 } }
	if err != nil || res == nil || len(res.Errors) != 0 || json.Unmarshal(res.Data, &result) != nil || len(result.Dispatches) != 1 || result.Dispatches[0].Total == nil || !core.SourceAccessStillCurrent(ctx) {
		return false, errProtocol
	}
	return *result.Dispatches[0].Total > 1, nil
}

type blueprintFinanceKey struct{}

// Resolve the reviewer independently, before entering the business transaction.
// The authorization context is never installed on the dispatch mutation.
func (s *graphjinService) prepareBlueprintHold(ctx, exec context.Context, b blueprintAction) (context.Context, error) {
	q, err := s.loadReview(ctx, b.Review)
	if err != nil || q == nil || q.Version != b.Version || q.Blueprint == nil || q.Blueprint.Request.Subject != b.Subject || q.Blueprint.Request.Check != "payment" || q.Blueprint.Request.Source != b.Source || q.TaskID != b.Task.ID || q.Status != reviewReady || !s.protocolRequester(ctx, *q) {
		return nil, errProtocol
	}
	provider := s.ownerContext(ctx, q.Decider, accountRoleUser, q.Account)
	if !s.protocolReviewer(provider, *q) || s.protocolAuthority(provider, "", q.Blueprint.Provider) == "" {
		return nil, errProtocol
	}
	return context.WithValue(exec, blueprintFinanceKey{}, provider), nil
}

func (s *graphjinService) blueprintTxContext(ctx context.Context, db *sql.DB, tx *sql.Tx) context.Context {
	ctx = withAccessTx(ctx, db, tx)
	if store, _, _, _ := s.artifactDB(); store == db {
		ctx = withStoreTx(ctx, tx)
	}
	return ctx
}

// A prior clearance, including a signed review, is insufficient here. The
// exact invoice, region and queue must qualify on the mutation snapshot.
func (s *graphjinService) verifyBlueprintHold(ctx context.Context, db *sql.DB, tx *sql.Tx, b blueprintAction) error {
	provider, ok := ctx.Value(blueprintFinanceKey{}).(context.Context)
	if !ok || db != s.dbs()[b.Source] {
		return errProtocol
	}
	provider = s.blueprintTxContext(provider, db, tx)
	q, err := s.loadReview(ctx, b.Review)
	if err != nil || q == nil || q.Blueprint == nil || q.Version != b.Version || !time.Now().Before(q.Expires) || !core.SourceAccessStillCurrent(provider) {
		return errProtocol
	}
	if err := s.verifyBlueprintVerdict(provider, *q, tx); err != nil {
		return err
	}
	dispatch, err := s.permissionDataTx(ctx, permission{Scope: dispatchScope(b.Source, b.Subject)}, tx)
	if err != nil || dispatch["region"] != "south" || dispatch["status"] != "queued" {
		return errProtocol
	}
	high, err := s.dispatchQueueHigh(ctx, b, tx)
	if err != nil || !high {
		return errQueueRecovered
	}
	return nil
}

func (s *graphjinService) verifyBlueprintVerdict(provider context.Context, q humanReview, tx *sql.Tx) error {
	a := q.Blueprint
	child, err := s.internalTaskStoreRow(provider, a.Child)
	if err != nil || a.ChildPin == "" || taskReviewPin(child, q.Decider, q.Account) != a.ChildPin {
		return errProtocol
	}
	d, ok := protocolDefinition(a.Request.Check)
	auth := s.pinnedProtocolActor(provider, "", a.Provider)
	if !ok || auth == "" || !s.protocolReviewer(provider, q) {
		return errProtocol
	}
	verdict, evidence := s.readProtocolEvidence(provider, q, d, auth, tx)
	if verdict != "cleared" || a.Verdict != verdict || a.Evidence != evidence {
		return errProtocol
	}
	return nil
}

// Bind the provider before acquiring a business connection. Receipt
// inspection can run without that dependency, but any write requires it.
func (s *graphjinService) blueprintGoalHandoffContext(ctx, exec context.Context, b blueprintAction) context.Context {
	q, err := s.currentBlueprintHandoff(ctx, b)
	if err != nil {
		return exec
	}
	provider := s.ownerContext(ctx, q.Decider, accountRoleUser, q.Account)
	if !s.protocolReviewer(provider, *q) || s.protocolAuthority(provider, "", q.Blueprint.Provider) == "" {
		return exec
	}
	_ = workspaceTeams(exec)
	return context.WithValue(exec, blueprintFinanceKey{}, provider)
}

func (s *graphjinService) blueprintStepCheck(row map[string]any, l *approvalWatchLease) func(context.Context, *sql.DB, *sql.Tx, core.GoalStep) error {
	return func(ctx context.Context, db *sql.DB, tx *sql.Tx, step core.GoalStep) error {
		if l.policyGoal() {
			return s.checkPolicyGoalStep(ctx, db, tx, row, l, step)
		}
		if db != s.dbs()[step.Source] || l.Blueprint.permits(step) < 0 {
			return errBlueprintRoute
		}
		ctx = s.blueprintTxContext(ctx, db, tx)
		if err := s.checkBlueprintLease(ctx, row, l); err != nil {
			return err
		}
		b := *l.Blueprint
		if b.Handoff == nil {
			return nil
		}
		provider, ok := ctx.Value(blueprintFinanceKey{}).(context.Context)
		q, err := s.currentBlueprintHandoff(ctx, b)
		if !ok || err != nil || db != s.dbs()[b.Source] ||
			s.protocolBindingTx(ctx, "", q.Blueprint.Request, tx) != q.Blueprint.Binding {
			return errProtocol
		}
		if !s.blueprintTicketLinked(ctx, b, tx) {
			return errBlueprintTicketLink
		}
		return s.verifyBlueprintVerdict(s.blueprintTxContext(provider, db, tx), *q, tx)
	}
}

func (s *graphjinService) recordBlueprintHold(ctx context.Context, row map[string]any, l *approvalWatchLease, status string) {
	b := l.Blueprint
	body := "The hold could not be confirmed. Review the dispatch and the team check."
	outcome := "unknown"
	if status == approvalStatusExecuted {
		high, err := s.dispatchQueueHigh(ctx, *b, nil)
		switch {
		case err != nil:
			body = "The hold succeeded. The queue size could not be verified."
		case high:
			outcome = "above_target"
			body = "The hold succeeded. More than one dispatch is still queued. Keep this task open."
		default:
			outcome = "verified"
			body = "The hold succeeded. The queue is now at or below one dispatch."
		}
	}
	_, _, err := newTaskControlPlane(s).appendTaskEntry(ctx, taskEntrySpec{TaskID: b.Task.ID, Origin: "agent_run", Status: status,
		TraceID: stringMapValue(row, "id"), Body: body, DetailJSON: mustMarshalString(map[string]string{"blueprint_queue": outcome})})
	if err != nil && s.log != nil {
		s.log.Warnf("record Blueprint hold: %v", err)
	}
}

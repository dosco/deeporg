package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Budgets cap model usage over a rolling 24 hours: per person (their own runs
// and runs made on their behalf) and per watch routine (its runs and the
// continuations of its writes). Every agent run goes through budgetedRunner,
// which refuses a run over a cap and records what each run used in the
// agent_usage store table. A refused run is a blocked reply with the
// budget_exceeded refusal, and its owner gets a notification once a day.

const (
	usageCheckpoint           = "usage"
	defaultUserDailyTokens    = 20_000_000
	defaultRoutineDailyTokens = 2_000_000
	budgetWindow              = 24 * time.Hour
	usageRetention            = 48 * time.Hour
	usageStoreFields          = `id owner_id account_id delegated_by run_as_id kind ref tokens_in tokens_out llm_calls created_at`
	refusalBudgetExceeded     = "budget_exceeded"
)

func configBudgetsEnabled(conf *Config) bool {
	if conf == nil || !conf.Core.Artifacts.Enabled {
		return false
	}
	if conf.Agent.Budgets.Enabled != nil {
		return *conf.Agent.Budgets.Enabled
	}
	return effectiveMode(conf) == "agentic"
}

func (s *graphjinService) budgetsEnabled() bool {
	return s != nil && configBudgetsEnabled(s.conf())
}

func (s *graphjinService) budgetCaps() (user, routine int64) {
	user, routine = defaultUserDailyTokens, defaultRoutineDailyTokens
	if s == nil || s.conf() == nil {
		return
	}
	if v := s.conf().Agent.Budgets.UserDailyTokens; v > 0 {
		user = v
	}
	if v := s.conf().Agent.Budgets.RoutineDailyTokens; v > 0 {
		routine = v
	}
	return
}

// budgetedRunner checks the caps before a run and records its usage after.
type budgetedRunner struct {
	inner   graphjinAgentRunner
	service *graphjinService
}

func (s *graphjinService) withBudgets(runner graphjinAgentRunner) graphjinAgentRunner {
	if runner == nil || !s.budgetsEnabled() {
		return runner
	}
	return budgetedRunner{inner: runner, service: s}
}

func (r budgetedRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	s := r.service
	scope := s.usageScope(ctx)
	if scope.person != "" {
		if resp, over := s.checkBudget(ctx, scope); over {
			return resp, nil
		}
	}
	resp, err := r.inner.Run(ctx, req)
	if scope.person != "" {
		_, errUsage := gjagent.CheckpointContext(ctx, usageCheckpoint, nil, true, func(step context.Context) (bool, error) {
			err := s.insertUsage(step, scope, resp)
			if step.Value(internalStoreTxKey{}) == nil {
				s.logUsageError(err)
				return true, nil
			}
			return true, err
		})
		if errUsage != nil {
			return gjagent.Response{}, errUsage
		}
		s.pruneUsage(ctx)
	}
	return resp, err
}

// usageScope is who a run counts against.
type usageScope struct {
	identity    string // the identity the run executes as
	person      string // the person it counts against: the delegator, else the identity
	accountID   string
	delegatedBy string
	kind        string // chat, routine or continuation
	ref         string // the watch, for a routine; else the thread
}

func (s *graphjinService) usageScope(ctx context.Context) usageScope {
	identity, _ := artifactUserID(ctx)
	accountID := workAccountID(ctx)
	origin := runOriginFrom(ctx)
	scope := usageScope{identity: identity, person: identity, accountID: accountID, delegatedBy: origin.DelegatedBy, kind: origin.Origin}
	if origin.DelegatedBy != "" {
		scope.person = origin.DelegatedBy
	}
	if origin.WatchID != "" {
		scope.ref = origin.WatchID
	} else {
		scope.ref = runThreadFrom(ctx).threadID
	}
	return scope
}

func (s *graphjinService) checkBudget(ctx context.Context, scope usageScope) (gjagent.Response, bool) {
	userCap, routineCap := s.budgetCaps()
	since := notificationTime(time.Now().Add(-budgetWindow))
	used, err := s.usageSince(ctx, gql.Or(gql.Eq("owner_id", scope.person), gql.Eq("delegated_by", scope.person)), gql.Gt("created_at", since))
	if err == nil && used >= userCap {
		return s.budgetRefusal(ctx, scope, "user", used, userCap), true
	}
	if runOriginFrom(ctx).WatchID != "" {
		used, err := s.usageSince(ctx, gql.Eq("ref", scope.ref), gql.In("kind", []string{"routine", "continuation"}), gql.Gt("created_at", since))
		if err == nil && used >= routineCap {
			return s.budgetRefusal(ctx, scope, "routine", used, routineCap), true
		}
	}
	// A budget that cannot be read fails open: the ledger is bookkeeping, and
	// an unreadable store must not stop every run.
	return gjagent.Response{}, false
}

// usageSince sums tokens in the ledger in the store, not in Go.
func (s *graphjinService) usageSince(ctx context.Context, filters ...gql.Predicate) (int64, error) {
	query := s.storeQuery("agent_usage", "sum_tokens_in sum_tokens_out").Where(filters...)
	if query.TableName() == "" {
		return 0, fmt.Errorf("agent usage ledger is not available")
	}
	out, err := s.internalStoreResult(ctx, query)
	if err != nil {
		return 0, err
	}
	return aggregateSum(out, "sum_tokens_in") + aggregateSum(out, "sum_tokens_out"), nil
}

func aggregateSum(raw json.RawMessage, field string) int64 {
	var one map[string]any
	if json.Unmarshal(raw, &one) == nil && one != nil {
		return int64MapValue(one, field)
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) == nil && len(rows) != 0 {
		return int64MapValue(rows[0], field)
	}
	return 0
}

func (s *graphjinService) budgetRefusal(ctx context.Context, scope usageScope, which string, used, limit int64) gjagent.Response {
	subject := "Your agent budget"
	if which == "routine" {
		subject = "This routine's agent budget"
	}
	answer := fmt.Sprintf("%s for the last 24 hours is used up (%d of %d tokens), so this run did not start. It frees up as older runs pass the 24-hour mark.", subject, used, limit)
	s.notify(ctx, notification{
		OwnerID: scope.person, AccountID: scope.accountID, DelegatedBy: scope.delegatedBy,
		Kind: refusalBudgetExceeded, Severity: notificationSeverityWarning,
		Title: subject + " is used up for today", Body: answer,
		RefKind: which, RefID: scope.ref,
		DedupeKey: "budget:" + which + ":" + scope.ref + ":" + scope.person + ":" + time.Now().UTC().Format("2006-01-02"),
	})
	return gjagent.Response{
		Status: gjagent.StatusBlocked,
		Answer: answer,
		Refusal: &gjagent.Refusal{
			Code: refusalBudgetExceeded, BlockedAction: "agent_run",
			Because:     []string{fmt.Sprintf("%s budget: %d of %d tokens used in the last 24 hours", which, used, limit)},
			PolicyFinal: true, Retryable: true,
		},
	}
}

var lastUsagePrune atomic.Int64

// recordUsage writes the run's usage to the ledger and, at most once a
// minute, drops rows older than the window needs.
func (s *graphjinService) recordUsage(ctx context.Context, scope usageScope, resp gjagent.Response) {
	s.logUsageError(s.insertUsage(ctx, scope, resp))
	s.pruneUsage(ctx)
}

func (s *graphjinService) logUsageError(err error) {
	if err != nil && s.log != nil {
		s.log.Warnf("agent usage ledger: %v", err)
	}
}

func (s *graphjinService) insertUsage(ctx context.Context, scope usageScope, resp gjagent.Response) error {
	usage := gjagent.SummarizeUsage(resp.Usage)
	if usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.LLMCalls == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	now := time.Now()
	input := map[string]any{
		"id": "use_" + taskRandomHex(), "owner_id": scope.identity, "account_id": scope.accountID,
		"delegated_by": scope.delegatedBy, "run_as_id": "", "kind": scope.kind, "ref": scope.ref,
		"tokens_in": usage.PromptTokens, "tokens_out": usage.CompletionTokens, "llm_calls": usage.LLMCalls,
		"created_at": notificationTime(now),
	}
	if scope.delegatedBy != "" {
		input["run_as_id"] = scope.identity
	}
	return s.insertStoreRow(ctx, "agent_usage", input)
}

// Pruning is best effort and deliberately outside the checkpoint. An
// InnoDB deadlock can roll back the entire transaction even if the caller
// ignores the error from a single DELETE.
func (s *graphjinService) pruneUsage(ctx context.Context) {
	now := time.Now()
	if last := lastUsagePrune.Load(); now.Unix()-last >= 60 && lastUsagePrune.CompareAndSwap(last, now.Unix()) {
		_, _ = s.internalStoreRows(context.WithoutCancel(ctx), s.storeQuery("agent_usage", "id").
			Where(gql.Lt("created_at", notificationTime(now.Add(-usageRetention)))).
			Delete())
	}
}

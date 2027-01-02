package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var errScenarioMonitor = errors.New("monitor needs 1 to 32 checks at the within_hours interval, at least one minute apart and at most 720 hours in total")

func validMonitor(m *scenarioMonitor, hours float64) bool {
	return m == nil || m.Checks >= 1 && m.Checks <= core.MaxScenarioChecks && hours >= 1.0/60 && float64(m.Checks)*hours <= outcomeMaxWithinHours
}

func (m *scenarioMonitor) description(hours float64) string {
	text := fmt.Sprintf(". Check all limits in %sh", formatOutcomeNumber(hours))
	if m.Checks > 1 {
		text = fmt.Sprintf(". Check all limits up to %d times at %sh intervals", m.Checks, formatOutcomeNumber(hours))
	}
	if m.Recover {
		text += ". On a miss, propose a recovery for separate approval"
	}
	return text
}

// Only this journal changes after settlement. The original metric expectation,
// comparison and receipt remain untouched. Keep every number a decimal string.
type scenarioLog struct {
	Observations     []core.ScenarioObservation `json:"observations"`
	RecoveryStatus   string                     `json:"recovery_status,omitempty"`
	RecoveryApproval string                     `json:"recovery_approval,omitempty"`
}

func readScenarioLog(details map[string]any) (scenarioLog, bool) {
	var log scenarioLog
	if _, ok := details["scenario_checks"]; !ok {
		return log, true
	}
	err := json.Unmarshal([]byte(stringMapValue(details, "scenario_checks")), &log)
	return log, err == nil && len(log.Observations) > 0
}

// Recovery links only make sense after a confirmed miss on an opted-in
// decision. Never render inconsistent journal fields as another approval.
func (l scenarioLog) validFor(m *scenarioMonitor, status, parent string) bool {
	n := len(l.Observations)
	if n > m.Checks {
		return false
	}
	switch status {
	case outcomeChecking, outcomePending:
		if n >= m.Checks {
			return false
		}
	case outcomeHit:
		if n != m.Checks {
			return false
		}
	case outcomeMiss, outcomeError:
		if n == 0 {
			return false
		}
	}
	if status != outcomeMiss || !m.Recover {
		return l.RecoveryStatus == "" && l.RecoveryApproval == ""
	}
	switch l.RecoveryStatus {
	case "proposed":
		return strings.HasPrefix(l.RecoveryApproval, "apr_") && l.RecoveryApproval != parent
	case "unavailable", "infeasible", "incomplete", "restored":
		return l.RecoveryApproval == ""
	}
	return false
}

// This private value never crosses a worker boundary. The original options
// and the selected variables come from Core and the hash-bound approval.
type recoveryDraft struct {
	parent         string
	original       *scenarioProposal
	recommendation core.ScenarioRecovery
	input          map[string]any
}

func (d *recoveryDraft) bind(p *scenarioProposal) error {
	if d.parent == "" || d.original.Scope != p.Scope || !reflect.DeepEqual(p.Definitions, d.original.Definitions) ||
		p.Request.Select != d.recommendation.Selection || !p.Report.Complete || p.Report.Baseline.Eligible ||
		p.Report.Best != p.Request.Select || !reflect.DeepEqual(p.Report, d.recommendation.Comparison) {
		return errApprovalStale
	}
	p.RecoveryOf = d.parent
	return nil
}

func (s *graphjinService) planScenarioDraft(ctx context.Context, row map[string]any, exp *approvalExpectation, plan core.ScenarioPlan, target *approvalTargets) (string, map[string]any) {
	if !s.approvalsEnabled() || s.approvalStillPermitted(withAgentCaller(ctx), row) != nil || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
		return "unavailable", nil
	}
	p := exp.Metric.Scenario
	// Re-derive the full row selection from the sealed mutation, including
	// fields that are not returned by the preview. Never accept a worker query.
	full, err := s.approvalTargets(ctx, target.review.Source, target.review.Root, plan.Mutation, stringMapValue(row, "variables_json"), target.review.Namespace)
	if err != nil || full.scope != p.Scope {
		return "unavailable", nil
	}
	recommendation, err := s.gj().PlanScenarioRecovery(withAgentCaller(ctx), full.review, plan, p.Report, p.Request.Select)
	if err != nil {
		return "unavailable", nil
	}
	if recommendation.Status != "proposed" {
		return recommendation.Status, nil
	}
	req := p.Request
	search := core.ScenarioSearch{}
	if req.Search != nil {
		search = *req.Search
	}
	search.RequireBest = true
	req.Search = &search
	req.Select = recommendation.Selection
	req.Rationale = "A monitored limit was missed. This is the highest ranked eligible option on a fresh comparison. Review the changed data before approving."
	args := map[string]any{
		"query": plan.Mutation, "variables": recommendation.Variables, "namespace": target.review.Namespace,
		"expect": map[string]any{"metric_id": exp.Metric.ID, "op": exp.Op, "value": exp.Metric.Target, "within_hours": exp.WithinHours, "scenarios": req},
	}
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		return "unavailable", nil
	}
	draft := recoveryDraft{parent: stringMapValue(row, "id"), original: p, recommendation: recommendation}
	// No thread continuation or write delegation is inherited from the sweep.
	ctx = withRunThread(ctx, "", "")
	_, approval, err := rt.(*serviceAgentRuntime).prepareBoundProposal(ctx, args, "", nil, &draft)
	if err != nil || approval == nil || draft.input == nil || draft.input["status"] != approvalStatusPending ||
		draft.input["owner_id"] != row["owner_id"] || draft.input["account_id"] != row["account_id"] {
		return "unavailable", nil
	}
	return "proposed", draft.input
}

func (s *graphjinService) observeScenario(ctx context.Context, row map[string]any, exp *approvalExpectation, now time.Time) (core.ScenarioObservation, string, string, map[string]any) {
	at := notificationTime(now)
	unavailable := core.ScenarioObservation{At: at, Unavailable: true}
	// Verify the decision, scope, revision pins, ownership and recorded receipt
	// before issuing even the read-only observation.
	if ctx.Err() != nil || row["status"] != approvalStatusExecuted || row["origin"] != approvalOriginChat ||
		stringMapValue(row, "run_as_id") != "" || stringMapValue(row, "delegated_by") != "" || storedApprovalWatchLease(row) != nil ||
		s.scenarioHistory(ctx, row, now) == nil {
		return unavailable, outcomeError, "", nil
	}
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	db, table, ns := stringMapValue(details, "database"), stringMapValue(details, "table"), stringMapValue(row, "namespace")
	target := &approvalTargets{review: core.RowReview{Source: db, Root: table, Namespace: ns}, scope: proposalScope(ctx, db, table, ns)}
	primary, err := s.currentMetricRead(ctx, ns, exp)
	if err != nil {
		return unavailable, outcomeError, "", nil
	}
	plan, err := s.scenarioPlan(ctx, target, stringMapValue(row, "query"), exp, primary, false)
	if err != nil {
		return unavailable, outcomeError, "", nil
	}
	p := exp.Metric.Scenario
	ctx, err = core.WithPhysicalDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
	if err != nil {
		return unavailable, outcomeError, "", nil
	}
	obs, event, err := s.gj().VerifyScenario(ctx, target.review, plan, p.Report, p.Request.Select, at)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return unavailable, outcomeError, "", nil
	}
	if event.Kind != outcomeMiss || !p.Request.Monitor.Recover {
		return obs, event.Kind, "", nil
	}
	state, input := s.planScenarioDraft(ctx, row, exp, plan, target)
	if !core.SourceAccessStillCurrent(ctx) {
		return unavailable, outcomeError, "", nil
	}
	return obs, event.Kind, state, input
}

var scenarioCheckUpdate = mustStoreDocument(gql.From(approvalCols).
	Where(approvalCols.ID.EqParam("v6"), approvalCols.OutcomeStatus.EqParam("v7"), approvalCols.OutcomeCheckedAt.EqParam("v8"), approvalCols.Status.EqParam("v9")).
	Update(storeBindings(approvalCols.OutcomeStatus, approvalCols.OutcomeValue, approvalCols.OutcomeCheckedAt, approvalCols.OutcomeDueAt, approvalCols.SummaryJSON)).
	Returning("affected_rows"))

// Complete a check and create at most one pending recovery in one guarded
// store transaction. The expensive source reads and rolled back trials took
// place before the transaction. Losing replicas may not publish a proposal.
func (s *graphjinService) saveScenarioCheck(ctx context.Context, row map[string]any, summary, status, at, due string, child map[string]any) error {
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return errScenarioUnavailable
	}
	stmt := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, scenarioCheckUpdate)
	return storeTransactionWithOptions(ctx, db, kind, nil, func(c context.Context, tx *sql.Tx) error {
		result, err := stmt.Exec(c, tx, status, "", at, due, summary, row["id"], outcomeChecking, row["outcome_checked_at"], approvalStatusExecuted)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errApprovalStale
		}
		if child != nil {
			_, err = s.internalStoreRows(withStoreTx(c, tx), s.storeQuery("approvals", approvalStoreFields).Insert(child))
		}
		return err
	})
}

func (s *graphjinService) checkScenarioMonitor(storeCtx, ctx context.Context, row map[string]any, exp *approvalExpectation, now time.Time) {
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	log, ok := readScenarioLog(details)
	// A damaged journal cannot justify a trial or be cleared by a retry.
	// Preserve the original record and settle this claim as unavailable.
	summary, status := stringMapValue(row, "summary_json"), outcomeError
	due, at := stringMapValue(row, "outcome_due_at"), notificationTime(now)
	var child map[string]any
	if ok && details != nil && log.validFor(exp.Metric.Scenario.Request.Monitor, outcomeChecking, stringMapValue(row, "id")) {
		var obs core.ScenarioObservation
		obs, status, log.RecoveryStatus, child = s.observeScenario(ctx, row, exp, now)
		log.Observations = append(log.Observations, obs)
		if child != nil {
			log.RecoveryApproval = stringMapValue(child, "id")
		}
		details["scenario_checks"] = mustMarshalString(log)
		summary = mustMarshalString(details)
		if status == outcomeHit && len(log.Observations) < exp.Metric.Scenario.Request.Monitor.Checks {
			// Never fabricate a reading for a missed time slot after downtime.
			status, at = outcomePending, ""
			due = notificationTime(now.Add(time.Duration(exp.WithinHours * float64(time.Hour))))
		}
	}
	if err := s.saveScenarioCheck(storeCtx, row, summary, status, at, due, child); err != nil {
		if s.log != nil && !errors.Is(err, errApprovalStale) {
			s.log.Warnf("scenario follow-up %s: %v", row["id"], err)
		}
		return
	}
	s.consoleChanged(storeCtx, "reviews", stringMapValue(row, "account_id"), stringMapValue(row, "owner_id"))
	if status == outcomePending || ctx.Err() != nil || !core.SourceAccessStillCurrent(ctx) {
		return
	}
	// Keep numbers, bindings and rationale out of notifications and background
	// prompts. Owners can open their account-scoped, reauthorized history.
	if child != nil {
		s.notify(ctx, approvalPendingNotification(child, "A scenario recovery needs your review. No change has been applied."))
	}
	id := stringMapValue(row, "id")
	n := notification{OwnerID: stringMapValue(row, "owner_id"), AccountID: stringMapValue(row, "account_id"),
		RefKind: "approval", RefID: id, Link: approvalLink(stringMapValue(row, "thread_id")), DedupeKey: "outcome:" + id,
		Kind: notificationOutcomeMiss, Severity: notificationSeverityWarning, Body: "Open the approval to review its decision history."}
	switch status {
	case outcomeHit:
		n.Title = "All monitored limits held at the scheduled checks"
		n.Kind = notificationOutcomeHit
		n.Severity = notificationSeverityInfo
	case outcomeMiss:
		n.Title = "A monitored scenario limit was missed"
	default:
		n.Title = "A scenario check was unavailable"
	}
	s.notify(ctx, n)
}

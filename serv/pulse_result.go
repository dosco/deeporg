package serv

import (
	"context"
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// This projection deliberately has no preview, result JSON, error text,
// decision notes, query, bindings, proof, claim token or transcript.
type pulseResult struct {
	pulseRecord
	Requested      *time.Time          `json:"requested_at,omitempty"`
	Decided        *time.Time          `json:"decision_at,omitempty"`
	Decision       string              `json:"decision"`
	Execution      string              `json:"execution,omitempty"`
	Steps          int                 `json:"steps,omitempty"`
	Verified       bool                `json:"verified,omitempty"`
	Outcome        string              `json:"outcome,omitempty"`
	Checked        *time.Time          `json:"checked,omitempty"`
	Measures       []pulseMeasure      `json:"measures,omitempty"`
	Task           *pulseRecord        `json:"task,omitempty"`
	Case           *pulseRecord        `json:"case,omitempty"`
	Recovery       *pulseRecord        `json:"recovery,omitempty"`
	ReviewID       string              `json:"review_id,omitempty"`
	Thread         string              `json:"thread,omitempty"`
	CanInvestigate bool                `json:"can_investigate,omitempty"`
	Investigation  *pulseInvestigation `json:"investigation,omitempty"`
}

type pulseMeasure struct {
	Name       string `json:"name"`
	Unit       string `json:"unit,omitempty"`
	Comparison string `json:"comparison"`
	Target     string `json:"target"`
	Before     string `json:"before,omitempty"`
	Projected  string `json:"projected,omitempty"`
	Actual     string `json:"actual,omitempty"`
	Gap        string `json:"gap,omitempty"`
}

// Use the same proposal values before the decision and alongside its
// observed outcome. The caller has already verified the pinned metric.
func pulseMetricMeasure(exp *approvalExpectation) pulseMeasure {
	m := exp.Metric
	return pulseMeasure{Name: m.Name, Unit: m.Unit, Comparison: outcomeOps[exp.Op], Target: m.Target, Before: m.Before, Projected: m.Projected}
}

type pulseInvestigation struct {
	Total        string             `json:"total"`
	Gap          string             `json:"gap"`
	Rows         int                `json:"rows"`
	Contributors []pulseContributor `json:"contributors,omitempty"`
}

type pulseContributor struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

const pulseDecisionLimit = 50

func (s *graphjinService) pulseDecisionQuery(ctx context.Context, ns, owner string) gql.Query {
	return s.storeQuery("approvals", pulseApprovalFields+" owner_role decided_by thread_id wait_until_us wait_end outcome_status outcome_due_at outcome_checked_at outcome_value").
		Where(workOwnerScope(ctx, owner), gql.Eq("namespace", ns))
}

func (s *graphjinService) pulseDecisionList(ctx context.Context, ns, owner string, list *pulseExplore, now time.Time) (bool, error) {
	rows, err := s.internalStoreRows(ctx, s.pulseDecisionQuery(ctx, ns, owner).
		Where(gql.In("status", []string{approvalStatusApproved, approvalStatusExecuted, approvalStatusRejected, approvalStatusFailed})).
		OrderBy(gql.Desc("decided_at"), gql.Asc("id")).Limit(pulseDecisionLimit+1))
	if err != nil {
		return false, err
	}
	for _, row := range rows[:min(len(rows), pulseDecisionLimit)] {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if r := s.pulseDecisionResult(ctx, ns, row, now, false, false); r != nil {
			list.Records = append(list.Records, r.pulseRecord)
		}
	}
	return len(rows) > pulseDecisionLimit, nil
}

func (s *graphjinService) pulseDecision(ctx context.Context, ns, owner, id string, investigate bool, now time.Time) (*pulseResult, error) {
	if !s.canDiscoverDecisionHistory(ctx) || !strings.HasPrefix(id, "approval_") {
		return nil, nil
	}
	rows, err := s.internalStoreRows(ctx, s.pulseDecisionQuery(ctx, ns, owner).Where(gql.Eq("id", strings.TrimPrefix(id, "approval_"))).Limit(1))
	if err != nil || len(rows) != 1 {
		return nil, err
	}
	return s.pulseDecisionResult(ctx, ns, rows[0], now, true, investigate), nil
}

// Goal execution is the one write path that can prove a committed prefix.
// Never infer partial effects from a failure message or a proposed route.
func pulseGoalEffect(row map[string]any) (int, bool, bool) {
	if !isGoalApproval(row) {
		return 0, false, false
	}
	var g core.GoalExecution
	if json.Unmarshal([]byte(stringMapValue(row, "result_json")), &g) != nil {
		return 0, false, false
	}
	return len(g.Completed), g.Unconfirmed != nil, g.Verified
}

func (s *graphjinService) pulseDecisionResult(ctx context.Context, ns string, row map[string]any, now time.Time, detail, investigate bool) *pulseResult {
	id := stringMapValue(row, "id")
	owner, ok := artifactUserID(ctx)
	if !ok || !matchesThreadOwner(row, owner, workAccountID(ctx)) || stringMapValue(row, "namespace") != ns || isConfigApproval(row) || strings.HasPrefix(id, accessApprovalPrefix) ||
		strings.HasPrefix(id, maintenanceApprovalPrefix) || !s.permissionApprovalReadable(ctx, row) ||
		strings.HasPrefix(id, connectorApprovalPrefix) && !s.connectorWritesEnabled(ctx) {
		return nil
	}
	status := stringMapValue(row, "status")
	r := &pulseResult{pulseRecord: pulseRecord{ID: "approval_" + id, At: pulseTime(stringMapValue(row, "decided_at")), State: status}, Decision: "approved"}
	if stringMapValue(row, "decided_by") != "" {
		r.Decision = "automatic"
	}
	switch status {
	case approvalStatusRejected:
		r.Decision = "rejected"
	case approvalStatusApproved:
		r.Execution = "in_progress"
		if approvalCanCheckCommit(row) {
			r.Execution = "uncertain"
		}
	case approvalStatusExecuted, approvalStatusFailed:
		r.Execution = status
	default:
		return nil
	}
	if isGoalApproval(row) && r.Execution != "" {
		steps, uncertain, verified := pulseGoalEffect(row)
		r.Steps = steps
		r.Verified = verified && status == approvalStatusExecuted
		if uncertain {
			r.Execution = "uncertain"
		} else if steps > 0 && status == approvalStatusFailed {
			r.Execution = "partial"
		}
	}
	if r.Execution != "" {
		r.State = r.Execution
	}
	valid := storedApprovalHash(row) == stringMapValue(row, "hash")
	if valid && (strings.HasPrefix(id, connectorApprovalPrefix) || storedApprovalWatchLease(row) != nil) {
		r.Case = s.pulseLinkedCase(ctx, row)
		if r.Case != nil && status == approvalStatusExecuted {
			r.State = r.Case.State
			r.Title = r.Case.Title
		}
	}
	if status == approvalStatusExecuted && stringMapValue(row, "outcome_status") != "" {
		r.Outcome = "unknown"
		if valid {
			s.pulseObserved(ctx, ns, row, r, now, detail, investigate)
		}
		r.State = r.Outcome
	}
	if valid && (detail || r.Case == nil && r.Outcome == "") {
		r.Task = s.pulseLinkedTask(ctx, row)
		if r.Task != nil && r.Case == nil && r.Outcome == "" && status == approvalStatusExecuted {
			r.State = r.Task.State
			r.Title = r.Task.Title
		}
	}
	if !detail {
		return r
	}
	// Settlement and later lease claims have their own timestamp. Only
	// show the first decision when both ends of its wait are recorded.
	if from, until := int64MapValue(row, "wait_from_us"), int64MapValue(row, "wait_until_us"); valid && from > 0 && until >= from &&
		(row["wait_end"] == approvalStatusApproved || row["wait_end"] == approvalStatusRejected) {
		requested, decided := time.UnixMicro(from).UTC(), time.UnixMicro(until).UTC()
		r.Requested, r.Decided = &requested, &decided
	}
	if valid && isGoalApproval(row) && status == approvalStatusFailed {
		var previous goalApprovalResult
		if json.Unmarshal([]byte(stringMapValue(row, "result_json")), &previous) == nil && previous.RepairID != "" {
			s.pulseRecovery(ctx, ns, r, previous.RepairID, true, now)
		}
	}
	if r.ReviewID == "" && (status == approvalStatusApproved || status == approvalStatusFailed) && s.pulseReviewOpen(ctx, ns, r.ID, now) {
		r.ReviewID = r.ID
	}
	return r
}

func (s *graphjinService) pulseReviewOpen(ctx context.Context, ns, id string, now time.Time) bool {
	if !s.pulseReviewsAvailable(ctx) {
		return false
	}
	reviews := s.readPulseReviews(ctx, ns, id, now)
	return !reviews.partial && len(reviews.items) == 1
}

// Validate the same current permissions and pinned revision for a pending
// preview as for a measured outcome. Never run the saved mutation here.
func (s *graphjinService) pulseExpectation(ctx context.Context, ns string, row map[string]any, now time.Time) (*approvalExpectation, *core.DecisionHistory) {
	exp := expectationFromRow(row)
	if exp == nil || stringMapValue(row, "run_as_id") != "" || !core.SourceAccessStillCurrent(ctx) {
		return nil, nil
	}
	meta := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	scope := stringMapValue(meta, "outcome_scope")
	db := stringMapValue(meta, "database")
	if scope != "" && scope != proposalScope(ctx, db, stringMapValue(meta, "table"), ns) ||
		scope == "" && s.workspaceDirectory != nil && storedScenario(row) == nil ||
		!core.SourceAccessAllowed(ctx, db, false) {
		return nil, nil
	}
	var history *core.DecisionHistory
	m := exp.Metric
	if m != nil {
		if !s.metricsEnabled(ctx) {
			return nil, nil
		}
		if m.Scenario != nil {
			history = s.scenarioHistory(ctx, row, now)
			if history == nil {
				return nil, nil
			}
		} else if _, err := s.currentMetricRead(ctx, ns, exp); err != nil {
			return nil, nil
		}
	} else {
		// A free-form check can reference additional sources. Validate its
		// read under today's grants without measuring the business data.
		doc, err := core.ParseDocument(exp.Query)
		if err != nil || scope == "" && core.HasSourceAccessRestriction(ctx) {
			return nil, nil
		}
		plan, err := s.gj().ExplainDocument(ctx, doc, nil, nil)
		if err != nil || len(plan.Roots) == 0 || plan.Remote {
			return nil, nil
		}
		for _, root := range plan.Roots {
			if !core.SourceAccessAllowed(ctx, root.Source, false) || strings.HasPrefix(root.Table, "gj_") {
				return nil, nil
			}
		}
	}
	return exp, history
}

func (s *graphjinService) pulseObserved(ctx context.Context, ns string, row map[string]any, r *pulseResult, now time.Time, detail, investigate bool) {
	status := stringMapValue(row, "outcome_status")
	var checked, due *time.Time
	switch status {
	case outcomePending, outcomeChecking:
		due = pulseTime(stringMapValue(row, "outcome_due_at"))
		if due == nil {
			return
		}
	case outcomeHit, outcomeMiss, outcomeError:
		checked = pulseTime(stringMapValue(row, "outcome_checked_at"))
		if checked == nil {
			return
		}
	default:
		return
	}
	exp, history := s.pulseExpectation(ctx, ns, row, now)
	if exp == nil {
		return
	}
	m := exp.Metric
	if m != nil {
		r.Title = m.Name
	}
	var actual, gap string
	if (history == nil || history.Monitor == nil) && (status == outcomeHit || status == outcomeMiss) {
		actual = stringMapValue(row, "outcome_value")
		if m == nil {
			n, err := strconv.ParseFloat(actual, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || exp.holds(n) != (status == outcomeHit) {
				return
			}
		} else {
			value, ok := new(big.Int).SetString(actual, 10)
			target, valid := new(big.Int).SetString(m.Target, 10)
			if !ok || !valid || value.String() != actual {
				return
			}
			delta := new(big.Int).Sub(value, target)
			if exp.Op == "gte" {
				delta.Neg(delta)
			}
			if (delta.Sign() > 0) != (status == outcomeMiss) {
				return
			}
			if delta.Sign() > 0 {
				gap = delta.String()
			}
		}
	}
	r.Outcome, r.Checked, r.Due = status, checked, due
	if !detail {
		return
	}
	if history != nil && history.Monitor != nil {
		r.Required = history.Monitor.Checks
		for _, e := range history.Events {
			if e.Kind != outcomeHit && e.Kind != outcomeMiss && e.Kind != outcomeError {
				continue
			}
			r.Checks++
			r.Checked = pulseTime(e.At)
			r.Measures = nil
			for _, v := range e.Measures {
				op := "at most"
				if v.Check.Operator == "at_least" {
					op = "at least"
				}
				r.Measures = append(r.Measures, pulseMeasure{Name: v.Label, Unit: v.Unit, Comparison: op, Target: v.Check.Target, Projected: v.Projected, Actual: v.Actual, Gap: v.Check.Gap})
			}
		}
		if child := history.RecoveryApproval; child != "" {
			s.pulseRecovery(ctx, ns, r, child, false, now)
		}
		return
	}
	var measure pulseMeasure
	if m != nil {
		measure = pulseMetricMeasure(exp)
		r.CanInvestigate = true
		if investigate {
			r.Investigation = s.pulseInvestigate(ctx, ns, exp)
		}
	} else {
		measure = pulseMeasure{Name: "Recorded measure", Comparison: outcomeOps[exp.Op], Target: formatOutcomeNumber(exp.Value)}
		if exp.Baseline != nil {
			measure.Before = formatOutcomeNumber(*exp.Baseline)
		}
	}
	measure.Actual, measure.Gap = actual, gap
	r.Measures = []pulseMeasure{measure}
	if status == outcomeMiss {
		r.Thread = s.pulseOutcomeThread(ctx, row)
	}
}

// A proposal in the original journal is historical evidence. Resolve the
// child independently and verify the back-link before offering a destination.
func (s *graphjinService) pulseRecovery(ctx context.Context, ns string, r *pulseResult, child string, goal bool, now time.Time) {
	owner, _ := artifactUserID(ctx)
	rows, err := s.internalStoreRows(ctx, s.pulseDecisionQuery(ctx, ns, owner).Where(gql.Eq("id", child)).Limit(1))
	if err != nil || len(rows) != 1 {
		return
	}
	if goal {
		if !isGoalApproval(rows[0]) || "approval_"+goalRepairParentID(rows[0]) != r.ID || storedApprovalHash(rows[0]) != stringMapValue(rows[0], "hash") {
			return
		}
	} else {
		h := s.scenarioHistory(ctx, rows[0], now)
		if h == nil || "approval_"+h.RecoveryOf != r.ID {
			return
		}
	}
	id := "approval_" + child
	if s.pulseReviewOpen(ctx, ns, id, now) {
		r.ReviewID = id
	} else if next := s.pulseDecisionResult(ctx, ns, rows[0], now, false, false); next != nil {
		r.Recovery = &next.pulseRecord
	} else if approvalStatus(rows[0], now) == approvalStatusExpired {
		r.Recovery = &pulseRecord{State: "expired"}
	}
}

func (s *graphjinService) pulseOutcomeThread(ctx context.Context, row map[string]any) string {
	id := stringMapValue(row, "thread_id")
	if id == "" || !s.canReadRunActivity(ctx) {
		return ""
	}
	thread, err := s.ownedThreadStoreRow(ctx, id)
	if err != nil || !matchesThreadOwner(thread, stringMapValue(row, "owner_id"), workAccountID(ctx)) || !s.threadSourceCheck(ctx)(thread) {
		return ""
	}
	runs, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Where(workOwnerScope(ctx, stringMapValue(row, "owner_id")),
		visibleLabelRows(ctx), gql.Eq("thread_id", id), gql.Eq("id", outcomeTurnID(stringMapValue(row, "id")))).Limit(1))
	if err != nil || len(runs) != 1 {
		return ""
	}
	return id
}

// A separate, explicit request reads today's contributors using the existing
// saved-metric explanation. Never feed prior observations into another turn.
func (s *graphjinService) pulseInvestigate(ctx context.Context, ns string, exp *approvalExpectation) *pulseInvestigation {
	m := exp.Metric
	v, err := s.explainMetric(ctx, ns, metricCommand{Action: "explain", ID: m.ID, Op: exp.Op, Value: json.RawMessage(strconv.Quote(m.Target))})
	if err != nil || v.Outcome.Check == nil || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	o := v.Outcome
	out := &pulseInvestigation{Total: o.Current.Total, Gap: o.Check.Gap, Rows: o.Current.Rows}
	for _, c := range o.Contributions[:min(5, len(o.Contributions))] {
		id := string(c.ID)
		if strings.HasPrefix(id, "\"") && json.Unmarshal(c.ID, &id) != nil {
			return nil
		}
		out.Contributors = append(out.Contributors, pulseContributor{ID: id, Value: c.After})
	}
	return out
}

// Expose only the exact, hash-bound Core outcome preview, never today's
// reading as a substitute. A target without a projection is a follow-up.
func (s *graphjinService) pulseProposalMeasure(ctx context.Context, ns, owner string, item pulseCandidate, now time.Time) *pulseMeasure {
	if !s.canDiscoverDecisionHistory(ctx) {
		return nil
	}
	rows, err := s.internalStoreRows(ctx, s.pulseDecisionQuery(ctx, ns, owner).
		Where(gql.Eq("id", strings.TrimPrefix(item.ID, "approval_")), gql.Eq("status", approvalStatusPending),
			gql.Eq("hash", item.version)).Limit(1))
	if err != nil || len(rows) != 1 {
		return nil
	}
	row := rows[0]
	if !s.workspaceRowAllowed(ctx, row) || !s.permissionApprovalReadable(ctx, row) || storedApprovalHash(row) != item.version ||
		stringMapValue(row, "expect_json") != metricExpectationRef || approvalStatus(row, now) != approvalStatusPending {
		return nil
	}
	exp, _ := s.pulseExpectation(ctx, ns, row, now)
	if exp == nil || exp.Metric == nil || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	measure := pulseMetricMeasure(exp)
	return &measure
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// MySQL and MariaDB limit expect_json to 191 characters. Keep the full
// server-generated proof with the private fields in summary_json (LONGTEXT).
// Its exact bytes are bound to the decision and omitted from public views.
const metricExpectationRef = `{"metric_review":true}`

func approvalExpectationText(row map[string]any) string {
	text := stringMapValue(row, "expect_json")
	if text != metricExpectationRef {
		return text
	}
	var summary struct {
		Metric string `json:"metric_expectation"`
	}
	if json.Unmarshal([]byte(stringMapValue(row, "summary_json")), &summary) != nil {
		return ""
	}
	return summary.Metric
}

type approvalMetric struct {
	Scenario  *scenarioProposal `json:"scenario,omitempty"`
	ID        string            `json:"id"`
	Formula   string            `json:"formula"`
	Name      string            `json:"name"`
	Unit      string            `json:"unit,omitempty"`
	Target    string            `json:"target"`
	Before    string            `json:"before"`
	Projected string            `json:"projected,omitempty"`
}

var errMetricChange = errors.New("a saved metric requires a reviewed local update or delete, or a separately approved goal. Supply metric_id, op, value and within_hours")

func (s *graphjinService) prepareChangeExpectation(ctx context.Context, ns string, raw any, goal bool) (*approvalExpectation, string, core.ReviewQuery, error) {
	var read core.ReviewQuery
	input := raw
	if text, ok := raw.(string); ok {
		input = parseJSONValue(text)
	}
	args := mapFromAny(input)
	id, pinned := args["metric_id"]
	var proposal *scenarioProposal
	fields := 4
	if v, ok := args["scenarios"]; ok {
		if !pinned || goal {
			return nil, "", read, errMetricChange
		}
		var err error
		proposal, err = parseScenarioRequest(v)
		if err != nil {
			return nil, "", read, err
		}
		fields++
	}
	if !pinned {
		e, text, err := s.prepareExpectation(ctx, raw)
		return e, text, read, err
	}
	key, ok := id.(string)
	op, _ := args["op"].(string)
	if !ok || key == "" || len(args) != fields || op != "gte" && op != "lte" {
		return nil, "", read, errMetricChange
	}
	target, err := metricTarget(args["value"])
	if err != nil {
		return nil, "", read, err
	}
	within, ok := watchMetricNumber(args["within_hours"])
	if !ok || !(within > 0 && within <= outcomeMaxWithinHours) {
		return nil, "", read, errMetricChange
	}
	if proof := proofFrom(ctx); proof != nil && proof.withinHours > 0 {
		if proof.withinHours > outcomeMaxWithinHours {
			return nil, "", read, errMetricChange
		}
		within = proof.withinHours
	}
	if proposal != nil && !validMonitor(proposal.Request.Monitor, within) {
		return nil, "", read, errScenarioMonitor
	}
	m, err := s.outcomeRevision(ctx, ns, key)
	if err != nil {
		return nil, "", read, err
	}
	read, err = m.outcomeRead(op, target, nil)
	if err != nil {
		return nil, "", read, err
	}
	exp := &approvalExpectation{Op: op, WithinHours: within, Metric: &approvalMetric{Scenario: proposal, ID: key, Formula: workFormula(m.Rule), Name: m.Rule.Name, Unit: m.Rule.Unit, Target: target}}
	if goal {
		// Goals can commit several steps separately. Their aggregate is
		// checked after completion, never inferred from the proposed route.
		v, err := s.readMetricOutcome(ctx, ns, read)
		if err != nil {
			return nil, "", read, err
		}
		exp.Metric.Before = v.Current.Total
	}
	return exp, "", read, nil
}

// Rebuild from the current catalog, never from worker-supplied query text.
func (s *graphjinService) currentMetricRead(ctx context.Context, ns string, exp *approvalExpectation) (core.ReviewQuery, error) {
	p := exp.Metric
	m, err := s.outcomeRevision(ctx, ns, p.ID)
	if err != nil || p.Formula != workFormula(m.Rule) || m.Rule.Name != p.Name || m.Rule.Unit != p.Unit {
		return core.ReviewQuery{}, errMetricUnavailable
	}
	return m.outcomeRead(exp.Op, p.Target, nil)
}

func metricDecisionDigest(digest, text string) string {
	var exp approvalExpectation
	if text != "" && json.Unmarshal([]byte(text), &exp) == nil && exp.Metric != nil {
		return reviewKey("metric-outcome-v1", digest, text)
	}
	return digest
}

func (e *approvalExpectation) metricDescription() string {
	p := e.Metric
	return fmt.Sprintf("%s %s %s within %sh", p.Name, outcomeOps[e.Op], strings.TrimSpace(p.Target+" "+p.Unit), formatOutcomeNumber(e.WithinHours))
}

// Keep contributor lists out of persisted approval previews and follow-ups.
// A new breakdown must pass current permissions.
func (e *approvalExpectation) metricPreview(impact *core.OutcomeReport) (map[string]any, string, error) {
	p := e.Metric
	prefix := "Follow-up only. "
	if impact != nil {
		if impact.Baseline == nil || impact.Check == nil {
			return nil, "", errMetricUnavailable
		}
		p.Before, p.Projected = impact.Baseline.Total, impact.Current.Total
		prefix = fmt.Sprintf("Projected %s from %s to %s. ", p.Name, p.Before, p.Projected)
	}
	view := map[string]any{"metric_id": p.ID, "name": p.Name, "unit": p.Unit, "before": p.Before, "op": e.Op, "target": p.Target}
	if impact != nil {
		view["projected"], view["delta"], view["met"], view["gap"] = p.Projected, impact.Delta, impact.Check.Met, impact.Check.Gap
	}
	if p.Scenario != nil && p.Scenario.Request.Monitor != nil {
		return view, strings.TrimSuffix(prefix, ". "), nil
	}
	return view, prefix + "Check " + e.metricDescription() + ".", nil
}

func (s *graphjinService) observeApprovedMetric(ctx context.Context, row map[string]any, exp *approvalExpectation) (string, string) {
	ns := stringMapValue(row, "namespace")
	read, err := s.currentMetricRead(ctx, ns, exp)
	if err != nil {
		return outcomeError, errMetricUnavailable.Error()
	}
	v, err := s.readMetricOutcome(ctx, ns, read)
	if err != nil || v.Check == nil {
		return outcomeError, errMetricUnavailable.Error()
	}
	if v.Check.Met {
		return outcomeHit, v.Current.Total
	}
	return outcomeMiss, v.Current.Total
}

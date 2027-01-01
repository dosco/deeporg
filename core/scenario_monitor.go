package core

import (
	"context"
	"encoding/json"
	"math/big"
)

// MaxScenarioChecks bounds the evidence retained for one decision.
const MaxScenarioChecks = 32

// ScenarioObservation is compact evidence for one snapshot, in the approved
// measure order. An unavailable snapshot carries no invented readings.
type ScenarioObservation struct {
	At          string   `json:"at"`
	Totals      []string `json:"totals,omitempty"`
	Unavailable bool     `json:"unavailable,omitempty"`
}

type ScenarioReading struct {
	Name       string       `json:"name"`
	MetricID   string       `json:"metric_id,omitempty"`
	Label      string       `json:"label,omitempty"`
	Unit       string       `json:"unit,omitempty"`
	Projected  string       `json:"projected"`
	Actual     string       `json:"actual"`
	Difference string       `json:"difference"`
	Check      OutcomeCheck `json:"check"`
}

func validScenarioNumber(s string) bool {
	if len(s) > 128 {
		return false
	}
	n, ok := new(big.Int).SetString(s, 10)
	return ok && n.String() == s
}

// Recompute the verdict from trusted values, including when rebuilding history.
// The host never supplies a pass flag or a gap.
func (choice ScenarioResult) assess(obs ScenarioObservation) (DecisionEvent, error) {
	if obs.Unavailable && len(obs.Totals) == 0 {
		return DecisionEvent{Kind: "error", At: obs.At}, nil
	}
	if obs.Unavailable || len(choice.Metrics) != len(obs.Totals) || len(obs.Totals) == 0 || len(obs.Totals) > 4 {
		return DecisionEvent{}, ErrDecisionEvidence
	}
	event := DecisionEvent{At: obs.At, Kind: "hit"}
	for i, m := range choice.Metrics {
		actual := obs.Totals[i]
		if m.Check == nil || !m.Check.Met || (m.Check.Operator != "at_most" && m.Check.Operator != "at_least") || !validScenarioNumber(m.Check.Target) || !validScenarioNumber(m.Total) || !validScenarioNumber(actual) {
			return DecisionEvent{}, ErrDecisionEvidence
		}
		spec := outcomeSpec{boundOp: m.Check.Operator, bound: m.Check.Target}
		check := spec.reconcile(nil, outcomeSet{reading: OutcomeReading{Total: actual}}).Check
		if !check.Met {
			event.Kind = "miss"
		}
		event.Measures = append(event.Measures, ScenarioReading{Name: m.Name, MetricID: m.MetricID, Label: m.Label, Unit: m.Unit, Projected: m.Total, Actual: actual, Difference: outcomeDelta(m.Total, actual), Check: *check})
	}
	return event, nil
}

func (r ScenarioReport) verifySnapshot(selection string, current ScenarioResult, at string) (ScenarioObservation, DecisionEvent, error) {
	var selected *ScenarioResult
	for i := range r.Options {
		if r.Options[i].Name == selection {
			if selected != nil {
				return ScenarioObservation{}, DecisionEvent{}, ErrDecisionEvidence
			}
			selected = &r.Options[i]
		}
	}
	if selection == "" || selection == "baseline" || selected == nil || !selected.Eligible || len(selected.Metrics) != len(current.Metrics) {
		return ScenarioObservation{}, DecisionEvent{}, ErrDecisionEvidence
	}
	obs := ScenarioObservation{At: at}
	for i, m := range current.Metrics {
		prev := selected.Metrics[i]
		if prev.Name != m.Name || prev.MetricID != m.MetricID || prev.Label != m.Label || prev.Unit != m.Unit || prev.Prefer != m.Prefer ||
			prev.Check == nil || m.Check == nil || prev.Check.Target != m.Check.Target || prev.Check.Operator != m.Check.Operator {
			return ScenarioObservation{}, DecisionEvent{}, ErrDecisionEvidence
		}
		obs.Totals = append(obs.Totals, m.Total)
	}
	event, err := selected.assess(obs)
	if err != nil {
		return ScenarioObservation{}, DecisionEvent{}, err
	}
	return obs, event, nil
}

// A follow-up attaches the original decision to a fresh snapshot. Keep the
// winning bindings from the actual trials, including synthesized combinations.
type scenarioFollowUp struct {
	approved      ScenarioReport
	selection, at string
	recover       bool
	observation   ScenarioObservation
	event         DecisionEvent
	variables     json.RawMessage
}

// VerifyScenario reads all bounds together, bypassing cache, without trying
// any writes. Supply the original trusted plan and its approved comparison.
// The host owns scheduling, access checks, metric revisions and timestamps.
func (g *GraphJin) VerifyScenario(ctx context.Context, targets RowReview, plan ScenarioPlan, approved ScenarioReport, selection, at string) (ScenarioObservation, DecisionEvent, error) {
	if at == "" {
		return ScenarioObservation{}, DecisionEvent{}, ErrDecisionEvidence
	}
	f := scenarioFollowUp{approved: approved, selection: selection, at: at}
	_, err := g.scenarioSnapshot(ctx, targets, plan, &f)
	if err != nil {
		return ScenarioObservation{}, DecisionEvent{}, err
	}
	return f.observation, f.event, nil
}

// ScenarioRecovery contains no permission to execute. Bind Variables only in
// a new, independently reviewed proposal. Never send bindings with history.
type ScenarioRecovery struct {
	Status     string          `json:"status"`
	Selection  string          `json:"selection,omitempty"`
	Variables  json.RawMessage `json:"-"`
	Comparison ScenarioReport  `json:"comparison"`
}

// PlanScenarioRecovery retries the original bounded search on current data.
// All trial writes roll back. A healthy baseline, partial search or infeasible
// set cannot produce a recommendation, even if the original search was advisory.
func (g *GraphJin) PlanScenarioRecovery(ctx context.Context, targets RowReview, plan ScenarioPlan, approved ScenarioReport, selection string) (ScenarioRecovery, error) {
	plan.RequireSafeTable = true
	f := scenarioFollowUp{approved: approved, selection: selection, recover: true}
	report, err := g.scenarioSnapshot(ctx, targets, plan, &f)
	if err != nil {
		return ScenarioRecovery{}, err
	}
	proposal := ScenarioRecovery{Comparison: report}
	switch {
	case f.event.Kind == "hit":
		proposal.Status = "restored"
	case !report.Complete:
		proposal.Status = "incomplete"
	case report.Best == "":
		proposal.Status = "infeasible"
	case len(f.variables) == 0:
		return ScenarioRecovery{}, ErrScenario
	default:
		proposal.Status, proposal.Selection, proposal.Variables = "proposed", report.Best, f.variables
	}
	return proposal, nil
}

package core

import (
	"encoding/json"
	"errors"
	"math/big"
)

// DecisionEvidence comes from an authorized, durable host record. A worker
// may explain a proposal but cannot supply the decision, receipt or reading.
type DecisionEvidence struct {
	ID, Selection, Rationale, ProposedAt        string
	Status, Owner, Reason, DecidedAt, SettledAt string
	Receipt                                     *MutationReceipt
	Observation, Actual, CheckedAt, DueAt       string
}

// DecisionHistory is a read model, never executable authority. Receipts
// establish commits. A later measurement alone establishes no causality.
type DecisionHistory struct {
	ID         string          `json:"id"`
	Selection  string          `json:"selection"`
	Rationale  string          `json:"rationale"`
	Comparison ScenarioReport  `json:"comparison"`
	Events     []DecisionEvent `json:"events"`
	DueAt      string          `json:"due_at,omitempty"`
}

type DecisionEvent struct {
	Kind       string           `json:"kind"`
	At         string           `json:"at,omitempty"`
	Owner      string           `json:"owner,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	Receipt    *MutationReceipt `json:"receipt,omitempty"`
	Projected  string           `json:"projected,omitempty"`
	Actual     string           `json:"actual,omitempty"`
	Difference string           `json:"difference,omitempty"`
}

var ErrDecisionEvidence = errors.New("inconsistent scenario decision evidence")

// History reconstructs the lifecycle from the original comparison and the
// host's recorded transition facts. Do not rerun today's SQL to infer history.
func (r ScenarioReport) History(e DecisionEvidence) (DecisionHistory, error) {
	var empty DecisionHistory
	var selected *ScenarioResult
	for i := range r.Options {
		if r.Options[i].Name == e.Selection {
			if selected != nil {
				return empty, ErrDecisionEvidence
			}
			selected = &r.Options[i]
		}
	}
	if e.ID == "" || e.ProposedAt == "" || e.Selection == "" || e.Selection == "baseline" || selected == nil || !selected.Eligible || len(selected.Metrics) == 0 {
		return empty, ErrDecisionEvidence
	}
	projected := selected.Metrics[0].Total
	h := DecisionHistory{ID: e.ID, Selection: e.Selection, Rationale: e.Rationale, DueAt: e.DueAt}
	// Return an independent record even when the caller reuses report buffers.
	data, err := json.Marshal(r)
	if err != nil || json.Unmarshal(data, &h.Comparison) != nil {
		return empty, ErrDecisionEvidence
	}
	h.Events = []DecisionEvent{{Kind: "proposed", At: e.ProposedAt, Projected: projected}}
	if e.Status != "executed" && (e.Observation != "" || e.Actual != "" || e.CheckedAt != "" || e.DueAt != "" || e.Receipt != nil) {
		return empty, ErrDecisionEvidence
	}
	switch e.Status {
	case "pending":
		if e.DecidedAt != "" || e.Reason != "" || e.SettledAt != "" {
			return empty, ErrDecisionEvidence
		}
		return h, nil
	case "expired":
		if e.DecidedAt != "" || e.Reason != "" {
			return empty, ErrDecisionEvidence
		}
		h.Events = append(h.Events, DecisionEvent{Kind: "expired", At: e.SettledAt})
		return h, nil
	case "rejected", "approved", "executed", "failed":
	default:
		return empty, ErrDecisionEvidence
	}
	if e.DecidedAt == "" || e.Owner == "" {
		return empty, ErrDecisionEvidence
	}
	decision := DecisionEvent{Kind: "approved", At: e.DecidedAt, Owner: e.Owner, Reason: e.Reason}
	if e.Status == "rejected" {
		decision.Kind = "rejected"
	}
	h.Events = append(h.Events, decision)
	if e.Status == "approved" || e.Status == "rejected" {
		return h, nil
	}
	if e.SettledAt == "" {
		return empty, ErrDecisionEvidence
	}
	if e.Status == "failed" {
		h.Events = append(h.Events, DecisionEvent{Kind: "failed", At: e.SettledAt})
		return h, nil
	}
	committed := DecisionEvent{Kind: "committed", At: e.SettledAt, Projected: projected}
	if e.Receipt == nil || e.Receipt.ID == "" {
		return empty, ErrDecisionEvidence
	}
	receipt := *e.Receipt
	committed.Receipt = &receipt
	h.Events = append(h.Events, committed)
	switch e.Observation {
	case "", "pending", "checking":
		if e.CheckedAt != "" || e.Actual != "" {
			return empty, ErrDecisionEvidence
		}
	case "hit", "miss", "error":
		if e.CheckedAt == "" {
			return empty, ErrDecisionEvidence
		}
		event := DecisionEvent{Kind: e.Observation, At: e.CheckedAt}
		if e.Observation != "error" && selected.Metrics[0].Check == nil {
			return empty, ErrDecisionEvidence
		}
		if e.Observation != "error" {
			actual, ok := new(big.Int).SetString(e.Actual, 10)
			if !ok || actual.String() != e.Actual {
				return empty, ErrDecisionEvidence
			}
			if bound := selected.Metrics[0].Check; bound != nil {
				limit, ok := new(big.Int).SetString(bound.Target, 10)
				if !ok || (bound.Operator != "at_least" && bound.Operator != "at_most") {
					return empty, ErrDecisionEvidence
				}
				met := actual.Cmp(limit) >= 0
				if bound.Operator == "at_most" {
					met = actual.Cmp(limit) <= 0
				}
				if met != (e.Observation == "hit") {
					return empty, ErrDecisionEvidence
				}
			}
			event.Actual = e.Actual
			event.Difference = outcomeDelta(projected, e.Actual)
		}
		h.Events = append(h.Events, event)
	default:
		return empty, ErrDecisionEvidence
	}
	return h, nil
}

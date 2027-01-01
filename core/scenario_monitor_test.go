package core

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func monitoredReport() ScenarioReport {
	return ScenarioReport{Options: []ScenarioResult{{Name: "partial", Eligible: true, Metrics: []ScenarioMetric{
		{Name: "risk", MetricID: "risk-v2", Label: "Overdue", Unit: "cents", Total: "290000", Check: &OutcomeCheck{Operator: "at_most", Target: "300000", Met: true}},
		{Name: "revenue", MetricID: "revenue-v1", Label: "Revenue", Unit: "cents", Total: "9007199254740994", Check: &OutcomeCheck{Operator: "at_least", Target: "9007199254740993", Met: true}},
	}}}}
}

func TestScenarioMonitorHistory(t *testing.T) {
	r := monitoredReport()
	e := DecisionEvidence{ID: "id", Selection: "partial", ProposedAt: "1", Owner: "alice", DecidedAt: "2", SettledAt: "3", Receipt: &MutationReceipt{ID: "commit"}, Status: "executed", Observation: "pending", Observations: []ScenarioObservation{{At: "4", Totals: []string{"300000", "9007199254740993"}}}}
	h, err := r.History(e)
	if err != nil || len(h.Events) != 4 || h.Events[3].Kind != "hit" || h.Events[3].Measures[1].Difference != "-1" {
		t.Fatal(h, err)
	}
	e.Observations = append(e.Observations, ScenarioObservation{At: "5", Totals: []string{"290000", "9007199254740992"}})
	e.Observation, e.CheckedAt = "miss", "5"
	h, err = r.History(e)
	if err != nil || len(h.Events) != 5 {
		t.Fatal(h, err)
	}
	event := h.Events[4]
	if event.Kind != "miss" || !event.Measures[0].Check.Met || event.Measures[1].Check.Met || event.Measures[1].Check.Gap != "1" || event.Measures[1].Difference != "-2" {
		t.Fatal(event)
	}
	e.Observations[1].Totals[1] = "12"
	if event.Measures[1].Actual != "9007199254740992" {
		t.Fatal("aliased readings")
	}
	e.Observations[1] = ScenarioObservation{At: "5", Unavailable: true}
	e.Observation = "error"
	if h, err = r.History(e); err != nil || len(h.Events[4].Measures) != 0 || h.Events[4].Kind != "error" {
		t.Fatal(h, err)
	}
	for _, change := range []func(*DecisionEvidence){
		func(e *DecisionEvidence) { e.Observations[1].Totals = []string{"1", "2"} },
		func(e *DecisionEvidence) { e.Status = "rejected"; e.Receipt = nil },
		func(e *DecisionEvidence) { e.Observation = "hit" },
		func(e *DecisionEvidence) { e.Observations[0].Totals = []string{"301000", "9007199254740994"} },
		func(e *DecisionEvidence) { e.Observations[0].Totals = []string{"not a number", "1"} },
		func(e *DecisionEvidence) { e.Observations[0].Totals = []string{"001", "1"} },
		func(e *DecisionEvidence) { e.Observations[0].Totals = []string{"1"} },
		func(e *DecisionEvidence) { e.CheckedAt = "6" },
		func(e *DecisionEvidence) { e.Actual = "12" },
		func(e *DecisionEvidence) { e.Observations = make([]ScenarioObservation, MaxScenarioChecks+1) },
	} {
		invalid := e
		invalid.Observations = append([]ScenarioObservation{}, e.Observations...)
		change(&invalid)
		if _, err := r.History(invalid); !errors.Is(err, ErrDecisionEvidence) {
			t.Fatal("accepted inconsistent evidence", invalid)
		}
	}
}

func TestScenarioMonitorPinnedMeasures(t *testing.T) {
	for _, mutate := range []func(*ScenarioMetric){
		func(m *ScenarioMetric) { m.Unit = "dollars" },
		func(m *ScenarioMetric) { m.Name = "another" },
		func(m *ScenarioMetric) { m.Label = "another" },
		func(m *ScenarioMetric) { m.MetricID = "another" },
		func(m *ScenarioMetric) { m.Prefer = "min" },
		func(m *ScenarioMetric) { m.Check = nil },
		func(m *ScenarioMetric) { m.Check.Target = "5" },
		func(m *ScenarioMetric) { m.Check.Operator = "at_most" },
	} {
		current := monitoredReport().Options[0]
		mutate(&current.Metrics[1])
		if _, _, err := monitoredReport().verifySnapshot("partial", current, "now"); !errors.Is(err, ErrDecisionEvidence) {
			t.Fatal("changed metric accepted")
		}
	}
	raw, err := json.Marshal(ScenarioRecovery{Selection: "winner", Variables: json.RawMessage(`{"private":42}`)})
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatal("private bindings in recovery report", string(raw), err)
	}
}

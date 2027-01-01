package core

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestDecisionEvidence(t *testing.T) {
	r := ScenarioReport{Options: []ScenarioResult{{Name: "apply", Eligible: true, Metrics: []ScenarioMetric{{Total: "9007199254740993", Check: &OutcomeCheck{Operator: "at_least", Target: "9007199254740992", Met: true}}}}}}
	e := DecisionEvidence{ID: "review", Selection: "apply", ProposedAt: "1", Owner: "alex", DecidedAt: "2", Reason: "verified", SettledAt: "3", Status: "executed", Receipt: &MutationReceipt{ID: "receipt", Replay: true}, Observation: "hit", CheckedAt: "4", Actual: "9007199254740992"}
	got, err := r.History(e)
	if err != nil || len(got.Events) != 4 || got.Events[3].Difference != "-1" || got.Events[1].Owner != "alex" || got.Events[1].Reason != "verified" {
		t.Fatal(got, err)
	}
	got.Comparison.Options[0].Metrics[0].Check.Target = "0"
	got.Events[2].Receipt.ID = ""
	if r.Options[0].Metrics[0].Check.Target == "0" || e.Receipt.ID == "" {
		t.Fatal("history aliases host state")
	}
	for _, change := range []func(*DecisionEvidence){
		func(x *DecisionEvidence) { x.Receipt = nil }, func(x *DecisionEvidence) { x.Receipt = &MutationReceipt{} },
		func(x *DecisionEvidence) { x.Selection = "baseline" }, func(x *DecisionEvidence) { x.Selection = "unknown" },
		func(x *DecisionEvidence) { x.Owner = "" }, func(x *DecisionEvidence) { x.Status = "pending" },
		func(x *DecisionEvidence) { x.Observation = "miss" }, func(x *DecisionEvidence) { x.Actual = "00" },
		func(x *DecisionEvidence) { x.Observation = "checking" }, func(x *DecisionEvidence) { x.Status = "failed" },
		func(x *DecisionEvidence) { x.DecidedAt = "" }, func(x *DecisionEvidence) { x.CheckedAt = "" },
	} {
		x := e
		change(&x)
		if _, err := r.History(x); !errors.Is(err, ErrDecisionEvidence) {
			t.Fatal("accepted", x, err)
		}
	}
	e.Observation, e.Actual = "error", "private diagnostic"
	if h, err := r.History(e); err != nil || h.Events[3].Actual != "" || h.Events[3].Difference != "" {
		t.Fatal(h, err)
	}
}

func TestScenarioRanking(t *testing.T) {
	choice := func(name, x, y string) ScenarioResult {
		return ScenarioResult{Name: name, Members: []string{name}, Eligible: true, Metrics: []ScenarioMetric{{Total: x}, {Total: y}}}
	}
	r := ScenarioReport{Options: []ScenarioResult{choice("a", "9007199254740992", "0"), choice("b", "9007199254740993", "-5"), choice("c", "9007199254740993", "-6")}}
	r.rank(ScenarioPlan{Measures: []ScenarioMeasure{{Prefer: "max"}, {Prefer: "min"}}})
	if r.Best != "c" {
		t.Fatal(r)
	}
}

func TestScenarioSearchValidation(t *testing.T) {
	doc, err := scenarioDocument(`mutation { orders(where:{id:{in:$ids}},update:{status:$state}){id} }`, "orders")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"ids":[2,3],"state":"paid"}`, `{"ids":[1],"state":"paid"}`, `{"ids":["1"],"state":"paid"}`, `{"ids":[2],"state":"void"}`, `{"ids":[1.5],"state":"paid"}`, `{"ids":[null],"state":"paid"}`, `{"ids":2,"state":"paid"}`} {
		plan := ScenarioPlan{Options: []ScenarioOption{{Name: "a", Variables: json.RawMessage(`{"ids":[1],"state":"paid"}`)}, {Name: "b", Variables: json.RawMessage(bad)}}, Search: &ScenarioSearch{Combine: "ids", MaxPicks: 2, MaxTrials: 3}}
		if _, _, err := scenarioCandidates(plan, doc, []string{"id"}); err == nil {
			t.Fatal(bad)
		}
	}
}

package core

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPlanEvidenceArithmetic(t *testing.T) {
	s := outcomeSpec{op: "sum", column: "amount", boundOp: "at_most", bound: "0"}
	huge := strings.Repeat("9", 90)
	base := outcomeSet{reading: OutcomeReading{"before", 2, huge}, values: map[string]string{"1": huge, "2": "0"}}
	current := outcomeSet{reading: OutcomeReading{"after", 2, "-" + huge}, values: map[string]string{"2": "0", `"item"`: "-" + huge}}
	r := s.reconcile(&base, current)
	if err := r.VerifyArithmetic(); err != nil || !r.Check.Met || len(r.Contributions) != 3 {
		t.Fatal(r, err)
	}
	raw, _ := json.Marshal(r)
	var copy OutcomeReport
	if json.Unmarshal(raw, &copy) != nil || copy.VerifyArithmetic() != nil {
		t.Fatal("round trip")
	}
	for _, change := range []func(*OutcomeReport){
		func(x *OutcomeReport) { x.Contributions[0].ID = json.RawMessage("null") },
		func(x *OutcomeReport) { x.Contributions[1].Before = "" },
		func(x *OutcomeReport) { x.Contributions[1].After = strings.Repeat("1", 1025) },
		func(x *OutcomeReport) { x.Contributions[0].Delta = "42" },
		func(x *OutcomeReport) { x.Contributions = x.Contributions[1:] },
		func(x *OutcomeReport) { x.Contributions = make([]OutcomeContribution, 2001) },
		func(x *OutcomeReport) { x.Check.Target = "+1" },
		func(x *OutcomeReport) { x.Measure = "count_id" },
	} {
		x := s.reconcile(&base, current)
		change(&x)
		if x.VerifyArithmetic() == nil {
			t.Fatal("invalid contribution accepted")
		}
	}
}

func TestPlanEvidenceRanking(t *testing.T) {
	choice := func(name, score string, cost, steps int) ObjectiveChoice {
		return ObjectiveChoice{Cost: cost, Steps: make([]GoalStep, steps), ScenarioResult: ScenarioResult{Name: name, Eligible: true, Metrics: []ScenarioMetric{
			{Name: "pages", Total: "20", Prefer: "max"}, {Name: "time", Total: score, Prefer: "min"},
		}}}
	}
	r := FeasibilityReport{Choices: []ObjectiveChoice{
		choice("a", "5", 2, 1), choice("b", "7", 1, 1), choice("c", "5", 3, 1),
		choice("d", "5", 2, 2), choice("e", "5", 2, 1), choice("f", "3", 1, 1),
	}}
	r.Choices[5].Eligible = false
	r.Choices[5].Metrics[0].Check = &OutcomeCheck{Gap: "1"}
	r.Best = "a"
	got := r.Comparisons()
	for name, why := range map[string]string{"a": "selected", "b": "preference", "c": "cost", "d": "steps", "e": "stable_order", "f": "constraint"} {
		if got[name].Reason != why || name == "b" && got[name].Measure != "time" {
			t.Fatal(got)
		}
	}
}

// Exercise all 32,767 nonempty families of plans on four excluded records.
// The oracle builds both sets directly, then discards every strict superset.
func TestExploreObjectivesMinimalBlockers(t *testing.T) {
	rows := []ObjectiveRow{{ID: "0"}, {ID: "1"}, {ID: "2"}, {ID: "3"}}
	for family := 1; family < 1<<15; family++ {
		var options []int
		for mask := 1; mask <= 15; mask++ {
			if family&(1<<(mask-1)) != 0 {
				options = append(options, mask)
			}
		}
		p := ObjectiveProtection{Unavailable: rows}
		p.explainLoss(options)
		for repair, sets := range [][][]ObjectiveRow{p.Conflicts, p.Restore} {
			var eligible, want, got []int
			for held := 1; held <= 15; held++ {
				hitsAll, containsOne := true, false
				for _, a := range options {
					hitsAll = hitsAll && a&held != 0
					containsOne = containsOne || a&held == a
				}
				if repair == 0 && hitsAll || repair == 1 && containsOne {
					eligible = append(eligible, held)
				}
			}
			for _, a := range eligible {
				if !slices.ContainsFunc(eligible, func(b int) bool { return b != a && b&a == b }) {
					want = append(want, a)
				}
			}
			for _, set := range sets {
				mask := 0
				for _, r := range set {
					i, _ := strconv.Atoi(r.ID)
					mask |= 1 << i
				}
				got = append(got, mask)
			}
			if !slices.Equal(want, got) {
				t.Fatalf("options %v repair %d expected %v got %v", options, repair, want, got)
			}
		}
	}
}

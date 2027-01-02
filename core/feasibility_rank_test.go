package core

import (
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// Exhaust every nonempty family of attainable bound masks on three measures.
// The oracle checks all strict subsets directly, independent of the search.
func TestFeasibilityMinimalConflicts(t *testing.T) {
	for family := 1; family < 256; family++ {
		var r FeasibilityReport
		for met := 0; met < 8; met++ {
			if family&(1<<met) == 0 {
				continue
			}
			c := ObjectiveChoice{ScenarioResult: ScenarioResult{Name: strconv.Itoa(met), Eligible: met == 7}}
			for i := 0; i < 3; i++ {
				value := strconv.Itoa(met >> i & 1)
				c.Metrics = append(c.Metrics, ScenarioMetric{Name: strconv.Itoa(i), Total: value, Check: &OutcomeCheck{Target: "1", Operator: "at_least", Met: value == "1", Gap: outcomeDelta(value, "1")}})
			}
			r.Choices = append(r.Choices, c)
		}
		r.analyze()
		possible := func(need int) bool {
			for met := 0; met < 8; met++ {
				if family&(1<<met) != 0 && need&met == need {
					return true
				}
			}
			return false
		}
		var want [][]string
		for need := 1; need <= 7; need++ {
			minimal := !possible(need)
			for subset := 1; subset < need; subset++ {
				if subset&need == subset && !possible(subset) {
					minimal = false
				}
			}
			if minimal {
				var names []string
				for i := 0; i < 3; i++ {
					if need&(1<<i) != 0 {
						names = append(names, strconv.Itoa(i))
					}
				}
				want = append(want, names)
			}
		}
		if !reflect.DeepEqual(r.Conflicts, want) || possible(7) != (r.Status == "feasible") {
			t.Fatalf("family %x: got %v want %v", family, r.Conflicts, want)
		}
		for i, l := range r.Limits {
			if (l.Witness != "") != possible(7^(1<<i)) {
				t.Fatalf("family %x witness %+v", family, l)
			}
			if l.Witness != "" && (l.Gap == "0") != possible(7) {
				t.Fatal(family, l)
			}
		}
		for mask := 0; mask < 8; mask++ {
			dominated := false
			for other := 0; other < 8; other++ {
				if family&(1<<other) != 0 && mask&other == mask && bits.OnesCount(uint(other)) > bits.OnesCount(uint(mask)) {
					dominated = true
				}
			}
			if slices.Contains(r.Frontier, strconv.Itoa(mask)) != (family&(1<<mask) != 0 && !dominated) {
				t.Fatal(family, r.Frontier)
			}
		}
	}
}

func TestFeasibilityPriorityAndPrecision(t *testing.T) {
	makeChoice := func(n int, x, y string, cost int) ObjectiveChoice {
		return ObjectiveChoice{Cost: cost, ScenarioResult: ScenarioResult{Name: fmt.Sprint(n), Eligible: true, Metrics: []ScenarioMetric{
			{Name: "pages", Total: x, Prefer: "max"},
			{Name: "duration", Total: y, Prefer: "min"},
		}}}
	}
	r := FeasibilityReport{Choices: []ObjectiveChoice{
		makeChoice(1, "9007199254740992", "-42", 0), makeChoice(2, "9007199254740993", "-40", 3),
		makeChoice(3, "9007199254740993", "-40", 2), makeChoice(4, "9007199254740992", "-39", 0),
	}}
	r.analyze()
	if r.Best != "3" || !slices.Equal(r.Frontier, []string{"1", "3"}) {
		t.Fatal(r)
	}
	for _, c := range r.Choices {
		slices.Reverse(c.Metrics)
	}
	reversed := FeasibilityReport{Choices: r.Choices}
	reversed.analyze()
	if reversed.Best != "1" || !slices.Equal(reversed.Frontier, r.Frontier) {
		t.Fatal(reversed)
	}
}

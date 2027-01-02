package core

import "math/big"

// compareTotals compares exact signed totals in preference order. A negative
// result favors a. Only reconciled database integers reach this function.
func compareTotals(a, b, prefer string) int {
	x, _ := new(big.Int).SetString(a, 10)
	y, _ := new(big.Int).SetString(b, 10)
	if prefer == "max" {
		return y.Cmp(x)
	}
	return x.Cmp(y)
}

func (a *ObjectiveChoice) better(b *ObjectiveChoice) bool {
	if b == nil {
		return true
	}
	cmp, _ := a.preference(b)
	if cmp != 0 {
		return cmp < 0
	}
	return a.cheaper(b)
}

// Return the first decisive preference using the very same order as ranking.
func (a *ObjectiveChoice) preference(b *ObjectiveChoice) (int, string) {
	for i, m := range a.Metrics {
		if m.Prefer == "" {
			continue
		}
		if cmp := compareTotals(m.Total, b.Metrics[i].Total, m.Prefer); cmp != 0 {
			return cmp, m.Name
		}
	}
	return 0, ""
}

// PlanComparison explains why an alternative was not selected. Measure is
// the first priority on which the two feasible choices differ.
type PlanComparison struct {
	Reason  string `json:"reason"` // selected, constraint, preference, cost, steps or stable_order
	Measure string `json:"measure,omitempty"`
}

// Comparisons accounts for each alternative in a complete Core report.
// Constraint failures have per-measure checks, even if there is no winner.
func (r FeasibilityReport) Comparisons() map[string]PlanComparison {
	var best *ObjectiveChoice
	for i := range r.Choices {
		if r.Choices[i].Name == r.Best {
			best = &r.Choices[i]
		}
	}
	out := map[string]PlanComparison{}
	for i := range r.Choices {
		c := &r.Choices[i]
		why := PlanComparison{Reason: "constraint"}
		if c.Eligible && best != nil {
			switch {
			case c.Name == r.Best:
				why.Reason = "selected"
			default:
				if _, name := best.preference(c); name != "" {
					why.Reason = "preference"
					why.Measure = name
				} else if best.Cost != c.Cost {
					why.Reason = "cost"
				} else if len(best.Steps) != len(c.Steps) {
					why.Reason = "steps"
				} else {
					why.Reason = "stable_order"
				}
			}
		}
		out[c.Name] = why
	}
	return out
}

func (a *ObjectiveChoice) cheaper(b *ObjectiveChoice) bool {
	if a.Cost != b.Cost {
		return a.Cost < b.Cost
	}
	return len(a.Steps) < len(b.Steps)
}

// With no feasible choice compare vectors of deficits, never grams to minutes.
// Otherwise retain the trade-offs between the stated preferences. Collapse
// equivalent vectors to one cheapest, shortest, stable witness.
func (a *ObjectiveChoice) dominates(b *ObjectiveChoice, feasible bool) (better, equal bool) {
	improved := false
	for i, m := range a.Metrics {
		other := b.Metrics[i]
		var cmp int
		if feasible {
			if m.Prefer == "" {
				continue
			}
			cmp = compareTotals(m.Total, other.Total, m.Prefer)
		} else {
			if m.Check == nil {
				continue
			}
			cmp = compareTotals(m.Check.Gap, other.Check.Gap, "min")
		}
		if cmp > 0 {
			return false, false
		}
		improved = improved || cmp < 0
	}
	return improved, !improved
}

func (r *FeasibilityReport) analyze() {
	var best *ObjectiveChoice
	// Each bit represents a bound. A mask is achievable iff at least one
	// choice satisfies all of its bits. At most four measures => 16 subsets.
	metrics := r.Choices[0].Metrics
	met := make([]int, len(r.Choices))
	possible := make([]bool, 1<<len(metrics))
	var all int
	for j, c := range r.Choices {
		for i, m := range c.Metrics {
			if m.Check == nil {
				continue
			}
			all |= 1 << i
			if m.Check.Met {
				met[j] |= 1 << i
			}
		}
		for subset := met[j]; ; subset = (subset - 1) & met[j] {
			possible[subset] = true
			if subset == 0 {
				break
			}
		}
		if c.Eligible && c.better(best) {
			best = &r.Choices[j]
		}
	}
	r.Status = "infeasible"
	if best != nil {
		r.Status = "feasible"
		r.Best = best.Name
	}
	for mask := 1; mask <= all; mask++ {
		if mask&^all != 0 || possible[mask] {
			continue
		}
		var names []string
		for i, m := range metrics {
			if mask&(1<<i) == 0 {
				continue
			}
			if !possible[mask&^(1<<i)] {
				names = nil
				break
			}
			names = append(names, m.Name)
		}
		if len(names) > 0 {
			r.Conflicts = append(r.Conflicts, names)
		}
	}
	for i, m := range metrics {
		if m.Check == nil {
			continue
		}
		others := all &^ (1 << i)
		dir := "min"
		if m.Check.Operator == "at_least" {
			dir = "max"
		}
		var witness *ObjectiveChoice
		for j, c := range r.Choices {
			if met[j]&others != others {
				continue
			}
			if witness != nil {
				cmp := compareTotals(c.Metrics[i].Total, witness.Metrics[i].Total, dir)
				if cmp > 0 || cmp == 0 && !c.better(witness) {
					continue
				}
			}
			witness = &r.Choices[j]
		}
		limit := ObjectiveLimit{Name: m.Name}
		if witness != nil {
			actual := witness.Metrics[i]
			limit.Witness = witness.Name
			limit.Attainable = actual.Total
			limit.Gap = actual.Check.Gap
			if actual.Check.Met {
				limit.Headroom = outcomeDelta(actual.Total, m.Check.Target)
				if dir == "max" {
					limit.Headroom = outcomeDelta(m.Check.Target, actual.Total)
				}
			}
		}
		r.Limits = append(r.Limits, limit)
	}
	for i, a := range r.Choices {
		if best != nil && !a.Eligible {
			continue
		}
		keep := true
		for j, b := range r.Choices {
			if i == j || best != nil && !b.Eligible {
				continue
			}
			better, equal := b.dominates(&a, best != nil)
			if better || equal && (b.cheaper(&a) || !a.cheaper(&b) && j < i) {
				keep = false
				break
			}
		}
		if keep {
			r.Frontier = append(r.Frontier, a.Name)
		}
	}
}

package core

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
)

// ObjectiveRow identifies an assignment target, never a predicate or a write.
// ID is the exact scalar value rendered as text, without JSON string quotes.
// Table and Schema can be omitted only when the reference is unambiguous.
type ObjectiveRow struct {
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table,omitempty"`
	ID     string `json:"id"`
}

// ObjectiveVariation changes only the original inclusive targets and the
// availability of future assignments. It cannot alter readings or guards.
type ObjectiveVariation struct {
	Limits      map[string]string `json:"limits,omitempty"`
	Unavailable []ObjectiveRow    `json:"unavailable,omitempty"`
}

// ObjectiveExploration compares two questions on the same measured choices.
// Evidence is for Report. Original retains the reasons for excluded choices.
// Fingerprint always identifies the underlying unmodified search.
type ObjectiveExploration struct {
	Original   FeasibilityReport   `json:"original"`
	Report     FeasibilityReport   `json:"report"`
	Evidence   PlanEvidence        `json:"evidence"`
	Protection ObjectiveProtection `json:"protection"`
}

// ObjectiveProtection describes the remaining feasible sets, including
// dominated alternatives. Losing one option need not change the best score.
type ObjectiveProtection struct {
	Status      string         `json:"status"`
	Before      int            `json:"before"`
	Remaining   int            `json:"remaining"`
	Lost        []string       `json:"lost,omitempty"`
	Gained      []string       `json:"gained,omitempty"`
	Required    []ObjectiveRow `json:"required,omitempty"`
	Unavailable []ObjectiveRow `json:"unavailable,omitempty"`
	// Each group is inclusion-minimal under the revised limits. Conflicts
	// independently eliminate every plan. Releasing any one complete group in
	// Restore permits at least one plan. Empty if the limits alone cannot work.
	Conflicts [][]ObjectiveRow `json:"conflicts,omitempty"`
	Restore   [][]ObjectiveRow `json:"restore,omitempty"`
}

var ErrObjectiveVariation = errors.New("use existing integer limits and up to four distinct, unambiguous candidate rows")

func objectiveRow(step GoalStep) ObjectiveRow {
	id := string(step.ID)
	if len(id) > 0 && id[0] == '"' {
		_ = json.Unmarshal(step.ID, &id)
	}
	return ObjectiveRow{Schema: step.Schema, Table: step.Table, ID: id}
}

// ExploreObjectives recomputes under current access on every invocation. Pass
// a previous fingerprint to refuse changed evidence instead of rebasing.
// Each tested assignment already has its own database-verified readings.
// Changing a limit or omitting an assignment needs no further writes.
func (g *GraphJin) ExploreObjectives(ctx context.Context, q ObjectiveSearch, change ObjectiveVariation, fingerprint string) (ObjectiveExploration, error) {
	var empty ObjectiveExploration
	if len(change.Unavailable) > 4 || len(change.Limits) > 4 {
		return empty, ErrObjectiveVariation
	}
	r, e, err := g.ExplainObjectives(ctx, q)
	if err != nil {
		return empty, err
	}
	if fingerprint != "" && fingerprint != e.Fingerprint {
		return empty, ErrReviewedDataChanged
	}
	if r.Status == "limited" {
		return ObjectiveExploration{Original: r, Report: r, Protection: ObjectiveProtection{Status: "unknown"}}, nil
	}
	a, err := varyObjectives(q, r, e, change)
	if err != nil {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return empty, ErrReviewedDataChanged
	}
	return a, nil
}

func varyObjectives(q ObjectiveSearch, r FeasibilityReport, e PlanEvidence, v ObjectiveVariation) (ObjectiveExploration, error) {
	var empty ObjectiveExploration
	original := map[string]string{}
	matched := 0
	for _, l := range r.Limits {
		original[l.Name] = l.Original
	}
	for i, m := range q.Measures {
		s := &e.specs[i]
		target, ok := v.Limits[m.Name]
		if !ok {
			continue
		}
		if s.boundOp == "" || len(target) > 80 {
			return empty, ErrObjectiveVariation
		}
		b, valid := new(big.Int).SetString(target, 10)
		if !valid || b.String() != target {
			return empty, ErrObjectiveVariation
		}
		matched++
		original[m.Name] = target
		if amount, ok := q.Reserve[m.Name]; ok {
			reserve, _ := new(big.Int).SetString(amount, 10)
			if s.boundOp == "at_most" {
				reserve.Neg(reserve)
			}
			b.Add(b, reserve)
		}
		s.bound = b.String()
	}
	if matched != len(v.Limits) {
		return empty, ErrObjectiveVariation
	}
	p := ObjectiveProtection{}
	for _, input := range v.Unavailable {
		var found ObjectiveRow
		var key string
		if input.ID == "" {
			return empty, ErrObjectiveVariation
		}
		for _, c := range r.Choices {
			for _, step := range c.Steps {
				row := objectiveRow(step)
				if row.ID != input.ID || input.Schema != "" && input.Schema != row.Schema || input.Table != "" && input.Table != row.Table {
					continue
				}
				if key != "" && (found != row || key != string(step.ID)) {
					return empty, ErrObjectiveVariation
				}
				found, key = row, string(step.ID)
			}
		}
		if key == "" || slices.Contains(p.Unavailable, found) {
			return empty, ErrObjectiveVariation
		}
		p.Unavailable = append(p.Unavailable, found)
	}
	next := FeasibilityReport{MaxSteps: r.MaxSteps, Trials: r.Trials}
	var possible []int
	for _, c := range r.Choices {
		previous := c.Eligible
		if previous {
			p.Before++
		}
		c.Eligible, c.Reason = true, ""
		c.Metrics = slices.Clone(c.Metrics)
		for i, m := range c.Metrics {
			check := e.specs[i].check(m.Total)
			c.Metrics[i].Check = check
			if check != nil && !check.Met {
				c.Eligible, c.Reason = false, "constraint"
			}
		}
		var blocked int
		var rows []ObjectiveRow
		for _, step := range c.Steps {
			row := objectiveRow(step)
			rows = append(rows, row)
			if index := slices.Index(p.Unavailable, row); index >= 0 {
				blocked |= 1 << index
			}
		}
		if c.Eligible {
			possible = append(possible, blocked)
		}
		if previous && (!c.Eligible || blocked != 0) {
			p.Lost = append(p.Lost, c.Name)
		}
		if blocked != 0 {
			delete(e.values, c.Name)
			continue
		}
		if c.Eligible {
			if !previous {
				p.Gained = append(p.Gained, c.Name)
			}
			p.include(rows)
		}
		next.Choices = append(next.Choices, c)
	}
	next.analyze()
	next.applyReserves(q, original)
	p.classify()
	if p.Remaining == 0 && len(possible) > 0 {
		p.explainLoss(possible)
	}
	return ObjectiveExploration{Original: r, Report: next, Evidence: e, Protection: p}, nil
}

func (p *ObjectiveProtection) classify() {
	switch {
	case p.Before == 0 && p.Remaining == 0:
		p.Status = "already_infeasible"
	case p.Before == 0:
		p.Status = "restored"
	case p.Remaining == 0:
		p.Status = "blocked"
	case p.Remaining < p.Before:
		p.Status = "narrowed"
	case p.Remaining > p.Before:
		p.Status = "expanded"
	case len(p.Lost) > 0:
		p.Status = "changed"
	default:
		p.Status = "preserved"
	}
}

func (p *ObjectiveProtection) explainLoss(possible []int) {
	all := 1<<len(p.Unavailable) - 1
	// Monotonicity holds only for removing assignments from this fixed set.
	// Test every immediate subset before claiming a conflict is minimal.
	can := func(held int) bool {
		return slices.ContainsFunc(possible, func(used int) bool { return used&held == 0 })
	}
	for mask := 1; mask <= all; mask++ {
		conflict, repair := !can(mask), can(all^mask)
		var group []ObjectiveRow
		for i, row := range p.Unavailable {
			bit := 1 << i
			if mask&bit == 0 {
				continue
			}
			group = append(group, row)
			conflict = conflict && can(mask^bit)
			repair = repair && !can((all^mask)|bit)
		}
		if conflict {
			p.Conflicts = append(p.Conflicts, group)
		}
		if repair {
			p.Restore = append(p.Restore, group)
		}
	}
}

func (p *ObjectiveProtection) include(rows []ObjectiveRow) {
	if p.Remaining == 0 {
		p.Required = rows
	} else {
		p.Required = slices.DeleteFunc(p.Required, func(row ObjectiveRow) bool { return !slices.Contains(rows, row) })
	}
	p.Remaining++
}

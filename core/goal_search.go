package core

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/planner"
)

// An eligible action reads and writes exactly one distinct target. The only
// cross-row guard is "after": the other target must already meet its goal.
// Any valid route projects onto a valid local route per row. Concatenating
// local optima in dependency order attains that lower bound, without trying
// permutations of unrelated writes.
func (m *goalModel) solve(ctx context.Context) error {
	pending := slices.Clone(m.rows)
	slices.SortFunc(pending, func(a, b *goalRow) int { return strings.Compare(a.name, b.name) })
	done := map[string]bool{"": true}
	parts := make([]planner.Component, 0, len(pending))
	choices := map[string]*goalAction{}
	for _, row := range pending {
		done[row.name] = row.satisfied()
	}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		i := slices.IndexFunc(pending, func(row *goalRow) bool { return done[row.name] || done[row.after] })
		if i < 0 {
			return errors.New("unresolved goal prerequisite")
		}
		r := pending[i]
		pending = slices.Delete(pending, i, i+1)
		if done[r.name] {
			continue
		}
		parts = append(parts, r.component(m.excluded, choices))
		done[r.name] = true
	}
	result, err := planner.Search(ctx, parts, maxGoalStates)
	if err != nil {
		return err
	}
	m.plan = GoalPlan{Status: result.Status, States: result.States, Cost: result.Cost, Steps: []GoalStep{}}
	// Explain only the permitted search space. Never enumerate rejected
	// actions, hidden columns or policy details in a plan.
	switch result.Status {
	case planner.Impossible:
		m.plan.Reason = "unreachable"
		if slices.ContainsFunc(parts, func(p planner.Component) bool { return len(p.Actions) == 0 }) {
			m.plan.Reason = "no_eligible_action"
		}
	case planner.Limited:
		m.plan.Reason = "state_limit"
	}
	if len(result.Actions) > maxGoalSteps {
		m.plan.Status, m.plan.Cost = planner.Limited, 0
		m.plan.Reason = "step_limit"
		return nil
	}
	projected := map[*goalRow]goalValues{}
	for _, name := range result.Actions {
		a := choices[name]
		r := a.row
		if projected[r] == nil {
			projected[r] = maps.Clone(r.current)
		}
		m.plan.Steps = append(m.plan.Steps, a.step(projected[r]))
		maps.Copy(projected[r], a.effects)
		m.choices = append(m.choices, a)
	}
	return nil
}

func (r *goalRow) satisfied() bool {
	for col, value := range r.want {
		if !sameGoalValue(r.current[col], value) {
			return false
		}
	}
	return true
}

type goalSlot struct{ index, value int }
type goalSlots []goalSlot

func (slots goalSlots) match(state []int) bool {
	for _, s := range slots {
		if state[s.index] != s.value {
			return false
		}
	}
	return true
}

// Intern scalar values per row. A transition performs only integer checks
// and assignments, without looking up column names or parsing JSON.
func (r *goalRow) component(excluded []string, choices map[string]*goalAction) planner.Component {
	index := make(map[string]int, len(r.current))
	for i, col := range slices.Sorted(maps.Keys(r.current)) {
		index[col] = i
	}
	ids := map[string]int{}
	encode := func(values goalValues) goalSlots {
		out := make(goalSlots, 0, len(values))
		for _, k := range slices.Sorted(maps.Keys(values)) {
			value := string(values[k])
			n, ok := ids[value]
			if !ok {
				n = len(ids)
				ids[value] = n
			}
			out = append(out, goalSlot{index[k], n})
		}
		return out
	}
	initial := make([]int, len(r.current))
	for _, slot := range encode(r.current) {
		initial[slot.index] = slot.value
	}
	part := planner.Component{Initial: initial, Satisfied: encode(r.want).match}
	for _, a := range r.candidates {
		key := r.name + "." + a.action.spec.Name
		if _, found := slices.BinarySearch(excluded, key); found {
			continue
		}
		conditions, assignments := encode(a.guards), encode(a.effects)
		choices[key] = a
		part.Actions = append(part.Actions, planner.Action{Name: key, Cost: a.action.goalCost, Apply: func(src, dst []int) bool {
			if !conditions.match(src) || assignments.match(src) {
				return false
			}
			copy(dst, src)
			for _, s := range assignments {
				dst[s.index] = s.value
			}
			return true
		}})
	}
	slices.SortFunc(part.Actions, func(a, b planner.Action) int { return strings.Compare(a.Name, b.Name) })
	return part
}

func (a *goalAction) step(current goalValues) GoalStep {
	r := a.row
	before := maps.Clone(a.guards)
	for col := range a.effects {
		before[col] = current[col]
	}
	return GoalStep{
		Target: r.name, Source: r.db.name, Schema: r.table.Schema, Table: r.table.Name, ID: r.id,
		Action: a.action.spec.Name, Before: before, After: a.effects, Cost: a.action.goalCost,
	}
}

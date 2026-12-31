package core

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/planner"
)

// Intern scalar values once. Each column on each distinct row occupies one
// slot. Only the initial state and assignments can introduce a new value.
func (m *goalModel) solve(ctx context.Context, byName map[string]*goalRow) error {
	var initial []int
	ids := map[string]int{}
	encode := func(row *goalRow, values goalValues) map[int]int {
		out := make(map[int]int, len(values))
		for _, k := range slices.Sorted(maps.Keys(values)) {
			value := string(values[k])
			n, ok := ids[value]
			if !ok {
				n = len(ids)
				ids[value] = n
			}
			out[row.index[k]] = n
		}
		return out
	}
	matches := func(v []int, conditions map[int]int) bool {
		for i, want := range conditions {
			if v[i] != want {
				return false
			}
		}
		return true
	}
	want := map[int]int{}
	for _, r := range m.rows {
		r.index = map[string]int{}
		for _, col := range slices.Sorted(maps.Keys(r.current)) {
			r.index[col] = len(initial)
			initial = append(initial, 0)
		}
		for i, v := range encode(r, r.current) {
			initial[i] = v
		}
		maps.Copy(want, encode(r, r.want))
	}
	choices := map[string]*goalAction{}
	var ops []planner.Action
	for _, r := range m.rows {
		for _, a := range r.candidates {
			key := r.name + "." + a.action.spec.Name
			conditions := encode(r, a.guards)
			if prev := byName[r.after]; prev != nil {
				maps.Copy(conditions, encode(prev, prev.want))
			}
			assignments := encode(r, a.effects)
			choices[key] = a
			ops = append(ops, planner.Action{Name: key, Cost: a.action.goalCost, Apply: func(src, dst []int) bool {
				if !matches(src, conditions) || matches(src, assignments) {
					return false
				}
				copy(dst, src)
				for i, v := range assignments {
					dst[i] = v
				}
				return true
			}})
		}
	}
	slices.SortFunc(ops, func(a, b planner.Action) int { return strings.Compare(a.Name, b.Name) })
	result, err := planner.Search(ctx, initial, ops, func(v []int) bool { return matches(v, want) }, maxGoalStates)
	if err != nil {
		return err
	}
	m.plan = GoalPlan{Status: result.Status, States: result.States, Cost: result.Cost, Steps: []GoalStep{}}
	if len(result.Actions) > maxGoalSteps {
		m.plan.Status, m.plan.Cost = planner.Limited, 0
		return nil
	}
	projected := map[*goalRow]goalValues{}
	for _, name := range result.Actions {
		a := choices[name]
		r := a.row
		if projected[r] == nil {
			projected[r] = maps.Clone(r.current)
		}
		before := maps.Clone(a.guards)
		for col := range a.effects {
			before[col] = projected[r][col]
		}
		maps.Copy(projected[r], a.effects)
		m.choices = append(m.choices, a)
		m.plan.Steps = append(m.plan.Steps, GoalStep{
			Target: r.name, Source: r.db.name, Schema: r.table.Schema, Table: r.table.Name, ID: r.id,
			Action: a.action.spec.Name, Before: before, After: a.effects, Cost: a.action.goalCost,
		})
	}
	return nil
}

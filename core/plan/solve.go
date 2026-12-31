// Package plan computes proposals over explicit finite facts. It has no
// execution hooks. Reading actual data and authorizing writes remain separate.
package plan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/planner"
)

// Facts assigns resource counts to named facts. A capacity of one models a
// boolean. Omitted values are zero. All values must be nonnegative.
type Facts map[string]int

// Action is a repeatable, fully bound candidate. Use distinct names for
// different choices of arguments. Require and Consume both test the old state,
// then Consume subtracts and Produce adds in one step.
type Action struct {
	Name                      string
	Require, Consume, Produce Facts
	Cost                      int
}

// Problem bounds every resource. Goal and Preserve are inclusive minima.
// Preserve must hold initially and after each action. MaxStates bounds the
// number of states across independent components, counting the initial state
// once (default 10000).
type Problem struct {
	Capacity, Initial, Goal, Preserve Facts
	Actions                           []Action
	MaxStates                         int
}

type Status string

const (
	Found      Status = planner.Found
	Impossible Status = planner.Impossible
	Limited    Status = planner.Limited
)

// Result is advisory. Found with no actions means the goal already holds.
// Impossible is relative to the given model. Limited never implies impossibility.
type Result struct {
	Status  Status   `json:"status"`
	Actions []string `json:"actions,omitempty"`
	Cost    int      `json:"cost"`
	States  int      `json:"states"`
}

type change struct{ index, minimum, delta int }
type operation struct {
	name    string
	cost    int
	changes []change
}

func (p Problem) compile() (initial, capacity, goal, floor []int, ops []operation, err error) {
	names := slices.Sorted(maps.Keys(p.Capacity))
	if len(names) == 0 || len(p.Goal) == 0 || p.MaxStates < 0 {
		err = fmt.Errorf("planning requires capacities, a goal and a nonnegative state limit")
		return
	}
	check := func(f Facts) error {
		for _, k := range slices.Sorted(maps.Keys(f)) {
			c, ok := p.Capacity[k]
			if strings.TrimSpace(k) == "" || !ok || f[k] < 0 || f[k] > c {
				return fmt.Errorf("invalid or unbounded fact %q", k)
			}
		}
		return nil
	}
	for _, f := range []Facts{p.Capacity, p.Initial, p.Goal, p.Preserve} {
		if err = check(f); err != nil {
			return
		}
	}
	indices := make(map[string]int, len(names))
	for i, k := range names {
		indices[k] = i
		if p.Initial[k] < p.Preserve[k] {
			err = fmt.Errorf("initial %q is below its required minimum", k)
			return
		}
		initial = append(initial, p.Initial[k])
		capacity = append(capacity, p.Capacity[k])
		goal = append(goal, p.Goal[k])
		floor = append(floor, p.Preserve[k])
	}
	actions := slices.Clone(p.Actions)
	slices.SortFunc(actions, func(a, b Action) int { return strings.Compare(a.Name, b.Name) })
	// Visit only facts used by this action. Large independent problems are
	// sparse and should not pay for every fact/action pair during binding.
	var touched []int
	for i, a := range actions {
		if strings.TrimSpace(a.Name) == "" || i > 0 && actions[i-1].Name == a.Name || a.Cost < 0 {
			err = fmt.Errorf("action %q needs a unique name and nonnegative cost", a.Name)
			return
		}
		touched = touched[:0]
		for _, f := range []Facts{a.Require, a.Consume, a.Produce} {
			if err = check(f); err != nil {
				err = fmt.Errorf("action %q: %w", a.Name, err)
				return
			}
			for k := range f {
				touched = append(touched, indices[k])
			}
		}
		op := operation{name: a.Name, cost: a.Cost}
		slices.Sort(touched)
		for _, j := range slices.Compact(touched) {
			k := names[j]
			min := max(a.Require[k], a.Consume[k])
			delta := a.Produce[k] - a.Consume[k]
			if min != 0 || delta != 0 {
				op.changes = append(op.changes, change{j, min, delta})
			}
		}
		ops = append(ops, op)
	}
	return
}

func (op operation) apply(src, dst, capacity, floor []int) bool {
	for _, c := range op.changes {
		v := src[c.index]
		if v < c.minimum || c.delta > capacity[c.index]-v || v+c.delta < floor[c.index] {
			return false
		}
	}
	copy(dst, src)
	for _, c := range op.changes {
		dst[c.index] += c.delta
	}
	return true
}

func meets(state, minimum []int) bool {
	for i, v := range minimum {
		if state[i] < v {
			return false
		}
	}
	return true
}

// Solve minimizes total cost then step count. Independent resource groups
// run in order of their smallest fact name. Within each group, sorted action
// names and deterministic discovery order break ties.
func Solve(ctx context.Context, p Problem) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	initial, capacity, goal, floor, ops, err := p.compile()
	if err != nil {
		return Result{}, err
	}
	parts := resourceComponents(initial, capacity, goal, floor, ops)
	r, err := planner.Search(ctx, parts, p.MaxStates)
	return Result{Status: Status(r.Status), Actions: r.Actions, Cost: r.Cost, States: r.States}, err
}

// Conservatively join every fact an operation reads or changes, including
// read-only requirements and reserves. Shared stock or a shared prerequisite
// must be solved together. Independent groups need no interleaving search.
func resourceComponents(initial, capacity, goal, floor []int, ops []operation) []planner.Component {
	if meets(initial, goal) {
		return nil
	}
	if len(initial) == 1 || len(ops) <= 1 {
		part := planner.Component{Initial: initial, Satisfied: func(v []int) bool { return meets(v, goal) }}
		for _, op := range ops {
			part.Actions = append(part.Actions, op.action(capacity, floor))
		}
		return []planner.Component{part}
	}
	parent := make([]int, len(initial))
	for i := range parent {
		parent[i] = i
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for _, op := range ops {
		if len(op.changes) < 2 {
			continue
		}
		a := root(op.changes[0].index)
		for _, c := range op.changes[1:] {
			b := root(c.index)
			parent[b] = a
		}
	}
	type group struct {
		initial, capacity, goal, floor []int
		actions                        []planner.Action
	}
	needed := make(map[int]bool)
	for i, v := range goal {
		if v > initial[i] {
			needed[root(i)] = true
		}
	}
	byRoot := map[int]*group{}
	var ordered []*group
	local := make([]int, len(initial))
	for i, v := range initial {
		key := root(i)
		if !needed[key] {
			continue
		}
		g := byRoot[key]
		if g == nil {
			g = &group{}
			byRoot[key] = g
			ordered = append(ordered, g)
		}
		local[i] = len(g.initial)
		g.initial = append(g.initial, v)
		g.capacity = append(g.capacity, capacity[i])
		g.goal = append(g.goal, goal[i])
		g.floor = append(g.floor, floor[i])
	}
	for _, op := range ops {
		if len(op.changes) == 0 {
			continue
		}
		g := byRoot[root(op.changes[0].index)]
		if g == nil {
			continue
		}
		// These operations are private to this invocation of compile.
		for i, c := range op.changes {
			op.changes[i].index = local[c.index]
		}
		g.actions = append(g.actions, op.action(g.capacity, g.floor))
	}
	parts := make([]planner.Component, 0, len(ordered))
	for _, g := range ordered {
		parts = append(parts, planner.Component{Initial: g.initial, Actions: g.actions, Satisfied: func(v []int) bool { return meets(v, g.goal) }})
	}
	return parts
}

func (op operation) action(capacity, floor []int) planner.Action {
	return planner.Action{Name: op.name, Cost: op.cost, Apply: func(src, dst []int) bool {
		return op.apply(src, dst, capacity, floor)
	}}
}

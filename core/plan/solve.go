// Package plan computes proposals over explicit finite facts. It has no
// execution hooks. Reading actual data and authorizing writes remain separate.
package plan

import (
	"container/heap"
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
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
// number of distinct states retained, including the initial state (default 10000).
type Problem struct {
	Capacity, Initial, Goal, Preserve Facts
	Actions                           []Action
	MaxStates                         int
}

type Status string

const (
	Found      Status = "found"
	Impossible Status = "impossible"
	Limited    Status = "limited"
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
	for _, k := range names {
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
	for i, a := range actions {
		if strings.TrimSpace(a.Name) == "" || i > 0 && actions[i-1].Name == a.Name || a.Cost < 0 {
			err = fmt.Errorf("action %q needs a unique name and nonnegative cost", a.Name)
			return
		}
		for _, f := range []Facts{a.Require, a.Consume, a.Produce} {
			if err = check(f); err != nil {
				err = fmt.Errorf("action %q: %w", a.Name, err)
				return
			}
		}
		op := operation{name: a.Name, cost: a.Cost}
		for j, k := range names {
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

type node struct {
	values                       []int
	parent                       *node
	action                       string
	cost, depth, sequence, index int
}

type frontier []*node

func (q frontier) Len() int { return len(q) }
func (q frontier) Less(i, j int) bool {
	a, b := q[i], q[j]
	if a.cost != b.cost {
		return a.cost < b.cost
	}
	if a.depth != b.depth {
		return a.depth < b.depth
	}
	return a.sequence < b.sequence
}
func (q frontier) Swap(i, j int) { q[i], q[j] = q[j], q[i]; q[i].index = i; q[j].index = j }
func (q *frontier) Push(x any)   { n := x.(*node); n.index = len(*q); *q = append(*q, n) }
func (q *frontier) Pop() any {
	old := *q
	n := old[len(old)-1]
	old[len(old)-1] = nil
	*q = old[:len(old)-1]
	n.index = -1
	return n
}

func stateKey(buf []byte, values []int) string {
	buf = buf[:0]
	for _, v := range values {
		buf = binary.AppendUvarint(buf, uint64(v))
	}
	return string(buf)
}

func meets(state, minimum []int) bool {
	for i, v := range minimum {
		if state[i] < v {
			return false
		}
	}
	return true
}

// Solve uses uniform-cost search, minimizing total cost then step count.
// Sorted action names and deterministic discovery order break ties. Each
// state has at most one queue entry, even for zero-cost cycles.
func Solve(ctx context.Context, p Problem) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	initial, capacity, goal, floor, ops, err := p.compile()
	if err != nil {
		return Result{}, err
	}
	if p.MaxStates == 0 {
		p.MaxStates = 10000
	}
	root := &node{values: initial}
	q := frontier{root}
	buf := make([]byte, 0, len(initial)*2)
	visited := map[string]*node{stateKey(buf, initial): root}
	next := make([]int, len(initial))
	for len(q) > 0 {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		cur := heap.Pop(&q).(*node)
		if meets(cur.values, goal) {
			result := Result{Status: Found, Cost: cur.cost, States: len(visited)}
			for n := cur; n.parent != nil; n = n.parent {
				result.Actions = append(result.Actions, n.action)
			}
			slices.Reverse(result.Actions)
			return result, nil
		}
		for _, op := range ops {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if !op.apply(cur.values, next, capacity, floor) {
				continue
			}
			key := stateKey(buf, next)
			n := visited[key]
			if n != nil && n.index < 0 {
				continue
			}
			if cur.cost > math.MaxInt-op.cost {
				return Result{}, fmt.Errorf("plan cost overflow at %q", op.name)
			}
			cost, depth := cur.cost+op.cost, cur.depth+1
			if n == nil {
				if len(visited) >= p.MaxStates {
					return Result{Status: Limited, States: len(visited)}, nil
				}
				n = &node{values: slices.Clone(next), sequence: len(visited), index: -1}
				visited[key] = n
			} else if n.cost < cost || n.cost == cost && n.depth <= depth {
				continue
			}
			n.parent, n.action, n.cost, n.depth = cur, op.name, cost, depth
			if n.index < 0 {
				heap.Push(&q, n)
			} else {
				heap.Fix(&q, n.index)
			}
		}
	}
	return Result{Status: Impossible, States: len(visited)}, nil
}

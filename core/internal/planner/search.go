// Package planner provides the bounded uniform-cost search shared by the
// resource planner and registered-action goals. It never runs database calls.
package planner

import (
	"container/heap"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

// Action inputs must be sorted by stable unique name with nonnegative costs.
// Apply fills dst on success and must leave src unmodified.
type Action struct {
	Name  string
	Cost  int
	Apply func(src, dst []int) bool
}

type Result struct {
	Status       string
	Actions      []string
	Cost, States int
}

const (
	Found      = "found"
	Impossible = "impossible"
	Limited    = "limited"
)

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

func stateKey(buf []byte, values []int) []byte {
	buf = buf[:0]
	for _, v := range values {
		buf = binary.AppendUvarint(buf, uint64(v))
	}
	return buf
}

// Component is a self-contained set of facts and operations. Callers must
// prove independence or supply a valid execution order in which every
// cross-component prerequisite holds permanently when its consumer starts.
type Component struct {
	Initial   []int
	Actions   []Action
	Satisfied func([]int) bool
}

// Search adds the optimal costs and depths of disjoint components. Each
// component starts at the previous one's endpoint, so charge it only once.
// A failed component never exposes a partial route.
func Search(ctx context.Context, parts []Component, maxStates int) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if maxStates == 0 {
		maxStates = 10000
	}
	if len(parts) == 1 {
		p := parts[0]
		return search(ctx, p.Initial, p.Actions, p.Satisfied, maxStates)
	}
	out := Result{Status: Found, States: 1}
	for _, part := range parts {
		r, err := search(ctx, part.Initial, part.Actions, part.Satisfied, maxStates-out.States+1)
		if err != nil {
			return Result{}, err
		}
		out.States += r.States - 1
		if r.Status != Found {
			return Result{Status: r.Status, States: out.States}, nil
		}
		if r.Cost > math.MaxInt-out.Cost {
			return Result{}, fmt.Errorf("plan cost overflow across components")
		}
		out.Cost += r.Cost
		out.Actions = append(out.Actions, r.Actions...)
	}
	return out, nil
}

func search(ctx context.Context, initial []int, ops []Action, satisfied func([]int) bool, maxStates int) (Result, error) {
	root := &node{values: initial}
	q := frontier{root}
	buf := stateKey(make([]byte, 0, len(initial)*2), initial)
	visited := map[string]*node{string(buf): root}
	next := make([]int, len(initial))
	sequence := 0
	for len(q) > 0 {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		cur := heap.Pop(&q).(*node)
		if satisfied(cur.values) {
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
			if !op.Apply(cur.values, next) {
				continue
			}
			// Only copy the key into a string for a newly retained state.
			buf = stateKey(buf, next)
			n := visited[string(buf)]
			if n != nil && n.index < 0 {
				continue
			}
			if cur.cost > math.MaxInt-op.Cost {
				return Result{}, fmt.Errorf("plan cost overflow at %q", op.Name)
			}
			cost, depth := cur.cost+op.Cost, cur.depth+1
			if n == nil {
				if len(visited) >= maxStates {
					return Result{Status: Limited, States: len(visited)}, nil
				}
				n = &node{values: slices.Clone(next), index: -1}
				visited[string(buf)] = n
			} else if n.cost < cost || n.cost == cost && n.depth <= depth {
				continue
			}
			n.parent, n.action, n.cost, n.depth = cur, op.Name, cost, depth
			// Order equal priorities by discovery of the current best path.
			// An earlier, superseded path must not influence the suffix
			// selected after a restart from a committed intermediate state.
			sequence++
			n.sequence = sequence
			if n.index < 0 {
				heap.Push(&q, n)
			} else {
				heap.Fix(&q, n.index)
			}
		}
	}
	return Result{Status: Impossible, States: len(visited)}, nil
}

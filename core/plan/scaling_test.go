package plan

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func independentProblem(n int) Problem {
	p := Problem{Capacity: Facts{}, Goal: Facts{}, MaxStates: 4096}
	for i := range n {
		k := fmt.Sprintf("item%02d", i)
		p.Capacity[k], p.Goal[k] = 1, 1
		p.Actions = append(p.Actions, Action{Name: k, Produce: Facts{k: 1}, Cost: 1})
	}
	return p
}

func BenchmarkSolveResources(b *testing.B) {
	for _, n := range []int{1, 8, 16} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			p := independentProblem(n)
			var r Result
			b.ReportAllocs()
			for b.Loop() {
				var err error
				r, err = Solve(b.Context(), p)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(r.States), "states/op")
			b.ReportMetric(float64(len(r.Actions)), "steps/op")
		})
	}
}

func TestSolveIndependentBudgets(t *testing.T) {
	for _, n := range []int{2, 16, 128} {
		p := independentProblem(n)
		p.MaxStates = n
		r, err := Solve(t.Context(), p)
		if err != nil || r.Status != Limited || r.States != n || len(r.Actions) != 0 || r.Cost != 0 {
			t.Fatalf("limited %+v %v", r, err)
		}
		p.MaxStates++
		r, err = Solve(t.Context(), p)
		if err != nil || r.Status != Found || r.States != n+1 || len(r.Actions) != n || r.Cost != n {
			t.Fatalf("found %+v %v", r, err)
		}
	}
	p := independentProblem(2)
	p.Actions[0].Cost = math.MaxInt
	if _, err := Solve(t.Context(), p); err == nil {
		t.Fatal("combined cost overflow")
	}
	p = independentProblem(2)
	p.Actions = p.Actions[:1]
	if r, err := Solve(t.Context(), p); err != nil || r.Status != Impossible || len(r.Actions) != 0 || r.Cost != 0 {
		t.Fatalf("partial %+v %v", r, err)
	}
}

func TestSolveSharedPrerequisites(t *testing.T) {
	p := Problem{Capacity: Facts{"a": 1, "b": 1, "stock": 2, "open": 1, "extra": 1}, Initial: Facts{"stock": 2}, Goal: Facts{"a": 1, "b": 1, "extra": 1}, Actions: []Action{
		{Name: "orderB", Require: Facts{"open": 1}, Consume: Facts{"stock": 1}, Produce: Facts{"b": 1}, Cost: 2},
		{Name: "orderA", Require: Facts{"open": 1}, Consume: Facts{"stock": 1}, Produce: Facts{"a": 1}, Cost: 1},
		{Name: "grant", Produce: Facts{"open": 1}, Cost: 4},
		{Name: "extra", Produce: Facts{"extra": 1}, Cost: 3},
	}}
	got, err := Solve(t.Context(), p)
	if err != nil || got.Status != Found || got.Cost != 10 || !slices.Equal(got.Actions, []string{"grant", "orderA", "orderB", "extra"}) {
		t.Fatalf("shared %+v %v", got, err)
	}
	p.Preserve = Facts{"stock": 1}
	got, err = Solve(t.Context(), p)
	if err != nil || got.Status != Impossible || len(got.Actions) != 0 {
		t.Fatalf("overspent %+v %v", got, err)
	}
}

// Oracle for tiny problems. Enumerate all reachable states with repeated
// relaxation, using the public resource rules directly and no decomposition.
type testInventory [3]int

var testKeys = [3]string{"a", "b", "c"}

func (v testInventory) apply(p Problem, a Action) (testInventory, bool) {
	next := v
	for i, k := range testKeys {
		if v[i] < a.Require[k] || v[i] < a.Consume[k] {
			return v, false
		}
		next[i] += a.Produce[k] - a.Consume[k]
		if next[i] < p.Preserve[k] || next[i] > p.Capacity[k] {
			return v, false
		}
	}
	return next, true
}
func (v testInventory) meets(p Problem) bool {
	for i, k := range testKeys {
		if v[i] < p.Goal[k] {
			return false
		}
	}
	return true
}

func exhaustiveResources(p Problem, start testInventory) (int, int) {
	type score struct{ cost, steps int }
	better := func(a, b score) bool { return a.cost < b.cost || a.cost == b.cost && a.steps < b.steps }
	best := map[testInventory]score{start: {}}
	queue := []testInventory{start}
	answer := score{math.MaxInt, 0}
	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]
		cur := best[state]
		if state.meets(p) && better(cur, answer) {
			answer = cur
		}
		for _, a := range p.Actions {
			next, ok := state.apply(p, a)
			if !ok {
				continue
			}
			candidate := score{cur.cost + a.Cost, cur.steps + 1}
			if old, ok := best[next]; ok && !better(candidate, old) {
				continue
			}
			best[next] = candidate
			queue = append(queue, next)
		}
	}
	return answer.cost, answer.steps
}

func TestSolveExhaustiveResources(t *testing.T) {
	rng := rand.New(rand.NewSource(72))
	for sample := range 600 {
		var initial testInventory
		p := Problem{Capacity: Facts{}, Initial: Facts{}, Goal: Facts{}, Preserve: Facts{}}
		for i, k := range testKeys {
			initial[i] = rng.Intn(3)
			p.Capacity[k], p.Initial[k], p.Goal[k], p.Preserve[k] = 2, initial[i], rng.Intn(3), rng.Intn(initial[i]+1)
		}
		for i := range 8 {
			a := Action{Name: fmt.Sprintf("a%d", i), Cost: rng.Intn(5), Require: Facts{}, Consume: Facts{}, Produce: Facts{}}
			k := testKeys[rng.Intn(3)]
			a.Produce[k] = rng.Intn(3)
			if rng.Intn(2) == 0 {
				k = testKeys[rng.Intn(3)]
			}
			a.Consume[k] = rng.Intn(2)
			if rng.Intn(3) == 0 {
				a.Require[testKeys[rng.Intn(3)]] = rng.Intn(3)
			}
			p.Actions = append(p.Actions, a)
		}
		cost, steps := exhaustiveResources(p, initial)
		r, err := Solve(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(p.Actions)
		shuffled, err := Solve(t.Context(), p)
		if err != nil || !reflect.DeepEqual(r, shuffled) {
			t.Fatalf("%d non-deterministic %+v %+v %v", sample, r, shuffled, err)
		}
		if cost == math.MaxInt {
			if r.Status != Impossible || len(r.Actions) != 0 || r.Cost != 0 {
				t.Fatalf("case %d impossible: %+v", sample, r)
			}
			continue
		}
		if r.Status != Found || r.Cost != cost || len(r.Actions) != steps {
			t.Fatalf("case %d optimum %d/%d got %+v", sample, cost, steps, r)
		}
		state := initial
		for _, name := range r.Actions {
			i := slices.IndexFunc(p.Actions, func(a Action) bool { return a.Name == name })
			var ok bool
			state, ok = state.apply(p, p.Actions[i])
			if !ok {
				t.Fatalf("case %d invalid step %s", sample, name)
			}
		}
		if !state.meets(p) {
			t.Fatalf("case %d unmet goal", sample)
		}
	}
}

package plan

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
)

// Independent oracle: try every allocation and pay once per Dallas hold.
// Each one-unit reservation has the same cost and prerequisites as its peers.
func TestFulfillment(t *testing.T) {
	for _, fee := range []int{0, 12, 15, 16, 25} {
		for _, floor := range []int{0, 3} {
			for _, canHold := range []bool{false, true} {
				p := Problem{
					Capacity: Facts{"freeN": 25, "freeD": 20, "freeC": 40, "slot": 1, "reserved": 40},
					Initial:  Facts{"freeN": 25, "freeD": 20, "freeC": 40},
					Goal:     Facts{"reserved": 40}, Preserve: Facts{"freeN": floor},
					MaxStates: 60000,
					Actions: []Action{
						{Name: "newark", Consume: Facts{"freeN": 1}, Produce: Facts{"reserved": 1}, Cost: 1},
						{Name: "dallas", Consume: Facts{"freeD": 1}, Require: Facts{"slot": 1}, Produce: Facts{"reserved": 1}, Cost: 2},
						{Name: "chicago", Consume: Facts{"freeC": 1}, Produce: Facts{"reserved": 1}, Cost: 3},
					},
				}
				if canHold {
					p.Actions = append(p.Actions, Action{Name: "hold", Produce: Facts{"slot": 1}, Cost: fee})
				}
				best, noHold := math.MaxInt, math.MaxInt
				for n := 0; n <= 25-floor; n++ {
					for d := 0; d <= 20 && n+d <= 40; d++ {
						if d != 0 && !canHold {
							continue
						}
						cost := n + 2*d + 3*(40-n-d)
						if d > 0 {
							cost += fee
						} else {
							noHold = min(noHold, cost)
						}
						best = min(best, cost)
					}
				}
				r, err := Solve(t.Context(), p)
				if err != nil || r.Status != Found || r.Cost != best {
					t.Fatalf("fee %d floor %d hold %v: want %d got %+v %v", fee, floor, canHold, best, r, err)
				}
				held := false
				n, d, c := 0, 0, 0
				for _, step := range r.Actions {
					switch step {
					case "newark":
						n++
					case "dallas":
						if !held {
							t.Fatal("missing prerequisite")
						}
						d++
					case "chicago":
						c++
					case "hold":
						if !canHold || held {
							t.Fatal("invalid hold")
						}
						held = true
					}
				}
				if n+d+c != 40 || n > 25-floor || d > 20 || held != (best < noHold) {
					t.Fatalf("allocation %+v", r)
				}
			}
		}
	}
}

func TestSolve(t *testing.T) {
	p := Problem{Initial: Facts{"x": 1}, Capacity: Facts{"x": 1, "y": 1, "z": 1}, Goal: Facts{"z": 1}, Actions: []Action{
		{Name: "expensive", Consume: Facts{"x": 1}, Produce: Facts{"z": 1}, Cost: 12},
		{Name: "b", Consume: Facts{"x": 1}, Produce: Facts{"y": 1}},
		{Name: "a", Consume: Facts{"x": 1}, Produce: Facts{"y": 1}},
		{Name: "cycle", Consume: Facts{"y": 1}, Produce: Facts{"x": 1}},
		{Name: "finish", Consume: Facts{"y": 1}, Produce: Facts{"z": 1}, Cost: 1},
	}}
	want := Result{Status: Found, States: 3, Actions: []string{"a", "finish"}, Cost: 1}
	for i := 0; i < 2; i++ {
		if r, err := Solve(t.Context(), p); err != nil || !reflect.DeepEqual(r, want) {
			t.Fatalf("unstable optimum %+v %v", r, err)
		}
		slices.Reverse(p.Actions)
	}
	p.MaxStates = 1
	if r, err := Solve(t.Context(), p); err != nil || r.Status != Limited || r.States != 1 || len(r.Actions) != 0 {
		t.Fatalf("limit %+v %v", r, err)
	}
	p.Goal = Facts{"x": 1}
	if r, err := Solve(t.Context(), p); err != nil || r.Status != Found || len(r.Actions) != 0 {
		t.Fatalf("satisfied %+v %v", r, err)
	}
	p.MaxStates = 0
	p.Goal = Facts{"z": 1}
	p.Preserve = Facts{"x": 1}
	if r, err := Solve(t.Context(), p); err != nil || r.Status != Impossible {
		t.Fatalf("impossible %+v %v", r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Solve(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation %v", err)
	}
}

func TestInvalidPlan(t *testing.T) {
	for _, a := range [][]Action{
		{{Name: "a", Cost: -1}}, {{Name: "a", Produce: Facts{"missing": 1}}}, {{Name: "a", Consume: Facts{"x": -1}}},
		{{Name: "a"}, {Name: "a"}}, {{Name: ""}}, {{Name: "a", Require: Facts{"x": 3}}},
		{{Name: "overflow", Produce: Facts{"x": 1}, Cost: math.MaxInt}},
	} {
		if _, err := Solve(t.Context(), Problem{Capacity: Facts{"x": 2}, Goal: Facts{"x": 2}, Actions: a}); err == nil {
			t.Fatalf("accepted %+v", a)
		}
	}
	if _, err := Solve(t.Context(), Problem{Capacity: Facts{"x": 1}, Goal: Facts{"x": 1}, Preserve: Facts{"x": 1}}); err == nil {
		t.Fatal("invalid initial reserve")
	}
}

package core

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func testGoalRow(name, after string, from, want int) *goalRow {
	return &goalRow{name: name, after: after, id: fmt.Appendf(nil, "%q", name), db: &dbContext{name: "main"},
		current: goalValues{"state": fmt.Append(nil, from)}, want: goalValues{"state": fmt.Append(nil, want)}}
}

func testGoalEdge(r *goalRow, name string, from, to, cost int) {
	r.candidates = append(r.candidates, &goalAction{row: r, action: registeredAction{spec: Action{Name: name}, goalCost: cost},
		guards: goalValues{"state": fmt.Append(nil, from)}, effects: goalValues{"state": fmt.Append(nil, to)}})
}

func independentTargets(n int) []*goalRow {
	rows := make([]*goalRow, n)
	for i := range rows {
		rows[i] = testGoalRow(fmt.Sprintf("row%02d", i), "", 0, 1)
		testGoalEdge(rows[i], "finish", 0, 1, 1)
	}
	return rows
}

func TestGoalComponentLimits(t *testing.T) {
	for _, tc := range []struct {
		n, depth int
		status   string
	}{{16, 1, "found"}, {16, 2, "found"}, {11, 3, "limited"}} {
		m := goalModel{}
		for i := range tc.n {
			r := testGoalRow(fmt.Sprintf("r%02d", i), "", 0, tc.depth)
			for j := range tc.depth {
				testGoalEdge(r, fmt.Sprintf("s%d", j), j, j+1, 1)
			}
			m.rows = append(m.rows, r)
		}
		slices.Reverse(m.rows)
		if err := m.solve(t.Context()); err != nil || m.plan.Status != tc.status || m.plan.States != 1+tc.n*tc.depth {
			t.Fatalf("depth %d: %+v %v", tc.depth, m.plan, err)
		}
		if tc.status == "limited" {
			if len(m.plan.Steps) != 0 || len(m.choices) != 0 || m.plan.Cost != 0 {
				t.Fatal("partial limited plan")
			}
		} else if m.plan.Cost != tc.n*tc.depth || len(m.choices) != tc.n*tc.depth || m.plan.Steps[0].Target != "r00" {
			t.Fatalf("wrong route %+v", m.plan)
		}
	}
	m := goalModel{rows: independentTargets(2)}
	m.rows[1].candidates[0].action.goalCost = math.MaxInt
	if err := m.solve(t.Context()); err == nil {
		t.Fatal("cost overflow across rows")
	}
}

// Independent exhaustive oracle over all 3^3 global states. It explicitly
// explores interleavings and after guards, with no row decomposition.
func exhaustiveGoal(rows []*goalRow, start [3]int) (int, int) {
	type score struct{ cost, depth int }
	best := map[[3]int]score{start: {}}
	queue := [][3]int{start}
	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]
		for i, r := range rows {
			if r.after != "" && state[int(r.after[0]-'a')] != 2 {
				continue
			}
			for _, a := range r.candidates {
				if int(a.guards["state"][0]-'0') != state[i] {
					continue
				}
				next := state
				next[i] = int(a.effects["state"][0] - '0')
				cur := best[state]
				s := score{cur.cost + a.action.goalCost, cur.depth + 1}
				if old, ok := best[next]; ok && (old.cost < s.cost || old.cost == s.cost && old.depth <= s.depth) {
					continue
				}
				best[next] = s
				queue = append(queue, next)
			}
		}
	}
	if target, ok := best[[3]int{2, 2, 2}]; ok {
		return target.cost, target.depth
	}
	return -1, 0
}

func TestGoalComponentOptimum(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for sample := range 500 {
		var rows []*goalRow
		var start [3]int
		for i := range start {
			after := ""
			if i > 0 && rng.Intn(2) == 0 {
				after = string(rune('a' + rng.Intn(i)))
			}
			start[i] = rng.Intn(3)
			r := testGoalRow(string(rune('a'+i)), after, start[i], 2)
			for j := range 7 {
				testGoalEdge(r, fmt.Sprintf("a%d", j), rng.Intn(3), rng.Intn(3), rng.Intn(4))
			}
			rows = append(rows, r)
		}
		cost, depth := exhaustiveGoal(rows, start)
		m := goalModel{rows: slices.Clone(rows)}
		if err := m.solve(t.Context()); err != nil {
			t.Fatal(err)
		}
		if cost < 0 {
			if m.plan.Status != "impossible" || len(m.plan.Steps) != 0 || m.plan.Cost != 0 {
				t.Fatalf("case %d: %+v", sample, m.plan)
			}
			continue
		}
		if m.plan.Status != "found" || cost != m.plan.Cost || depth != len(m.choices) {
			t.Fatalf("case %d expected %d/%d got %+v", sample, cost, depth, m.plan)
		}
		slices.Reverse(m.rows)
		for _, row := range rows {
			slices.Reverse(row.candidates)
		}
		// Every prefix must admit exactly the reviewed suffix on restart.
		for i, a := range m.choices {
			replanned := goalModel{rows: m.rows}
			if err := replanned.solve(t.Context()); err != nil || !reflect.DeepEqual(replanned.plan.Steps, m.plan.Steps[i:]) {
				t.Fatalf("case %d step %d changed suffix: %+v %v", sample, i, replanned.plan, err)
			}
			r := a.row
			if r.after != "" && !rows[r.after[0]-'a'].satisfied() || !sameGoalValue(r.current["state"], a.guards["state"]) {
				t.Fatalf("case %d invalid guard", sample)
			}
			r.current["state"] = a.effects["state"]
		}
		for _, r := range rows {
			if !r.satisfied() {
				t.Fatalf("case %d missed target", sample)
			}
		}
	}
}

func TestGoalEqualCostSuffixAfterCheaperPath(t *testing.T) {
	// D is discovered early by an expensive edge. When the cheaper B->D
	// path arrives, its priority must reflect that path. Otherwise the
	// plan switches branches after B commits, despite unchanged evidence.
	r := testGoalRow("target", "", 0, 4)
	testGoalEdge(r, "directD", 0, 3, 9)
	testGoalEdge(r, "startB", 0, 1, 1)
	testGoalEdge(r, "viaC", 1, 2, 1)
	testGoalEdge(r, "viaD", 1, 3, 1)
	testGoalEdge(r, "finishC", 2, 4, 1)
	testGoalEdge(r, "finishD", 3, 4, 1)
	m := goalModel{rows: []*goalRow{r}}
	if err := m.solve(t.Context()); err != nil || len(m.choices) != 3 {
		t.Fatalf("plan %+v %v", m.plan, err)
	}
	r.current["state"] = json.RawMessage("1")
	remaining := goalModel{rows: m.rows}
	if err := remaining.solve(t.Context()); err != nil || !reflect.DeepEqual(remaining.plan.Steps, m.plan.Steps[1:]) {
		t.Fatalf("unstable continuation: original %+v, restart %+v %v", m.plan.Steps, remaining.plan.Steps, err)
	}
}

func BenchmarkGoalTargets(b *testing.B) {
	for _, n := range []int{1, 8, 16} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			rows := independentTargets(n)
			var plan GoalPlan
			b.ReportAllocs()
			for b.Loop() {
				m := goalModel{rows: rows}
				if err := m.solve(b.Context()); err != nil {
					b.Fatal(err)
				}
				plan = m.plan
			}
			b.ReportMetric(float64(plan.States), "states/op")
			b.ReportMetric(float64(len(plan.Steps)), "steps/op")
		})
	}
}

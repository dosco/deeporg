package core

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestOutcomeRequiresCompleteContributions(t *testing.T) {
	spec := outcomeSpec{op: "sum", key: "id", column: "amount", labels: []string{"total"}}
	for _, data := range []string{
		`{}`, `{"totals0":[],"rows0":[]}`,
		`{"totals0":[{"n":0,"value":null}]}`,
		`{"totals0":[{"n":0,"value":null}],"rows0":null}`,
		`{"totals0":[{"n":1,"value":2}],"rows0":[]}`,
		`{"totals0":[{"n":1,"value":2}],"rows0":[{"id":2,"amount":3}]}`,
		`{"totals0":[{"n":1,"value":2}],"rows0":[{"amount":2}]}`,
		`{"totals0":[{"n":1,"value":2}],"rows0":[{"id":null,"amount":2}]}`,
		`{"totals0":[{"n":1,"value":2}],"rows0":[{"id":1,"amount":null}]}`,
		`{"totals0":[{"n":2,"value":4}],"rows0":[{"id":1,"amount":2},{"id":1,"amount":2}]}`,
		`{"totals0":[{"n":1,"value":2.5}],"rows0":[{"id":1,"amount":2.5}]}`,
	} {
		if _, err := spec.decode(json.RawMessage(data), 0); !errors.Is(err, ErrOutcomeIncomplete) {
			t.Errorf("%s accepted: %v", data, err)
		}
	}
	for _, data := range []string{
		`{"totals0":[{"n":0,"value":null}],"rows0":[]}`,
		`{"totals0":[{"n":2,"value":0}],"rows0":[{"id":"1","amount":-2},{"id":1,"amount":2}]}`,
	} {
		set, err := spec.decode(json.RawMessage(data), 0)
		if err != nil || set.reading.Total != "0" || len(set.values) != set.reading.Rows {
			t.Fatalf("%s: %+v %v", data, set, err)
		}
	}
}

func TestOutcomeFilterSize(t *testing.T) {
	for _, test := range []struct {
		n, depth int
		valid    bool
	}{{64, 7, true}, {65, 7, false}, {1, 8, false}} {
		where := "{or:[" + strings.Repeat("{amount:{lt:5}},", test.n) + "]}"
		for i := 0; i < test.depth; i++ {
			where = "{and:[" + where + "]}"
		}
		doc, err := ParseDocument("query @outcome { items(where:" + where + ") {count_id} }")
		if err == nil {
			err = ValidateOutcomeDocument(doc, nil)
		}
		if (err == nil) != test.valid {
			t.Errorf("terms %d depth %d: %v", test.n, test.depth, err)
		}
	}
}

func FuzzOutcomeDocument(f *testing.F) {
	for _, seed := range []string{`query @outcome { orders { sum_total } }`, `query @outcome(at_most:$max) { orders(where:{or:[{status:{eq:"open"}},{status:{eq:"new"}}]},want:$want){count_id} }`, `query @outcome { a:orders {count_id} b:orders {count_id} }`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		doc, err := ParseDocument(input)
		if err == nil {
			_ = ValidateOutcomeDocument(doc, nil)
		}
	})
}

// Exercise the distinction between a missing row and a zero amount, both
// signs of contribution, and both bound directions for every snapshot pair.
func TestOutcomeReconciliationExhaustive(t *testing.T) {
	snapshot := func(code int) (outcomeSet, int) {
		s := outcomeSet{values: map[string]string{}}
		total := 0
		for key := 1; key <= 3; key++ {
			state := code % 4
			code /= 4
			if state == 0 {
				continue
			}
			amount := []int{0, -3, 0, 7}[state]
			s.values[strconv.Itoa(key)] = strconv.Itoa(amount)
			total += amount
		}
		s.reading = OutcomeReading{Rows: len(s.values), Total: strconv.Itoa(total)}
		return s, total
	}
	for i := 0; i < 64; i++ {
		base, b := snapshot(i)
		for j := 0; j < 64; j++ {
			now, a := snapshot(j)
			for _, op := range []string{"at_most", "at_least"} {
				spec := outcomeSpec{op: "sum", column: "amount", boundOp: op, bound: "4"}
				got := spec.reconcile(&base, now)
				gap := 4 - a
				if op == "at_most" {
					gap = a - 4
				}
				gap = max(0, gap)
				if got.Delta != strconv.Itoa(a-b) || got.Check.Gap != strconv.Itoa(gap) || got.Check.Met != (gap == 0) {
					t.Fatalf("case %d/%d %s: %+v", i, j, op, got)
				}
				sum := 0
				seen := map[string]bool{}
				for _, c := range got.Contributions {
					k := string(c.ID)
					d, err := strconv.Atoi(c.Delta)
					if err != nil || seen[k] || c.Before != base.values[k] || c.After != now.values[k] || c.Before == "" && c.After == "" {
						t.Fatalf("case %d/%d: %+v", i, j, c)
					}
					seen[k] = true
					sum += d
				}
				if sum != a-b {
					t.Fatalf("case %d/%d: %d != %d", i, j, sum, a-b)
				}
				for k := range base.values {
					if !seen[k] {
						t.Fatalf("missing baseline key %s", k)
					}
				}
				for k := range now.values {
					if !seen[k] {
						t.Fatalf("missing current key %s", k)
					}
				}
			}
		}
	}
}

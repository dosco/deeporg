package eval

import (
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v3"
)

// The 2028.9 run failed every attempt at an average whose exact value is
// 282857.142857143: each answered "282,857.14 cents", the right value stated to
// the cent. A number rounded to the places it shows now passes; a coarser or
// wrong number still fails.
func TestGroundTruthAcceptsANumberRoundedToTheDigitsItShows(t *testing.T) {
	task := Task{ExpectedStatus: "answered", Answer: AnswerRule{Kind: "number"}}
	oracle := OracleResult{Value: "282857.142857143"}
	pass := map[string]string{
		"recorded answer": "The average `amount_cents` across paid invoices is **282,857.14 cents**.",
		"one decimal":     "The average is 282,857.1 cents.",
		"whole cents":     "The average is 282,857 cents.",
		"exact":           "The average is 282857.142857143.",
	}
	for name, answer := range pass {
		if ok, why := evaluateGroundTruth(task, oracle, gjagent.Response{Status: "answered", Answer: answer}); !ok {
			t.Errorf("%s must pass: %s", name, why)
		}
	}
	fail := map[string]string{
		"off by a cent": "The average is 282,857.15 cents.",
		"coarse":        "The average is about 283,000 cents.",
		"wrong":         "The average is 282,858 cents.",
	}
	for name, answer := range fail {
		if ok, _ := evaluateGroundTruth(task, oracle, gjagent.Response{Status: "answered", Answer: answer}); ok {
			t.Errorf("%s must fail", name)
		}
	}
	// Too few significant digits to say anything: a rate of 0.4167 is not 0.
	small := OracleResult{Value: "0.4167"}
	for answer, want := range map[string]bool{"The rate is 0.": false, "The rate is 0.4.": false, "The rate is 0.417.": true} {
		ok, _ := evaluateGroundTruth(task, small, gjagent.Response{Status: "answered", Answer: answer})
		if ok != want {
			t.Errorf("%q: pass=%v, want %v", answer, ok, want)
		}
	}
}

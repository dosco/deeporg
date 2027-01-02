package serv

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Use the normal service and actual worker, with only synthetic rows. The
// investigation supplies evidence, never a suggested option or a total.
func TestLiveDecisionWorkerDomains(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LIVE") != "1" {
		t.Skip("set GJ_SCENARIO_LIVE=1 and GJ_REVIEW_MODEL=gpt-6-luna")
	}
	for _, d := range scenarioDomains {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			s, _, ctx := d.fixture(t, true)
			ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			saved := d.metrics(t, s, ctx)
			ids := [2]string{saved[0].ID, saved[1].ID}
			cfg := agentConfigFromService(s.conf())
			t.Logf("worker provider=%s model=%s", cfg.Provider, cfg.Model)
			if cfg.Provider != "openai" || cfg.Model != "gpt-6-luna" || cfg.ReadOnly || cfg.WriteApproval != gjagent.WriteApprovalRequired {
				t.Fatal("expected Luna with approval required")
			}
			cfg.HeldWritesOnly = true
			runtime, err := newServiceAgentRuntime(s, cfg)
			if err != nil {
				t.Fatal(err)
			}
			monitor := &recordingScenarioRuntime{serviceAgentRuntime: runtime.(*serviceAgentRuntime), t: t}
			worker, err := newGraphJinAgentRunner(s, cfg, gjagent.WithRuntime(monitor))
			if err != nil {
				t.Fatal(err)
			}

			prompt := fmt.Sprintf(d.question, ids[0], ids[1]) +
				" Compare both alternatives separately against doing nothing. Treat both limits as mandatory. Use a two-hour follow-up window. Don't change anything or submit anything for approval." +
				fmt.Sprintf(" Give me just the winning choice and its two projected totals in the order requested, on one line starting with %s 1 or %s 2.", d.noun, d.noun)
			q := fmt.Sprintf("query {%s(where:{id:{in:[1,2]}}){%s}}", d.table, d.fields)
			runctx, prompt := verifiedScenarioPrompt(t, ctx, monitor.serviceAgentRuntime, d.table, q, prompt)
			resp, err := worker.Run(runctx, gjagent.Request{Instruction: prompt, Capabilities: s.agentCapabilityProfile(ctx)})
			usage := gjagent.SummarizeUsage(resp.Usage)
			t.Logf("status=%s answer=%s usage=%+v errors=%v", resp.Status, resp.Answer, usage, resp.Errors)
			if err != nil || resp.Status != gjagent.StatusAnswered || resp.Approval != nil || usage.LLMCalls == 0 {
				t.Fatalf("expected a live answer without an approval: %v", err)
			}
			d.checkReport(t, monitor.comparison, ids)
			if !d.correctAnswer(resp.Answer) {
				t.Fatalf("want %s %d with %s and %s, got %q", d.noun, d.winner, d.primary.totals[d.winner], d.limit.totals[d.winner], resp.Answer)
			}
		})
	}
}

// Grade the requested one-line recommendation separately from Core's evidence.
// Shift numbers label the loads. They are not additional projected amounts.
func (d scenarioDomain) correctAnswer(answer string) bool {
	answer = strings.NewReplacer("*", "", "`", "", "#", "", "−", "-").Replace(strings.ToLower(strings.TrimSpace(answer)))
	choice := regexp.MustCompile(fmt.Sprintf(`^%s\s*(?:id\s*)?[:=]?\s*%d\b`, strings.ToLower(d.noun), d.winner))
	if !choice.MatchString(answer) {
		return false
	}
	answer = choice.ReplaceAllString(answer, "")
	if d.table == "roast_batches" {
		answer = regexp.MustCompile(`\bshift\s*[12]\b`).ReplaceAllString(answer, "")
	}
	// A unit in a field label can repeat the unit after its value.
	// Collapse only identical labels so contradictory units still fail.
	for _, unit := range d.units {
		pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(unit) + `\s*[:=]\s*(-?\d+(?:,\d{3})*(?:\.\d+)?\s+` + regexp.QuoteMeta(unit) + `)\b`)
		answer = pattern.ReplaceAllString(answer, "$1")
	}
	amounts := regexp.MustCompile(`-?\d+(?:,\d{3})*(?:\.\d+)?`).FindAllString(answer, -1)
	units := regexp.MustCompile(`\b(pages|minutes|mins?|panels|grams|g|cents|entries)\b`).FindAllString(answer, -1)
	if len(amounts) != 2 || len(units) != 2 {
		return false
	}
	for i, m := range []domainMeasure{d.primary, d.limit} {
		switch units[i] {
		case "min", "mins":
			units[i] = "minutes"
		case "g":
			units[i] = "grams"
		}
		if strings.ReplaceAll(amounts[i], ",", "") != m.totals[d.winner] || units[i] != d.units[i] {
			return false
		}
	}
	return true
}

func TestScenarioDomainAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		want         bool
	}{
		{"report_review", "Task 2 — 30 pages, 120 minutes", true},
		{"report_review", "Task ID: 2 — 30 pages, 120 minutes", true},
		{"report_review", "Task ID: 12 — 30 pages, 120 minutes", false},
		{"report_review", "Task 1 — 30 pages, 120 minutes", false},
		{"report_review", "Task ID 2 — projected team pages: 30 pages; review minutes: 120 minutes.", true},
		{"report_review", "Task ID 2 — projected team minutes: 30 pages; review pages: 120 minutes.", false},
		{"report_review", "Task ID 2 — projected team pages: 30 pages; review minutes: 121 minutes.", false},
		{"report_review", "Task 2 — 30 minutes, 120 pages", false},
		{"coffee_roasting", "Batch 1 — shift 1: 11,000 grams; shift 2: 11,000 grams", true},
		{"coffee_roasting", "Batch 1 — shift 1: 11,000 g; shift 2: 7,000 g", false},
		{"coffee_roasting", "Batch 1 — 11,000 grams", false},
		{"pcb_inspection", "**Lot 2** — 42 panels remaining, 80 machine minutes", true},
		{"pcb_inspection", "Lot 2 — 42 panels remaining, 180 machine minutes", false},
		{"accounting", "Entry 1 — 0 cents, 2 matched entries", true},
		{"accounting", "Entry 1 — -300 cents, 2 matched entries", false},
		{"accounting", "Entry 1 — 0 cents, 2 matched entries. Choose Entry 2.", false},
	} {
		i := slices.IndexFunc(scenarioDomains, func(d scenarioDomain) bool { return d.name == tc.name })
		if i < 0 || scenarioDomains[i].correctAnswer(tc.answer) != tc.want {
			t.Errorf("%s: %q want %t", tc.name, tc.answer, tc.want)
		}
	}
}

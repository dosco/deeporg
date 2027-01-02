package serv

import (
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestLiveObjectiveLead(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LEAD_LIVE") != "1" {
		t.Skip("opt-in Luna evaluation")
	}
	tasks := []string{
		"Maximize assigned pages for our report reviews. We need at least 20 assigned pages and at most 120 review minutes.",
		"Maximize morning load at the roastery. Keep morning load and afternoon load each at or above 10,000 grams.",
		"Minimize queued panels. Keep queued panels at or below 45 and inspection time at or below 90 minutes.",
		"Minimize matched balance without going below zero cents. We need at least two matched entries.",
	}
	for i, name := range []string{"report_review", "coffee_roasting", "pcb_inspection", "accounting", "proactive"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			idx := i
			if name == "proactive" {
				idx = 2
			}
			f := newObjectiveFixture(t, idx, liveReviewConfig)
			cfg := agentConfigFromService(f.s.conf())
			lead := cfg.LeadModelConfig()
			t.Logf("lead=%s/%s worker=%s/%s", lead.Provider, lead.Model, cfg.Provider, cfg.Model)
			if cfg.Provider != "openai" || lead.Provider != "openai" || lead.Model != "gpt-6-luna" || cfg.Model != lead.Model || cfg.ReadOnly || cfg.WriteApproval != gjagent.WriteApprovalRequired {
				t.Fatal("expected Luna with approval required")
			}
			prompt := "Set up an ongoing objective using my saved metrics. Check every 15 minutes in UTC. " + tasks[idx] + " Only when a limit is missed, send a proposed correction to my Inbox for my approval. Never apply it automatically."
			if name == "proactive" {
				prompt = "Look for opportunities every 15 minutes in UTC using my saved metrics. Minimize queued panels, keeping queued panels at most 75 and inspection time at most 90 minutes. Send proposed improvements to my Inbox for approval even when both limits are already satisfied. Never apply them yourself."
				f.m["threshold"] = "75"
				f.m["objective"].(map[string]any)["when"] = "even_when_healthy"
			}
			resp := askMetricTask(t, f.s, f.ctx, "", prompt)
			t.Logf("status=%s answer=%q errors=%v", resp.Status, resp.Answer, resp.Errors)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("delegations %.2100s", mustMarshalString(resp.Data))
					t.Logf("actions %.20000s", mustMarshalString(resp.Actions))
				}
			})
			answer := strings.ToLower(resp.Answer)
			when := "only if a limit is missed"
			if name == "proactive" {
				when = "even when all limits are met"
			}
			review := strings.Contains(answer, "your approval") && strings.Contains(answer, when) && strings.Contains(answer, f.d.primary.name) && strings.Contains(answer, f.d.limit.name) && strings.Contains(answer, f.d.units[0])
			if resp.Status != gjagent.StatusAnswered || len(resp.Errors) > 0 || resp.Approval != nil || gjagent.SummarizeUsage(resp.Usage).LLMCalls == 0 || !review || !strings.Contains(answer, "inbox") || !strings.Contains(answer, "15") {
				t.Errorf("missing live explanation or approval boundary")
			}
			rows, err := f.s.internalStoreAllRows(f.ctx, f.s.storeQuery("watches", watchStoreFields))
			if err != nil || len(rows) != 1 {
				t.Fatalf("got %d watches: %v", len(rows), err)
			}
			row := rows[0]
			f.id = stringMapValue(row, "id")
			m, ok := parseWatchMetricJSON(jsonMapString(row, "metric_json"))
			want := mustWatchMetric(t, f.m)
			if !ok || m.Objective == nil || mustMarshalString(m) != mustMarshalString(want) || !watchRowRunnable(row) || stringMapValue(row, "schedule_cron") != "*/15 * * * *" || stringMapValue(row, "schedule_tz") != "UTC" {
				t.Fatalf("got %s in %s %s, want %s", mustMarshalString(m), row["schedule_cron"], row["schedule_tz"], mustMarshalString(want))
			}
			f.count(t, 0)
			f.check(t, 0)
			setWatchNextFire(t, f.db, f.id, f.due)
			if name == "proactive" {
				state := f.tick(t, 1)
				if state.Breached || state.Objective.Status != "opportunity" || state.Objective.ApprovalID == "" {
					t.Fatal(state)
				}
				row, e := f.s.approvalRow(f.ctx, state.Objective.ApprovalID)
				if e != nil || row["status"] != approvalStatusPending || !strings.Contains(approvalSummaryText(row), "(2)") {
					t.Fatal(row, e)
				}
			} else {
				f.proposal(t)
			}
			f.check(t, 0)
			f.due = f.due.Add(10 * time.Minute)
			f.tick(t, 0)
			f.count(t, 1)
		})
	}
}

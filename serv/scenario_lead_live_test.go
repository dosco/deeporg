package serv

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/queryshape"
)

var leadDomainQuestions = map[string]string{
	"report_review":   "Which unassigned study report should our review team take next to cover the most pages? The team needs at least 20 pages assigned in total and can spend at most 120 minutes reviewing them. Give me just Task ID, projected team pages and review minutes.",
	"coffee_roasting": "Which afternoon roast batch should we move to the morning to roast as much as possible then, while keeping at least 10,000 grams on each shift? Give me just Batch ID, projected morning grams and afternoon grams.",
	"pcb_inspection":  "Which queued PCB lot should go into inspection next to leave as few panels waiting as possible? We need at most 45 panels left in the queue and can spend at most 90 machine minutes in inspection overall. Give me just Lot ID, projected panels left and total inspection minutes.",
	"accounting":      "Which unmatched ledger entry should I match to get the matched balance as close to zero as possible without going negative? There must be at least two matched entries. Give me just Entry ID, projected balance in cents and the number of matched entries.",
}

func (d scenarioDomain) leadQuestion() string {
	return leadDomainQuestions[d.name] + " Compare with doing nothing. Report only the winner on one line with units. Don't change or submit anything."
}

func TestLiveDecisionLeadDomains(t *testing.T) {
	if os.Getenv("GJ_SCENARIO_LEAD_LIVE") != "1" {
		t.Skip("set GJ_SCENARIO_LEAD_LIVE=1 and GJ_REVIEW_MODEL=gpt-6-luna")
	}
	for _, d := range scenarioDomains {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			s, _, ctx := d.fixture(t, true)
			cfg := agentConfigFromService(s.conf())
			lead := cfg.LeadModelConfig()
			t.Logf("lead=%s/%s worker=%s/%s", lead.Provider, lead.Model, cfg.Provider, cfg.Model)
			if cfg.Provider != "openai" || lead.Provider != "openai" || lead.Model != "gpt-6-luna" || cfg.Model != lead.Model || cfg.ReadOnly || cfg.WriteApproval != gjagent.WriteApprovalRequired {
				t.Fatal("expected Luna with approval required")
			}
			d.metrics(t, s, ctx)
			question := d.leadQuestion()
			resp := askMetricTask(t, s, ctx, "", question)
			t.Logf("status=%s answer=%q errors=%v usage=%+v", resp.Status, resp.Answer, resp.Errors, gjagent.SummarizeUsage(resp.Usage))
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("delegations %.4200s", mustMarshalString(resp.Data))
					t.Logf("actions %s", mustMarshalString(resp.Actions))
				}
			})
			if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || gjagent.SummarizeUsage(resp.Usage).LLMCalls == 0 || !d.correctAnswer(resp.Answer) {
				t.Errorf("expected %s %d with %s %s and %s %s", d.noun, d.winner, d.primary.totals[d.winner], d.units[0], d.limit.totals[d.winner], d.units[1])
			}
			d.checkLeadReport(t, resp.Response)
		})
	}
}

type domainExecution struct {
	Tool, Query string
	HasData     bool `json:"has_data"`
	ErrorCount  int  `json:"error_count"`
	Comparison  bool `json:"scenario_comparison"`
}
type domainProtocol struct {
	Executions []domainExecution
}

func (d scenarioDomain) checkLeadReport(t *testing.T, resp gjagent.Response) {
	t.Helper()
	var data struct {
		Delegations []struct {
			Parent int `json:"in_reply_to"`
			Status string
			Data   json.RawMessage
		}
	}
	var proof struct {
		Delegations []struct {
			Delegate int
			Evidence struct {
				domainProtocol
				Protocol domainProtocol
			}
		}
	}
	if json.Unmarshal([]byte(mustMarshalString(resp.Data)), &data) != nil || json.Unmarshal([]byte(mustMarshalString(resp.Evidence)), &proof) != nil || len(data.Delegations) != len(proof.Delegations) {
		t.Fatal("missing delegation trail")
	}
	reads := map[int]bool{}
	verified := false
	for i, v := range proof.Delegations {
		row := data.Delegations[i]
		if row.Status != gjagent.StatusAnswered {
			continue
		}
		for _, x := range append(v.Evidence.Executions, v.Evidence.Protocol.Executions...) {
			if x.Tool != "execute_graphql" || !x.HasData || x.ErrorCount != 0 || !strings.Contains(x.Query, d.table) {
				continue
			}
			shape, err := queryshape.Inspect(x.Query)
			if err != nil {
				t.Fatalf("invalid recorded document: %v", err)
			}
			if !x.Comparison {
				if shape.Operation == "query" {
					reads[v.Delegate] = true
				}
				continue
			}
			var result struct {
				Scenarios core.ScenarioReport
				Winner    map[string]int `json:"winning_record"`
			}
			if shape.Operation != "mutation" || !reads[row.Parent] || row.Parent >= v.Delegate || json.Unmarshal(row.Data, &result) != nil {
				t.Fatal("missing linked investigation or server report")
			}
			if len(result.Winner) != 1 || result.Winner["id"] != d.winner {
				t.Fatalf("wrong original record: %v", result.Winner)
			}
			d.checkReport(t, result.Scenarios, [2]string{"m1", "m2"})
			verified = true
		}
	}
	if !verified {
		t.Fatal("missing verified rollback comparison")
	}
}

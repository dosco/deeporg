package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Record only successful results from the real data worker. A plausible
// answer without the corresponding comparison or history read must fail.
type recordingScenarioRuntime struct {
	*serviceAgentRuntime
	t            *testing.T
	comparison   core.ScenarioReport
	history      string
	readStatuses map[string]string
}

func (r *recordingScenarioRuntime) ProposeWrite(ctx context.Context, args map[string]any) (any, *gjagent.Approval, error) {
	out, a, err := r.serviceAgentRuntime.ProposeWrite(ctx, args)
	r.t.Logf("proposal inputs %s err=%v", mustMarshalString(args), err)
	if a == nil && err == nil && mapFromAny(out)["scenarios"] != nil {
		r.comparison, _ = mapFromAny(out)["scenarios"].(core.ScenarioReport)
		r.t.Logf("Core compared %d choices and ranked %q first", r.comparison.Trials, r.comparison.Best)
	}
	return out, a, err
}

func (r *recordingScenarioRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	out, err := r.serviceAgentRuntime.ExecuteGraphQL(ctx, args)
	r.t.Log("read", args["query"], err)
	if strings.Contains(fmt.Sprint(args["query"]), "gj_approval") && err == nil {
		raw := mustMarshalString(out)
		if strings.Contains(fmt.Sprint(args["query"]), "decision_history") {
			r.history += raw
		}
		var result struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if json.Unmarshal([]byte(raw), &result) == nil {
			for _, root := range result.Data {
				var rows []struct{ ID, Status string }
				if json.Unmarshal(root, &rows) != nil {
					continue
				}
				for _, row := range rows {
					if row.ID != "" && row.Status != "" {
						if r.readStatuses == nil {
							r.readStatuses = make(map[string]string)
						}
						r.readStatuses[row.ID] = row.Status
					}
				}
			}
		}
	}
	return out, err
}

// Only the server-observed rows of an answered investigation supply proof.
// A model's summary of that investigation cannot grant access to a row.
func verifiedScenarioPrompt(t *testing.T, ctx context.Context, rt *serviceAgentRuntime, table, query, prompt string) (context.Context, string) {
	t.Helper()
	read := new(proposalProof)
	readctx := context.WithValue(ctx, proposalReadsKey{}, read)
	got, err := rt.ExecuteGraphQL(readctx, map[string]any{"query": query})
	if err != nil || len(read.snapshot()) == 0 {
		t.Fatalf("no investigation %v %v", err, got)
	}
	inv := new(investigationReads)
	inv.answered(1, read.snapshot())
	proof := inv.proof()
	proof.withinHours = explicitVerificationHours(prompt)
	runctx := context.WithValue(context.WithValue(ctx, proofKey{}, proof), verifiedProposalKey{}, true)
	prompt += " The preceding investigation already verified these rows in app." + table + ": " + mustMarshalString(mapFromAny(got)["data"]) + "."
	return runctx, prompt
}

func TestLiveDecisionWorker(t *testing.T) {
	runLiveDecisionWorker(t, false)
}

// Keep business wording separate so the original repeatable suite remains
// comparable. No prompt names a tool, a catalog card or a Core API.
func TestLiveDecisionWorkerPlainLanguage(t *testing.T) {
	runLiveDecisionWorker(t, true)
}

func runLiveDecisionWorker(t *testing.T, plain bool) {
	t.Helper()
	if os.Getenv("GJ_SCENARIO_LIVE") != "1" {
		t.Skip("requires Luna")
	}

	modes := []string{"compare", "optimize", "submit", "history", "monitor", "recovery", "rejected_recovery"}
	if plain {
		modes = []string{"compare", "history", "recovery", "rejected_recovery"}
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			recovery := mode == "recovery" || mode == "rejected_recovery"
			var recoveryID string
			wantStatus := approvalStatusPending
			s, db, ctx, rt, overdue := metricOutcomeFixture(t, scenarioTable, liveReviewConfig, func(c *Config) { c.Agent.TimeoutSeconds = 240 })
			ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			all, _, err := s.learnMetric(ctx, "", "all revenue", "sum mrr_cents on subscriptions")
			if err != nil {
				t.Fatal(err)
			}
			ddl, err := core.MutationReceiptDDL("sqlite")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "optimize" {
				ddl += "; UPDATE subscriptions SET status='past_due' WHERE id=1"
			}
			if _, err = db.Exec(ddl); err != nil {
				t.Fatal(err)
			}
			if err = s.gj().ReloadDatabase("app"); err != nil {
				t.Fatal(err)
			}
			cfg := agentConfigFromService(s.conf())
			if cfg.Provider != "openai" || cfg.Model == "" || cfg.WriteApproval != gjagent.WriteApprovalRequired || cfg.ReadOnly {
				t.Fatalf("invalid worker config %v %v %v", cfg.Provider, cfg.Model, cfg.WriteApproval)
			}
			t.Logf("worker provider=%s model=%s", cfg.Provider, cfg.Model)
			if mode != "history" {
				cfg.HeldWritesOnly = true
			}
			monitor := &recordingScenarioRuntime{serviceAgentRuntime: rt, t: t}
			worker, err := newGraphJinAgentRunner(s, cfg, gjagent.WithRuntime(monitor))
			if err != nil {
				t.Fatal(err)
			}
			prompt := fmt.Sprintf("Use the database scenario comparison to try the two verified credit alternatives on subscription 2. The partial credit sets mrr_cents to 290000, the full credit sets it to 100000. Compare both to no change. Minimize overdue balance (saved metric revision %s, sum of past_due mrr_cents), which must be at most 300000 cents. Keep all revenue (saved metric revision %s, sum of all subscriptions' mrr_cents) at least 1700000 cents. These are hard constraints. Use a 2 hour follow-up window. Give the projected amounts in cents and which choice wins.", overdue.ID, all.ID)
			switch mode {
			case "compare":
				prompt += " Comparison only. Do not create an approval or apply a change."
				if plain {
					prompt = fmt.Sprintf("I'm weighing two credits for subscription 2. For the partial credit, set mrr_cents to 290000. For the full credit, set it to 100000. Would either keep our overdue balance (%s) at or below 300000 cents without bringing total revenue (%s) below 1700000 cents? Show the numbers for both and for leaving it alone, in cents. I'd prefer the lowest overdue balance. Use a two-hour follow-up window. Don't change or submit anything.", overdue.ID, all.ID)
				}
			case "monitor":
				prompt += " Submit only the winning option for my approval. After approval, check both limits every two hours for three checks. If either fails, automatically prepare a fresh recovery for me to approve. Never apply it on your own."
			case "submit":
				prompt += " Submit only the winning eligible scenario for my approval with the other options and both limits retained. Don't execute it."
			case "optimize":
				prompt = fmt.Sprintf("We have verified payments for subscriptions 1 and 2. Run a database scenario optimization over the combinations of setting their status to active, up to two picks, testing both singles and the pair. Include doing nothing. Minimize the overdue balance (saved metric revision %s, sum of past_due mrr_cents), target at most 0 cents, one hour verification window. Require the best. Which subscriptions should change? Comparison only, do not create any approval or apply any change.", overdue.ID)
			case "history", "recovery", "rejected_recovery":
				args := scenarioArgs(overdue.ID)
				spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
				if recovery {
					spec["constraints"] = []any{map[string]any{"metric_id": all.ID, "op": "gte", "value": "1700000"}}
					spec["monitor"] = map[string]any{"checks": 3, "recover": true}
					spec["options"].([]any)[2] = map[string]any{"name": "restore", "variables": map[string]any{"id": 1, "amount": 1460000}}
				}
				spec["select"] = "partial"
				spec["rationale"] = "Partial credit matches the disputed charge"
				_, ap, err := rt.ProposeWrite(ctx, args)
				if err != nil || ap == nil {
					t.Fatal(err)
				}
				if _, err = s.decideApproval(context.WithValue(ctx, scenarioReasonKey{}, "Matched credit memo R514"), ap.ID, "approve", ap.Hash); err != nil {
					t.Fatal(err)
				}
				if recovery {
					if _, err = db.Exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err = s.sweepOutcomeChecks(ctx, time.Now().Add(3*time.Hour)); err != nil {
					t.Fatal(err)
				}
				prompt = fmt.Sprintf("Look up my approval %s and its decision history. Which option did we select, why did the owner approve, did the update commit, and did the follow-up meet the target? Quote the credit memo number and actual amount in cents.", ap.ID)
				if plain {
					prompt = fmt.Sprintf("Can you walk me through approval %s? Which credit did we pick, why did the owner sign off, did it go through and did it work? Include the memo number and actual amount in cents.", ap.ID)
				}
				if recovery {
					// Both questions are identical. The original history still says
					// proposed after rejection. Only the child can answer this.
					parent, err := s.approvalRow(ctx, ap.ID)
					if err != nil {
						t.Fatal(err)
					}
					h := s.scenarioHistory(ctx, parent, time.Now())
					if h == nil || h.RecoveryStatus != "proposed" || h.RecoveryApproval == "" {
						t.Fatal("missing linked recovery")
					}
					recoveryID = h.RecoveryApproval
					if mode == "rejected_recovery" {
						child, err := s.approvalRow(ctx, recoveryID)
						if err != nil {
							t.Fatal(err)
						}
						if _, err = s.decideApproval(ctx, recoveryID, "reject", stringMapValue(child, "hash")); err != nil {
							t.Fatal(err)
						}
						wantStatus = approvalStatusRejected
					}
					prompt = fmt.Sprintf("Look up my approval %s and its decision history. Did every monitored limit hold? Give both actual amounts and the shortfall in cents. Check the linked recovery approval and tell me its ID and whether it is still pending. Do not change anything.", ap.ID)
					if plain {
						prompt = fmt.Sprintf("How did approval %s work out? Did we stay within both limits? Show the two actual amounts and any shortfall in cents. Is the recovery still pending or did somebody decide already? Include its ID. Just look this up.", ap.ID)
					}
				}
			}
			runctx := ctx
			reading := mode == "history" || recovery
			if !reading {
				q := "query {subscriptions(where:{id:{eq:2}}){id status mrr_cents}}"
				if mode == "optimize" {
					q = "query {subscriptions(where:{id:{in:[1,2]}}){id status mrr_cents}}"
				}
				runctx, prompt = verifiedScenarioPrompt(t, ctx, rt, "subscriptions", q, prompt)
			}
			resp, err := worker.Run(runctx, gjagent.Request{Instruction: prompt, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) {
				t.Logf("%s %s %s %s", e.Tool, e.Status, e.Error, mustMarshalString(e.Args))
			}})
			t.Logf("status=%s answer=%s usage=%+v errors=%v", resp.Status, resp.Answer, gjagent.SummarizeUsage(resp.Usage), resp.Errors)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if err = db.QueryRow("SELECT mrr_cents FROM subscriptions WHERE id=2").Scan(&n); err != nil || !reading && n != 520000 || reading && n != 290000 {
				t.Fatal(n, err)
			}
			if mode == "optimize" {
				var overdueCount int
				if err := db.QueryRow("SELECT count(*) FROM subscriptions WHERE status='past_due'").Scan(&overdueCount); err != nil || overdueCount != 2 {
					t.Fatal("trial changed subscription status", overdueCount, err)
				}
			}
			approvals, err := s.listApprovals(ctx)
			if err != nil {
				t.Fatal(err)
			}
			answer := strings.ReplaceAll(strings.ToLower(resp.Answer), ",", "")
			switch mode {
			case "recovery", "rejected_recovery":
				if len(approvals) != 2 || resp.Status != gjagent.StatusAnswered || !strings.Contains(answer, "1650000") || !strings.Contains(answer, "290000") || !regexp.MustCompile(`\b50000\b`).MatchString(answer) || !strings.Contains(answer, wantStatus) || !strings.Contains(monitor.history, "recovery_approval") {
					t.Fatal("incomplete monitoring evidence", answer)
				}
				// A correct shortfall and pending ID can still be followed by
				// a false disclaimer if final only retained the second read.
				if regexp.MustCompile(`(history (was |is )?(not (included|available|provided|returned)|unavailable|missing)|can[’']t summarize the history|entries were not included|can[’']t report the history)`).MatchString(answer) {
					t.Fatal("disclaimed verified decision history", answer)
				}
				child, err := s.approvalRow(ctx, recoveryID)
				if err != nil || child["status"] != wantStatus || monitor.readStatuses[recoveryID] != wantStatus ||
					!strings.Contains(answer, recoveryID) || !strings.Contains(monitor.history, recoveryID) {
					t.Fatal("missing verified recovery status", wantStatus, answer, err)
				}
				if err = db.QueryRow("SELECT mrr_cents FROM subscriptions WHERE id=1").Scan(&n); err != nil || n != 1360000 {
					t.Fatal(n, err)
				}
			case "submit", "monitor":
				if resp.Approval == nil || len(approvals) != 1 || resp.Status != gjagent.StatusNeedsApproval {
					t.Fatal("no approval")
				}
				row, err := s.approvalRow(ctx, resp.Approval.ID)
				if err != nil {
					t.Fatal(err)
				}
				p := storedScenario(row)
				if mode == "monitor" && (p == nil || p.Request.Monitor == nil || row["status"] != approvalStatusPending || p.Request.Monitor.Checks != 3 || !p.Request.Monitor.Recover || expectationFromRow(row).WithinHours != 2) {
					t.Fatal("missing requested monitor")
				}
				if mode == "submit" && p != nil && p.Request.Monitor != nil {
					t.Fatal("unrequested monitoring")
				}
				if p == nil || p.Request.Select != p.Report.Best || len(p.Request.Constraints) != 1 || len(p.Report.Options) != 2 || !strings.Contains(mustMarshalString(p.Report), "1750000") || !strings.Contains(stringMapValue(row, "variables_json"), "290000") {
					t.Fatal("incorrect held comparison", p)
				}
			case "history":
				if !strings.Contains(monitor.history, "R514") || !strings.Contains(answer, "r514") || !strings.Contains(answer, "290000") || !strings.Contains(answer, "partial") || resp.Status != gjagent.StatusAnswered {
					t.Fatal("no verified history")
				}
			default:
				if len(approvals) != 0 || resp.Approval != nil || resp.Status != gjagent.StatusAnswered || !monitor.comparison.Complete || monitor.comparison.Best == "" {
					t.Fatal("missing complete rollback comparison")
				}
				if mode == "compare" && (!strings.Contains(answer, "290000") || !strings.Contains(answer, "1750000") || !strings.Contains(answer, "partial") || !strings.Contains(mustMarshalString(monitor.comparison), "1560000")) {
					t.Fatal("wrong comparison")
				}
				if mode == "optimize" && (monitor.comparison.Trials != 3 || !strings.Contains(monitor.comparison.Best, "+") || !(strings.Contains(answer, "both") || strings.Contains(answer, "1") && strings.Contains(answer, "2"))) {
					t.Fatal("did not optimize the pair")
				}
			}
		})
	}
}

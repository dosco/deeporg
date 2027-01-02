package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

const userGoal = `query @goal { users(id: $id, want: {name: "Grace"}) }`

func goalApprovalService(t *testing.T) (*graphjinService, *serviceAgentRuntime) {
	t.Helper()
	return goalApprovalServiceAt(t, createSQLiteDBFile(t, "goals.sqlite3", true), filepath.Join(t.TempDir(), "config"))
}

func goalApprovalServiceAt(t *testing.T, path, dir string, configure ...func(*Config)) (*graphjinService, *serviceAgentRuntime) {
	t.Helper()
	conf := &Config{Core: core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Path: path,
		Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}, Capabilities: map[string]bool{sourcecap.KeyDataWrite: true}}},
		Artifacts: core.ArtifactsConfig{Enabled: true, Source: "main"}},
		Serv: Serv{DataDir: dir, MCP: MCPConfig{AllowRawQueries: true, AllowMutations: true, IncludeToolsWithAgent: true}}}
	allowAgenticGraphJinConfigWrite(conf)
	conf.Agent.WriteApproval = gjagent.WriteApprovalRequired
	for _, edit := range configure {
		edit(conf)
	}
	machine := core.StateMachine{Source: "main", Table: "users", Column: "name", Initial: "Ada", Transitions: []core.StateTransition{
		{Name: "firstRename", From: "Ada", To: "Mary"}, {Name: "lastRename", From: "Mary", To: "Grace"},
		{Name: "expressRename", From: "Ada", To: "Grace"},
	}}
	svc, err := newGraphJinService(conf, nil, OptionSetGoalPlanning(nil, []core.StateMachine{machine}, map[string]int{"firstRename": 2, "expressRename": 4}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestService(svc) })
	rt, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf()))
	if err != nil {
		t.Fatal(err)
	}
	return svc, rt.(*serviceAgentRuntime)
}

func TestLiveReviewLeadGoal(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("scripts/agent-review-eval.sh")
	}
	s, _ := goalApprovalServiceAt(t, createSQLiteDBFile(t, "goal-eval.sqlite3", true), t.TempDir(), liveReviewConfig)
	ctx := approvalUserCtx("user_1")
	runner, err := s.agentRunnerBeforeBudget(agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	run := func(instruction string) gjagent.Response {
		t.Helper()
		trace := true
		resp, err := runner.Run(ctx, gjagent.Request{Instruction: instruction, Capabilities: s.agentCapabilityProfile(ctx), ReturnTrace: &trace})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %s", resp.Status, resp.Answer)
		t.Log(jsonText(resp.Actions))
		return resp
	}
	name := func() string {
		t.Helper()
		var name string
		if err := s.dbs()["main"].QueryRowContext(ctx, "SELECT name FROM users WHERE id=1").Scan(&name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	preview := run("User 1 needs to end up named Grace. What sequence of allowed changes would get there? Show me the plan only.")
	if preview.Status != gjagent.StatusAnswered || preview.Approval != nil || name() != "Ada" ||
		!strings.Contains(preview.Answer, "Mary") || !strings.Contains(preview.Answer, "Grace") {
		t.Fatalf("expected the read-only route through Mary to Grace, got %s", preview.Answer)
	}
	held := run("Please prepare the allowed changes to get user 1 from their current name to Grace. Hold the entire plan for my approval.")
	if held.Status != gjagent.StatusNeedsApproval || held.Approval == nil || name() != "Ada" {
		t.Fatalf("expected an approval with the source unchanged, got %s", held.Answer)
	}
	ap := held.Approval
	steps, ok := ap.Preview["steps"].([]map[string]any)
	if !ok || len(steps) != 2 || steps[0]["action"] != "firstRename" || steps[1]["action"] != "lastRename" {
		t.Fatalf("unexpected held route %+v", ap.Preview)
	}
	if _, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash); err != nil {
		t.Fatal(err)
	}
	if name() != "Grace" {
		t.Fatalf("approved route left user named %s", name())
	}
	for _, tc := range []struct {
		want   string
		status string
		answer []string
	}{
		{"Grace", "found", []string{"already", "no changes are needed", "no steps needed"}},
		{"Pat", "impossible", []string{"no eligible", "no permitted", "no allowed", "no route", "no sequence", "no valid", "impossible", "unreachable", "cannot", "can't", "not possible", "could not find"}},
	} {
		resp := run("Plan the permitted steps to get user 1 named " + tc.want + ". Show only the plan, including if the requested state already holds or no route exists.")
		if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || name() != "Grace" {
			t.Fatalf("unexpected plan response for %s: %s", tc.want, resp.Answer)
		}
		var actions []struct {
			Tool    string
			Status  string
			Summary map[string]any
		}
		if err := json.Unmarshal([]byte(jsonText(resp.Actions)), &actions); err != nil {
			t.Fatal(err)
		}
		planned := false
		for _, action := range actions {
			planned = planned || action.Tool == "execute_graphql" && action.Status == "ok" &&
				stringMapValue(action.Summary, "goal_status") == tc.status && int64MapValue(action.Summary, "goal_steps") == 0
		}
		answer := strings.ToLower(resp.Answer)
		if !planned || !slices.ContainsFunc(tc.answer, func(text string) bool { return strings.Contains(answer, text) }) {
			t.Fatalf("missing planner result for %s: %s", tc.want, resp.Answer)
		}
	}
}

func TestGoalApproval(t *testing.T) {
	for _, mode := range []string{"approve", "reject", "stale", "permission", "wrong caller", "no route"} {
		t.Run(mode, func(t *testing.T) {
			svc, rt := goalApprovalService(t)
			db := svc.dbs()["main"]
			db.SetMaxOpenConns(1)
			ctx, cancel := context.WithTimeout(approvalUserCtx("user_1"), 8*time.Second)
			defer cancel()
			get := func() string {
				var name string
				if err := db.QueryRowContext(ctx, "SELECT name FROM users WHERE id=1").Scan(&name); err != nil {
					t.Fatal(err)
				}
				return name
			}
			query := userGoal
			if mode == "no route" {
				query = strings.Replace(query, "Grace", "Impossible", 1)
			}
			args := map[string]any{"query": query, "variables": map[string]any{"id": 1}, "propose_goal": true}
			proposalCtx := withAgentCaller(ctx)
			if mode == "approve" {
				proposalCtx = context.WithValue(proposalCtx, verifiedProposalKey{}, true)
			}
			out, approval, err := rt.ProposeWrite(proposalCtx, args)
			if mode == "no route" {
				if err != nil || approval != nil || get() != "Ada" {
					t.Fatalf("unexpected approval %+v: %v", approval, err)
				}
				return
			}
			if err != nil || approval == nil || !strings.HasPrefix(approval.ID, goalApprovalPrefix) || get() != "Ada" {
				t.Fatalf("proposal %+v out %+v: %v", approval, out, err)
			}
			pending, err := svc.approvalRow(ctx, approval.ID)
			if err != nil {
				t.Fatal(err)
			}
			preview := mapFromAny(approvalAPIRow(pending, time.Now())["preview"])
			steps, _ := preview["steps"].([]any)
			if preview["kind"] != "goal" || preview["cost"] != "3" || len(steps) != 2 ||
				mapFromAny(steps[0])["id"] != "1" || mapFromAny(mapFromAny(steps[1])["after"])["name"] != `"Grace"` {
				t.Fatalf("incomplete review %+v", preview)
			}
			decide := func(c context.Context, d string) (map[string]any, error) {
				return svc.decideApproval(c, approval.ID, d, approval.Hash)
			}
			if _, err := decide(withAgentCaller(ctx), "approve"); err == nil {
				t.Fatal("agent approved its own write")
			}
			switch mode {
			case "reject":
				if _, err := decide(ctx, "reject"); err != nil || get() != "Ada" {
					t.Fatalf("reject %v", err)
				}
				return
			case "permission":
				svc.conf().Agent.ReadOnly = true
			case "wrong caller":
				ctx = approvalUserCtx("user_2")
			case "stale":
				if _, err := db.ExecContext(ctx, "UPDATE users SET name='Mary' WHERE id=1"); err != nil {
					t.Fatal(err)
				}
			}
			row, err := decide(ctx, "approve")
			if mode == "permission" || mode == "wrong caller" {
				if err == nil || get() != "Ada" {
					t.Fatalf("bypassed gate: %+v %v", row, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result core.GoalExecution
			raw, err := json.Marshal(row["result"])
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatalf("result %v: %+v", err, row)
			}
			if mode == "stale" {
				if row["status"] != approvalStatusFailed || get() != "Mary" || result.Replan == nil || len(result.Replan.Steps) != 1 || len(result.Completed) != 0 {
					t.Fatalf("stale %+v", row)
				}
				return
			}
			if row["status"] != approvalStatusExecuted || !result.Verified || len(result.Completed) != 2 || get() != "Grace" {
				t.Fatalf("approved %+v", row)
			}
			if _, err := decide(ctx, "approve"); err == nil {
				t.Fatal("decision repeated")
			}
		})
	}
}

func TestGoalPreviewPreservesExactValues(t *testing.T) {
	const big = "9007199254740993"
	preview := goalPreview(core.GoalPlan{Steps: []core.GoalStep{{
		ID:     json.RawMessage(big),
		Before: map[string]json.RawMessage{"ref": json.RawMessage(big)},
		After:  map[string]json.RawMessage{"ref": json.RawMessage(`"` + big + `"`)},
	}}})
	data, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	step := mapFromAny(mapFromAny(parseJSONValue(string(data)))["steps"].([]any)[0])
	if step["id"] != big || mapFromAny(step["before"])["ref"] != big || mapFromAny(step["after"])["ref"] != `"`+big+`"` {
		t.Fatalf("lost precision or scalar type %+v", step)
	}
}

func TestGoalCompetingApprovalDecisions(t *testing.T) {
	svc, rt := goalApprovalService(t)
	ctx := approvalUserCtx("user_1")
	args := map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true}
	_, approval, err := rt.ProposeWrite(withAgentCaller(ctx), args)
	if err != nil || approval == nil {
		t.Fatalf("hold %+v %v", approval, err)
	}
	if _, err := svc.decideApproval(ctx, approval.ID, "approve", "wrong"); err == nil {
		t.Fatal("wrong hash accepted")
	}
	type outcome struct {
		decision string
		err      error
	}
	done := make(chan outcome, 2)
	start := make(chan struct{})
	for _, decision := range []string{"approve", "reject"} {
		go func() {
			<-start
			_, err := svc.decideApproval(ctx, approval.ID, decision, approval.Hash)
			done <- outcome{decision, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	if (a.err == nil) == (b.err == nil) {
		t.Fatalf("expected one decision: %+v %+v", a, b)
	}
	if a.err != nil {
		a = b
	}
	row, err := svc.approvalRow(ctx, approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected, stored := "Grace", approvalStatusExecuted
	if a.decision == "reject" {
		expected, stored = "Ada", approvalStatusRejected
	}
	var got string
	if err := svc.dbs()["main"].QueryRow("SELECT name FROM users WHERE id=1").Scan(&got); err != nil || got != expected || row["status"] != stored {
		t.Fatalf("decision %+v name %s row %+v err %v", a, got, row, err)
	}
}

func TestGoalApprovalFailedPrefix(t *testing.T) {
	// Install the failure before any background store readers start.
	// Keep the normal pool and service running for the entire decision.
	path := createSQLiteDBFile(t, "goals.sqlite3", true)
	fixture, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fixture.Exec(`CREATE TRIGGER fail_second BEFORE UPDATE ON users WHEN NEW.name='Grace' BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	if err := errors.Join(err, fixture.Close()); err != nil {
		t.Fatal(err)
	}
	svc, rt := goalApprovalServiceAt(t, path, filepath.Join(t.TempDir(), "config"))
	db := svc.dbs()["main"]
	ctx := approvalUserCtx("user_1")
	args := map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true}
	_, approval, err := rt.ProposeWrite(withAgentCaller(ctx), args)
	if err != nil || approval == nil {
		t.Fatalf("hold %+v %v", approval, err)
	}
	final, err := svc.decideApproval(ctx, approval.ID, "approve", approval.Hash)
	if err != nil || final["status"] != approvalStatusFailed {
		t.Fatalf("decision %+v: %v", final, err)
	}
	row, err := svc.approvalRow(ctx, approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	var result core.GoalExecution
	if err := json.Unmarshal([]byte(stringMapValue(row, "result_json")), &result); err != nil || len(result.Completed) != 1 || result.Verified {
		t.Fatalf("prefix %+v %v", result, err)
	}
	pulse := pulseResultFor(t, svc, ctx, approval.ID)
	if pulse.Execution != "partial" || pulse.Steps != 1 || pulse.Verified || pulse.Outcome != "" {
		t.Fatalf("partial change overstated %+v", pulse)
	}
	for _, text := range []string{approvalOutcomeText(row), approvalContinuationInstruction(row)} {
		if !strings.Contains(text, "1 confirmed") || strings.Contains(text, "nothing was applied") {
			t.Fatalf("misleading outcome %s", text)
		}
	}
	var name string
	if err := db.QueryRow("SELECT name FROM users WHERE id=1").Scan(&name); err != nil || name != "Mary" {
		t.Fatalf("stored %s: %v", name, err)
	}
}

func TestGoalServiceWorkerPreviewAndGuards(t *testing.T) {
	svc, rt := goalApprovalService(t)
	ctx := withAgentCaller(approvalUserCtx("user_1"))
	args := map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}}
	out, err := rt.ExecuteGraphQL(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		Data struct {
			Goal core.GoalPlan `json:"goal"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &preview); err != nil || preview.Data.Goal.Cost != 3 || len(preview.Data.Goal.Steps) != 2 {
		t.Fatalf("preview %s %v", raw, err)
	}
	if entries := configApprovalRows(t, svc, ctx); len(entries) != 0 {
		t.Fatalf("preview generated approvals %v", entries)
	}
	for _, q := range []string{`query { users(id:1){ name } }`, `mutation @action { firstRename(id:1) }`, `mutation @goal { users(id:1,update:{name:"Grace"}) {id} }`} {
		if _, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": q, "propose_goal": true}); err == nil || approval != nil {
			t.Fatalf("accepted %s", q)
		}
	}
	args["propose_goal"] = true
	svc.conf().MCP.AllowMutations = false
	if _, approval, err := rt.ProposeWrite(ctx, args); err == nil || approval != nil {
		t.Fatal("disabled mutations allowed")
	}
	if entries := configApprovalRows(t, svc, ctx); len(entries) != 0 {
		t.Fatalf("invalid proposal generated approvals %v", entries)
	}
}

// GJ_TEST_CHAT_DB selects the real installation dialect. Verify the private
// adapter separately from Core's standard mutation receipt table.
func TestGoalServiceReceipts(t *testing.T) {
	server, db := migrationDB(t)
	db.SetMaxOpenConns(1)
	s := &graphjinService{}
	ctx := t.Context()
	store, err := s.goalReceipts(ctx, db, "sales", server.kind, true)
	if err != nil {
		t.Fatal(err)
	}
	id, prior, next := hashString("run"), hashString("reserved"), hashString("committed")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := store.Insert(ctx, tx, id, prior); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	store, err = s.goalReceipts(ctx, db, "sales", server.kind, false)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(commit bool) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := store.Advance(ctx, tx, id, prior, next); err != nil {
			return err
		}
		if commit {
			return tx.Commit()
		}
		return tx.Rollback()
	}
	for _, commit := range []bool{false, true} {
		if err := advance(commit); err != nil {
			t.Fatal(err)
		}
		want := prior
		if commit {
			want = next
		}
		if proof, err := store.Read(ctx, id); err != nil || proof != want {
			t.Fatalf("proof %q after commit=%t: %v", proof, commit, err)
		}
	}
	if err := advance(true); err == nil {
		t.Fatal("accepted a superseded proof")
	}
}

func TestGoalApprovalRecovery(t *testing.T) {
	for _, mode := range []string{"restart", "reviews", "HTTP", "GraphQL", "lost settlement", "expired", "expired after commit", "changed", "competing", "missing receipt", "missing target"} {
		t.Run(mode, func(t *testing.T) {
			path := createSQLiteDBFile(t, "restart.db", true)
			dir := filepath.Join(t.TempDir(), "config")
			ctx, cancel := context.WithTimeout(approvalUserCtx("user_1"), 15*time.Second)
			defer cancel()
			var id, hash, oldClaim string
			// Close the service, including its pool and registered actions,
			// after the source commit and before approval settlement.
			if !t.Run("first process", func(t *testing.T) {
				s, rt := goalApprovalServiceAt(t, path, dir)
				db := s.dbs()["main"]
				db.SetMaxOpenConns(1)
				if _, err := db.Exec(`CREATE TABLE applied(name TEXT); CREATE TRIGGER count_goal AFTER UPDATE ON users BEGIN INSERT INTO applied VALUES(NEW.name); END`); err != nil {
					t.Fatal(err)
				}
				_, ap, err := rt.ProposeWrite(withAgentCaller(ctx), map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true})
				if err != nil || ap == nil {
					t.Fatalf("propose %+v %v", ap, err)
				}
				id, hash = ap.ID, ap.Hash
				if mode == "lost settlement" || mode == "expired after commit" {
					if _, err := db.Exec(`CREATE TRIGGER block_settlement BEFORE UPDATE ON _graphjin_approvals WHEN NEW.status='executed' BEGIN SELECT RAISE(ABORT,'lost settlement'); END`); err != nil {
						t.Fatal(err)
					}
					if _, err := s.decideApproval(ctx, id, "approve", hash); err == nil {
						t.Fatal("settlement unexpectedly succeeded")
					}
					if _, err := db.Exec("DROP TRIGGER block_settlement"); err != nil {
						t.Fatal(err)
					}
				} else {
					row, err := s.approvalRow(ctx, id)
					if err != nil {
						t.Fatal(err)
					}
					exec := s.goalContext(withAgentCaller(ctx))
					vars := json.RawMessage(stringMapValue(row, "variables_json"))
					run, err := s.gj().PrepareGoalRun(exec, userGoal, vars, goalRequestConfig(""), approvalDigest(row), id)
					if err != nil {
						t.Fatal(err)
					}
					raw, err := json.Marshal(run)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved, result: string(raw)}); err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`CREATE TRIGGER stop_goal BEFORE UPDATE ON users WHEN NEW.name='Grace' BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
						t.Fatal(err)
					}
					got, err := s.gj().ResumeGoal(exec, userGoal, vars, goalRequestConfig(""), run)
					if err == nil || len(got.Completed) != 1 {
						t.Fatalf("partial %+v %v", got, err)
					}
					if _, err := db.Exec("DROP TRIGGER stop_goal"); err != nil {
						t.Fatal(err)
					}
				}
				row, err := s.approvalRow(ctx, id)
				if err != nil || row["status"] != approvalStatusApproved {
					t.Fatalf("claim %+v: %v", row, err)
				}
				visible := mapFromAny(approvalAPIRow(row, time.Now())["result"])
				if visible["resumeAfter"] == nil || len(visible) != 1 {
					t.Fatalf("exposed ticket: %v", visible)
				}
				if _, err := s.decideApproval(ctx, id, "resume", hash); err == nil {
					t.Fatal("took over live lease")
				}
				if items, err := s.nativeReviews(ctx, "", "approval_"+id); err != nil || len(items) != 0 {
					t.Fatalf("offered a live goal for recovery: %v %v", items, err)
				}
				oldClaim = time.Now().UTC().Add(-2 * goalAttemptLease).Format(time.RFC3339Nano)
				if _, err := db.Exec("UPDATE _graphjin_approvals SET decided_at=? WHERE id=?", oldClaim, id); err != nil {
					t.Fatal(err)
				}
			}) {
				return
			}
			s, _ := goalApprovalServiceAt(t, path, dir)
			db := s.dbs()["main"]
			db.SetMaxOpenConns(1)
			for _, c := range []context.Context{withAgentCaller(ctx), approvalUserCtx("user_2")} {
				if _, err := s.decideApproval(c, id, "resume", hash); err == nil {
					t.Fatal("wrong actor resumed goal")
				}
			}
			if _, err := s.decideApproval(ctx, id, "resume", "wrong"); err == nil {
				t.Fatal("wrong hash accepted")
			}
			s.conf().Agent.ReadOnly = true
			if _, err := s.decideApproval(ctx, id, "resume", hash); err == nil {
				t.Fatal("revoked permission ignored")
			}
			s.conf().Agent.ReadOnly = false
			if mode == "expired" || mode == "expired after commit" {
				if _, err := db.Exec("UPDATE _graphjin_approvals SET expires_at=? WHERE id=?", storeNow(), id); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "changed" {
				if _, err := db.Exec("UPDATE users SET name='Ada' WHERE id=1"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "missing target" {
				if _, err := db.Exec("DELETE FROM users WHERE id=1"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "missing receipt" {
				if _, err := db.Exec("DELETE FROM _graphjin_chat_receipts"); err != nil {
					t.Fatal(err)
				}
			}
			count := 1
			if mode == "competing" {
				count = 2
			}
			results := make(chan error, count)
			for i := 0; i < count; i++ {
				switch mode {
				case "HTTP":
					hs := &HttpService{}
					hs.Store(s)
					h := hs.AgentApprovals(nil, nil)
					url := routeAgentApprovals + "/" + id
					read := shareRequest(h, ctx, url, "")
					if read.Code != 200 || !strings.Contains(read.Body.String(), "resumeAfter") || strings.Contains(read.Body.String(), "fingerprint") {
						t.Fatalf("unexpected approval %d %s", read.Code, read.Body)
					}
					res := shareRequest(h, ctx, url, jsonText(map[string]string{"decision": "resume", "hash": hash}))
					if res.Code != 200 || !strings.Contains(res.Body.String(), approvalStatusExecuted) {
						t.Fatalf("HTTP resume %d %s", res.Code, res.Body)
					}
					results <- nil
				case "GraphQL":
					const resume = `mutation Resume($id: String!, $hash: String!) { gj_approval(where: {id: {eq: $id}}, update: {decision: "resume", expected_hash: $hash}) { id status } }`
					vars, _ := json.Marshal(map[string]string{"id": id, "hash": hash})
					res, err := s.gj().GraphQL(ctx, resume, vars, nil)
					if err != nil || !strings.Contains(string(res.Data), approvalStatusExecuted) {
						t.Fatalf("GraphQL resume %v %v", res, err)
					}
					results <- nil
				case "reviews":
					items, err := s.nativeReviews(ctx, "", "approval_"+id)
					if err != nil || len(items) != 1 || strings.Join(items[0]["actions"].([]string), ",") != "resume" {
						t.Fatalf("missing review: %v %v", items, err)
					}
					cmd := reviewCommand{ID: "approval_" + id, Action: "resume", Version: hash}
					out, err := s.reviewDecision(ctx, "", cmd)
					if err != nil || mapFromAny(out["detail"])["result"] == nil {
						t.Fatalf("review failed: %v %v", out, err)
					}
					results <- err
				default:
					go func() { _, err := s.decideApproval(ctx, id, "resume", hash); results <- err }()
				}
			}
			var success int
			var last error
			for i := 0; i < count; i++ {
				if err := <-results; err == nil {
					success++
				} else {
					last = err
				}
			}
			row, err := s.approvalRow(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			var changes string
			if err := db.QueryRow("SELECT group_concat(name,',') FROM (SELECT name FROM applied ORDER BY rowid)").Scan(&changes); err != nil {
				t.Fatal(err)
			}
			if mode == "missing receipt" || mode == "missing target" {
				if success != 0 || !errors.Is(last, core.ErrGoalRecovery) || changes != "Mary" || row["status"] != approvalStatusApproved {
					t.Fatalf("missing proof: %d %s %v %v", success, changes, row["status"], last)
				}
				if _, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusApproved, status: approvalStatusExecuted, prior: oldClaim}); !errors.Is(err, errApprovalDecided) {
					t.Fatalf("superseded attempt settled: %v", err)
				}
				if row, err := s.approvalRow(ctx, id); err != nil || row["status"] != approvalStatusApproved || stringMapValue(row, "result_json") == "" {
					t.Fatalf("lost recovery state: %v %v", row["status"], err)
				}
				return
			}
			if success != 1 {
				t.Fatalf("resume count %d: %v", success, last)
			}
			var result core.GoalExecution
			if err := json.Unmarshal([]byte(stringMapValue(row, "result_json")), &result); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "expired", "changed":
				want := "Mary"
				if mode == "changed" {
					want = "Mary,Ada"
					if result.Replan != nil {
						t.Fatal("exposed an ordinary replan that could repeat committed actions")
					}
					hs := &HttpService{}
					hs.Store(s)
					res := shareRequest(hs.AgentApprovals(nil, nil), ctx, routeAgentApprovals+"/"+id,
						jsonText(map[string]string{"decision": "repair", "hash": hash}))
					if res.Code != 200 || !strings.Contains(res.Body.String(), "expressRename") ||
						strings.Contains(res.Body.String(), `"fingerprint"`) {
						t.Fatalf("HTTP repair %d %s", res.Code, res.Body)
					}
				}
				if row["status"] != approvalStatusFailed || changes != want || len(result.Completed) != 1 || result.Verified {
					t.Fatalf("unsafe continuation %s %+v", changes, result)
				}
			default:
				if row["status"] != approvalStatusExecuted || changes != "Mary,Grace" || len(result.Completed) != 2 || !result.Verified {
					t.Fatalf("recovery %s %+v", changes, result)
				}
			}
			if _, err := s.decideApproval(ctx, id, "resume", hash); err == nil {
				t.Fatal("resumed a settled goal")
			}
		})
	}
}

func TestGoalApprovalRepairAfterCommittedStep(t *testing.T) {
	items := func(v any) []any {
		list, _ := v.([]any)
		return list
	}
	svc, rt := goalApprovalService(t)
	db := svc.dbs()["main"]
	db.SetMaxOpenConns(1)
	ctx := approvalUserCtx("user_1")
	sql := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	name := func(want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, "SELECT name FROM users WHERE id=1").Scan(&got); err != nil || got != want {
			t.Fatalf("name = %q, want %q: %v", got, want, err)
		}
	}
	sql(`CREATE TABLE name_changes (name TEXT)`)
	sql(`CREATE TRIGGER record_name AFTER UPDATE ON users BEGIN INSERT INTO name_changes VALUES (NEW.name); END`)
	sql(`CREATE TRIGGER fail_second BEFORE UPDATE ON users WHEN NEW.name='Grace' BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	_, approval, err := rt.ProposeWrite(withAgentCaller(ctx), map[string]any{
		"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true,
	})
	if err != nil || approval == nil {
		t.Fatalf("hold %+v: %v", approval, err)
	}
	failed, err := svc.decideApproval(ctx, approval.ID, "approve", approval.Hash)
	if err != nil || failed["status"] != approvalStatusFailed {
		t.Fatalf("initial approval %+v: %v", failed, err)
	}
	result := mapFromAny(failed["result"])
	if result["canRepair"] != true || len(items(result["completed"])) != 1 || result["run"] != nil {
		t.Fatalf("public failure %+v", result)
	}
	name("Mary")

	// A separate writer reverses the state after the first step committed.
	// The cheapest unreviewed route would repeat it. Repair must exclude it.
	sql(`DROP TRIGGER fail_second`)
	sql(`UPDATE users SET name='Ada' WHERE id=1`)
	if _, err := svc.decideApproval(approvalUserCtx("user_2"), approval.ID, "repair", approval.Hash); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("another owner could request repair: %v", err)
	}
	if _, err := svc.decideApproval(withAgentCaller(ctx), approval.ID, "repair", approval.Hash); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("an agent could request repair: %v", err)
	}
	review, err := svc.nativeReviewDecision(ctx, "", reviewCommand{
		ID: "approval_" + approval.ID, Action: "repair", Version: approval.Hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	offer := mapFromAny(review["detail"])
	repair := mapFromAny(offer["repair"])
	replacement := mapFromAny(repair["replacement"])
	newID, hash := stringMapValue(replacement, "id"), stringMapValue(replacement, "hash")
	preview := mapFromAny(replacement["preview"])
	steps := items(preview["steps"])
	if repair["status"] != "review" || newID == approval.ID || newID == "" || hash == approval.Hash ||
		len(steps) != 1 || mapFromAny(steps[0])["action"] != "expressRename" || replacement["status"] != approvalStatusPending {
		t.Fatalf("unexpected offer: %+v", offer)
	}
	diff := mapFromAny(preview["repair"])
	brief := svc.personalPulse(ctx, "", "user_1", "", "", false, time.Now())
	if brief.Lead == nil || brief.Lead.ID != "approval_"+newID || !brief.Lead.Urgent || brief.MoreUrgent == nil || *brief.MoreUrgent != 0 || *brief.More != 0 {
		t.Fatalf("expected one actionable recovery %+v %+v", brief, brief.Lead)
	}
	if got := pulseResultFor(t, svc, ctx, approval.ID); got.ReviewID != "approval_"+newID || got.State != "partial" {
		t.Fatalf("missing recovery review %+v", got)
	}
	if len(items(diff["completed"])) != 1 || len(items(diff["removed"])) != 1 {
		t.Fatalf("missing route changes: %+v", diff)
	}
	second, err := svc.decideApproval(ctx, approval.ID, "repair", approval.Hash)
	if err != nil || mapFromAny(mapFromAny(second["repair"])["replacement"])["id"] != newID {
		t.Fatalf("repair created a duplicate: %+v %v", second, err)
	}
	name("Ada")
	if _, err := svc.decideApproval(ctx, newID, "approve", approval.Hash); !errors.Is(err, errApprovalStale) {
		t.Fatalf("original hash authorized the replacement: %v", err)
	}

	sql(`UPDATE users SET name='Bob' WHERE id=1`)
	stale, err := svc.decideApproval(ctx, newID, "approve", hash)
	if err != nil || stale["status"] != approvalStatusFailed {
		t.Fatalf("accepted a stale replacement: %+v %v", stale, err)
	}
	name("Bob")
	sql(`UPDATE users SET name='Ada' WHERE id=1`)
	refreshed, err := svc.decideApproval(ctx, approval.ID, "repair", approval.Hash)
	replacement = mapFromAny(mapFromAny(refreshed["repair"])["replacement"])
	if err != nil || replacement["id"] == newID || replacement["status"] != approvalStatusPending {
		t.Fatalf("failed to refresh a stale replacement: %+v %v", refreshed, err)
	}
	newID, hash = stringMapValue(replacement, "id"), stringMapValue(replacement, "hash")

	db.SetMaxOpenConns(4)
	start := make(chan struct{})
	decisions := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			final, err := svc.decideApproval(ctx, newID, "approve", hash)
			if err == nil && (final["status"] != approvalStatusExecuted || mapFromAny(final["result"])["verified"] != true) {
				err = fmt.Errorf("unexpected repair result: %+v", final)
			}
			decisions <- err
		}()
	}
	close(start)
	first, secondErr := <-decisions, <-decisions
	if (first == nil) == (secondErr == nil) {
		t.Fatalf("expected exactly one successful decision: %v, %v", first, secondErr)
	}
	name("Grace")
	for _, want := range []string{"Mary", "Grace"} {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM name_changes WHERE name=?", want).Scan(&count); err != nil || count != 1 {
			t.Fatalf("step %s wrote %d times: %v", want, count, err)
		}
	}
	if _, err := svc.decideApproval(ctx, approval.ID, "repair", approval.Hash); !errors.Is(err, errApprovalDecided) {
		t.Fatalf("the original approval remained repairable: %v", err)
	}
	original, err := svc.approvalRow(ctx, approval.ID)
	if got := pulseResultFor(t, svc, ctx, approval.ID); got.ReviewID != "" || got.State != "partial" || got.Recovery == nil || got.Recovery.State != "executed" {
		t.Fatalf("missing separate replacement result %+v", got)
	}
	var stored goalApprovalResult
	if err != nil || json.Unmarshal([]byte(stringMapValue(original, "result_json")), &stored) != nil ||
		!stored.Retired || stored.Run == nil || stored.RepairID != newID {
		t.Fatalf("the predecessor lost its history: %+v %v", stored, err)
	}
	approvedReplacement, err := svc.approvalRow(ctx, newID)
	for _, request := range []map[string]any{original, approvedReplacement} {
		if request["wait_end"] != approvalStatusApproved || int64MapValue(request, "wait_from_us") <= 0 || int64MapValue(request, "wait_until_us") < int64MapValue(request, "wait_from_us") {
			t.Fatal("each reviewed plan needs its own closed wait")
		}
	}
	stored = goalApprovalResult{}
	if err != nil || json.Unmarshal([]byte(stringMapValue(approvedReplacement, "result_json")), &stored) != nil ||
		stored.Run == nil || !slices.Equal(stored.Run.Excluded, []string{"users.firstRename"}) {
		t.Fatalf("the replacement lost its run history: %+v %v", stored, err)
	}
}

func TestGoalApprovalConcurrentPreparation(t *testing.T) {
	s, rt := goalApprovalService(t)
	ctx := approvalUserCtx("user_1")
	args := map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true}
	_, ap, err := rt.ProposeWrite(withAgentCaller(ctx), args)
	if err != nil || ap == nil {
		t.Fatal(ap, err)
	}
	// Model a request paused after it began preparation but before claiming
	// the approval. A staged view must coordinate with the serving instance.
	key := goalPreparationKey{workAccountID(ctx), "user_1", ap.ID, ap.Hash}
	release, err := s.beginGoalPreparation(ctx, key.owner, key.id, key.hash)
	if err != nil {
		t.Fatal(err)
	}
	// A duplicate request must not even read the approval. Hold the sole
	// connection, as a goal transaction on the shared source could do.
	db, _, _, ok := s.artifactDB()
	if !ok {
		t.Fatal("missing shared store")
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	duplicate, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := s.stagedView().decideApproval(duplicate, ap.ID, "approve", ap.Hash); !errors.Is(err, errGoalPreparing) {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(duplicate, ap.ID, "approve", ap.Hash); !errors.Is(err, errGoalPreparing) {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for _, denied := range []context.Context{approvalUserCtx("user_2"), withAgentCaller(ctx)} {
		if _, err := s.decideApproval(denied, ap.ID, "approve", ap.Hash); !errors.Is(err, errApprovalNotFound) {
			t.Fatalf("unrelated caller saw another preparation: %v", err)
		}
	}
	if _, err := s.decideApproval(ctx, ap.ID, "approve", "wrong"); !errors.Is(err, errApprovalStale) {
		t.Fatalf("incorrect version saw another preparation: %v", err)
	}
	current, err := s.approvalRow(ctx, ap.ID)
	if err != nil || current["status"] != approvalStatusPending {
		t.Fatal(current, err)
	}
	release()
	// A failed preparation must free its slot without consuming the decision.
	s.conf().Agent.ReadOnly = true
	if _, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash); err == nil {
		t.Fatal("approval ran after losing write access")
	}
	s.conf().Agent.ReadOnly = false
	if _, busy := s.goalPreparations.Load(key); busy {
		t.Fatal("preparation leaked after failed validation")
	}
	result, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash)
	if err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	if _, busy := s.goalPreparations.Load(key); busy {
		t.Fatal("preparation leaked after settlement")
	}
}

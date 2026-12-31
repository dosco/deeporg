package serv

import (
	"context"
	"encoding/json"
	"path/filepath"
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
	path := createSQLiteDBFile(t, "goals.sqlite3", true)
	conf := &Config{Core: core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Path: path,
		Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}, Capabilities: map[string]bool{sourcecap.KeyDataWrite: true}}},
		Artifacts: core.ArtifactsConfig{Enabled: true, Source: "main"}},
		Serv: Serv{DataDir: filepath.Join(t.TempDir(), "config"), MCP: MCPConfig{AllowRawQueries: true, AllowMutations: true, IncludeToolsWithAgent: true}}}
	allowAgenticGraphJinConfigWrite(conf)
	conf.Agent.WriteApproval = gjagent.WriteApprovalRequired
	machine := core.StateMachine{Source: "main", Table: "users", Column: "name", Initial: "Ada", Transitions: []core.StateTransition{
		{Name: "firstRename", From: "Ada", To: "Mary"}, {Name: "lastRename", From: "Mary", To: "Grace"},
	}}
	svc, err := newGraphJinService(conf, nil, OptionSetGoalPlanning(nil, []core.StateMachine{machine}, map[string]int{"firstRename": 2}))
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
			out, approval, err := rt.ProposeWrite(withAgentCaller(ctx), args)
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
	svc, rt := goalApprovalService(t)
	db := svc.dbs()["main"]
	if _, err := db.Exec(`CREATE TRIGGER fail_second BEFORE UPDATE ON users WHEN NEW.name='Grace' BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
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

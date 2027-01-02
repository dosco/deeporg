package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestGoalConfiguredSources(t *testing.T) {
	dir := t.TempDir()
	crm := filepath.Join(dir, "crm.db")
	erp := filepath.Join(dir, "erp.db")
	create := func(path, ddl string) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	create(crm, "CREATE TABLE accounts (id INTEGER PRIMARY KEY, status TEXT); INSERT INTO accounts VALUES (1,'active')")
	create(erp, "CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT); INSERT INTO orders VALUES (1,'queued')")
	conf, err := NewConfig(fmt.Sprintf(`
sources:
  - name: crm
    kind: database
    default: true
    type: sqlite
    path: %q
    access: {read: public, write: authenticated}
    capabilities: {data.read: true, data.write: true}
  - name: erp
    kind: database
    type: sqlite
    path: %q
    access: {read: public, write: authenticated}
    capabilities: {data.read: true, data.write: true}
agent:
  write_approval: required
system:
  capabilities: {raw_graphql.query: true, raw_graphql.mutate: true}
goal_planning:
  actions:
    - name: flagAccount
      source: crm
      table: accounts
      require: {status: active}
      set: {status: review}
      cost: 2
  state_machines:
    - source: erp
      table: orders
      column: status
      initial: queued
      transitions:
        - {name: pauseOrder, from: queued, to: paused}
`, crm, erp), "yaml")
	if err != nil {
		t.Fatal(err)
	}
	conf.DataDir = dir
	s, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestService(s) })
	runtime, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.(*serviceAgentRuntime)
	ctx := approvalUserCtx("user_1")
	agentCtx := withAgentCaller(ctx)
	snap, err := rt.agentCatalogSnapshot(agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := snap.QueryResult(core.CatalogQuery{Table: "accounts", Kind: "table"})
	if err != nil || len(accounts.Cards) != 1 {
		t.Fatalf("catalog accounts %+v %v", accounts, err)
	}
	out, err := rt.queryCatalogSnapshot(agentCtx, snap, map[string]any{"id": accounts.Cards[0].ID})
	result, ok := out.(agentCatalogResult)
	if err != nil || !ok || len(result.Actions) != 1 || result.Actions[0].Name != "flagAccount" {
		t.Fatalf("catalog actions %+v %v", out, err)
	}
	investigator, err := newServiceAgentRuntime(s, readOnlyAgentConfig(agentConfigFromService(s.conf())))
	if err != nil {
		t.Fatal(err)
	}
	out, err = investigator.QueryCatalog(agentCtx, map[string]any{"id": accounts.Cards[0].ID})
	result, ok = out.(agentCatalogResult)
	if err != nil || !ok || len(result.Actions) != 1 || result.Actions[0].Name != "flagAccount" {
		t.Fatalf("read-only catalog actions %+v %v", out, err)
	}
	out, err = investigator.QueryCatalog(agentCtx, map[string]any{"id": accounts.Cards[0].ID, "goal_row_id": 1})
	result, ok = out.(agentCatalogResult)
	if err != nil || !ok || result.GoalOptions == nil || result.GoalOptions.Limited || len(result.GoalOptions.Options) != 1 ||
		result.GoalOptions.Options[0].Want["status"] != "review" || len(result.GoalOptions.Options[0].Steps) != 1 {
		t.Fatalf("reachable outcomes %+v %v", out, err)
	}
	goal := gql.Goal(
		gql.From("orders").As("order").Database("erp").ByID(1).Want(gql.Values{"status": "paused"}).After("account"),
		gql.From("accounts").As("account").Database("crm").ByID(1).Want(gql.Values{"status": "review"}),
	).BudgetWithDatabaseCalls(2, 5000, 80)
	doc, vars, err := goal.Build()
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"query": doc.String(), "variables": vars, "propose_goal": true}
	// A routine cannot hold changes based solely on the worker's new plan.
	routine := withRunOrigin(agentCtx, runOrigin{Origin: approvalOriginRoutine, WatchID: "sla"})
	if _, ap, err := rt.ProposeWrite(routine, args); !errors.Is(err, gjagent.ErrProposalEvidence) || ap != nil {
		t.Fatalf("missing evidence: %+v %v", ap, err)
	}
	proof := new(proposalProof)
	for _, q := range []gql.Query{
		gql.From("accounts").Database("crm").ByID(1).Select("id", "status"),
		gql.From("orders").Database("erp").ByID(1).Select("id", "status"),
	} {
		read, values, err := q.Build()
		if err != nil {
			t.Fatal(err)
		}
		readArgs := map[string]any{"query": read.String(), "variables": values}
		observed, err := rt.ExecuteGraphQL(agentCtx, readArgs)
		if err != nil {
			t.Fatal(err)
		}
		proof.record(agentCtx, s, readArgs, observed)
	}
	routine = context.WithValue(routine, proofKey{}, proof)
	if _, ap, err := rt.ProposeWrite(routine, args); err == nil || ap != nil || !strings.Contains(err.Error(), "must say what it should achieve") {
		t.Fatalf("missing outcome: %+v %v", ap, err)
	}
	args["expect"] = map[string]any{
		"query": `query { orders(where:{status:{eq:"paused"}}) @database(name:"erp") { count_id } }`,
		"path":  "orders.0.count_id", "op": "eq", "value": 1, "within_hours": 1,
	}
	const saved = "paused_order"
	if _, err := s.saveUserArtifact(ctx, artifactKindSavedQuery, saved,
		`query paused_order { orders(id:1) @database(name:"erp") { status } }`, map[string]any{"operation": "query"}); err != nil {
		t.Fatal(err)
	}
	tasks := newTaskControlPlane(s)
	task := insertTaskForTest(t, tasks, ctx, "Flag the account for review and pause its pending order")
	taskID := stringMapValue(task, "id")
	taskChange := core.ManagedMutationRoot{Table: tasksRootTable, Operation: "update",
		Where: map[string]any{"id": taskID}, Input: map[string]any{"verify_json": map[string]any{
			"saved_query_name": saved, "expect": map[string]any{"path": "orders.status", "op": "eq", "value": "paused"},
		}}}
	if _, err := tasks.mutateRow(ctx, taskChange); err != nil {
		t.Fatal(err)
	}
	routine = context.WithValue(routine, goalTaskKey{}, taskID)
	_, ap, err := rt.ProposeWrite(routine, args)
	if err != nil || ap == nil {
		t.Fatalf("propose %+v %v", ap, err)
	}
	steps, ok := ap.Preview["steps"].([]map[string]any)
	if !ok || len(steps) != 2 || steps[0]["action"] != "flagAccount" || steps[1]["action"] != "pauseOrder" || ap.Preview["cost"] != "3" {
		t.Fatalf("incorrect route %+v", ap.Preview)
	}
	row, err := s.approvalRow(ctx, ap.ID)
	if err != nil {
		t.Fatal(err)
	}
	exec := s.goalContext(agentCtx)
	run, err := s.gj().PrepareGoalRun(exec, doc.String(), vars, nil, approvalDigest(row), ap.ID)
	if err != nil {
		t.Fatal(err)
	}
	runData, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved,
		claimed: time.Now().Add(-2 * goalAttemptLease).UTC().Format(time.RFC3339Nano), result: string(runData)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.dbs()["erp"].Exec(`CREATE TRIGGER pause_failure BEFORE UPDATE ON orders BEGIN SELECT RAISE(ABORT, 'unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	first, err := s.gj().ResumeGoal(exec, doc.String(), vars, nil, run)
	if err == nil || len(first.Completed) != 1 || first.Completed[0].Source != "crm" {
		t.Fatalf("interrupted result %+v %v", first, err)
	}
	if _, err := s.dbs()["erp"].Exec(`DROP TRIGGER pause_failure`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(approvalUserCtx("another_owner"), ap.ID, "resume", ap.Hash); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("other owner could resume: %v", err)
	}
	resultRow, err := s.decideApproval(ctx, ap.ID, "resume", ap.Hash)
	if err != nil || resultRow["status"] != approvalStatusExecuted {
		t.Fatalf("resume %+v %v", resultRow, err)
	}
	row, err = s.approvalRow(ctx, ap.ID)
	if err != nil || row["outcome_status"] != outcomePending {
		t.Fatalf("outcome not scheduled %+v %v", row, err)
	}
	task, err = s.internalTaskStoreRow(ctx, taskID)
	if err != nil || task["status"] != "open" {
		t.Fatalf("task must use its saved verification %+v %v", task, err)
	}
	pulse := pulseResultFor(t, s, ctx, ap.ID)
	if !pulse.Verified || pulse.Steps != 2 || pulse.Task == nil || pulse.Task.State != "open" || pulse.Task.ID != taskID {
		t.Fatalf("goal and task checks were conflated %+v", pulse)
	}
	entries, err := s.internalStoreAllRows(ctx, s.storeQuery("task_entries", taskEntryStoreFields).Where(gql.Eq("task_id", taskID)))
	if err != nil || !strings.Contains(fmt.Sprint(entries), ap.ID) || !strings.Contains(fmt.Sprint(entries), "Verification passed") {
		t.Fatalf("goal missing from task trail %+v %v", entries, err)
	}
	taskChange.Input = map[string]any{"status": "closed", "outcome": "Account flagged and order paused."}
	closed, err := tasks.mutateRow(ctx, taskChange)
	if err != nil || closed["status"] != "closed" {
		t.Fatalf("close with saved verification %+v %v", closed, err)
	}
	if r := pulseResultFor(t, s, ctx, ap.ID); r.Task == nil || r.Task.State != "verified" || r.Outcome != "pending" {
		t.Fatalf("expected verified task with separate follow-up %+v", r)
	}
}

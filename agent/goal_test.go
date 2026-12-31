package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

const ticketGoal = `query @goal { support_tickets(id:7, want:{status:"closed"}) }`

func TestGoalFinalizationRequiresPlannerEvidence(t *testing.T) {
	state := discoveryState{goal: goalEvidence{mode: "propose_goal"}}
	if !strings.Contains(state.gateFinalization(), "goal_plan_required") {
		t.Fatal("goal settled without a planner call")
	}
	args := map[string]any{"query": ticketGoal}
	result := func(plan map[string]any) map[string]any {
		return map[string]any{"data": map[string]any{"goal": plan}}
	}
	state.recordExecution("execute_graphql", args, result(map[string]any{"status": "found", "steps": []any{map[string]any{"action": "close"}}}))
	if !strings.Contains(state.gateFinalization(), "goal_approval_required") {
		t.Fatal("a nonempty preview counted as a held plan")
	}
	state.pendingApproval = &Approval{Preview: map[string]any{"kind": "goal"}}
	if err := state.gateFinalization(); err != "" {
		t.Fatalf("held plan did not satisfy proposal: %s", err)
	}
	state.pendingApproval = nil
	state.recordExecution("execute_graphql", args, result(map[string]any{"status": "impossible", "reason": "no_eligible_action"}))
	if err := state.gateFinalization(); err != "" {
		t.Fatalf("a planner result with no route requires no approval: %s", err)
	}
}

func TestGoalPreviewAnswerShowsCoreSteps(t *testing.T) {
	preview := map[string]any{"goal_preview": map[string]any{"status": "found", "cost": 3, "steps": []any{
		map[string]any{"source": "app", "table": "users", "id": 1, "action": "first", "before": map[string]any{"name": "Ada"}, "after": map[string]any{"name": "Mary"}},
		map[string]any{"source": "app", "table": "users", "id": 1, "action": "last", "before": map[string]any{"name": "Mary"}, "after": map[string]any{"name": "Grace"}},
	}}}
	answer := goalPreviewAnswer(map[string]any{"protocol": preview})
	for _, expected := range []string{"2 steps", "`first`", "`last`", "Ada", "Mary", "Grace"} {
		if !strings.Contains(answer, expected) {
			t.Errorf("missing %q in rendered plan %s", expected, answer)
		}
	}
}

type goalResolvingRuntime struct {
	proposingRuntime
}

func (*goalResolvingRuntime) ResolveGoalTargets(context.Context, core.Document) ([]core.ActionTarget, error) {
	return []core.ActionTarget{{Source: "west", Schema: "public", Table: "support_tickets"}}, nil
}

func TestGoalProposalRequiresDiscoveryOnResolvedSource(t *testing.T) {
	base := &goalResolvingRuntime{}
	rt := writeReadyRuntime(&base.proposingRuntime, true)
	rt.base = base
	east := core.ActionTarget{Source: "east", Schema: "public", Table: "support_tickets"}
	west := core.ActionTarget{Source: "west", Schema: "public", Table: "support_tickets"}
	rt.state.goalTablesDetailed = map[core.ActionTarget]bool{east: true}
	if err := rt.checkGoalProposal(t.Context(), ticketGoal); err == nil {
		t.Fatal("same table name on another source counted as discovery")
	}
	rt.state.goalTablesDetailed[west] = true
	if err := rt.checkGoalProposal(t.Context(), ticketGoal); err != nil {
		t.Fatal(err)
	}
}

func TestStructuredGoalUsesPreviewAndProposalPaths(t *testing.T) {
	base := &proposingRuntime{}
	rt := writeReadyRuntime(base, true)
	args := map[string]any{"goal": []any{map[string]any{
		"table": "support_tickets", "id": 7, "want": map[string]any{"status": "closed"},
	}}}
	if _, err := executeGoalInput(t.Context(), rt, args); err != nil || len(base.executed) != 1 || len(base.proposed) != 0 {
		t.Fatalf("structured preview didn't reach the read path: %v", err)
	}
	args["propose_goal"] = true
	if _, err := executeGoalInput(t.Context(), rt, args); err != nil || len(base.proposed) != 1 {
		t.Fatalf("structured proposal didn't reach approval: %v", err)
	}
}

func TestGoalWorkerPreviewThenProposal(t *testing.T) {
	base := &proposingRuntime{}
	rt := writeReadyRuntime(base, true)
	if _, err := rt.ExecuteGraphQL(t.Context(), map[string]any{"query": ticketGoal}); err != nil {
		t.Fatal(err)
	}
	if len(base.executed) != 1 || len(base.proposed) != 0 {
		t.Fatal("preview was not read-only")
	}
	hold := map[string]any{"query": ticketGoal, "propose_goal": true}
	if _, err := rt.ExecuteGraphQL(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	if len(base.executed) != 1 || len(base.proposed) != 1 || rt.state.pendingApproval == nil || rt.state.mutationSucceeded {
		t.Fatalf("proposal %+v", rt.state.pendingApproval)
	}
	if _, err := rt.ExecuteGraphQL(t.Context(), hold); err == nil || len(base.proposed) != 1 {
		t.Fatalf("duplicate %v", err)
	}
}
func TestGoalWorkerGates(t *testing.T) {
	for _, mode := range []string{"disabled", "read only", "no update", "undiscovered", "second table", "mutation", "no goal"} {
		t.Run(mode, func(t *testing.T) {
			base := &proposingRuntime{}
			rt := writeReadyRuntime(base, mode != "disabled")
			query := ticketGoal
			switch mode {
			case "read only":
				rt.readOnly = true
			case "no update":
				rt.state.capabilities.AllowedActions = nil
			case "undiscovered":
				rt.state.tablesDetailed = nil
			case "second table":
				query = strings.TrimSuffix(query, "}") + ` orders(id:1,want:{status:"paid"}) }`
			case "mutation":
				query = closeTicket
			case "no goal":
				query = `query { support_tickets { id } }`
			}
			_, err := rt.ExecuteGraphQL(t.Context(), map[string]any{"query": query, "propose_goal": true})
			if err == nil || len(base.executed)+len(base.proposed) != 0 {
				t.Fatalf("accepted %s: %v", mode, err)
			}
		})
	}
}

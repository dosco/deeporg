package agent

import (
	"strings"
	"testing"
)

const ticketGoal = `query @goal { support_tickets(id:7, want:{status:"closed"}) }`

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

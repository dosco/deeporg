package serv

import (
	"encoding/json"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// The worker uses the normal authorized GraphQL runtime. A contribution
// investigation must never claim a decision or perform the suggested write.
func TestOutcomeWorkerInvestigation(t *testing.T) {
	svc, rt := goalApprovalService(t)
	ctx := withAgentCaller(approvalUserCtx("user_1"))
	hits, err := rt.GraphQLHelp(ctx, map[string]any{"search": "explain a metric"})
	if err != nil {
		t.Fatal(err)
	}
	search, ok := hits.(*gjagent.GuideResult)
	if !ok || len(search.Matches) == 0 || search.Matches[0].ID != "language:directive.outcome" || search.Guide != nil {
		t.Fatal(hits)
	}
	detail, err := rt.GraphQLHelp(ctx, map[string]any{"id": search.Matches[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	help, ok := detail.(*gjagent.GuideResult)
	if !ok || help.Guide == nil || len(help.Guide.Examples) < 3 || !strings.Contains(help.Guide.Examples[0].Code, "at_least") {
		t.Fatal(detail)
	}
	args := map[string]any{"query": `query @outcome {users(where:{id:{eq:$id}},want:{name:"Grace"}){ count_id }}`, "variables": map[string]any{"id": 1}}
	out, err := rt.ExecuteGraphQL(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Data struct{ Outcome core.OutcomeReport }
	}
	if err = json.Unmarshal(raw, &response); err != nil || len(response.Data.Outcome.Contributions) != 1 || strings.Contains(string(raw), "fingerprint") {
		t.Fatalf("investigation %s %v", raw, err)
	}
	route := response.Data.Outcome.Contributions[0].Route
	if route == nil || route.Cost != 3 || len(route.Actions) != 2 || len(route.MeasureInputs) != 0 {
		t.Fatalf("route %+v", route)
	}
	args["propose_goal"] = true
	if _, approval, e := rt.ProposeWrite(ctx, args); e == nil || approval != nil {
		t.Fatal("outcome accepted for approval", approval, e)
	}
	if rows := configApprovalRows(t, svc, ctx); len(rows) != 0 {
		t.Fatal(rows)
	}
}

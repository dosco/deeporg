package serv

import (
	"context"
	"errors"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type databaseBudgetProbe struct {
	gjagent.GraphRuntime
	engine *core.GraphJin
}

func (p databaseBudgetProbe) ExecuteGraphQL(ctx context.Context, _ map[string]any) (any, error) {
	for i := 0; i <= workerDatabaseCallsPerOperation; i++ {
		if _, err := p.engine.GraphQL(ctx, `query { orders { id } }`, nil, nil); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func TestWorkerBoundsDatabaseCalls(t *testing.T) {
	_, svc, rt := newApprovalService(t)
	rt.base = databaseBudgetProbe{GraphRuntime: rt.base, engine: svc.gj()}
	_, err := rt.ExecuteGraphQL(approvalUserCtx("user_1"), map[string]any{"query": "query { orders { id } }"})
	if !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
		t.Fatalf("worker database budget: %v", err)
	}
}

func TestWorkerBudgetKeepsManagedQueriesAvailable(t *testing.T) {
	_, _, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	for _, tc := range []struct {
		query string
		want  string
	}{
		{`query { gj_artifacts { id } }`, `"gj_artifacts"`},
		{`query @budget(max_db_calls: 10) { gj_artifacts { id } }`, "database call budgets are unavailable for managed queries"},
	} {
		out, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": tc.query})
		if err != nil || !strings.Contains(jsonText(out), tc.want) {
			t.Fatalf("managed query returned %s: %v", jsonText(out), err)
		}
	}
}

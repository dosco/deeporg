package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlanQueryDependencies(t *testing.T) {
	gj, ctx := auditFixture(t)
	plan, err := gj.PlanQueryDependencies(ctx, auditFilter, nil, nil)
	want := []QueryDependency{
		{Source: "default", Schema: "main", Table: "accounts", Columns: []string{"mrr_cents", "plan_id"}},
		{Source: "default", Schema: "main", Table: "plans", Columns: []string{"id", "name"}},
	}
	if err != nil || plan.Incomplete || !reflect.DeepEqual(plan.Tables, want) {
		t.Fatalf("expected filter, join and aggregate dependencies: %+v, %v", plan, err)
	}
	encoded, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(encoded), "growth") || strings.Contains(string(encoded), "customers") {
		t.Fatalf("unexpected literal or response alias: %s, %v", encoded, err)
	}
	for _, query := range []string{
		`mutation { accounts(id:1, update:{name:"changed"}) { id } }`,
		`subscription { accounts { id } }`,
		`query { accounts {`,
	} {
		if plan, err := gj.PlanQueryDependencies(ctx, query, nil, nil); err == nil || len(plan.Tables) != 0 {
			t.Errorf("expected no report for %q: %+v, %v", query, plan, err)
		}
	}
}

func TestPlanQueryDependenciesReportScope(t *testing.T) {
	gj, ctx := auditFixture(t)
	const query = `query { accounts(limit:1) { name } }`
	plan, err := gj.PlanQueryDependencies(WithReportRead(ctx, "default"), query, nil, nil)
	if err != nil || plan.Incomplete || len(plan.Tables) != 1 || plan.Tables[0].Table != "accounts" {
		t.Fatalf("expected a single-source report: %+v, %v", plan, err)
	}
	for _, scope := range []struct{ source, query string }{
		{"elsewhere", query},
		{"default", auditNested},
	} {
		plan, err := gj.PlanQueryDependencies(WithReportRead(ctx, scope.source), scope.query, nil, nil)
		if !errors.Is(err, errReportRead) || len(plan.Tables) != 0 {
			t.Errorf("expected report scope to reject %s: %+v, %v", scope.query, plan, err)
		}
	}
}

func TestPlanQueryDependenciesCrossSource(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{
			{Name: "tickets", Source: "app", Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}},
			{Name: "notes", Source: "ledger"},
		}
	})
	ctx := mutationContext(t)
	const query = `query Empty($id: Int!) { tickets(id:$id) { details: notes { text: body } } }`
	vars := json.RawMessage(`{"id":999}`)
	want := []QueryDependency{
		{Source: "app", Schema: "main", Table: "tickets", Columns: []string{"id"}},
		{Source: "ledger", Schema: "main", Table: "notes", Columns: []string{"body", "id"}},
	}

	// Reserve both connections. Dependency planning must return without
	// waiting for a connection to run either business query.
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	e.app.SetMaxOpenConns(1)
	e.ledger.SetMaxOpenConns(1)
	app, err := e.app.Conn(bounded)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ledger, err := e.ledger.Conn(bounded)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	for _, q := range []string{query, `query Empty($id: Int!) {
		tickets(id:$id) { details: notes { text: body } }
		other: notes { body }
	}`} {
		plan, err := e.gj.PlanQueryDependencies(bounded, q, vars, nil)
		if err != nil || plan.Incomplete || !reflect.DeepEqual(plan.Tables, want) {
			t.Fatalf("cross-source plan for %s: %+v, %v", q, plan, err)
		}
	}
	app.Close()
	ledger.Close()

	var run ExecutionAudit
	observed := WithExecutionAudit(ctx, func(_ context.Context, audit ExecutionAudit) { run = audit })
	result, err := e.gj.GraphQL(observed, query, vars, nil)
	if err != nil || string(result.Data) != `{"tickets":null}` || len(run.Fragments) != 1 || run.Fragments[0].Source != "app" {
		t.Fatalf("empty parent should not dispatch the child: %+v, %+v, %v", result, run, err)
	}
	for _, access := range []RequestAccess{
		{Sources: map[string]bool{"app": true}},
		{Sources: map[string]bool{"app": true, "ledger": true}, Current: func(context.Context, string) bool { return false }},
	} {
		plan, err := e.gj.PlanQueryDependencies(WithRequestAccess(ctx, access), query, vars, nil)
		if err == nil || len(plan.Tables) != 0 {
			t.Errorf("expected no plan for a denied or stale scope: %+v, %v", plan, err)
		}
	}
}

func TestPlanQueryDependenciesPolicy(t *testing.T) {
	gj := relatedRulesEngine(t, relatedRulesDB(t), enterpriseAccounts(SourceAccessGrantTable{Name: "notes", Columns: []string{"id"}}))
	ctx := relatedRulesCaller("enterprise_team", "")
	plan, err := gj.PlanQueryDependencies(ctx, `query { subscriptions { seats } }`, nil, nil)
	if err != nil || plan.Incomplete || !slices.ContainsFunc(plan.Tables, func(d QueryDependency) bool {
		return d.Table == "accounts" && slices.Contains(d.Columns, "plan")
	}) {
		t.Fatalf("missing table referenced in role filter: %+v, %v", plan, err)
	}
	plan, err = gj.PlanQueryDependencies(ctx, `query { notes { id hiddenAlias: body } }`, nil, nil)
	if err == nil && slices.ContainsFunc(plan.Tables, func(d QueryDependency) bool {
		return d.Table == "notes" && slices.Contains(d.Columns, "body")
	}) {
		t.Fatalf("plan disclosed a disallowed field: %+v", plan)
	}
}

func TestPlanQueryDependenciesOpaqueSource(t *testing.T) {
	root := t.TempDir()
	db := relatedRulesDB(t)
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{
		{Name: "app", Kind: "database", Type: "sqlite", Default: true},
		{Name: "documents", Kind: "file", Backend: "local", Root: root},
	}}, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	plan, err := gj.PlanQueryDependencies(t.Context(), `query { documents { key } }`, nil, nil)
	if err != nil || !plan.Incomplete || len(plan.Tables) != 0 {
		t.Fatalf("expected an incomplete plan without SQL tables: %+v, %v", plan, err)
	}
}

func TestWriteDependencyHintsFollowManagedTransactions(t *testing.T) {
	var hints []RowRef
	e := newCrossDatabaseEngine(t, nil, OptionObserveWriteDependencies(func(refs []RowRef) {
		hints = append(hints, refs...)
	}))
	ctx := mutationContext(t)
	const update = `mutation { tickets(id:1, update:{status:"changed"}) { id } }`
	for _, commit := range []bool{false, true} {
		tx, err := e.app.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		run := RollbackCacheTransaction
		if commit {
			run = RunCacheTransaction
		}
		err = run(ctx, tx, func(txCtx context.Context) error {
			_, err := e.gj.GraphQLTx(txCtx, tx, update, nil, nil)
			if len(hints) != 0 {
				t.Fatalf("write hint before transaction completion: %+v", hints)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if commit {
			if !slices.Equal(hints, []RowRef{DBTableRef("app", "tickets")}) {
				t.Fatalf("expected a source-scoped hint after commit: %+v", hints)
			}
		} else if len(hints) != 0 {
			t.Fatalf("rollback emitted a write hint: %+v", hints)
		}
	}
}

package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const auditOrdersQuery = `query Orders { purchases: orders(where:{status:{eq:"filter-literal"}}) { order_id: id } }`

type auditTestRunner struct{ svc *graphjinService }

func (r auditTestRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if len(req.History) == 0 {
		if _, err := r.svc.gj().GraphQL(ctx, auditOrdersQuery, nil, nil); err != nil {
			return gjagent.Response{}, err
		}
		// The same context reaches the reserved-role installation store.
		if _, err := r.svc.internalStoreAllRows(ctx, r.svc.storeQuery("runs", "id")); err != nil {
			return gjagent.Response{}, err
		}
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Done."}, nil
}

func TestThreadExecutionAudit(t *testing.T) {
	svc := newSQLiteThreadService(t)
	hs := &HttpService{}
	hs.Store(svc)
	ctx := threadUserCtx("alice")
	th, err := svc.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(th, "id")
	prev := newGraphJinLeadRunner
	newGraphJinLeadRunner = func(*graphjinService, gjagent.Config, graphjinAgentRunner) (graphjinAgentRunner, error) {
		return auditTestRunner{svc}, nil
	}
	t.Cleanup(func() { newGraphJinLeadRunner = prev })
	worker := newGraphJinAgentRunner
	newGraphJinAgentRunner = func(*graphjinService, gjagent.Config, ...gjagent.Option) (graphjinAgentRunner, error) {
		return &scriptedAgentRunner{}, nil
	}
	t.Cleanup(func() { newGraphJinAgentRunner = worker })
	turn := func() string {
		t.Helper()
		rec := postThreadTurn(t, hs, ctx, `{"thread_id":"`+tid+`","instruction":"check orders"}`, false)
		var response threadAgentResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Answer != "Done." || strings.Contains(rec.Body.String(), "execution_audit") {
			t.Fatalf("turn: %s", rec.Body)
		}
		return response.RunID
	}
	read := func(c context.Context, thread, run string) []map[string]any {
		t.Helper()
		out, e := threadGraphQL(t, svc, c, fmt.Sprintf(`query {gj_thread_run(where:{thread_id:{eq:%q},id:{eq:%q}}){id details: execution_audit}}`, thread, run))
		if e != "" {
			t.Fatal(e)
		}
		return threadRows(t, out["gj_thread_run"])
	}
	run := turn()
	rows := read(ctx, tid, run)
	raw := jsonText(rows)
	if len(rows) != 1 || !strings.Contains(raw, `"coverage":"complete"`) || !strings.Contains(raw, `"table":"orders"`) || !strings.Contains(raw, `"as":"order_id"`) || strings.Contains(raw, "filter-literal") || strings.Contains(raw, `"table":"runs"`) {
		t.Fatalf("owner: %s", raw)
	}
	if len(read(threadUserCtx("bob"), tid, run)) != 0 || len(read(ctx, "other", run)) != 0 {
		t.Fatal("run escaped scope")
	}
	if _, e := threadGraphQL(t, svc, ctx, `query {gj_thread_run {execution_audit}}`); e == "" {
		t.Fatal("broad audit query succeeded")
	}
	// A changed source policy must hide both the name and the alias.
	scoped := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
	details, err := svc.internalStoreRows(ctx, svc.storeQuery("runs", "execution_audit").Where(gql.Eq("id", run)))
	if err != nil || len(details) != 1 {
		t.Fatal(details, err)
	}
	projected := svc.threadAuditView(scoped, details[0])
	if projected == nil || projected.Coverage != "partial" || len(projected.Queries) != 0 {
		t.Fatalf("revoked source: %+v", projected)
	}
	follow := turn()
	second := jsonText(read(ctx, tid, follow))
	if !strings.Contains(second, run) || !strings.Contains(second, `"queries":[]`) || strings.Contains(second, "purchases") {
		t.Fatal(second)
	}
	svc.conf().Core.Threads.DisableExecutionAudit = true
	if rows := read(ctx, tid, turn()); len(rows) != 1 || rows[0]["details"] != nil {
		t.Fatalf("disabled: %v", rows)
	}
}

func TestThreadExecutionAuditBounded(t *testing.T) {
	ctx := context.Background()
	rec := newRunAudit(ctx, "", auditInputs{})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ctx := context.WithValue(ctx, auditDelegateKey{}, index)
			ctx = context.WithValue(ctx, auditDryRunKey{}, true)
			rec.record(ctx, core.ExecutionAudit{Operation: "mutation"})
		}(i)
	}
	wg.Wait()
	rec.record(ctx, core.ExecutionAudit{Fragments: []core.AuditFragment{{Source: strings.Repeat("x", maxRunAuditBytes)}}})
	raw := rec.snapshot()
	var a threadAudit
	if len(raw) > maxRunAuditBytes || json.Unmarshal([]byte(raw), &a) != nil || a.Coverage != "partial" || !a.Truncated || len(a.Queries) != 12 || a.Queries[0].Delegate == nil || !a.Queries[0].DryRun {
		t.Fatalf("invalid snapshot %s", raw)
	}
}

// Include three core calls, collection, encoding and the actual terminal
// store write. Set up each claimed run outside the timed section.
func BenchmarkThreadExecutionAudit(b *testing.B) {
	for _, mode := range []string{"off", "on"} {
		b.Run("audit="+mode, func(b *testing.B) {
			svc := newSQLiteThreadService(b)
			ctx := threadUserCtx("alice")
			th, err := svc.createThread(ctx, threadSpec{})
			if err != nil {
				b.Fatal(err)
			}
			th, err = svc.ownedThreadStoreRow(ctx, stringMapValue(th, "id"))
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			var audit string
			for b.Loop() {
				b.StopTimer()
				id := "run_" + taskRandomHex()
				if err := svc.insertRun(ctx, th, id); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				runCtx := ctx
				var rec *runAuditRecorder
				if mode == "on" {
					rec = newRunAudit(ctx, "", auditInputs{})
					runCtx = core.WithExecutionAudit(ctx, rec.record)
				}
				for i := 0; i < 3; i++ {
					if _, err := svc.gj().GraphQL(runCtx, auditOrdersQuery, nil, nil); err != nil {
						b.Fatal(err)
					}
				}
				audit = rec.snapshot()
				if err := svc.finishRunWithAudit(ctx, id, runStatusDone, "", gjagent.Response{}, audit); err != nil {
					b.Fatal(err)
				}
			}
			if mode == "on" && strings.Count(audit, `"table":"orders"`) != 3 {
				b.Fatalf("expected three queries: %s", audit)
			}
			b.ReportMetric(float64(len(audit)), "audit-B/run")
		})
	}
}

func TestThreadExecutionAuditScopeAndLease(t *testing.T) {
	svc := newSQLiteThreadService(t)
	member := func(account, grant int64) context.Context {
		return context.WithValue(threadUserCtx("alice"), workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: grant})
	}
	ctx := member(1, 10)
	th, err := svc.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(th, "id")
	th, err = svc.ownedThreadStoreRow(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	const runID = "run_grant_test"
	if err = svc.insertRun(ctx, th, runID); err != nil {
		t.Fatal(err)
	}
	first := newRunAudit(ctx, svc.conf().storeVersion, auditInputs{}).snapshot()
	if err = svc.finishRunWithAudit(ctx, runID, runStatusFailed, "lost lease", gjagent.Response{}, first); err != nil {
		t.Fatal(err)
	}
	if err = svc.finishRunWithAudit(ctx, runID, runStatusDone, "", gjagent.Response{}, "invalid"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ctx  context.Context
		want int
	}{{ctx, 1}, {member(2, 10), 0}, {member(1, 11), 0}} {
		result, msg := threadGraphQL(t, svc, tc.ctx, fmt.Sprintf(`query {gj_thread_run(where:{thread_id:{eq:%q},id:{eq:%q}}){status execution_audit}}`, tid, runID))
		if msg != "" {
			t.Fatal(msg)
		}
		rows := threadRows(t, result["gj_thread_run"])
		if len(rows) != tc.want || (tc.want == 1 && (rows[0]["status"] != runStatusFailed || rows[0]["execution_audit"] == nil)) {
			t.Fatalf("unexpected run visibility or lease outcome: %+v", rows)
		}
	}
}

func TestThreadExecutionAuditMigration(t *testing.T) {
	svc := newSQLiteThreadService(t)
	db, kind, ok := svc.threadDB()
	if !ok {
		t.Fatal("thread store unavailable")
	}
	schema := svc.conf().Core.EffectiveArtifactsConfig().Schema
	runs := artifactTableName(kind, schema, "runs")
	if _, err := db.Exec("ALTER TABLE " + runs + " DROP COLUMN execution_audit"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateThreadSchema(context.Background(), db, kind, schema); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("SELECT execution_audit FROM " + runs + " LIMIT 0"); err != nil {
		t.Fatal(err)
	}
}

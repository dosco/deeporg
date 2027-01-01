package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func metricOutcomeFixture(t *testing.T, configure ...func(*Config)) (*graphjinService, *sql.DB, context.Context, *serviceAgentRuntime, metricRevision) {
	t.Helper()
	s, db, ctx := newMetricServiceWithConfig(t, func(c *Config) {
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations = true
		c.MCP.IncludeToolsWithAgent = true
		c.MCP.AllowRawQueries = true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Access.Delete = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		for _, fn := range configure {
			fn(c)
		}
	})
	m, _, err := s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions where status = past_due")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	return s, db, ctx, rt.(*serviceAgentRuntime), m
}

func TestMetricOutcomeExplain(t *testing.T) {
	s, db, ctx, _, m := metricOutcomeFixture(t)
	cmd := metricCommand{Action: "explain", ID: m.ID, Op: "lte", Value: json.RawMessage(`"300000"`), Want: map[string]json.RawMessage{"status": json.RawMessage(`"active"`)}}
	v, err := s.explainMetric(ctx, "", cmd)
	if err != nil || v.Outcome.Check == nil || v.Outcome.Check.Gap != "220000" || v.Outcome.Current.Total != "520000" || len(v.Outcome.Contributions) != 1 || v.Outcome.Contributions[0].Route.Status != "impossible" {
		t.Fatal(v, err)
	}
	if _, err = db.Exec("UPDATE subscriptions SET mrr_cents=9007199254740993 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	cmd.Value = json.RawMessage(`"9007199254740992"`)
	cmd.Want = nil
	v, err = s.explainMetric(ctx, "", cmd)
	if err != nil || v.Outcome.Check.Gap != "1" {
		t.Fatal(v, err)
	}
	for _, other := range []context.Context{approvalUserCtx("bob"), core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}), core.WithRequestAccess(ctx, core.RequestAccess{Current: func(context.Context, string) bool { return false }})} {
		if got, err := s.explainMetric(other, "", cmd); err == nil || got.ID != "" {
			t.Fatal("unavailable revision disclosed", got, err)
		}
	}
	if _, err := s.explainMetric(ctx, "different", cmd); err == nil {
		t.Fatal("read another namespace")
	}
	hs := &HttpService{}
	hs.Store(s)
	post := func(c context.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", routeAgentMetrics, strings.NewReader(body)).WithContext(c)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		hs.AgentMetrics(nil, nil).ServeHTTP(w, req)
		return w
	}
	b, _ := json.Marshal(cmd)
	w := post(ctx, string(b))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"gap":"1"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{`"op":"gte"`, `"op":"lte","value":1.5`, `"op":"lt","value":5`, `"value":1`, `"query":"query {users{id}}"`, `"want":{"id":1}`} {
		if got := post(ctx, `{"action":"explain","id":"`+m.ID+`",`+bad+`}`); got.Code == 200 {
			t.Fatal(bad, got.Body.String())
		}
	}
	if _, _, err := s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.explainMetric(ctx, "", cmd); err == nil {
		t.Fatal("obsolete revision")
	}
}

func metricProposal(id string) map[string]any {
	return map[string]any{
		"query":  `mutation { subscriptions(where:{id:{eq:2}}, update:{mrr_cents:290000}) {id status mrr_cents} }`,
		"expect": map[string]any{"metric_id": id, "op": "lte", "value": "300000", "within_hours": 2},
	}
}

func TestMetricOutcomeReview(t *testing.T) {
	for _, name := range []string{"hit", "miss", "stale", "trigger", "redefined", "missed_preview", "tamper", "lost_commit", "later_unavailable"} {
		t.Run(name, func(t *testing.T) {
			s, db, ctx, rt, m := metricOutcomeFixture(t)
			ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			sqlExec := func(q string) {
				t.Helper()
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			checkBalance := func(want int64) {
				t.Helper()
				var n int64
				if err := db.QueryRowContext(ctx, "SELECT mrr_cents FROM subscriptions WHERE id=2").Scan(&n); err != nil || n != want {
					t.Fatalf("balance=%d want=%d err=%v", n, want, err)
				}
			}
			replace := func() {
				if _, _, err := s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
					t.Fatal(err)
				}
			}
			if name == "lost_commit" || name == "trigger" {
				ddl, err := core.MutationReceiptDDL("sqlite")
				if err != nil {
					t.Fatal(err)
				}
				sqlExec(ddl)
				if err := s.gj().ReloadDatabase("app"); err != nil {
					t.Fatal(err)
				}
			}
			if name == "hit" {
				s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "subscriptions", Level: gjagent.AutonomyAuto}}
				db.SetMaxOpenConns(1)
			}
			args := metricProposal(m.ID)
			if name == "missed_preview" {
				args["expect"].(map[string]any)["value"] = "100000"
			}
			out, ap, err := rt.ProposeWrite(ctx, args)
			if err != nil {
				t.Fatal(err)
			}
			checkBalance(520000)
			if name == "missed_preview" {
				if ap != nil || mapFromAny(mapFromAny(out)["impact"])["gap"] != "190000" {
					t.Fatalf("missed target held: %+v %+v", out, ap)
				}
				return
			}
			if ap == nil {
				t.Fatalf("no approval: %+v", out)
			}
			view := mapFromAny(mapFromAny(ap.Preview)["impact"])
			if view["before"] != "520000" || view["projected"] != "290000" || view["met"] != true || view["contributions"] != nil {
				t.Fatal(view)
			}
			row, err := s.approvalRow(ctx, ap.ID)
			if err != nil || expectationFromRow(row) == nil || len(stringMapValue(row, "expect_json")) > 191 || strings.Contains(mustMarshalString(approvalAPIRow(row, time.Now())), "formula") {
				t.Fatal("missing or unsafe expectation", err)
			}
			sqlExec("CREATE TRIGGER require_schedule BEFORE UPDATE ON _graphjin_approvals WHEN OLD.status='approved' AND NEW.status='executed' AND (NEW.outcome_status!='pending' OR NEW.outcome_due_at='') BEGIN SELECT RAISE(ABORT,'missing atomic check'); END")
			switch name {
			case "stale":
				sqlExec("UPDATE subscriptions SET status='past_due' WHERE id=3")
			case "trigger":
				sqlExec("CREATE TRIGGER different_effect AFTER UPDATE ON subscriptions WHEN NEW.mrr_cents=290000 BEGIN UPDATE subscriptions SET mrr_cents=280000 WHERE id=2; END")
			case "redefined":
				replace()
			case "tamper":
				sqlExec("UPDATE _graphjin_approvals SET summary_json=replace(summary_json,'300000','400000')")
			case "lost_commit":
				sqlExec("CREATE TRIGGER lose_settlement BEFORE UPDATE ON _graphjin_approvals WHEN NEW.status='executed' BEGIN SELECT RAISE(ABORT,'lost settlement'); END")
			}
			res, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash)
			switch name {
			case "redefined", "tamper":
				if !errors.Is(err, errApprovalStale) {
					t.Fatal(res, err)
				}
				checkBalance(520000)
				return
			case "trigger", "stale":
				if err != nil || res["status"] != approvalStatusFailed || res["error"] != errTargetChanged.Error() {
					t.Fatal(res, err)
				}
				checkBalance(520000)
				if name == "trigger" {
					if proof, err := s.inspectApprovalReceipt(withAgentCaller(ctx), row); err != nil || proof.ID != "" {
						t.Fatal(proof, err)
					}
				}
				return
			case "lost_commit":
				if err == nil {
					t.Fatal("expected interrupted settlement")
				}
				checkBalance(290000)
				sqlExec("DROP TRIGGER lose_settlement")
				sqlExec("UPDATE subscriptions SET mrr_cents=290001 WHERE id=2")
				res, err = s.decideApproval(ctx, ap.ID, "check_commit", ap.Hash)
				checkBalance(290001)
			default:
				checkBalance(290000)
			}
			if err != nil || res["status"] != approvalStatusExecuted {
				t.Fatal(res, err)
			}
			want := outcomeHit
			if name == "miss" {
				sqlExec("UPDATE subscriptions SET mrr_cents=310000 WHERE id=2")
				want = outcomeMiss
			}
			if name == "later_unavailable" {
				replace()
				want = outcomeError
			}
			if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(time.Hour)); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(3*time.Hour)); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			row, err = s.approvalRow(ctx, ap.ID)
			if err != nil || row["outcome_status"] != want {
				t.Fatal(row, err)
			}
			wantValue := map[string]string{"hit": "290000", "miss": "310000", "lost_commit": "290001", "later_unavailable": errMetricUnavailable.Error()}
			if row["outcome_value"] != wantValue[name] {
				t.Fatal(row["outcome_value"])
			}
			if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(4*time.Hour)); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestMetricOutcomeWatch(t *testing.T) {
	s, db, ctx, _, m := metricOutcomeFixture(t)
	args := map[string]any{"query": nil, "metric": map[string]any{"metric_id": m.ID, "op": "gte", "threshold": "9007199254740993"}}
	if _, err := insertMetricWatch(t, s, approvalUserCtx("bob"), "private", args); err == nil {
		t.Fatal("another user watched a private definition")
	}
	for _, bad := range []map[string]any{
		{"metric": args["metric"]},
		{"metric": args["metric"], "query": nil, "variables_json": map[string]any{"id": 1}},
		{"query": nil, "metric": map[string]any{"metric_id": m.ID, "op": "gte", "path": "x", "threshold": 1}},
		{"query": nil, "metric": map[string]any{"metric_id": m.ID, "op": "change_pct", "threshold": 1}},
		{"query": nil, "metric": map[string]any{"metric_id": m.ID, "op": "gte", "threshold": 1.5}},
	} {
		if _, err := insertMetricWatch(t, s, ctx, "invalid", bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	row, err := insertMetricWatch(t, s, ctx, "overdue", args)
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(row, "id")
	state := metricWatchState(t, s, ctx, id)
	if state.LastValue != "520000" || state.Breached {
		t.Fatal(state)
	}
	t0 := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	setWatchNextFire(t, db, id, t0)
	for i, test := range []struct {
		amount string
		fired  int
		met    bool
	}{
		{"9007199254740992", 0, false},
		{"9007199254740993", 1, true},
		{"9007199254740994", 0, true},
		{"100", 0, false},
		{"9007199254740993", 1, true},
	} {
		if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=? WHERE id=2", test.amount); err != nil {
			t.Fatal(err)
		}
		sweep, err := s.sweepWatchSchedules(ctx, t0.Add(time.Duration(i)*5*time.Minute+time.Second))
		state = metricWatchState(t, s, ctx, id)
		if err != nil || sweep.Fired != test.fired || state.LastValue != test.amount || state.Breached != test.met || state.LastError != "" {
			t.Fatalf("tick %d: %+v %+v %v", i, sweep, state, err)
		}
	}
	if _, _, err := s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
		t.Fatal(err)
	}
	sweep, err := s.sweepWatchSchedules(ctx, t0.Add(25*time.Minute+time.Second))
	state = metricWatchState(t, s, ctx, id)
	if err != nil || sweep.Fired != 0 || state.LastValue != "9007199254740993" || state.LastError == "" {
		t.Fatal(sweep, state, err)
	}
}

func TestMetricOutcomeGoal(t *testing.T) {
	s, rt := goalApprovalServiceAt(t, createSQLiteDBFile(t, "metric-goal.db", true), t.TempDir(), func(c *Config) { c.Memory.Enabled = true; c.Core.Threads.Enabled = true })
	s.setMetadataDB("")
	ctx := approvalUserCtx("user_1")
	m, _, err := s.learnMetric(ctx, "", "pending renames", "count id on users where name = Ada")
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.explainMetric(ctx, "", metricCommand{Action: "explain", ID: m.ID, Op: "lte", Value: json.RawMessage("0"), Want: map[string]json.RawMessage{"name": json.RawMessage(`"Grace"`)}})
	if err != nil || v.Outcome.Current.Total != "1" || len(v.Outcome.Contributions) != 1 || v.Outcome.Contributions[0].Route.Status != "found" || len(v.Outcome.Contributions[0].Route.Actions) != 2 {
		t.Fatal(v, err)
	}
	args := map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true,
		"expect": map[string]any{"metric_id": m.ID, "op": "lte", "value": "0", "within_hours": 1}}
	_, ap, err := rt.ProposeWrite(withAgentCaller(ctx), args)
	if err != nil || ap == nil {
		t.Fatal(ap, err)
	}
	view := mapFromAny(ap.Preview["impact"])
	if view["before"] != "1" || view["projected"] != nil || !strings.Contains(ap.Summary, "Follow-up only") {
		t.Fatal(ap)
	}
	if _, err := s.decideApproval(approvalUserCtx("other"), ap.ID, "approve", ap.Hash); err == nil {
		t.Fatal("approved another owner's plan")
	}
	res, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash)
	if err != nil || res["status"] != approvalStatusExecuted {
		t.Fatal(res, err)
	}
	if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	row, err := s.approvalRow(ctx, ap.ID)
	if err != nil || row["outcome_status"] != outcomeHit {
		t.Fatal(row, err)
	}
}

func TestMetricOutcomeRequiresOwnerAndExactTarget(t *testing.T) {
	s, db, ctx, rt, m := metricOutcomeFixture(t)
	for k, v := range map[string]any{"query": "query { subscriptions { count_id } }", "path": "orders", "metric_id": "wrong", "op": "increase", "value": "1.1", "within_hours": 721, "projected": 0} {
		args := metricProposal(m.ID)
		args["expect"].(map[string]any)[k] = v
		if _, ap, err := rt.ProposeWrite(ctx, args); err == nil || ap != nil {
			t.Fatal(k, ap, err)
		}
	}
	for _, bad := range []any{"+1", "-0", " 1", "01", "1e3", "1.5", float64(1 << 53), strings.Repeat("9", 81), true, nil} {
		if _, err := metricTarget(bad); err == nil {
			t.Fatal("invalid target", bad)
		}
	}
	if rows := configApprovalRows(t, s, ctx); len(rows) != 0 {
		t.Fatal(rows)
	}
	args := metricProposal(m.ID)
	args["query"] = `mutation { subscriptions(where:{id:{eq:2}}, delete:true) { id } }`
	args["expect"] = mustMarshalString(args["expect"])
	if _, err := rt.ExecuteGraphQL(ctx, args); err == nil {
		t.Fatal("direct write ran")
	}
	_, ap, err := rt.ProposeWrite(withAgentCaller(ctx), args)
	if err != nil || ap == nil || mapFromAny(ap.Preview["impact"])["projected"] != "0" {
		t.Fatal(ap, err)
	}
	for _, other := range []context.Context{approvalUserCtx("bob"), withAgentCaller(ctx), core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})} {
		if _, err := s.decideApproval(other, ap.ID, "approve", ap.Hash); err == nil {
			t.Fatal("unauthorized approval")
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM subscriptions WHERE id=2").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if res, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash); err != nil || res["status"] != approvalStatusExecuted || mapFromAny(res["outcome"])["status"] != outcomePending {
		t.Fatal(res, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM subscriptions WHERE id=2").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestMetricOutcomePublishedScope(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, teamMetricConfig)
	editor := metricMember("editor", "org", "Finance", "Accountants")
	reader := metricMember("reader", "org", "Finance")
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	v := publishTestMetric(t, s, editor, item, "")
	cmd := metricCommand{Action: "explain", ID: v["id"]}
	out, err := s.explainMetric(reader, "", cmd)
	if err != nil || out.Outcome.Current.Total != "1460000" {
		t.Fatal(out, err)
	}
	for _, ctx := range []context.Context{metricMember("reader", "org", "Sales"), metricMember("reader", "other", "Finance")} {
		if got, err := s.explainMetric(ctx, "", cmd); err == nil || got.ID != "" {
			t.Fatal("revoked or wrong account", got, err)
		}
	}
	publicationStep(t, s, editor, "Finance", "unpublish", v["id"], v["version"])
	if _, err := s.explainMetric(reader, "", cmd); err == nil {
		t.Fatal("unpublished revision still available")
	}
}

func TestMetricOutcomeWatchGraphQL(t *testing.T) {
	s, _, ctx, _, m := metricOutcomeFixture(t)
	const query = `mutation { gj_watch(insert:{name:"overdue",schedule:{cron:"*/5 * * * *",timezone:"UTC"},metric:{metric_id:$revision,op:"gte",threshold:"520000"},delivery_json:{kind:"inbox"}}){id metric metric_state} }`
	vars, _ := json.Marshal(map[string]any{"revision": m.ID})
	res, err := s.gj().GraphQL(ctx, query, vars, nil)
	if err != nil || len(res.Errors) != 0 {
		t.Fatal(res, err)
	}
	var data struct {
		Watch struct {
			Metric watchMetric
			State  watchMetricState `json:"metric_state"`
		} `json:"gj_watch"`
	}
	if json.Unmarshal(res.Data, &data) != nil || data.Watch.Metric.MetricID != m.ID || !data.Watch.State.Breached || data.Watch.State.LastValue != "520000" || strings.Contains(string(res.Data), "contributions") {
		t.Fatal(string(res.Data))
	}
}

// Check the copyable requests in order, including the saved ID handed from
// the HTTP API to the data worker, the human decision and the new watch.
func TestMetricOutcomeGuide(t *testing.T) {
	b, err := os.ReadFile("../docs/METRIC-OUTCOMES.md")
	if err != nil {
		t.Fatal(err)
	}
	s, db, ctx, rt, m := metricOutcomeFixture(t)
	if err := s.undoMetric(ctx, "", m.ID); err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	post := func(command string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", routeAgentMetrics, strings.NewReader(command)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		hs.AgentMetrics(nil, nil).ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return mapFromAny(parseJSONValue(w.Body.String()))
	}
	parts := strings.Split(string(b), "```")
	if len(parts) != 13 {
		t.Fatal("update the scenario when editing guide examples")
	}
	block := func(i int, revision string) string {
		_, body, _ := strings.Cut(parts[2*i-1], "\n")
		return strings.ReplaceAll(body, "REVISION", revision)
	}
	id := stringMapValue(post(block(1, "")), "id")
	if id == "" {
		t.Fatal("missing revision")
	}
	report := mapFromAny(post(block(2, id))["outcome"])
	if mapFromAny(report["check"])["gap"] != "220000" {
		t.Fatal(report)
	}
	out, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": block(3, id)})
	if err != nil || !strings.Contains(mustMarshalString(out), `"gap":"220000"`) {
		t.Fatal(out, err)
	}
	_, ap, err := rt.ProposeWrite(ctx, mapFromAny(parseJSONValue(block(4, id))))
	if err != nil || ap == nil || mapFromAny(ap.Preview["impact"])["delta"] != "-230000" {
		t.Fatal(ap, err)
	}
	// There is no transition in this fixture. The goal must not become a direct edit.
	if _, alternative, err := rt.ProposeWrite(ctx, mapFromAny(parseJSONValue(block(5, id)))); err != nil || alternative != nil {
		t.Fatal(alternative, err)
	}
	if res, err := s.decideApproval(ctx, ap.ID, "approve", ap.Hash); err != nil || res["status"] != approvalStatusExecuted {
		t.Fatal(res, err)
	}
	vars, _ := json.Marshal(map[string]any{"revision": id})
	res, err := s.gj().GraphQL(ctx, block(6, id), vars, nil)
	if err != nil || len(res.Errors) != 0 || !strings.Contains(string(res.Data), `"last_value":"290000"`) {
		t.Fatal(res, err)
	}
	var value int64
	if err := db.QueryRow("SELECT mrr_cents FROM subscriptions WHERE id=2").Scan(&value); err != nil || value != 290000 {
		t.Fatal(value, err)
	}
}

package serv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func newMetricService(t *testing.T) (*graphjinService, *sql.DB, context.Context) {
	t.Helper()
	return newMetricServiceWithConfig(t, nil)
}

func newMetricServiceWithConfig(t *testing.T, configure func(*Config)) (*graphjinService, *sql.DB, context.Context) {
	t.Helper()
	return newMetricFixture(t, configure, "")
}

func newMetricFixture(t *testing.T, configure func(*Config), extra string) (*graphjinService, *sql.DB, context.Context) {
	t.Helper()
	db, svc := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {

		c.Core.Threads.Enabled = true
		c.Memory.Enabled = true
		c.Core.Roles = append(c.Core.Roles, core.Role{Name: "limited"})
		c.Core.Sources[0].Access.Grants = []core.SourceAccessGrant{{Role: "limited", Tables: []core.SourceAccessGrantTable{
			{Name: "subscriptions", Filter: `{status:{eq:"active"}}`},
			{Name: "accounts", Block: true},
		}}}
		if configure != nil {
			configure(c)
		}
	})
	_, err := db.Exec(`CREATE TABLE subscriptions(id INTEGER PRIMARY KEY, status TEXT, plan TEXT, mrr_cents INTEGER);
	INSERT INTO subscriptions VALUES (1,'active','pro',1460000),(2,'past_due','pro',520000),(3,'cancelled','free',0);
	CREATE TABLE accounts(id INTEGER PRIMARY KEY, status TEXT, mrr_cents INTEGER);
	INSERT INTO accounts VALUES(1,'active',1460000),(2,'at_risk',520000);` + extra)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.initWorkspaceDirectory(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := svc.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, svc, db)
	// The watch helper makes "app" the metadata DB, which excludes it from
	// catalog discovery. Here it represents an ordinary application source.
	svc.setMetadataDB("")
	return svc, db, approvalUserCtx("alice")
}

func TestPersonalMetricRoundTrip(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m, v, err := s.learnMetric(ctx, "", "What's our MRR?", "For MRR, use only active subscriptions.")
	if err != nil || v.Value != "1460000" {
		t.Fatalf("learn: %+v %s %v", m, v.Value, err)
	}
	b, err := s.metricBook(ctx, "")
	if err != nil || len(b.Active) != 1 || b.Active[0].ID != m.ID {
		t.Fatalf("read: %+v %v", b, err)
	}
}

func TestPersonalMetricSelectionUndoAndReplay(t *testing.T) {
	s, db, ctx := newMetricService(t)
	m, v, err := s.learnMetric(ctx, "", "What's our MRR?", "We only count active subscriptions.")
	if err != nil || v.Value != "1460000" {
		t.Fatalf("correction = %+v %s %v", m, v.Value, err)
	}
	again, _, err := s.learnMetric(ctx, "", "What's our MRR?", "sum mrr_cents on subscriptions where status = active")
	if err != nil || again.ID != m.ID {
		t.Fatalf("duplicate: %+v %v", again, err)
	}
	for _, question := range []string{"What's our MRR?", "MRR", "Show me my total MRR", "What is our current MRR?"} {
		r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: question})
		if !ok || !strings.Contains(r.Answer, "1460000 cents") {
			t.Fatalf("%s: %+v", question, r)
		}
	}
	for _, question := range []string{"Which account has the most MRR?", "MRR by plan", "MRR including past-due accounts", "What was MRR last year?", "What is Finance MRR?"} {
		if _, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: question}); ok {
			t.Fatalf("hijacked %s", question)
		}
	}
	for _, other := range []context.Context{approvalUserCtx("bob"), contextWithUserRole(approvalUserCtx("bob"), "admin"), context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "another"})} {
		b, err := s.metricBook(other, "")
		if err != nil || len(b.Active) != 0 {
			t.Fatalf("other caller: %v %v", b, err)
		}
		if !errors.Is(s.undoMetric(other, "", m.ID), errMetricConflict) {
			t.Fatal("foreign undo")
		}
	}
	if b, err := s.metricBook(ctx, "other"); err != nil || len(b.Active) != 0 {
		t.Fatal("namespace leak")
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=mrr_cents+10000 WHERE status IN ('active','cancelled')"); err != nil {
		t.Fatal(err)
	}
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "passed" {
		t.Fatalf("replay %s %v", verdict, err)
	}
	r, _ := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "MRR"})
	if !strings.Contains(r.Answer, "1470000 cents") {
		t.Fatal(r.Answer)
	}
	changed, _, err := s.learnMetric(ctx, "", "MRR", "sum mrr_cents on accounts where status = active")
	if err != nil || changed.ID == m.ID {
		t.Fatalf("edit %+v %v", changed, err)
	}
	if err = s.undoMetric(ctx, "", m.ID); !errors.Is(err, errMetricConflict) {
		t.Fatalf("stale undo %v", err)
	}
	if err = s.undoMetric(ctx, "", changed.ID); err != nil {
		t.Fatal(err)
	}
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "passed" {
		t.Fatal(verdict)
	}
	if err = s.undoMetric(ctx, "", m.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "MRR"}); ok {
		t.Fatal("still active")
	}
}

func TestPersonalMetricValidation(t *testing.T) {
	s, _, ctx := newMetricService(t)
	for _, formula := range []string{"$14,600", "sum mrr_cents on accounts limit 1", "sum mrr_cents on subscriptions where status = active and status = past_due", "count gj_artifacts", "count orders where missing = invalid", "count accounts where status = active) {id}", "sum missing on subscriptions", "sum mrr on subscriptions", "sum status on subscriptions", "count accounts where id = active", "count accounts where status = 1"} {
		if _, _, err := s.learnMetric(ctx, "", "Revenue", formula); err == nil {
			t.Errorf("accepted %s", formula)
		}
	}
	b, err := s.metricBook(ctx, "")
	if err != nil || len(b.Active) != 0 {
		t.Fatalf("failed corrections changed book: %+v %v", b, err)
	}
	m, v, err := s.learnMetric(ctx, "", "How many paid plans?", "count subscriptions where status = active and plan = pro")
	if err != nil || v.Value != "1" {
		t.Fatalf("count: %+v %v %s", m, err, v.Value)
	}
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "passed" {
		t.Fatal(verdict)
	}
	m.Check.Variables = []byte(`{"v0":"pro","v1":"past_due"}`)
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "calculation_changed" {
		t.Fatal(verdict)
	}
	s.conf().Agent.ReadOnly = true
	if err := s.undoMetric(ctx, "", m.ID); !errors.Is(err, errMetricDisabled) {
		t.Fatal(err)
	}
	if _, _, err = s.learnMetric(ctx, "", "Growth", "count accounts"); !errors.Is(err, errMetricDisabled) {
		t.Fatal(err)
	}
}

func TestPersonalMetricChatAndManagement(t *testing.T) {
	s, _, alice := newMetricService(t)
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: "answered", Answer: "Generic answer"}})
	chat := func(ctx context.Context, id, text string) gjagent.Response {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"thread_id": id, "instruction": text})
		w := postThreadTurn(t, hs, ctx, string(body), false)
		var r gjagent.Response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatalf("chat: %d %s", w.Code, w.Body.String())
		}
		return r
	}
	metric := func(ctx context.Context, cmd metricCommand, status int) string {
		t.Helper()
		method := "POST"
		if cmd.Action == "" {
			method = "GET"
		}
		body, _ := json.Marshal(cmd)
		req := httptest.NewRequest(method, routeAgentMetrics, bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		hs.AgentMetrics(nil, nil).ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("metrics: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	create := func() string {
		thread, err := s.createThread(alice, threadSpec{})
		if err != nil {
			t.Fatal(err)
		}
		return stringMapValue(thread, "id")
	}
	first := create()
	if r := chat(alice, first, "What's our MRR?"); r.Answer != "Generic answer" {
		t.Fatal(r)
	}
	if r := chat(alice, first, "We only count active subscriptions."); !strings.Contains(r.Answer, "1460000 cents") {
		t.Fatalf("correction: %+v", r)
	}
	if r := chat(alice, create(), "What is my MRR?"); !strings.Contains(r.Answer, "1460000 cents") || r.Actions == nil {
		t.Fatalf("fresh: %+v", r)
	}
	for _, prompt := range []string{"For MRR, show the top account", "For MRR, count accounts", "For MRR, use only active accounts this time", "For this question, count only active subscriptions", "For MRR, use only active accounts?"} {
		if r := chat(alice, first, prompt); r.Answer != "Generic answer" {
			t.Fatalf("mistook %q for a definition: %+v", prompt, r)
		}
	}
	if r := chat(alice, first, "For MRR, exclude past_due subscriptions"); r.Status != gjagent.StatusNeedsClarification {
		t.Fatal(r)
	}
	specialist := addProfile(t, newArtifactControlPlane(s), alice, "Returns", "Help with returns.")
	for _, spec := range []threadSpec{{Channel: "watch"}, {Profile: stringMapValue(specialist, "id")}} {
		thread, err := s.createThread(alice, spec)
		if err != nil {
			t.Fatal(err)
		}
		if r := chat(alice, stringMapValue(thread, "id"), "MRR"); r.Answer != "Generic answer" {
			t.Fatal(r)
		}
	}
	// An unavailable specialist must not fall back to the primary bot
	// and its personal definitions.
	removed, err := s.createThread(alice, threadSpec{Profile: "removed"})
	if err != nil {
		t.Fatal(err)
	}
	body := jsonText(map[string]string{"thread_id": stringMapValue(removed, "id"), "instruction": "MRR"})
	if w := postThreadTurn(t, hs, alice, body, false); w.Code != 404 || !strings.Contains(w.Body.String(), errProfileNotFound.Error()) {
		t.Fatalf("unavailable specialist: %d %s", w.Code, w.Body.String())
	}
	bob := approvalUserCtx("bob")
	if r := chat(bob, "", "MRR"); r.Answer != "Generic answer" {
		t.Fatal(r)
	}
	if rows := metric(bob, metricCommand{}, 200); strings.Contains(rows, "subscriptions") {
		t.Fatal(rows)
	}
	teach := metricCommand{Action: "learn", MessageID: first + "-00000002", Correction: "sum mrr_cents on accounts"}
	metric(bob, teach, 404)
	var item metricView
	if err := json.Unmarshal([]byte(metric(alice, teach, 200)), &item); err != nil || item.Value != "1980000 cents" {
		t.Fatalf("%+v %v", item, err)
	}
	if got := metric(alice, metricCommand{Action: "check", ID: item.ID}, 200); !strings.Contains(got, "passed") {
		t.Fatal(got)
	}
	metric(bob, metricCommand{Action: "undo", ID: item.ID}, 409)
	metric(alice, metricCommand{Action: "undo", ID: item.ID}, 200)
	if got := chat(alice, create(), "MRR"); !strings.Contains(got.Answer, "1460000 cents") {
		t.Fatal(got)
	}
	if reports := mustFeedback(t, s, alice); len(reports) != 0 {
		t.Fatal("private correction published as feedback")
	}
}

func TestPersonalMetricConflictAndAccessChange(t *testing.T) {
	s, db, ctx := newMetricService(t)
	m, _, err := s.learnMetric(ctx, "", "MRR", "sum mrr_cents on accounts")
	if err != nil {
		t.Fatal(err)
	}
	old, _ := s.metricBook(ctx, "")
	if _, _, err = s.learnMetric(ctx, "", "Open orders", "count orders where status = open"); err != nil {
		t.Fatal(err)
	}
	if err = s.writeMetricBook(ctx, "", old); !errors.Is(err, errMetricConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	if _, err := db.Exec("DROP TABLE accounts"); err != nil {
		t.Fatal(err)
	}
	if r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "MRR"}); !ok || r.Status != gjagent.StatusBlocked {
		t.Fatalf("lost access: %+v", r)
	}
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "blocked" {
		t.Fatal(verdict)
	}
}

func TestPersonalMetricCallerPermissions(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m, _, err := s.learnMetric(ctx, "", "MRR", "sum mrr_cents on subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := s.learnMetric(ctx, "", "Account revenue", "sum mrr_cents on accounts")
	if err != nil {
		t.Fatal(err)
	}
	limited := contextWithUserRole(ctx, "limited")
	resp, ok := s.answerPersonalMetric(limited, gjagent.Request{Instruction: "MRR"})
	if !ok || !strings.Contains(resp.Answer, "1460000 cents") {
		t.Fatalf("row policy: %+v", resp)
	}
	if verdict := s.checkPersonalMetric(limited, "", m); verdict != "passed" {
		t.Fatal(verdict)
	}
	if verdict := s.checkPersonalMetric(limited, "", a); verdict != "blocked" {
		t.Fatal(verdict)
	}
	for _, caller := range []context.Context{ctx, limited, contextWithUserRole(approvalUserCtx("bob"), "admin")} {
		res, err := s.gj().GraphQL(caller, `query { _graphjin_personal_metrics { id document } }`, nil, nil)
		if err == nil && len(res.Errors) == 0 {
			t.Fatal("raw private store accessible")
		}
	}
	s.conf().Memory.Enabled = false
	if _, err := s.metricBook(ctx, ""); !errors.Is(err, errMetricDisabled) {
		t.Fatal(err)
	}
}

func TestPersonalMetricAliases(t *testing.T) {
	s, _, ctx := newMetricService(t)
	monthly, _, err := s.learnMetric(ctx, "", "What's our MRR?", "Define monthly recurring revenue as sum mrr_cents on subscriptions where status = active")
	if err != nil || monthly.Check.Generated {
		t.Fatalf("%+v %v", monthly, err)
	}
	if verdict := s.checkPersonalMetric(ctx, "", monthly); verdict != "passed" {
		t.Fatal(verdict)
	}
	other, _, err := s.learnMetric(ctx, "", "", "Define monthly renewal revenue as sum mrr_cents on accounts")
	if err != nil || !other.Check.Generated {
		t.Fatalf("%+v %v", other, err)
	}
	if r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "MRR"}); !ok || r.Status != gjagent.StatusNeedsClarification || r.Actions != nil {
		t.Fatalf("multiple meanings: %+v", r)
	}
	if verdict := s.checkPersonalMetric(ctx, "", monthly); verdict != "selection_changed" {
		t.Fatal(verdict)
	}
	if r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "Monthly recurring revenue"}); !ok || !strings.Contains(r.Answer, "1460000 cents") {
		t.Fatal(r)
	}
	pin, _, err := s.learnMetric(ctx, "", "MRR", "count of subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "MRR"}); !ok || !strings.Contains(r.Answer, " is 3 ") {
		t.Fatal(r)
	}
	if err := s.undoMetric(ctx, "", pin.ID); err != nil {
		t.Fatal(err)
	}
	if verdict := s.checkPersonalMetric(ctx, "", monthly); verdict != "selection_changed" {
		t.Fatal(verdict)
	}
}

func TestPersonalMetricCorrectionRequiresDirectQuestion(t *testing.T) {
	s, _, ctx := newMetricService(t)
	for _, q := range []string{"What's our MRR by plan?", "Which account has the most MRR?", "What was MRR last year?", "MRR including past due", "Show me the top 5 accounts", "And last month?", "How about Q3?"} {
		if _, _, err := s.learnMetric(ctx, "", q, "sum mrr_cents on accounts"); err == nil {
			t.Errorf("saved a single total for %q", q)
		}
	}
	for _, q := range []string{"Define revenue as you would to a customer", "When I ask for a chart, use blue", "For today only, use active subscriptions", "For Europe, count only active subscriptions"} {
		if _, _, ok := chatMetricCorrection(gjagent.Request{Instruction: q}); ok {
			t.Errorf("treated %q as a permanent metric", q)
		}
	}
	m, _, err := s.learnMetric(ctx, "", "What's our MRR by plan?", "Define MRR as sum mrr_cents on accounts")
	if err != nil || !m.Check.Generated || m.Check.Question != "What is my MRR?" {
		t.Fatalf("explicit definition: %+v %v", m, err)
	}
	if _, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "What's our MRR by plan?"}); ok {
		t.Fatal("replaced a breakdown with a single value")
	}
}

func TestPersonalMetricCountAndAmounts(t *testing.T) {
	s, _, ctx := newMetricService(t)
	for _, formula := range []string{"count active subscriptions", "count only active subscriptions", "We only count active subscriptions"} {
		m, read, err := s.learnMetric(ctx, "", "How many active subscriptions?", formula)
		if err != nil || read.Value != "1" || m.Rule.Operation != "count" {
			t.Errorf("count %q = %s %s %v", formula, m.Rule.Operation, read.Value, err)
		}
	}
	for _, formula := range []string{"count only active subscriptions", "We only count active subscriptions"} {
		m, read, err := s.learnMetric(ctx, "", "What's our MRR?", formula)
		if err != nil || read.Value != "1460000" || m.Rule.Operation != "sum" || m.Rule.Name != "MRR" {
			t.Errorf("amount %q = %s %s %s %v", formula, m.Rule.Name, m.Rule.Operation, read.Value, err)
		}
	}
}

func TestPersonalMetricNoFalsePositiveWhenTotalsCoincide(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m, _, err := s.learnMetric(ctx, "", "MRR", "sum mrr_cents on subscriptions where status = active")
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := parseMetric("MRR", "sum mrr_cents on accounts where status = active")
	if err != nil {
		t.Fatal(err)
	}
	wrong, err = s.bindMetric(ctx, wrong)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.metricBook(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	b.Active[0].Rule = wrong
	if err = s.writeMetricBook(ctx, "", b); err != nil {
		t.Fatal(err)
	}
	if got := s.checkPersonalMetric(ctx, "", m); got != "calculation_changed" {
		t.Fatalf("identical total hid a change of source: %s", got)
	}
}

func TestPersonalMetricRevisionEdit(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m, _, err := s.learnMetric(ctx, "", "What's our MRR?", "sum mrr_cents on accounts")
	if err != nil {
		t.Fatal(err)
	}
	edit := metricCommand{Action: "learn", ID: m.ID, Correction: "Define MRR as sum mrr_cents on subscriptions where status = active"}
	result, err := s.metricCommand(ctx, "", edit)
	if err != nil {
		t.Fatal(err)
	}
	row := result.(metricView)
	if row.ID == m.ID || row.Question != m.Check.Question || row.Value != "1460000 cents" || row.Unchanged {
		t.Fatalf("edited: %+v", row)
	}
	if _, err = s.metricCommand(ctx, "", edit); !errors.Is(err, errMetricConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	edit.ID = row.ID
	edit.Correction = "Define MRR as " + row.Calculation
	retry, err := s.metricCommand(ctx, "", edit)
	if err != nil || !retry.(metricView).Unchanged || retry.(metricView).ID != row.ID {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	if err = s.undoMetric(ctx, "", row.ID); err != nil {
		t.Fatal(err)
	}
	if got := s.checkPersonalMetric(ctx, "", m); got != "passed" {
		t.Fatal(got)
	}
}

func TestPersonalMetricThreadBudget(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) {
		on := true
		c.Agent.Budgets = gjagent.BudgetConfig{Enabled: &on, UserDailyTokens: 1000, RoutineDailyTokens: 300}
	})
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "unrelated", Usage: map[string]any{"prompt_tokens": 1000, "completion_tokens": 100, "llm_calls": 1}}})
	thread, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(prompt string) gjagent.Response {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": prompt})
		w := postThreadTurn(t, hs, ctx, string(data), false)
		var resp gjagent.Response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("turn: %d %s", w.Code, w.Body.String())
		}
		return resp
	}
	if r := ask("How are sales?"); r.Answer != "unrelated" {
		t.Fatal(r)
	}
	if r := ask("For MRR, use only active subscriptions."); r.Refusal == nil || r.Refusal.Code != refusalBudgetExceeded {
		t.Fatalf("budget bypass: %+v", r)
	}
	if b, err := s.metricBook(ctx, ""); err != nil || len(b.Active) != 0 {
		t.Fatalf("blocked correction saved: %+v %v", b, err)
	}
}

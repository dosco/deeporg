package serv

import (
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

func TestFluentMetricPreservesStoredChecksAndPins(t *testing.T) {
	s, _, ctx := newMetricService(t)
	m, _, err := s.learnMetric(ctx, "", "How many paid plans?", "count subscriptions where status = active and plan = pro")
	if err != nil {
		t.Fatal(err)
	}
	m.Check.Query, m.Check.Variables = m.Rule.legacyQuery()
	if verdict := s.checkPersonalMetric(ctx, "", m); verdict != "passed" {
		t.Fatalf("saved check returned %q", verdict)
	}
	link := workMetric{Formula: metricFormulaKey(m.Rule, m.Check.Query, string(m.Check.Variables))}
	if !link.matchesFormula(m.Rule) {
		t.Fatal("stored routine pin no longer matches")
	}
	different := m.Rule
	different.Filters = nil
	if link.matchesFormula(different) {
		t.Fatal("stored routine pin matched a different calculation")
	}
}

// Use separate database handles across restarts, so passing this test
// requires the selection, undo target and check to come from disk.
func openMetricStore(t *testing.T, dsn string, setup string) (*graphjinService, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if setup != "" {
		if _, err = db.Exec(setup); err != nil {
			t.Fatal(err)
		}
	}
	_, s := newSQLiteWatchServiceWithDBAndOptions(t, db, dsn, 20, func(c *Config) {

		c.Core.Threads.Enabled = true
		c.Memory.Enabled = true
	})
	if err = s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	s.setMetadataDB("")
	return s, db
}

func TestPersonalMetricBusyCommitRollsBack(t *testing.T) {
	s, _ := openMetricStore(t, "file:"+t.TempDir()+"/app.db", "CREATE TABLE invoices(id INTEGER PRIMARY KEY)")
	db, kind, _, ok := s.artifactDB()
	if !ok {
		t.Fatal("missing artifact store")
	}
	db.SetMaxOpenConns(2)
	ctx := approvalUserCtx("alice")
	b, err := s.readMetricBook(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "personal_metrics")
	query := "SELECT count(*) FROM " + table + " WHERE id = ?"
	// On a rollback-journal database the reader lets the second connection
	// insert but prevents its COMMIT. The next reader must see no change.
	reader, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	var count int
	if err := reader.QueryRowContext(ctx, query, b.key).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := s.commitMetricBook(ctx, db, kind, "", b, "new", "{}"); !isInternalStoreSQLiteBusyError(err) {
		t.Fatalf("expected a busy commit, got %v", err)
	}
	if err := db.QueryRowContext(ctx, query, b.key).Scan(&count); err != nil || count != 0 {
		t.Fatalf("uncommitted personal definitions visible: count %d, error %v", count, err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := s.writeMetricBook(ctx, "", b); err != nil {
		t.Fatal(err)
	}
}

func TestPersonalMetricRestartAndSchemaChange(t *testing.T) {
	dsn := "file:" + t.TempDir() + "/app.db"
	s, db := openMetricStore(t, dsn, `CREATE TABLE invoices (id INTEGER PRIMARY KEY, amount_cents INTEGER, status TEXT);
	INSERT INTO invoices VALUES(1,500,'paid'),(2,700,'open');`)
	ctx := approvalUserCtx("alice")
	first, _, err := s.learnMetric(ctx, "", "What is revenue?", "sum amount_cents on invoices where status = paid")
	if err != nil {
		t.Fatal(err)
	}
	latest, _, err := s.learnMetric(ctx, "", "revenue", "sum amount_cents on invoices")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, db = openMetricStore(t, dsn, "UPDATE invoices SET amount_cents=900 WHERE id=1")
	got, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "revenue"})
	if !ok || !strings.Contains(got.Answer, "1600 cents") {
		t.Fatalf("after restart: %+v", got)
	}
	if err = s.undoMetric(ctx, "", latest.ID); err != nil {
		t.Fatal(err)
	}
	if verdict := s.checkPersonalMetric(ctx, "", first); verdict != "passed" {
		t.Fatal(verdict)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ = openMetricStore(t, dsn, `ALTER TABLE invoices RENAME TO old_invoices;
	CREATE TABLE invoices (id INTEGER PRIMARY KEY, amount_cents REAL, status TEXT);
	INSERT INTO invoices SELECT * FROM old_invoices;`)
	if verdict := s.checkPersonalMetric(ctx, "", first); verdict != "blocked" {
		t.Fatalf("schema changed: %s", verdict)
	}
}

func TestPersonalMetricColumnPermissions(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) {
		for role, columns := range map[string][]string{"no_amount": {"id", "status"}, "no_status": {"id", "mrr_cents"}} {
			c.Core.Roles = append(c.Core.Roles, core.Role{Name: role})
			c.Core.Sources[0].Access.Grants = append(c.Core.Sources[0].Access.Grants, core.SourceAccessGrant{Role: role, Tables: []core.SourceAccessGrantTable{{Name: "subscriptions", Columns: columns}}})
		}
	})
	m, _, err := s.learnMetric(ctx, "", "MRR", "sum mrr_cents on subscriptions where status = active")
	if err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	for _, role := range []string{"user", "limited", "no_amount", "no_status"} {
		limited := contextWithUserRole(ctx, role)
		w := httptest.NewRecorder()
		hs.AgentMetrics(nil, nil).ServeHTTP(w, httptest.NewRequest("GET", routeAgentMetrics, nil).WithContext(limited))
		if role == "user" || role == "limited" {
			if w.Code != 200 || !strings.Contains(w.Body.String(), "subscriptions") {
				t.Errorf("visible metric %s: %s", role, w.Body.String())
			}
			continue
		}
		if w.Code != 200 || strings.Contains(w.Body.String(), "subscriptions") || !strings.Contains(w.Body.String(), "Unavailable definition") {
			t.Errorf("%s list: %s", role, w.Body.String())
		}
		if got := s.checkPersonalMetric(limited, "", m); got != "blocked" {
			t.Errorf("%s check: %s", role, got)
		}
	}
}

func TestPersonalMetricConcurrentChanges(t *testing.T) {
	s, db, ctx := newMetricService(t)
	db.SetMaxOpenConns(1)
	for _, phase := range []string{"first insert", "update"} {
		// Both callers have observed the same initial version before either writes.
		one, err := s.metricBook(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		two, err := s.metricBook(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		one.Active = []metricRevision{{ID: "one"}}
		two.Active = []metricRevision{{ID: "two"}}
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, b := range []metricBook{one, two} {
			go func(book metricBook) {
				<-start
				results <- s.writeMetricBook(context.WithoutCancel(ctx), "", book)
			}(b)
		}
		close(start)
		writes, conflicts := 0, 0
		for i := 0; i < 2; i++ {
			switch err := <-results; {
			case err == nil:
				writes++
			case errors.Is(err, errMetricConflict):
				conflicts++
			default:
				t.Errorf("%s: %v", phase, err)
			}
		}
		if writes != 1 || conflicts != 1 {
			t.Errorf("%s: %d succeeded, %d conflicts", phase, writes, conflicts)
		}
	}
}

func TestPersonalMetricRequiresActualAggregate(t *testing.T) {
	s, _ := openMetricStore(t, "file:"+t.TempDir()+"/app.db", `CREATE TABLE invoices (id INTEGER PRIMARY KEY, amount_cents INTEGER, sum_amount_cents INTEGER);
	INSERT INTO invoices VALUES(1,500,123);`)
	_, v, err := s.learnMetric(approvalUserCtx("alice"), "", "revenue", "sum amount_cents on invoices")
	if err != nil || v.Value != "500" {
		t.Fatalf("aggregate with a matching column name: %s, %v", v.Value, err)
	}
}

func TestPersonalMetricCorrectOriginalRevision(t *testing.T) {
	s, _, ctx := newMetricService(t)
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
	original, _, err := s.learnMetric(ctx, "", "", "Define monthly recurring revenue as sum mrr_cents on accounts")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	body, _ := json.Marshal(map[string]string{"thread_id": id, "instruction": "What's our MRR?"})
	w := postThreadTurn(t, hs, ctx, string(body), false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), original.ID) {
		t.Fatalf("answer: %d %s", w.Code, w.Body.String())
	}
	correction := metricCommand{Action: "learn", MessageID: id + "-00000002", Correction: "sum mrr_cents on subscriptions where status = active"}
	result, err := s.metricCommand(ctx, "", correction)
	if err != nil {
		t.Fatal(err)
	}
	edited := result.(metricView)
	if edited.Name != original.Rule.Name || edited.Value != "1460000 cents" {
		t.Errorf("correcting the acronym created a shadow definition: %+v", edited)
	}
	correction.Correction = "sum mrr_cents on subscriptions"
	if _, err = s.metricCommand(ctx, "", correction); !errors.Is(err, errMetricConflict) {
		t.Errorf("old message overwrote a newer revision: %v", err)
	}
	b, err := s.metricBook(ctx, "")
	if err != nil || len(b.Active) != 1 || b.Active[0].ID != edited.ID {
		t.Fatalf("expected one corrected definition, got %d: %v", len(b.Active), err)
	}
}

func TestPersonalMetricCorrectTeachingReply(t *testing.T) {
	s, _, ctx := newMetricService(t)
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
	thread, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	body, _ := json.Marshal(map[string]string{"thread_id": id, "instruction": "For MRR, use only active subscriptions."})
	w := postThreadTurn(t, hs, ctx, string(body), false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "1460000 cents") {
		t.Fatalf("teaching reply: %d %s", w.Code, w.Body.String())
	}
	result, err := s.metricCommand(ctx, "", metricCommand{Action: "learn", MessageID: id + "-00000002", Correction: "sum mrr_cents on accounts"})
	if err != nil || result.(metricView).Name != "MRR" || result.(metricView).Value != "1980000 cents" {
		t.Fatalf("could not correct the saved calculation: %+v, %v", result, err)
	}
}

func TestPersonalMetricNewCannotReplaceExisting(t *testing.T) {
	s, _, ctx := newMetricService(t)
	cmd := metricCommand{Action: "learn", Correction: "Define Open subscriptions as count subscriptions where status = active"}
	result, err := s.metricCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	first := result.(metricView)
	if retry, err := s.metricCommand(ctx, "", cmd); err != nil || !retry.(metricView).Unchanged || retry.(metricView).ID != first.ID {
		t.Fatalf("retry of create: %+v %v", retry, err)
	}
	cmd.Correction = "Define OPEN_subscriptions as count subscriptions"
	if _, err := s.metricCommand(ctx, "", cmd); !errors.Is(err, errMetricExists) {
		t.Fatalf("expected a duplicate name conflict, got %v", err)
	}
	b, err := s.metricBook(ctx, "")
	if err != nil || len(b.Active) != 1 || b.Active[0].ID != first.ID || len(b.Previous) != 0 {
		t.Fatalf("unexpected changes: %+v, %v", b, err)
	}
}

func TestPersonalMetricChatFollowUpRevision(t *testing.T) {
	for _, test := range []struct {
		name, savedName, correction string
		interveningEdit             bool
	}{
		{"named correction via initials", "monthly recurring revenue", "For MRR, use only active subscriptions.", false},
		{"stale implied correction", "MRR", "We only count active subscriptions.", true},
		{"stale named correction", "MRR", "For MRR, use only active subscriptions.", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, ctx := newMetricService(t)
			hs := &HttpService{}
			hs.Store(s)
			withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
			first, _, err := s.learnMetric(ctx, "", "", "Define "+test.savedName+" as sum mrr_cents on accounts")
			if err != nil {
				t.Fatal(err)
			}
			thread, err := s.createThread(ctx, threadSpec{})
			if err != nil {
				t.Fatal(err)
			}
			turn := func(prompt string) gjagent.Response {
				t.Helper()
				body, _ := json.Marshal(map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": prompt})
				w := postThreadTurn(t, hs, ctx, string(body), false)
				var resp gjagent.Response
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
					t.Fatal(w.Body.String())
				}
				return resp
			}
			if r := turn("What's our MRR?"); !strings.Contains(r.Answer, "1980000 cents") {
				t.Fatal(r.Answer)
			}
			var updated metricView
			if test.interveningEdit {
				edit, err := s.metricCommand(ctx, "", metricCommand{Action: "learn", ID: first.ID, Correction: "Define MRR as sum mrr_cents on subscriptions where status = past_due"})
				if err != nil {
					t.Fatal(err)
				}
				updated = edit.(metricView)
			}
			r := turn(test.correction)
			b, err := s.metricBook(ctx, "")
			if err != nil || len(b.Active) != 1 {
				t.Fatalf("got %d definitions, %v", len(b.Active), err)
			}
			if test.interveningEdit {
				if r.Status != gjagent.StatusNeedsClarification || b.Active[0].ID != updated.ID {
					t.Fatalf("stale chat overwrote an edit: %s", r.Answer)
				}
			} else if !strings.Contains(r.Answer, "1460000 cents") || b.Active[0].Rule.Name != test.savedName || b.Previous[b.Active[0].ID].ID != first.ID {
				t.Fatalf("incorrect revision or value: %s", r.Answer)
			}
		})
	}
}

func TestPersonalMetricLargeIntegerFilter(t *testing.T) {
	s, db, ctx := newMetricService(t)
	_, err := db.Exec("INSERT INTO accounts VALUES (9007199254740992,'active',40000),(9007199254740993,'active',75000)")
	if err != nil {
		t.Fatal(err)
	}
	m, v, err := s.learnMetric(ctx, "", "Revenue", "sum mrr_cents on accounts where id = 9007199254740993")
	if err != nil || v.Value != "75000" {
		t.Fatalf("first read %v, %v", v, err)
	}
	r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: "Revenue"})
	if !ok || !strings.Contains(r.Answer, "75000 cents") || s.checkPersonalMetric(ctx, "", m) != "passed" {
		t.Errorf("replay: %s", r.Answer)
	}
}

func TestPersonalMetricThreadAccountIsolation(t *testing.T) {
	s, _, alice := newMetricService(t)
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
	finance := context.WithValue(alice, core.IdentityVarsKey, map[string]any{"account_id": "finance"})
	sales := context.WithValue(alice, core.IdentityVarsKey, map[string]any{"account_id": "sales"})
	unscoped := context.WithValue(alice, core.IdentityVarsKey, map[string]any{})
	thread, err := s.createThread(finance, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	body, _ := json.Marshal(map[string]string{"thread_id": id, "instruction": "For MRR, use only active subscriptions."})
	w := postThreadTurn(t, hs, finance, string(body), false)
	var response threadAgentResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || !strings.Contains(response.Answer, "1460000 cents") || response.RunID == "" {
		t.Fatalf("metric turn failed: %s", w.Body.String())
	}
	messageID := id + "-00000002"
	if _, err := rateAnswer(s, finance, messageID, "up", ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		visible bool
	}{
		{"owner", finance, true},
		{"different account", sales, false},
		{"missing account", unscoped, false},
		{"admin", contextWithUserRole(approvalUserCtx("root"), "admin"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errText := threadGraphQL(t, s, tc.ctx, `query { gj_thread { id } gj_thread_message { id content } gj_thread_run { id } }`)
			if errText != "" {
				t.Fatal(errText)
			}
			for _, root := range []string{"gj_thread", "gj_thread_message", "gj_thread_run"} {
				if n := len(threadRows(t, out[root])); (n > 0) != tc.visible {
					t.Errorf("%s returned %d rows, want visible=%t", root, n, tc.visible)
				}
			}
			if _, err := s.ownedThreadStoreRow(tc.ctx, id); (err == nil) != tc.visible {
				t.Errorf("thread visibility: %v", err)
			}
			if _, err := s.runForCaller(tc.ctx, response.RunID); (err == nil) != tc.visible {
				t.Errorf("run visibility: %v", err)
			}
			if n := len(mustFeedback(t, s, tc.ctx)); (n > 0) != tc.visible {
				t.Errorf("feedback: %d, want visible=%t", n, tc.visible)
			}
			rows := queryArtifactProjection(t, s, s.applyIdentityContext(tc.ctx), `query { gj_artifacts(where: { kind: { eq: "feedback" } }) { id } }`)
			if (len(rows) > 0) != tc.visible {
				t.Errorf("feedback artifacts: %d, want visible=%t", len(rows), tc.visible)
			}
			artifacts := newArtifactControlPlane(s)
			dbRows, err := artifacts.dbArtifactRows(tc.ctx)
			if err != nil || artifactRowsContain(dbRows, messageID) != tc.visible {
				t.Errorf("stored feedback visibility, want %t: %v", tc.visible, err)
			}
			if !tc.visible {
				remove := core.ManagedMutationRoot{Input: map[string]any{"id": feedbackArtifactID("alice", messageID)}}
				if _, err := artifacts.deleteArtifact(tc.ctx, remove); err != nil || len(mustFeedback(t, s, finance)) != 1 {
					t.Fatalf("another account deleted feedback: %v", err)
				}
				if _, err := s.feedbackReport(tc.ctx, "alice", messageID); !errors.Is(err, errFeedbackMessageNotFound) {
					t.Errorf("other account can rate answer: %v", err)
				}
				if _, _, err := s.metricSource(tc.ctx, messageID); !errors.Is(err, errFeedbackMessageNotFound) {
					t.Errorf("other account can learn from answer: %v", err)
				}
			}
		})
	}
}

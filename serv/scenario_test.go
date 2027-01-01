package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func scenarioTable(c *Config) {
	c.Core.Tables = append(c.Core.Tables, core.Table{Name: "subscriptions", Source: "app", ScenarioSafe: true})
}

func scenarioArgs(id string) map[string]any {
	args := metricProposal(id)
	args["query"] = `mutation { subscriptions(where:{id:{eq:$id}}, update:{mrr_cents:$amount}) {id status mrr_cents} }`
	args["variables"] = map[string]any{"id": 2, "amount": 290000}
	args["expect"].(map[string]any)["scenarios"] = map[string]any{
		"prefer": "min",
		"options": []any{
			map[string]any{"name": "partial", "variables": args["variables"]},
			map[string]any{"name": "full", "variables": map[string]any{"id": 2, "amount": 100000}},
			map[string]any{"name": "other", "variables": map[string]any{"id": 1, "amount": 1234567}},
		}}
	return args
}

func TestScenarioApproval(t *testing.T) {
	for _, tc := range []string{"hit", "miss", "reject", "lost", "stale", "constraint", "tamper", "unavailable", "wrong_selection", "no_receipt", "untrusted"} {
		t.Run(tc, func(t *testing.T) {
			configure := scenarioTable
			if tc == "untrusted" {
				configure = func(*Config) {}
			}
			s, db, ctx, rt, m := metricOutcomeFixture(t, configure)
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			db.SetMaxOpenConns(1)
			exec := func(q string) {
				t.Helper()
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			check := func(want int) {
				t.Helper()
				var got int
				if err := db.QueryRowContext(ctx, "select mrr_cents from subscriptions where id=2").Scan(&got); err != nil || got != want {
					t.Fatal(got, want, err)
				}
			}
			if tc != "no_receipt" {
				ddl, err := core.MutationReceiptDDL("sqlite")
				if err != nil {
					t.Fatal(err)
				}
				exec(ddl)
				if err = s.gj().ReloadDatabase("app"); err != nil {
					t.Fatal(err)
				}
			}
			args := scenarioArgs(m.ID)
			options := args["expect"].(map[string]any)["scenarios"].(map[string]any)
			if tc == "constraint" {
				cap, _, err := s.learnMetric(ctx, "", "all revenue", "sum mrr_cents on subscriptions")
				if err != nil {
					t.Fatal(err)
				}
				options["constraints"] = []any{map[string]any{"metric_id": cap.ID, "op": "gte", "value": "1700000"}}
			}
			out, ap, err := rt.ProposeWrite(ctx, args)
			check(520000)
			if tc == "untrusted" {
				if err == nil || ap != nil {
					t.Fatal("unsafe comparison", out, err)
				}
				return
			}
			if err != nil || ap != nil || mapFromAny(out)["executed"] != false {
				t.Fatal(out, ap, err)
			}
			var comparison core.ScenarioReport
			if err = json.Unmarshal([]byte(mustMarshalString(mapFromAny(out)["scenarios"])), &comparison); err != nil || len(comparison.Options) != 3 || !comparison.Options[0].Eligible || comparison.Options[1].Eligible == (tc == "constraint") {
				t.Fatal(comparison, err)
			}
			if rows, err := s.listApprovals(ctx); err != nil || len(rows) != 0 {
				t.Fatal(rows, err)
			}
			options["select"] = "partial"
			options["rationale"] = "Retain revenue"
			if tc == "wrong_selection" {
				options["select"] = "full"
			}
			out, ap, err = rt.ProposeWrite(ctx, args)
			check(520000)
			if tc == "wrong_selection" || tc == "no_receipt" {
				if err == nil || ap != nil {
					t.Fatal(out, ap, err)
				}
				return
			}
			if err != nil || ap == nil {
				t.Fatal("no proposal", out, err)
			}
			history := func() *core.DecisionHistory {
				t.Helper()
				rows, err := s.listApprovals(ctx)
				if err != nil || len(rows) != 1 {
					t.Fatal(rows, err)
				}
				if strings.Contains(mustMarshalString(rows[0]), "1234567") {
					t.Fatal("losing option variables leaked")
				}
				h, _ := rows[0]["decision_history"].(*core.DecisionHistory)
				return h
			}
			if h := history(); h == nil || len(h.Events) != 1 || h.Selection != "partial" || h.Rationale != "Retain revenue" {
				t.Fatal("no pending history", h)
			}
			row, err := s.approvalRow(ctx, ap.ID)
			if err != nil {
				t.Fatal(err)
			}
			if s.scenarioHistory(approvalUserCtx("bob"), row, time.Now()) != nil || s.scenarioHistory(core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}), row, time.Now()) != nil {
				t.Fatal("another user or revoked source read history")
			}
			decision := "approve"
			switch tc {
			case "reject":
				decision = "reject"
			case "tamper":
				exec("UPDATE _graphjin_approvals SET summary_json=replace(summary_json,'Retain revenue','Other')")
			case "stale":
				exec("update subscriptions set mrr_cents=1300000 where id=1")
			case "lost":
				exec("CREATE TRIGGER lose_settlement BEFORE UPDATE ON _graphjin_approvals WHEN NEW.status='executed' BEGIN SELECT RAISE(ABORT,'lost settlement'); END")
			case "unavailable":
				if _, _, err = s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
					t.Fatal(err)
				}
			}
			result, err := s.decideApproval(context.WithValue(ctx, scenarioReasonKey{}, "customer credit"), ap.ID, decision, ap.Hash)
			if tc == "unavailable" || tc == "tamper" {
				if !errors.Is(err, errApprovalStale) || history() != nil {
					t.Fatal(result, err)
				}
				check(520000)
				return
			}
			if tc == "lost" {
				if err == nil {
					t.Fatal("settlement succeeded")
				}
				check(290000)
				exec("DROP TRIGGER lose_settlement")
				exec("update subscriptions set mrr_cents=290001 where id=2")
				result, err = s.decideApproval(ctx, ap.ID, "check_commit", ap.Hash)
				check(290001)
			}
			if err != nil {
				t.Fatal(result, err)
			}
			h := history()
			if h == nil || len(h.Events) < 2 || h.Events[1].Reason != "customer credit" {
				t.Fatal("missing reason", h)
			}
			if tc == "stale" || tc == "reject" {
				want := "failed"
				if tc == "reject" {
					want = "rejected"
				}
				if result["status"] != want || h.Events[len(h.Events)-1].Kind != want {
					t.Fatal(result, h)
				}
				check(520000)
				return
			}
			if result["status"] != "executed" || len(h.Events) != 3 || h.Events[2].Receipt == nil || h.Events[2].Kind != "committed" || h.DueAt == "" {
				t.Fatal(result, h)
			}
			if tc != "lost" {
				check(290000)
			}
			want, difference := "hit", "0"
			if tc == "miss" {
				exec("update subscriptions set mrr_cents=310000 where id=2")
				want, difference = "miss", "20000"
			}
			if tc == "lost" {
				difference = "1"
			}
			if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(3*time.Hour)); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			h = history()
			if h == nil || len(h.Events) != 4 || h.Events[3].Kind != want || h.Events[3].Difference != difference || h.Events[2].Projected != "290000" {
				t.Fatal(h)
			}
		})
	}
}

func TestWorkerOptimizesWithEvidence(t *testing.T) {
	s, db, ctx, rt, m := metricOutcomeFixture(t, scenarioTable)
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ddl + ";UPDATE subscriptions SET status='past_due' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err = s.gj().ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	scenarios := map[string]any{
		"options": []any{map[string]any{"name": "first", "variables": map[string]any{"ids": []int{1}}}, map[string]any{"name": "second", "variables": map[string]any{"ids": []int{2}}}},
		"prefer":  "min", "search": map[string]any{"combine": "ids", "max_picks": 2, "max_trials": 3, "require_best": true}}
	args := map[string]any{
		"query":     `mutation {subscriptions(where:{id:{in:$ids}},update:{status:"active"}) {id status}}`,
		"variables": map[string]any{"ids": []int{1, 2}},
		"expect":    map[string]any{"metric_id": m.ID, "op": "lte", "value": "0", "within_hours": 1, "scenarios": scenarios}}
	proof := new(proposalProof)
	delegate := context.WithValue(context.WithValue(ctx, verifiedProposalKey{}, true), proofKey{}, proof)
	read := func(query string) {
		t.Helper()
		out, err := rt.ExecuteGraphQL(context.WithValue(ctx, proposalReadsKey{}, proof), map[string]any{"query": query})
		if err != nil || len(proof.snapshot()) == 0 {
			t.Fatal(out, err)
		}
	}
	read(`query {subscriptions(where:{id:{eq:1}}){id status}}`)
	if out, ap, err := rt.ProposeWrite(delegate, args); !errors.Is(err, gjagent.ErrProposalEvidence) || ap != nil {
		t.Fatal("accepted uninvestigated second trial", out, ap, err)
	}
	read(`query {subscriptions(where:{id:{eq:2}}){id status}}`)
	// A model may explicitly supply the pair as a third option. Reject it
	// with a usable correction. The worker must resubmit the valid search.
	individual := scenarios["options"].([]any)
	scenarios["options"] = append(individual, map[string]any{"name": "both", "variables": map[string]any{"ids": []int{1, 2}}})
	if _, ap, err := rt.ProposeWrite(delegate, args); ap != nil || !errors.Is(err, core.ErrScenario) || !strings.Contains(err.Error(), "single-key options") {
		t.Fatalf("bad repair for redundant pair: %v, approval %v", err, ap)
	}
	scenarios["options"] = individual
	out, ap, err := rt.ProposeWrite(delegate, args)
	if err != nil || ap != nil || !strings.Contains(mustMarshalString(out), `"best":"first+second"`) {
		t.Fatal(out, ap, err)
	}
	scenarios["select"], scenarios["rationale"] = "first+second", "Reconciled both accounts"
	out, ap, err = rt.ProposeWrite(delegate, args)
	if err != nil || ap == nil {
		t.Fatal(out, ap, err)
	}
	if _, err = s.decideApproval(withAgentCaller(ctx), ap.ID, "approve", ap.Hash); err == nil {
		t.Fatal("worker approved a scenario")
	}
	hs := &HttpService{}
	hs.Store(s)
	request := func(c context.Context, method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, routeAgentApprovals+"/"+ap.ID, strings.NewReader(body)).WithContext(c)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		hs.AgentApprovals(nil, nil).ServeHTTP(res, req)
		return res
	}
	if v := request(approvalUserCtx("bob"), "GET", ""); v.Code == 200 || strings.Contains(v.Body.String(), "Reconciled") {
		t.Fatal(v.Code, v.Body.String())
	}
	if v := request(ctx, "GET", ""); v.Code != 200 || !strings.Contains(v.Body.String(), "Reconciled") {
		t.Fatal(v.Code, v.Body.String())
	}
	if v := request(ctx, "POST", mustMarshalString(map[string]any{"decision": "approve", "hash": ap.Hash, "decision_reason": "matched receipts"})); v.Code != 200 {
		t.Fatal(v.Code, v.Body.String())
	}
	if v := request(ctx, "GET", ""); v.Code != 200 || !strings.Contains(v.Body.String(), "matched receipts") || !strings.Contains(v.Body.String(), `"kind":"committed"`) {
		t.Fatal(v.Code, v.Body.String())
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM subscriptions WHERE status='active'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	out, err = rt.ExecuteGraphQL(ctx, map[string]any{"query": `query {gj_approval {id decision_history}}`})
	if err != nil || !strings.Contains(mustMarshalString(out), "first+second") || strings.Contains(mustMarshalString(out), "metric_expectation") {
		t.Fatal(out, err)
	}
}

func TestScenarioInputsFailClosed(t *testing.T) {
	s, _, ctx, rt, m := metricOutcomeFixture(t, scenarioTable)
	for _, name := range []string{"missing_revision", "empty", "unknown", "no_reason", "bad_threshold", "duplicate", "bad_preference", "malformed", "goal"} {
		args := scenarioArgs(m.ID)
		exp := args["expect"].(map[string]any)
		spec := exp["scenarios"].(map[string]any)
		switch name {
		case "missing_revision":
			delete(exp, "metric_id")
		case "empty":
			spec["options"] = []any{}
		case "unknown":
			spec["executed"] = true
		case "no_reason":
			spec["select"] = "partial"
		case "bad_threshold":
			exp["value"] = "1.2"
		case "duplicate":
			spec["constraints"] = []any{map[string]any{"metric_id": m.ID, "op": "lte", "value": "1200"}}
		case "bad_preference":
			spec["prefer"] = "cheaper"
		case "malformed":
			exp["scenarios"] = nil
		case "goal":
			if _, _, _, err := s.prepareChangeExpectation(ctx, "", exp, true); err == nil {
				t.Fatal(name)
			}
			continue
		}
		if out, ap, err := rt.ProposeWrite(ctx, args); err == nil || ap != nil {
			t.Fatal(name, out, ap, err)
		}
	}
	if rows, err := s.listApprovals(ctx); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

// Exercise the worker payload printed in both the embedded and extended
// guides. Concurrent decisions must record only the winning owner's reason.
func TestScenarioDocumentationAndDecisionRace(t *testing.T) {
	s, db, ctx, rt, m := metricOutcomeFixture(t, scenarioTable)
	revenue, _, err := s.learnMetric(ctx, "", "all revenue", "sum mrr_cents on subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err := s.gj().ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	var args map[string]any
	for _, path := range []string{"../core/DATA_OPERATIONS.md", "../docs/SCENARIOS.md"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, found := strings.Cut(string(b), `"metric_id":"OVERDUE_REVISION"`)
		if !found {
			t.Fatal(path)
		}
		start := strings.LastIndex(string(b)[:len(b)-len(rest)], "\n{\n")
		stop := strings.Index(rest, "\n}\n")
		if start < 0 || stop < 0 {
			t.Fatal("worker example missing", path)
		}
		payload := strings.NewReplacer("OVERDUE_REVISION", m.ID, "REVENUE_REVISION", revenue.ID).Replace(string(b)[start : len(b)-len(rest)+stop+2])
		args = nil
		if err := json.Unmarshal([]byte(payload), &args); err != nil {
			t.Fatal(path, err)
		}
		out, ap, err := rt.ProposeWrite(ctx, args)
		if err != nil || ap != nil || !strings.Contains(mustMarshalString(out), `"best":"partial"`) {
			t.Fatal(path, out, ap, err)
		}
	}
	spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
	spec["select"] = "partial"
	spec["rationale"] = "Verified credit memo"
	_, ap, err := rt.ProposeWrite(ctx, args)
	if err != nil || ap == nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	type result struct {
		action string
		err    error
	}
	done := make(chan result, 2)
	for _, action := range []string{"approve", "reject"} {
		go func() {
			<-ready
			_, err := s.decideApproval(context.WithValue(ctx, scenarioReasonKey{}, action+" note"), ap.ID, action, ap.Hash)
			done <- result{action, err}
		}()
	}
	close(ready)
	a, b := <-done, <-done
	if (a.err == nil) == (b.err == nil) {
		t.Fatal(a, b)
	}
	if a.err != nil {
		a = b
	}
	row, err := s.approvalRow(ctx, ap.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := s.scenarioHistory(ctx, row, time.Now())
	if h == nil || len(h.Events) < 2 || h.Events[1].Reason != a.action+" note" {
		t.Fatal(h)
	}
	var amount int
	if err = db.QueryRow("select mrr_cents from subscriptions where id=2").Scan(&amount); err != nil {
		t.Fatal(err)
	}
	if a.action == "approve" && (row["status"] != "executed" || amount != 290000) || a.action == "reject" && (row["status"] != "rejected" || amount != 520000) {
		t.Fatal(row["status"], amount, a)
	}
}

func TestScenarioWorkerDiscovery(t *testing.T) {
	s, _, ctx, rt, _ := metricOutcomeFixture(t, scenarioTable)
	const id = "help:gj_approval"
	worker := withAgentCaller(ctx)
	for _, c := range []context.Context{worker, ctx, withAgentCaller(context.Background()), worker} {
		snap, err := rt.agentCatalogSnapshot(c)
		if err != nil {
			t.Fatal(err)
		}
		_, visible := snap.Card(id)
		if visible != (c == worker) {
			t.Fatalf("unexpected decision history visibility %t", visible)
		}
	}
	p := s.agentCapabilityProfile(ctx)
	if p == nil || !slices.Contains(p.AvailableSystemRoots, approvalsRootTable) {
		t.Fatal("owner cannot discover decision history")
	}
	out, err := rt.QueryCatalog(worker, map[string]any{"id": id})
	if err != nil || !strings.Contains(mustMarshalString(out), "decision_history") {
		t.Fatal("missing history example", err, out)
	}
	if _, err = rt.ExecuteGraphQL(worker, map[string]any{"query": decisionHistoryView.Example, "variables": map[string]any{"id": "no_such_decision"}}); err != nil {
		t.Fatal(err)
	}
	if s.canDiscoverDecisionHistory(context.Background()) || s.canDiscoverDecisionHistory(context.WithValue(worker, accessHistoryWorkerKey{}, "other")) {
		t.Fatal("advertised approvals outside an ordinary signed-in worker")
	}
}

// A near match must never silently select another business rule. Replay a
// single-character error observed in a live secondary constraint.
func TestScenarioExactMetricReference(t *testing.T) {
	s, db, ctx, rt, overdue := metricOutcomeFixture(t, scenarioTable)
	all, _, err := s.learnMetric(ctx, "", "all revenue", "sum mrr_cents on subscriptions")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err = s.gj().ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	args := scenarioArgs(overdue.ID)
	spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
	wrong := []byte(all.ID)
	if wrong[3] == 'f' {
		wrong[3] = 'd'
	} else {
		wrong[3] = 'f'
	}
	c := map[string]any{"metric_id": string(wrong), "op": "gte", "value": "1700000"}
	spec["constraints"] = []any{c}
	if _, a, err := rt.ProposeWrite(ctx, args); err != errMetricUnavailable || a != nil {
		t.Fatal("invalid reference", a, err)
	}
	c["metric_id"] = all.ID
	out, a, err := rt.ProposeWrite(ctx, args)
	report, ok := mapFromAny(out)["scenarios"].(core.ScenarioReport)
	if err != nil || a != nil || !ok || !report.Complete || !report.Options[0].Eligible || report.Options[1].Eligible {
		t.Fatal("exact reference", out, a, err)
	}
	var n int
	if err = db.QueryRowContext(ctx, "SELECT mrr_cents FROM subscriptions WHERE id=2").Scan(&n); err != nil || n != 520000 {
		t.Fatal(n, err)
	}
	if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 {
		t.Fatal(approvals, err)
	}
}

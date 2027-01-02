package serv

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func comparisonFixture(t *testing.T, d scenarioDomain, ids string) (context.Context, *comparisonRuntime, map[string]any) {
	t.Helper()
	s, _, ctx := d.fixture(t, false)
	saved := d.metrics(t, s, ctx)
	cfg := agentConfigFromService(s.conf())
	cfg.HeldWritesOnly = true
	base, err := newServiceAgentRuntime(s, cfg)
	if err != nil {
		t.Fatal(err)
	}
	rt := base.(*serviceAgentRuntime)
	ctx = context.WithValue(withAgentCaller(ctx), comparisonChatKey{}, true)
	q := fmt.Sprintf("query {%s(where:{id:{in:[%s]}}){%s}}", d.table, ids, d.fields)
	ctx, _ = verifiedScenarioPrompt(t, ctx, rt, d.table, q, "")
	catalog, err := s.comparisonCatalog(ctx, "", proofFrom(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.metrics) != 2 || catalog.revisions["m1"] != saved[0].ID || catalog.revisions["m2"] != saved[1].ID {
		t.Fatalf("wrong measures %+v", catalog)
	}
	for i, metric := range catalog.metrics {
		filters := saved[i].Rule.Filters
		if len(filters) == 0 || mustMarshalString(metric.StoredFilters) != mustMarshalString(filters) {
			t.Fatal("missing exact stored filter values")
		}
	}
	op := func(m domainMeasure) string {
		if m.bound == "at_least" {
			return "gte"
		}
		return "lte"
	}
	args := map[string]any{
		"query": d.mutation, "variables": map[string]any{"id": 1},
		"expect": map[string]any{"metric_id": "m1", "op": op(d.primary), "value": d.primary.target,
			"scenarios": map[string]any{"prefer": d.prefer,
				"constraints": []any{map[string]any{"metric_id": "m2", "op": op(d.limit), "value": d.limit.target}},
				"options":     []any{map[string]any{"name": "one", "variables": map[string]any{"id": 1}}, map[string]any{"name": "two", "variables": map[string]any{"id": 2}}}}}}
	return ctx, &comparisonRuntime{serviceAgentRuntime: rt, catalog: catalog}, args
}

func TestLeadScenarioComparison(t *testing.T) {
	for _, d := range scenarioDomains {
		t.Run(d.name, func(t *testing.T) {
			ctx, rt, args := comparisonFixture(t, d, "1,2")
			out, approval, err := rt.ProposeWrite(ctx, args)
			if err != nil || approval != nil || rt.report == nil || mapFromAny(out)["executed"] != false || mapFromAny(out)["approval_created"] != false {
				t.Fatalf("unexpected comparison %v %v %v", err, out, approval)
			}
			d.checkReport(t, *rt.report, [2]string{"m1", "m2"})
			if got := mustMarshalString(rt.details["winning_record"]); got != fmt.Sprintf(`{"id":%d}`, d.winner) {
				t.Fatal(got)
			}
			if strings.Contains(mustMarshalString(rt.details["measures"]), " where ") || strings.Contains(mustMarshalString(rt.details), "stored_filters") {
				t.Fatal("returned private filters")
			}
			for _, id := range rt.catalog.revisions {
				if strings.Contains(mustMarshalString(out), id) || strings.Contains(mustMarshalString(rt.catalog.metrics), id) {
					t.Fatal("exposed a revision")
				}
			}
			if _, err := rt.ExecuteGraphQL(ctx, args); err == nil {
				t.Fatal("ran template directly")
			}
		})
	}
}

func TestLeadScenarioRejectsUnsafeRequests(t *testing.T) {
	for _, name := range []string{"no_evidence", "missing_row", "other_schema", "missing_chat", "unknown_revision", "ordinary_write", "goal", "delete", "submit", "monitor", "namespace", "wrong_owner", "stale_metric", "wrong_table", "duplicate"} {
		t.Run(name, func(t *testing.T) {
			ids := "1,2"
			if name == "missing_row" {
				ids = "1"
			}
			ctx, rt, args := comparisonFixture(t, scenarioDomains[0], ids)
			exp := args["expect"].(map[string]any)
			spec := exp["scenarios"].(map[string]any)
			switch name {
			case "no_evidence":
				ctx = context.WithValue(ctx, proofKey{}, new(proposalProof))
			case "other_schema":
				// The same table, key and values under another schema
				// cannot prove the row chosen for a trial.
				proofFrom(ctx).reads[0].Schema = "other"
			case "missing_chat":
				ctx = context.WithValue(ctx, comparisonChatKey{}, false)
			case "unknown_revision":
				exp["metric_id"] = rt.catalog.revisions["m1"]
			case "ordinary_write":
				delete(args, "expect")
			case "goal":
				args["propose_goal"] = true
			case "delete":
				args["query"] = "mutation {review_tasks(where:{id:{eq:$id}},delete:true){id}}"
			case "submit":
				spec["select"] = "one"
				spec["rationale"] = "pretend"
			case "monitor":
				spec["monitor"] = map[string]any{"checks": 3, "recover": true}
			case "namespace":
				args["namespace"] = "other"
			case "wrong_owner":
				ctx = context.WithValue(context.WithValue(withAgentCaller(approvalUserCtx("bob")), comparisonChatKey{}, true), proofKey{}, proofFrom(ctx))
			case "stale_metric":
				if _, _, err := rt.service.learnMetric(ctx, "", "assigned pages", "sum pages on review_tasks where reviewer = unassigned"); err != nil {
					t.Fatal(err)
				}
			case "wrong_table":
				args["query"] = scenarioDomains[1].mutation
			case "duplicate":
				exp["metric_id"] = "m2"
			}
			out, a, err := rt.ProposeWrite(ctx, args)
			if err == nil || a != nil || out != nil || rt.report != nil {
				t.Fatalf("should refuse, got %v %v %v", out, a, err)
			}
			if (name == "missing_row" || name == "other_schema") && !errors.Is(err, gjagent.ErrProposalEvidence) {
				t.Fatal(err)
			}
		})
	}
}

func TestLeadScenarioMetricScope(t *testing.T) {
	ctx, rt, _ := comparisonFixture(t, scenarioDomains[0], "1,2")
	proof := proofFrom(ctx)
	if _, _, err := rt.service.learnMetric(ctx, "", "other table", "sum mrr_cents on subscriptions"); err != nil {
		t.Fatal(err)
	}
	if catalog, err := rt.service.comparisonCatalog(ctx, "", proof); err != nil || len(catalog.metrics) != 2 {
		t.Fatalf("%+v %v", catalog, err)
	}
	// A second read for just the favorite should never hide the earlier
	// list. Evidence belonging to a different scope cannot inflate it.
	reads := proof.snapshot()
	narrow, other := reads[0], reads[0]
	narrow.Rows = narrow.Rows[:1]
	other.Scope = "unrelated"
	other.Rows = []string{"x", "y", "z"}
	proof.add(narrow, other)
	catalog, err := rt.service.comparisonCatalog(ctx, "", proof)
	if err != nil || len(catalog.metrics) != 2 {
		t.Fatal(err)
	}
	for _, m := range catalog.metrics {
		if m.LargestRead != 2 || strings.Contains(mustMarshalString(m), narrow.Rows[0]) {
			t.Fatal(m)
		}
	}
	for _, test := range []struct {
		name string
		ctx  context.Context
		ns   string
		p    *proposalProof
	}{
		{"owner", approvalUserCtx("bob"), "", proof},
		{"namespace", ctx, "unrelated", proof},
		{"absent", ctx, "", nil},
		{"schema", ctx, "", &proposalProof{reads: []proposalRead{{Scope: proof.reads[0].Scope, Schema: "other", Rows: []string{"other"}}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if c, err := rt.service.comparisonCatalog(test.ctx, test.ns, test.p); err == nil || len(c.metrics) > 0 {
				t.Fatalf("leaked definitions: %+v", c)
			}
		})
	}
}

func TestLeadScenarioRequirePrivateInteractiveChat(t *testing.T) {
	ctx, rt, _ := comparisonFixture(t, scenarioDomains[1], "1,2")
	lead := leadRunner{service: rt.service, conf: agentConfigFromService(rt.service.conf())}
	if !lead.comparisonsEnabled(ctx, gjagent.Request{}) {
		t.Fatal("missing private comparison")
	}
	for _, v := range []gjagent.Request{
		{TaskID: "task"}, {DocumentSelection: &gjagent.DocumentSelection{}}, {PermissionHistory: true}, {OutcomeMiss: true}, {Context: map[string]any{"comparison": true}},
	} {
		if lead.comparisonsEnabled(ctx, v) {
			t.Fatal("leaked private metrics into another surface")
		}
	}
	for _, c := range []context.Context{
		context.WithValue(ctx, comparisonChatKey{}, false),
		withRunOrigin(ctx, runOrigin{Origin: "watch"}),
		withRunOrigin(ctx, runOrigin{Profile: "other"}),
		withRunOrigin(ctx, runOrigin{RunAsID: "other"}),
		withRunOrigin(ctx, runOrigin{DelegatedBy: "other"}),
	} {
		if lead.comparisonsEnabled(c, gjagent.Request{}) {
			t.Fatal("leaked private metrics to another caller")
		}
	}
	for _, change := range []func(*gjagent.Config){
		func(c *gjagent.Config) { c.ReadOnly = true },
		func(c *gjagent.Config) { c.HeldWritesOnly = true },
		func(c *gjagent.Config) { c.WriteApproval = gjagent.WriteApprovalOff },
	} {
		lr := lead
		change(&lr.conf)
		if lr.comparisonsEnabled(ctx, gjagent.Request{}) {
			t.Fatal("wrong write policy")
		}
	}
}

func TestLeadScenarioOnlyUsesAddressedProof(t *testing.T) {
	d := scenarioDomains[3]
	ctx, rt, args := comparisonFixture(t, d, "1")
	other, _ := verifiedScenarioPrompt(t, ctx, rt.serviceAgentRuntime, d.table, "query {ledger_entries(where:{id:{eq:2}}){id matched cents}}", "")
	var inv investigationReads
	inv.answered(2, proofFrom(other).snapshot())
	inv.answered(1, proofFrom(ctx).snapshot())
	for _, id := range []int{1, 2, 3} {
		single := context.WithValue(ctx, proofKey{}, inv.proofFor(id))
		if _, _, err := rt.ProposeWrite(single, args); !errors.Is(err, gjagent.ErrProposalEvidence) {
			t.Fatalf("used another worker's evidence %d: %v", id, err)
		}
	}
	// Both trials would pass if an implementation accidentally used the
	// turn-wide proposal proof.
	if _, _, err := rt.ProposeWrite(context.WithValue(ctx, proofKey{}, inv.proof()), args); err != nil {
		t.Fatal(err)
	}
}

func TestLeadScenarioRequiresReport(t *testing.T) {
	ctx, rt, _ := comparisonFixture(t, scenarioDomains[2], "1,2")
	fake := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Lot 2", Data: map[string]any{"scenarios": "claimed"}}}
	w := comparisonWorker{fake, rt}
	if _, err := w.Run(ctx, gjagent.Request{}); err == nil {
		t.Fatal("accepted a worker-supplied comparison")
	}
}

func TestLeadScenarioIntegerBounds(t *testing.T) {
	d := scenarioDomains[1]
	ctx, rt, args := comparisonFixture(t, d, "1,2")
	exp := args["expect"].(map[string]any)
	spec := exp["scenarios"].(map[string]any)
	secondary := spec["constraints"].([]any)[0].(map[string]any)
	exp["value"] = 10000
	secondary["value"] = 10000
	if _, a, err := rt.ProposeWrite(ctx, args); err != nil || a != nil {
		t.Fatal(a, err)
	}
	d.checkReport(t, *rt.report, [2]string{"m1", "m2"})
	for _, v := range []any{1.5, "1e3", "", nil, true, []string{"10000"}} {
		secondary["value"] = v
		if _, _, err := rt.ProposeWrite(ctx, args); err == nil {
			t.Fatal(v)
		}
	}
	secondary["value"] = 10000
	secondary["unknown"] = true
	if _, _, err := rt.ProposeWrite(ctx, args); err == nil {
		t.Fatal("allowed an unknown constraint field")
	}
}

func TestLeadScenarioQuestions(t *testing.T) {
	for _, d := range scenarioDomains {
		q := strings.ToLower(d.leadQuestion())
		if leadDomainQuestions[d.name] == "" || !strings.Contains(q, strings.ToLower(d.noun)) {
			t.Fatal(d.name)
		}
		for _, forbidden := range []string{d.table, "metric_id", "revision", "compare_scenarios", "graphql", "ask_graphjin", "go:", "unassigned'", "reply_to", "verified", "id 1", "id 2", "keep_open"} {
			if strings.Contains(q, forbidden) {
				t.Errorf("%s supplied implementation detail %q", d.name, forbidden)
			}
		}
	}
}

func TestLeadScenarioDistinguishesAdjacentKeys(t *testing.T) {
	d := scenarioDomains[0]
	d.seed += `INSERT INTO review_tasks VALUES (9007199254740992,'unassigned',40,190),(9007199254740993,'unassigned',40,190);`
	ctx, rt, args := comparisonFixture(t, d, "9007199254740993,2")
	// Both records are visible. Only the odd key was actually investigated.
	trial := args["expect"].(map[string]any)["scenarios"].(map[string]any)["options"].([]any)[0].(map[string]any)["variables"].(map[string]any)
	const adjacent = int64(9007199254740992)
	args["variables"].(map[string]any)["id"] = adjacent
	trial["id"] = adjacent
	if _, _, err := rt.ProposeWrite(ctx, args); !errors.Is(err, gjagent.ErrProposalEvidence) {
		t.Fatalf("trial on adjacent unobserved key: %v", err)
	}
	trial["id"] = adjacent + 1
	args["variables"].(map[string]any)["id"] = adjacent + 1
	if _, _, err := rt.ProposeWrite(ctx, args); err != nil {
		t.Fatalf("trial on exact observed key: %v", err)
	}
}

func TestLeadScenarioRequiresOneSnapshot(t *testing.T) {
	d := scenarioDomains[1]
	ctx, rt, args := comparisonFixture(t, d, "1,2")
	spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
	options := spec["options"].([]any)
	spec["options"] = options[:1]
	if _, _, err := rt.ProposeWrite(ctx, args); err != nil || rt.report == nil || rt.report.Best != "one" {
		t.Fatal("expected a valid single-option trial", err)
	}
	args["variables"] = map[string]any{"id": 2}
	spec["options"] = options[1:]
	if _, _, err := rt.ProposeWrite(ctx, args); err == nil || !strings.Contains(err.Error(), "together") || rt.report != nil || rt.details != nil {
		t.Fatalf("replaced or reused the earlier trial: %v %+v", err, rt.report)
	}
	spec["options"] = options[:1]
	if _, _, err := rt.ProposeWrite(ctx, args); err == nil || rt.report != nil {
		t.Fatal("only the first half of a split comparison was replayed")
	}
	spec["options"] = []any{options[1], options[0]}
	if _, _, err := rt.ProposeWrite(ctx, args); err != nil || rt.report == nil {
		t.Fatal("failed to compare the two options together", err)
	}
	d.checkReport(t, *rt.report, [2]string{"m1", "m2"})
	delete(args, "expect")
	if _, _, err := rt.ProposeWrite(ctx, args); err == nil || rt.report != nil || rt.details != nil {
		t.Fatal("stale comparison after failed correction")
	}
}

func TestLeadScenarioCannotSwapLiteralTarget(t *testing.T) {
	d := scenarioDomains[1]
	ctx, rt, args := comparisonFixture(t, d, "1,2")
	spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
	spec["options"] = []any{map[string]any{"name": "move", "variables": map[string]any{"shift": 1}}}
	args["variables"] = map[string]any{"shift": 1}
	trial := func(id string) error {
		args["query"] = strings.NewReplacer("$id", id, "shift_no:1", "shift_no:$shift").Replace(d.mutation)
		_, _, err := rt.ProposeWrite(ctx, args)
		return err
	}
	if err := trial("1"); err != nil || rt.report == nil || rt.report.Best != "move" {
		t.Fatal(err, rt.report)
	}
	if err := trial("2"); err == nil || rt.report != nil || rt.details != nil {
		t.Fatal("replaced the first target by changing a literal")
	}
}

func TestLeadScenarioRefusesPartialSearch(t *testing.T) {
	d := scenarioDomains[1]
	ctx, rt, args := comparisonFixture(t, d, "1,2")
	spec := args["expect"].(map[string]any)["scenarios"].(map[string]any)
	options := spec["options"].([]any)
	for i, opt := range options {
		opt.(map[string]any)["variables"] = map[string]any{"ids": []int{i + 1}}
	}
	args["variables"] = map[string]any{"ids": []int{1}}
	args["query"] = strings.Replace(d.mutation, "eq:$id", "in:$ids", 1)
	spec["search"] = map[string]any{"combine": "ids", "max_picks": 1, "max_trials": 1}
	out, a, err := rt.ProposeWrite(ctx, args)
	if err == nil || !strings.Contains(err.Error(), "incomplete") || out != nil || a != nil || rt.report != nil || rt.details != nil {
		t.Fatalf("partial report: %v %+v", err, out)
	}
	spec["search"].(map[string]any)["max_trials"] = 2
	if _, _, err := rt.ProposeWrite(ctx, args); err != nil || rt.report == nil || !rt.report.Complete {
		t.Fatalf("could not complete search: %v", err)
	}
}

func TestLeadScenarioUsesDistinctOptionNames(t *testing.T) {
	d := scenarioDomains[2]
	ctx, rt, args := comparisonFixture(t, d, "1,2")
	opts := args["expect"].(map[string]any)["scenarios"].(map[string]any)["options"].([]any)
	opts[0].(map[string]any)["name"] = "Lot 1"
	opts[1].(map[string]any)["name"] = "Lot 2"
	if _, _, err := rt.ProposeWrite(ctx, args); err != nil || rt.report == nil || rt.report.Best != "Lot_2" {
		t.Fatal(err, rt.report)
	}
	d.checkReport(t, *rt.report, [2]string{"m1", "m2"})
	for _, invalid := range []string{"Lot_1", "  ", "baseline", "bad*name"} {
		opts[1].(map[string]any)["name"] = invalid
		if _, _, err := rt.ProposeWrite(ctx, args); err == nil || rt.report != nil || rt.details != nil {
			t.Fatalf("accepted invalid name %q", invalid)
		}
	}
}

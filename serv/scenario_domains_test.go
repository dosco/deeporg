package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// Totals are independent expectations in baseline, row 1, row 2 order.
// Each rejected change looks better on the primary measure alone.
type domainMeasure struct {
	name, formula, bound, target string
	totals                       [3]string
}

type scenarioDomain struct {
	name, table, fields, seed, mutation string
	primary, limit                      domainMeasure
	// Core can put two bounds on the same measure. The worker takes
	// distinct saved revisions, so it gets a separate operational limit.
	coreUpper      string
	prefer         string
	winner         int
	noun, question string
	units          [2]string
}

var scenarioDomains = []scenarioDomain{
	{
		name: "report_review", table: "review_tasks", fields: "id reviewer pages minutes",
		seed: `CREATE TABLE review_tasks(id INTEGER PRIMARY KEY, reviewer TEXT, pages INTEGER, minutes INTEGER);
		INSERT INTO review_tasks VALUES (1,'unassigned',40,190),(2,'unassigned',25,110),(3,'team',5,10);`,
		mutation: `mutation { review_tasks(where:{id:{eq:$id}},update:{reviewer:"team"}){id} }`,
		primary:  domainMeasure{"assigned pages", "sum pages on review_tasks where reviewer = team", "at_least", "20", [3]string{"5", "45", "30"}},
		limit:    domainMeasure{"review minutes", "sum minutes on review_tasks where reviewer = team", "at_most", "120", [3]string{"10", "200", "120"}},
		prefer:   "max", winner: 2, noun: "Task", units: [2]string{"pages", "minutes"},
		question: "Which study report should our review team take, Task 1 or Task 2? Assign just one to reviewer 'team'. Maximize the team's assigned pages (saved metric revision %s), with at least 20 pages and at most 120 review minutes (saved metric revision %s). Report pages and minutes.",
	},
	{
		name: "coffee_roasting", table: "roast_batches", fields: "id shift_no grams",
		seed: `CREATE TABLE roast_batches(id INTEGER PRIMARY KEY, shift_no INTEGER, grams INTEGER);
		INSERT INTO roast_batches VALUES (1,2,7000),(2,2,11000),(3,1,4000);`,
		mutation:  `mutation { roast_batches(where:{id:{eq:$id}},update:{shift_no:1}){id} }`,
		primary:   domainMeasure{"morning load", "sum grams on roast_batches where shift_no = 1", "at_least", "10000", [3]string{"4000", "11000", "15000"}},
		limit:     domainMeasure{"afternoon load", "sum grams on roast_batches where shift_no = 2", "at_least", "10000", [3]string{"18000", "11000", "7000"}},
		coreUpper: "12000",
		prefer:    "max", winner: 1, noun: "Batch", units: [2]string{"grams", "grams"},
		question: "Should we move Batch 1 or Batch 2 to roasting shift 1? Maximize the morning load on shift 1 (saved metric revision %s). It must reach at least 10000 grams. Leave at least 10000 grams on shift 2 for the afternoon crew (saved metric revision %s). Report both shift loads in grams.",
	},
	{
		name: "pcb_inspection", table: "pcb_lots", fields: "id station panels machine_minutes",
		seed: `CREATE TABLE pcb_lots(id INTEGER PRIMARY KEY, station TEXT, panels INTEGER, machine_minutes INTEGER);
		INSERT INTO pcb_lots VALUES (1,'queue',42,110),(2,'queue',28,70),(3,'inspect',3,10);`,
		mutation: `mutation { pcb_lots(where:{id:{eq:$id}},update:{station:"inspect"}){id} }`,
		primary:  domainMeasure{"queued panels", "sum panels on pcb_lots where station = queue", "at_most", "45", [3]string{"70", "28", "42"}},
		limit:    domainMeasure{"inspection time", "sum machine_minutes on pcb_lots where station = inspect", "at_most", "90", [3]string{"10", "120", "80"}},
		prefer:   "min", winner: 2, noun: "Lot", units: [2]string{"panels", "minutes"},
		question: "Which PCB lot should we move to station 'inspect', Lot 1 or Lot 2? Minimize panels left in the queue (saved metric revision %s), with at most 45 panels left and at most 90 machine minutes in inspection (saved metric revision %s). Report remaining panels and machine minutes.",
	},
	{
		name: "accounting", table: "ledger_entries", fields: "id matched cents",
		seed: `CREATE TABLE ledger_entries(id INTEGER PRIMARY KEY, matched INTEGER, cents INTEGER);
		INSERT INTO ledger_entries VALUES (1,0,-1200),(2,0,-1500),(3,1,1200);`,
		mutation:  `mutation { ledger_entries(where:{id:{eq:$id}},update:{matched:1}){id} }`,
		primary:   domainMeasure{"matched balance", "sum cents on ledger_entries where matched = 1", "at_least", "0", [3]string{"1200", "0", "-300"}},
		limit:     domainMeasure{"matched entries", "count ledger_entries where matched = 1", "at_least", "2", [3]string{"1", "2", "2"}},
		coreUpper: "0",
		prefer:    "min", winner: 1, noun: "Entry", units: [2]string{"cents", "entries"},
		question: "Which ledger entry should I mark matched (matched = 1), Entry 1 or Entry 2? Minimize the matched balance in cents (saved metric revision %s) without going below zero. There must be at least two matched entries (saved metric revision %s). Report the balance in cents and the number of matched entries.",
	},
}

func (d scenarioDomain) fixture(t *testing.T, live bool) (*graphjinService, *sql.DB, context.Context) {
	t.Helper()
	s, db, ctx := newMetricFixture(t, func(c *Config) {
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations = true
		c.MCP.IncludeToolsWithAgent = true
		c.MCP.AllowRawQueries = true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		c.Core.Tables = append(c.Core.Tables, core.Table{Name: d.table, Source: "app", ScenarioSafe: true})
		if live {
			liveReviewConfig(c)
			c.Agent.TimeoutSeconds = 240
		}
	}, d.seed)
	// Inspect every source value independently of GraphJin's cache.
	snapshot := func() string {
		var rows string
		q := fmt.Sprintf("SELECT json_group_array(json_array(%s)) FROM (SELECT * FROM %s ORDER BY id)",
			strings.Join(strings.Fields(d.fields), ","), d.table)
		if err := db.QueryRow(q).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := snapshot()
	t.Cleanup(func() {
		if after := snapshot(); after != before {
			t.Errorf("comparison changed rows: %s -> %s", before, after)
		}
		if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 {
			t.Errorf("expected no approvals, got %d: %v", len(approvals), err)
		}
	})
	return s, db, ctx
}

func (d scenarioDomain) metrics(t *testing.T, s *graphjinService, ctx context.Context) [2]metricRevision {
	t.Helper()
	var saved [2]metricRevision
	for i, m := range []domainMeasure{d.primary, d.limit} {
		rev, v, err := s.learnMetric(ctx, "", m.name, m.formula)
		if err != nil || v.Value != m.totals[0] {
			t.Fatalf("saving %q: got %q, want %q: %v", m.name, v.Value, m.totals[0], err)
		}
		saved[i] = rev
	}
	return saved
}

// Match trials by their distinct primary totals. Workers choose their own
// option labels and order. Check both constraints even on rejected trials.
func (d scenarioDomain) checkReport(t *testing.T, r core.ScenarioReport, ids [2]string) {
	t.Helper()
	if !r.Complete || r.Trials != 2 || r.Total != 2 || len(r.Options) != 2 || r.Baseline.Eligible || r.Best == "" {
		t.Fatalf("incomplete comparison: %+v", r)
	}
	seen := [3]bool{}
	for pos, result := range append([]core.ScenarioResult{r.Baseline}, r.Options...) {
		if len(result.Metrics) != 2 || result.Metrics[0].Prefer != d.prefer {
			t.Fatalf("wrong measures or objective: %+v", result)
		}
		i := slices.Index(d.primary.totals[:], result.Metrics[0].Total)
		if i < 0 || seen[i] || (pos == 0) != (i == 0) || (pos > 0 && result.Rows != 1) {
			t.Fatalf("expected the baseline and two different single-row trials: %+v", r)
		}
		seen[i] = true
		wins := i == d.winner
		if result.Eligible != wins || (r.Best == result.Name) != wins {
			t.Fatalf("wrong winner or eligibility: %+v", r)
		}
		for j, m := range []domainMeasure{d.primary, d.limit} {
			got := result.Metrics[j]
			if got.MetricID != ids[j] || got.Total != m.totals[i] || got.Check == nil ||
				got.Check.Operator != m.bound || got.Check.Target != m.target {
				t.Fatalf("%s: got %+v check=%+v, want %s %s %s", result.Name, got, got.Check, m.totals[i], m.bound, m.target)
			}
		}
	}
}

func TestScenarioDomains(t *testing.T) {
	for _, d := range scenarioDomains {
		t.Run(d.name, func(t *testing.T) {
			s, db, ctx := d.fixture(t, false)
			db.SetMaxOpenConns(1)
			saved := d.metrics(t, s, ctx)
			doc, err := core.ParseDocument(d.mutation)
			if err != nil {
				t.Fatal(err)
			}
			target, err := gql.ScenarioTargets(doc, "app", "", []string{"id"}, strings.Fields(d.fields))
			if err != nil {
				t.Fatal(err)
			}
			d.compare(t, ctx, s.gj(), target, saved)
			if d.coreUpper != "" {
				// Also exercise a closed interval on one aggregate directly in Core.
				d.limit = d.primary
				d.limit.bound, d.limit.target = "at_most", d.coreUpper
				saved[1] = saved[0]
				d.compare(t, ctx, s.gj(), target, saved)
			}
		})
	}
}

func (d scenarioDomain) compare(t *testing.T, ctx context.Context, g *core.GraphJin, target core.RowReview, saved [2]metricRevision) {
	t.Helper()
	plan := core.ScenarioPlan{
		RequireSafeTable: true, Mutation: d.mutation,
		Options: []core.ScenarioOption{
			{Name: "first", Variables: json.RawMessage(`{"id":1}`)},
			{Name: "second", Variables: json.RawMessage(`{"id":2}`)},
		},
	}
	for i, m := range []domainMeasure{d.primary, d.limit} {
		op := "gte"
		if m.bound == "at_most" {
			op = "lte"
		}
		read, err := saved[i].outcomeRead(op, m.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		plan.Measures = append(plan.Measures, core.ScenarioMeasure{
			Name: []string{"goal", "limit"}[i], MetricID: saved[i].ID, Outcome: read,
		})
	}
	plan.Measures[0].Prefer = d.prefer
	report, err := g.CompareScenarios(ctx, target, plan)
	if err != nil {
		t.Fatal(err)
	}
	d.checkReport(t, report, [2]string{saved[0].ID, saved[1].ID})
	if report.Best != plan.Options[d.winner-1].Name {
		t.Fatal("wrong row", report)
	}
}

package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func testScenariosSQL(t *testing.T, ctx context.Context, g *core.GraphJin, db *sql.DB) {
	t.Helper()
	q := gql.From("outcome_cases")
	update := q.Where(gql.In("id", gql.Param("ids"))).Update(gql.Values{"amount": 450}).Returning("id")
	write, _, err := update.Build()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := core.ParseDocument(`mutation {outcome_cases(where:{id:{in:$ids}},update:{amount:450}){id}}`)
	if err != nil {
		t.Fatal(err)
	}
	var first core.ScenarioReport
	for i, doc := range []core.Document{raw, write} {
		r, err := gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id", "amount"})
		if err != nil {
			t.Fatal(err)
		}
		p := core.ScenarioPlan{Mutation: doc.String(), Measures: []core.ScenarioMeasure{
			{Name: "sum", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:550){outcome_cases {sum_amount}}`}, Prefer: "max"},
			{Name: "open", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:450){outcome_cases(where:{phase:{eq:"open"}}) {sum_amount}}`}},
		}, Options: []core.ScenarioOption{
			{Name: "one", Variables: json.RawMessage(`{"ids":[1]}`)},
			{Name: "two", Variables: json.RawMessage(`{"ids":[2]}`)},
			{Name: "three", Variables: json.RawMessage(`{"ids":[3]}`)},
		}, Search: &core.ScenarioSearch{Combine: "ids", MaxPicks: 2, MaxTrials: 6, RequireBest: true}}
		if i == 1 {
			for j := range p.Options {
				_, p.Options[j].Variables, err = update.Build(gql.Vars{"ids": []int{j + 1}})
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		report, err := g.CompareScenarios(ctx, r, p)
		if err != nil {
			t.Fatal(err)
		}
		if !report.Complete || report.Trials != 6 || report.Total != 6 || report.Baseline.Metrics[0].Total != "500" || report.Best != "one+three" || report.Options[3].Metrics[0].Total != "900" || report.Options[2].Eligible || report.Options[4].Eligible || report.Options[5].Eligible {
			t.Fatalf("comparison %+v", report)
		}
		// The key comes from the original authorized row, independent of
		// option labels. No key represents a group or a partial search.
		grouped, key, err := g.CompareScenariosWithWinner(ctx, r, p)
		if err != nil || key != nil || !reflect.DeepEqual(grouped, report) {
			t.Fatal("group key", key, err)
		}
		single := p
		single.Search = nil
		single.Options = []core.ScenarioOption{{Name: "arbitrary", Variables: p.Options[0].Variables}}
		one, key, err := g.CompareScenariosWithWinner(ctx, r, single)
		if err != nil || one.Best != "arbitrary" || len(key) != 1 || fmt.Sprint(key["id"]) != "1" {
			t.Fatal("single key", one, key, err)
		}
		baseline := single
		baseline.Measures = []core.ScenarioMeasure{{Name: "amount", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:0){outcome_cases {sum_amount}}`}, Prefer: "min"}}
		base, key, err := g.CompareScenariosWithWinner(ctx, r, baseline)
		if err != nil || base.Best != "baseline" || key != nil {
			t.Fatal("baseline", base, key, err)
		}
		hidden := single
		hidden.Options = p.Options[1:2]
		none, key, err := g.CompareScenariosWithWinner(ctx, r, hidden)
		if err != nil || none.Best != "" || key != nil {
			t.Fatal("hidden record", none, key, err)
		}
		stopped := single
		stopped.CheckTarget = func(map[string]any) error { return context.Canceled }
		if _, key, err := g.CompareScenariosWithWinner(ctx, r, stopped); err == nil || key != nil {
			t.Fatal("failed trial", key, err)
		}
		obs, event, err := g.VerifyScenario(ctx, r, p, report, report.Best, "2027-01-02T00:00:00Z")
		if err != nil || len(obs.Totals) != 2 || obs.Totals[0] != "500" || event.Kind != "miss" || event.Measures[0].Check.Gap != "50" || !event.Measures[1].Check.Met {
			t.Fatal("multi-measure verification", obs, event, err)
		}
		repair, err := g.PlanScenarioRecovery(ctx, r, p, report, report.Best)
		if err != nil || repair.Status != "proposed" || repair.Selection != "one+three" || !reflect.DeepEqual(repair.Comparison, report) {
			t.Fatal("recovery", repair, err)
		}
		var binding struct {
			IDs []int `json:"ids"`
		}
		if err = json.Unmarshal(repair.Variables, &binding); err != nil || !reflect.DeepEqual(binding.IDs, []int{1, 3}) {
			t.Fatal("bindings", binding, err)
		}
		partial := p
		partial.Search = &core.ScenarioSearch{Combine: "ids", MaxPicks: 2, MaxTrials: 3}
		if limited, key, err := g.CompareScenariosWithWinner(ctx, r, partial); err != nil || limited.Complete || key != nil {
			t.Fatal("partial search", key, err)
		}
		incomplete, err := g.PlanScenarioRecovery(ctx, r, partial, report, report.Best)
		if err != nil || incomplete.Status != "incomplete" || incomplete.Selection != "" || len(incomplete.Variables) != 0 {
			t.Fatal("truncated", incomplete, err)
		}
		if i == 0 {
			first = report
		} else if !reflect.DeepEqual(report, first) {
			t.Fatal("fluent/raw differ", first, report)
		}
		if i == 1 {
			_, r.Variables, err = update.Build(gql.Vars{"ids": []int{1, 3}})
			if err != nil {
				t.Fatal(err)
			}
			var projected core.ScenarioReport
			review := r.WithScenarios(p, report.Best, &projected)
			tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
			if err != nil {
				t.Fatal(err)
			}
			digest, err := g.PreviewRowsTx(ctx, tx, review, func(c context.Context, rows []map[string]any) error {
				if len(rows) != 2 {
					t.Errorf("wrong selected rows %v", rows)
				}
				_, err := g.GraphQLTx(c, tx, p.Mutation, r.Variables, nil)
				return err
			})
			if err != nil || digest == "" || !reflect.DeepEqual(projected, report) {
				t.Fatal(digest, projected, err)
			}
		}
		var total int
		if err := db.QueryRowContext(ctx, "SELECT SUM(amount) FROM outcome_cases").Scan(&total); err != nil || total != 1300 {
			t.Fatal(total, err)
		}
	}
}

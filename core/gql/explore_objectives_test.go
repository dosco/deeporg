package gql_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestExploreObjectivesAllHolds(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE lots(id INTEGER PRIMARY KEY, stage TEXT, urgent INTEGER, standard INTEGER, minutes INTEGER);
 INSERT INTO lots VALUES(1,'queued',40,0,60),(2,'queued',20,0,30),(3,'queued',0,50,60),(4,'queued',0,25,30)`); err != nil {
		t.Fatal(err)
	}
	cfg := &core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}, Tables: []core.Table{{Name: "lots", Source: "main", ScenarioSafe: true}}}
	inspect, err := gql.Action("inspect", gql.From("lots").ByID(gql.Param("key")).Require(gql.Eq("stage", "queued")).RequireOne().Update(gql.Values{"stage": "assigned"}).Returning("id"), "key")
	if err != nil {
		t.Fatal(err)
	}
	g, err := core.NewGraphJin(cfg, db, core.OptionSetActions(inspect))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	urgent := core.ScenarioMeasure{Name: "urgent", Prefer: "max", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:20){lots(where:{stage:{eq:"assigned"}}){sum_urgent}}`}}
	standard := core.ScenarioMeasure{Name: "standard", Prefer: "max", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:25){lots(where:{stage:{eq:"assigned"}}){sum_standard}}`}}
	minutes := core.ScenarioMeasure{Name: "time", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:90){lots(where:{stage:{eq:"assigned"}}){sum_minutes}}`}}
	q := core.ObjectiveSearch{Source: "main", Actions: []string{"inspect"}, Measures: []core.ScenarioMeasure{urgent, standard, minutes}}
	// The same outcome compiled by the fluent API must rank and explain
	// the choices identically to the raw GraphQL version.
	raw, _, err := g.ExplainObjectives(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	timeDoc, vars, err := gql.Outcome(gql.From("lots").Where(gql.Eq("stage", "assigned")).Select("sum_minutes")).AtMost(90).Build()
	if err != nil {
		t.Fatal(err)
	}
	q.Measures[2].Outcome = core.ReviewQuery{Query: timeDoc.String(), Variables: vars}
	fluent, proof, err := g.ExplainObjectives(ctx, q)
	if err != nil || !reflect.DeepEqual(raw, fluent) {
		t.Fatal("fluent and raw differ", err)
	}
	proof.Rules[0].Name = "time"
	calc, err := proof.Calculation(fluent.Best, "time")
	if err != nil || calc.VerifyArithmetic() != nil || calc.Current.Total != "90" {
		t.Fatal(calc, err)
	}
	doc, _, err := gql.From("lots").Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"stage": gql.Param("stage")}).Returning("id").Build()
	if err != nil {
		t.Fatal(err)
	}
	target, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "stage"})
	if err != nil {
		t.Fatal(err)
	}
	for mask := 0; mask < 16; mask++ {
		var change core.ObjectiveVariation
		for i := 0; i < 4; i++ {
			if mask&(1<<i) != 0 {
				change.Unavailable = append(change.Unavailable, core.ObjectiveRow{ID: fmt.Sprint(i + 1)})
			}
		}
		out, err := g.ExploreObjectives(ctx, q, change, "")
		if err != nil {
			t.Fatal(err)
		}
		r := out.Report
		guard := out.Protection
		if guard.Before != 3 || guard.Remaining+len(guard.Lost) != 3 {
			t.Fatal(guard)
		}
		if mask == 10 {
			change.Limits = map[string]string{"time": "120"}
			alt, e := g.ExploreObjectives(ctx, q, change, proof.Fingerprint)
			if e != nil || alt.Report.Best == "" || alt.Protection.Remaining != 1 || len(alt.Protection.Conflicts) != 0 {
				t.Fatal(alt.Protection, e)
			}
			if _, e = out.Evidence.Calculation(raw.Best, "urgent"); e == nil {
				t.Fatal("disclosed blocked calculation")
			}
		}
		if mask == 10 && (guard.Status != "blocked" || len(guard.Restore) != 2 || len(guard.Conflicts) != 1 || len(guard.Conflicts[0]) != 2) {
			t.Fatal(guard)
		}
		if mask == 2 && (guard.Status != "narrowed" || len(guard.Required) != 2 || guard.Required[0].ID != "1" || guard.Required[1].ID != "4") {
			t.Fatal(guard)
		}
		var plans [][]string
		for _, c := range r.Choices {
			if !c.Eligible {
				continue
			}
			var p []string
			for _, step := range c.Steps {
				p = append(p, string(step.ID))
			}
			plans = append(plans, p)
		}

		want := map[string]bool{}
		for picks := 0; picks < 16; picks++ {
			if picks&mask != 0 {
				continue
			}
			var ids []string
			var sums [3]int
			for i, f := range [][3]int{{40, 0, 60}, {20, 0, 30}, {0, 50, 60}, {0, 25, 30}} {
				if picks&(1<<i) == 0 {
					continue
				}
				ids = append(ids, fmt.Sprint(i+1))
				for j, v := range f {
					sums[j] += v
				}
			}
			if sums[0] >= 20 && sums[1] >= 25 && sums[2] <= 90 {
				want[fmt.Sprint(ids)] = true
			}
		}
		got := map[string]bool{}
		for _, p := range plans {
			got[fmt.Sprint(p)] = true
		}
		if !reflect.DeepEqual(got, want) || len(got) != len(plans) || (len(want) == 0) != (r.Status == "infeasible") || r.Status == "limited" || (mask == 10 && r.Limits[2].Gap != "30") {
			t.Fatalf("expected %v got %v", want, r)
		}
		if len(want) != guard.Remaining {
			t.Fatal(mask, guard)
		}
	}
	target.Variables = []byte(`{"id":2,"stage":"held"}`)
	a, err := g.ProjectObjectives(ctx, target, doc.String(), q)
	if err != nil || a.Protection.Before != 3 || a.Protection.Remaining != 1 || a.BeforeEvidence.Fingerprint == "" || a.AfterEvidence.Fingerprint == "" {
		t.Fatal(a.Protection, err)
	}
	for _, m := range a.Impact.Metrics {
		if m.Status != "unchanged" {
			t.Fatal(m)
		}
	}
	if _, err = db.Exec("UPDATE lots SET stage='held' WHERE id=4"); err != nil {
		t.Fatal(err)
	}
	a, err = g.ProjectObjectives(ctx, target, doc.String(), q)
	if err != nil || a.Protection.Status != "blocked" || a.After.Limits[2].Gap != "30" {
		t.Fatal(a.Protection, err)
	}
	partial := q
	partial.MaxTrials = 1
	if candidate, e := g.ProjectObjectives(ctx, target, doc.String(), partial); e != nil || candidate.Protection.Status != "unknown" || candidate.BeforeEvidence.Fingerprint != "" || candidate.After.Best != "" {
		t.Fatal(candidate, e)
	}
	if _, err = db.Exec("CREATE TRIGGER refuse_assignment BEFORE UPDATE ON lots WHEN NEW.stage='assigned' AND (SELECT stage FROM lots WHERE id=2)='held' BEGIN SELECT RAISE(ABORT,'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	if failed, err := g.ProjectObjectives(ctx, target, doc.String(), q); err == nil || !reflect.DeepEqual(failed, core.ObjectiveProjection{}) {
		t.Fatal(failed, err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM lots WHERE stage='queued'").Scan(&n); err != nil || n != 3 || db.Stats().InUse != 0 {
		t.Fatal(n, err)
	}
}

func TestExploreObjectivesBounds(t *testing.T) {
	g, _, ctx, o := objectiveEngine(t)
	q := core.ObjectiveSearch{Source: o.Source, Measures: o.Measures, Reserve: map[string]string{"ready": "1"}}
	r, e, err := g.ExplainObjectives(ctx, q)
	if err != nil || r.Status != "infeasible" {
		t.Fatal(r, err)
	}
	change := core.ObjectiveVariation{Limits: map[string]string{"ready": "1"}}
	a, err := g.ExploreObjectives(ctx, q, change, e.Fingerprint)
	if err != nil || a.Protection.Status != "restored" || a.Report.Limits[1].Original != "1" || a.Report.Limits[1].Reserve != "1" || a.Report.Best == "" || a.Original.Best != "" {
		t.Fatal(a, err)
	}
	v, err := a.Evidence.Calculation(a.Report.Best, "ready")
	if err != nil || v.Check.Target != "2" || !v.Check.Met || v.VerifyArithmetic() != nil {
		t.Fatal(v, err)
	}
	if _, err = g.ExploreObjectives(ctx, q, change, "outdated"); err != core.ErrReviewedDataChanged {
		t.Fatal(err)
	}
	for _, bad := range []core.ObjectiveVariation{
		{Limits: map[string]string{"ready": "+1"}}, {Limits: map[string]string{"unused": "1"}},
		{Unavailable: []core.ObjectiveRow{{ID: "1"}, {ID: "1", Table: "orders"}}},
		{Unavailable: []core.ObjectiveRow{{ID: "1", Table: "unknown"}}},
		{Unavailable: []core.ObjectiveRow{{ID: "1", Schema: "other"}}},
		{Unavailable: []core.ObjectiveRow{{ID: "999"}}},
		{Unavailable: make([]core.ObjectiveRow, 5)},
	} {
		if x, err := g.ExploreObjectives(ctx, q, bad, ""); err != core.ErrObjectiveVariation || x.Report.Best != "" {
			t.Fatal(x, err)
		}
	}
	q.MaxTrials = 1
	if x, err := g.ExploreObjectives(ctx, q, change, ""); err != nil || x.Protection.Status != "unknown" || len(x.Report.Choices) != 0 || x.Evidence.Fingerprint != "" {
		t.Fatal(x, err)
	}
}

package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func scenarioFixture(t *testing.T) (*core.GraphJin, *sql.DB, context.Context, core.RowReview, core.ScenarioPlan) {
	t.Helper()
	g, db, ctx := fixture(t)
	q := gql.From("orders")
	doc, _, err := q.Where(gql.Eq("id", gql.Param("id"))).Update(gql.Values{"status": gql.Param("value")}).Returning("id").Build()
	if err != nil {
		t.Fatal(err)
	}
	r, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "shop_id", "status"})
	if err != nil {
		t.Fatal(err)
	}
	m, vars, err := gql.Outcome(q.Select("count_id").Where(gql.Eq("status", "new"))).AtMost(0).Build()
	if err != nil {
		t.Fatal(err)
	}
	return g, db, ctx, r, core.ScenarioPlan{Mutation: doc.String(), Options: []core.ScenarioOption{
		{Name: "process", Variables: json.RawMessage(`{"id":1,"value":"paid"}`)},
		{Name: "void", Variables: json.RawMessage(`{"id":1,"value":"void"}`)},
		{Name: "other", Variables: json.RawMessage(`{"id":2,"value":"paid"}`)},
		{Name: "missing", Variables: json.RawMessage(`{"id":4,"value":"paid"}`)},
	}, Measures: []core.ScenarioMeasure{
		{Name: "open", Outcome: core.ReviewQuery{Query: m.String(), Variables: vars}},
		{Name: "paid", Outcome: core.ReviewQuery{Query: `query @outcome(at_least:2) { orders(where:{status:{eq:"paid"}}){ count_id } }`}},
	}}
}
func TestScenarios(t *testing.T) {
	g, db, ctx, r, p := scenarioFixture(t)
	check := func(want string) {
		t.Helper()
		var status string
		if e := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); e != nil || status != want {
			t.Fatal(status, e)
		}
	}
	report, err := g.CompareScenarios(ctx, r, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Options) != 4 || report.Baseline.Eligible || report.Baseline.Metrics[0].Total != "1" || !report.Options[0].Eligible || report.Options[1].Eligible || report.Options[2].Metrics[0].Total != "1" || report.Options[3].Reason != "no_targets" {
		t.Fatalf("%+v", report)
	}
	check("new")
	opts := &sql.TxOptions{Isolation: sql.LevelSerializable}
	r.Variables = p.Options[0].Variables
	execute := func(c context.Context, tx *sql.Tx) error {
		_, err := g.GraphQLTx(c, tx, p.Mutation, r.Variables, nil)
		return err
	}
	review := r.WithScenarios(p, "process", &report)
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := g.PreviewRowsTx(ctx, tx, review, func(c context.Context, rows []map[string]any) error { return execute(c, tx) })
	if err != nil || digest == "" {
		t.Fatal(err)
	}
	check("new")
	apply := func(c context.Context) error {
		return core.RunSQLiteTransaction(c, db, opts, func(c context.Context, tx *sql.Tx) error {
			return g.ApplyReviewedRowsTx(c, tx, review, digest, func(c context.Context) error { return execute(c, tx) })
		})
	}
	if _, err = db.Exec("UPDATE orders SET shop_id=1 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal("losing option changed", err)
	}
	check("new")
	if _, err = db.Exec("UPDATE orders SET shop_id=2 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if err := apply(context.WithValue(ctx, core.UserIDKey, 22)); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatal("wrong user", err)
	}
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	check("paid")
}

func TestScenarioOptimize(t *testing.T) {
	g, db, ctx := fixture(t)
	if _, err := db.Exec(`INSERT INTO orders VALUES (4,1,'new'), (3,1,'new'); UPDATE orders SET status='new'`); err != nil {
		t.Fatal(err)
	}
	doc, err := core.ParseDocument(`mutation {orders(where:{id:{in:$ids}},update:{status:"paid"}){id}}`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "status"})
	if err != nil {
		t.Fatal(err)
	}
	p := core.ScenarioPlan{
		Mutation: doc.String(), Search: &core.ScenarioSearch{Combine: "ids", MaxPicks: 2, MaxTrials: 10, RequireBest: true},
		Measures: []core.ScenarioMeasure{{Name: "cost", Outcome: core.ReviewQuery{Query: `query @outcome(at_most:5){orders(where:{status:{eq:"paid"}}){sum_id}}`}, Prefer: "max"}},
		Options: []core.ScenarioOption{
			{Name: "delta", Variables: json.RawMessage(`{"ids":[4]}`)},
			{Name: "bravo", Variables: json.RawMessage(`{"ids":[2]}`)},
			{Name: "alpha", Variables: json.RawMessage(`{"ids":[1]}`)},
			{Name: "charlie", Variables: json.RawMessage(`{"ids":[3]}`)},
		}}
	compare := func() core.ScenarioReport {
		t.Helper()
		got, err := g.CompareScenarios(ctx, r, p)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := compare()
	if !got.Complete || got.Best != "alpha+delta" || got.Total != 10 || got.Trials != 10 || got.Options[9].Eligible {
		t.Fatalf("bad rank %+v", got)
	}
	p.Options[3], p.Options[0] = p.Options[0], p.Options[3]
	if !reflect.DeepEqual(compare(), got) {
		t.Fatal("order changed result")
	}
	review := func(name, vars string) error {
		t.Helper()
		r.Variables = json.RawMessage(vars)
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
		if err != nil {
			t.Fatal(err)
		}
		var preview core.ScenarioReport
		digest, err := g.PreviewRowsTx(ctx, tx, r.WithScenarios(p, name, &preview), func(c context.Context, rows []map[string]any) error {
			_, e := g.GraphQLTx(c, tx, p.Mutation, r.Variables, nil)
			return e
		})
		if err != nil && (digest != "" || len(preview.Options) != 0) {
			t.Fatal("published failed preview")
		}
		return err
	}
	if err := review("alpha+delta", `{"ids":[1,4]}`); err != nil {
		t.Fatal(err)
	}
	if err := review("bravo+charlie", `{"ids":[2,3]}`); !errors.Is(err, core.ErrOutcomeUnmet) {
		t.Fatal("unreviewed tie", err)
	}
	p.Search.MaxTrials = 4
	if v := compare(); v.Complete || v.Trials != 4 || v.Total != 10 || v.Best != "delta" {
		t.Fatal(v)
	}
	if err := review("delta", `{"ids":[4]}`); !errors.Is(err, core.ErrOutcomeUnmet) {
		t.Fatal("partial optimum", err)
	}
	p.Measures[0].Prefer = "min"
	if got := compare(); got.Best != "baseline" {
		t.Fatal(got)
	}
	p.Measures[0].Outcome.Query = `query @outcome(at_least:99){orders(where:{status:{eq:"paid"}}){sum_id}}`
	if got := compare(); got.Best != "" {
		t.Fatal(got)
	}
	var count int
	if err := db.QueryRow("select count(*) from orders where status='paid'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestScenarioLimits(t *testing.T) {
	g, db, ctx, r, p := scenarioFixture(t)
	for _, tc := range []string{"insert", "delete", "goal", "nested", "batch", "unfiltered", "key_change", "bad_name", "duplicate", "unsafe", "multiple", "invalid_metric", "prefer", "not_outcome", "too_many", "no_options", "malformed", "alias", "foreign", "combine_filter", "budget", "cancel", "guard", "no_access"} {
		t.Run(tc, func(t *testing.T) {
			q := p
			q.Options = append([]core.ScenarioOption{}, p.Options...)
			q.Measures = append([]core.ScenarioMeasure{}, p.Measures...)
			c := ctx
			switch tc {
			case "insert":
				q.Mutation = `mutation { orders(insert:{id:11}) {id} }`
			case "delete":
				q.Mutation = `mutation {orders(where:{id:{eq:$id}},delete:true){id}}`
			case "goal":
				q.Mutation = `query @goal{orders(id:1,want:{status:"paid"})}`
			case "nested":
				q.Mutation = `mutation {orders(where:{id:{eq:$id}},update:{status:$value}){id shops{name}}}`
			case "batch":
				q.Mutation = `mutation {orders(where:{id:{eq:$id}},update:{status:$value}){id} b:orders(delete:true){id}}`
			case "unfiltered":
				q.Mutation = `mutation {orders(where:{},update:{status:$value}){id}}`
			case "key_change":
				q.Mutation = `mutation {orders(where:{id:{eq:$id}},update:{id:77}){id}}`
			case "bad_name":
				q.Options[0].Name = "baseline"
			case "duplicate":
				q.Options[1].Name = q.Options[0].Name
			case "unsafe":
				q.RequireSafeTable = true
			case "multiple":
				q.Measures[0].Outcome.Query = `query @outcome{a:orders{count_id} b:orders{count_id}}`
			case "invalid_metric":
				q.Measures[1].Name = q.Measures[0].Name
			case "prefer":
				q.Measures[0].Prefer = "guess"
			case "not_outcome":
				q.Measures[0].Outcome.Query = `query{orders{count_id}}`
			case "too_many":
				q.Options = make([]core.ScenarioOption, 17)
			case "no_options":
				q.Options = nil
			case "malformed":
				q.Options[1].Variables = json.RawMessage(`[]`)
			case "alias":
				q.Mutation = `mutation @atomic {orders(where:{id:{eq:$id}},update:{status:$value}){id}}`
			case "foreign":
				q.Mutation = `mutation {shops(where:{id:{eq:$id}},update:{name:$value}){id}}`
			case "combine_filter":
				q.Search = &core.ScenarioSearch{Combine: "id", MaxPicks: 2, MaxTrials: 3}
			case "budget":
				c, _ = core.WithDatabaseCallBudget(ctx, 4)
			case "cancel":
				var cancel context.CancelFunc
				c, cancel = context.WithCancel(ctx)
				cancel()
			case "guard":
				q.CheckTarget = func(map[string]any) error { return errors.New("missing investigation") }
			case "no_access":
				c = core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
			}
			got, err := g.CompareScenarios(c, r, q)
			if err == nil || len(got.Options) != 0 || tc == "budget" && !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
				t.Fatal(got, err)
			}
			var status string
			if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
				t.Fatal(status, err)
			}
		})
	}
}

func TestScenarioRollbackOnError(t *testing.T) {
	g, db, ctx, r, p := scenarioFixture(t)
	if _, err := db.Exec(`CREATE TABLE log (id INTEGER); CREATE TRIGGER after_trial AFTER UPDATE ON orders BEGIN INSERT INTO log VALUES (new.id); END;
 CREATE TRIGGER abort_second BEFORE UPDATE ON orders WHEN new.status='void' BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
		t.Fatal(err)
	}
	if got, err := g.CompareScenarios(ctx, r, p); err == nil || got.Trials != 0 {
		t.Fatal(got, err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM log").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec("DROP TRIGGER abort_second"); err != nil {
		t.Fatal(err)
	}
	r.Variables = p.Options[0].Variables
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	var report core.ScenarioReport
	digest, err := g.PreviewRowsTx(ctx, tx, r.WithScenarios(p, "process", &report), func(c context.Context, rows []map[string]any) error {
		_, err := tx.ExecContext(c, "UPDATE orders SET status='void' WHERE id=1")
		return err
	})
	if !errors.Is(err, core.ErrReviewedDataChanged) || digest != "" || report.Trials != 0 {
		t.Fatal("changed real effect", digest, report, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM log").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestScenarioMonitorUsesReadOnlySnapshot(t *testing.T) {
	g, db, ctx, r, p := scenarioFixture(t)
	report, err := g.CompareScenarios(ctx, r, p)
	if err != nil {
		t.Fatal(err)
	}
	// Even the first trial would hit this trigger. Observation needs no write permission.
	if _, err = db.Exec("UPDATE orders SET status='paid' WHERE id=1; CREATE TRIGGER refuse BEFORE UPDATE ON orders BEGIN SELECT RAISE(ABORT,'unexpected update'); END"); err != nil {
		t.Fatal(err)
	}
	obs, check, err := g.VerifyScenario(ctx, r, p, report, "process", "now")
	if err != nil || check.Kind != "hit" || len(obs.Totals) != 2 || obs.Totals[0] != "0" {
		t.Fatal(check, err)
	}
	fresh, err := g.PlanScenarioRecovery(ctx, r, p, report, "process")
	if err != nil || fresh.Status != "restored" || fresh.Comparison.Trials != 0 || len(fresh.Variables) > 0 {
		t.Fatal("unneeded trials", fresh, err)
	}
	if _, err = db.Exec("DROP TRIGGER refuse; UPDATE orders SET status='void' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	_, check, err = g.VerifyScenario(ctx, r, p, report, "process", "later")
	if err != nil || check.Kind != "miss" || check.Measures[1].Check.Gap != "1" {
		t.Fatal(check, err)
	}
	if _, err = g.PlanScenarioRecovery(ctx, r, p, report, "process"); !errors.Is(err, core.ErrScenario) {
		t.Fatal("untrusted table", err)
	}
	if _, err = g.PlanScenarioRecovery(ctx, r, p, report, "void"); !errors.Is(err, core.ErrDecisionEvidence) {
		t.Fatal("an invalid decision must be rejected before any trial", err)
	}
	limited, err := core.WithDatabaseCallBudget(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if obs, _, err = g.VerifyScenario(limited, r, p, report, "process", "later"); err == nil || len(obs.Totals) != 0 {
		t.Fatal("partial snapshot", obs, err)
	}
	for _, name := range []string{"void", "unknown", "baseline", ""} {
		if _, _, err = g.VerifyScenario(ctx, r, p, report, name, "later"); !errors.Is(err, core.ErrDecisionEvidence) {
			t.Fatal("invalid selection", name, err)
		}
	}
}

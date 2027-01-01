package gql_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Exercise the actual example text and bindings served to MCP. Use a real
// database so parsing alone cannot hide a bad directive or variable shape.
func TestGuideExamplesOnSQLite(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT, name TEXT);
CREATE TABLE products (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), name TEXT, price REAL);
CREATE TABLE orders (id INTEGER PRIMARY KEY, account_id INTEGER, month INTEGER, total INTEGER, status TEXT);
INSERT INTO users VALUES (42,'sam@example.org','Sam');
INSERT INTO products VALUES (1,42,'Mug',10),(2,42,'Tea',15);
INSERT INTO orders VALUES (1,1,1,30,'new'),(2,1,2,40,'new'),(481,1,3,50,'new');` + ddl)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &core.Config{SecretKey: "guide-example-only", Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}}
	action, err := gql.Action("shipOrder", gql.From("orders").ByID(gql.Param("id")).Require(gql.Eq("status", "paid")).Update(gql.Values{"status": "shipped"}).Returning("id", "status"), "id")
	if err != nil {
		t.Fatal(err)
	}
	engine, err := core.NewGraphJin(cfg, db, core.OptionSetActions(action))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	run := func(t *testing.T, id string) *core.Result {
		t.Helper()
		g, ok := core.LookupGuide("language:" + id)
		if !ok {
			t.Fatalf("no guide %s", id)
		}
		ex := g.Examples[0]
		res, err := engine.GraphQL(ctx, ex.Code, ex.Variables, nil)
		if err != nil || len(res.Errors) > 0 {
			t.Fatalf("%s: %v %+v", id, err, res)
		}
		return res
	}
	for _, id := range []string{"pattern.cursor", "pattern.nested", "pattern.order", "pattern.aggregate", "pattern.grouped_summary",
		"directive.running", "directive.moving", "directive.previous", "directive.next", "directive.first", "directive.last", "directive.rank", "directive.dense_rank", "directive.row_number",
		"directive.not_related", "directive.cache_control", "directive.object", "directive.include", "directive.skip", "directive.permissions", "directive.contract", "directive.budget", "directive.explain"} {
		t.Run(id, func(t *testing.T) { run(t, id) })
	}
	t.Run("go:scenarios", func(t *testing.T) {
		guide, ok := core.LookupGuide("go:scenarios")
		if !ok {
			t.Fatal("scenario guide")
		}
		update := gql.From("orders").Where(gql.In("id", gql.Param("ids"))).Update(gql.Values{"status": "paid"}).Returning("id")
		doc, a, err := update.Build(gql.Vars{"ids": []int{1}})
		if err != nil {
			t.Fatal(err)
		}
		_, b, err := update.Build(gql.Vars{"ids": []int{2}})
		if err != nil {
			t.Fatal(err)
		}
		targets, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "status", "total"})
		if err != nil {
			t.Fatal(err)
		}
		_, line, found := strings.Cut(guide.Examples[0].Code, "Query:\"")
		query, _, _ := strings.Cut(line, "\"")
		if !found {
			t.Fatal("missing example outcome")
		}
		plan := core.ScenarioPlan{Mutation: doc.String(), Options: []core.ScenarioOption{{Name: "a", Variables: a}, {Name: "b", Variables: b}},
			Measures: []core.ScenarioMeasure{{Name: "paid", Prefer: "max", Outcome: core.ReviewQuery{Query: query}}},
			Search:   &core.ScenarioSearch{Combine: "ids", MaxPicks: 2, MaxTrials: 3, RequireBest: true}}
		got, err := engine.CompareScenarios(ctx, targets, plan)
		if err != nil || got.Best != "a+b" || got.Options[2].Metrics[0].Total != "70" {
			t.Fatal(got, err)
		}
	})
	outcome, ok := core.LookupGuide("language:directive.outcome")
	if !ok || len(outcome.Examples) != 3 {
		t.Fatal("missing outcome examples")
	}
	for _, ex := range outcome.Examples {
		res, err := engine.GraphQL(ctx, ex.Code, ex.Variables, nil)
		reportOf(t, res, err)
	}
	for _, replay := range []bool{false, true} {
		r := run(t, "directive.receipt")
		if r.Extensions == nil || r.Extensions.Receipt == nil || r.Extensions.Receipt.Replay != replay {
			t.Fatalf("receipt %+v", r.Extensions)
		}
	}
	if r := run(t, "directive.goal"); !strings.Contains(string(r.Data), `"action":"shipOrder"`) {
		t.Fatalf("guide failed to derive the registered action: %s", r.Data)
	}
	run(t, "directive.action")
	if r := run(t, "directive.fresh"); !strings.Contains(string(r.Data), "shipped") {
		t.Fatalf("action result %s", r.Data)
	}
}

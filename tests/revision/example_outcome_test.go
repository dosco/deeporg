package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	_ "github.com/mattn/go-sqlite3"
)

// A severity change is possible. The ticket is still open and overdue.
// Run with go test -count=1 ./tests/revision -run '^Example_outcome$'.
func Example_outcome() {
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	db, err := sql.Open("sqlite3", ":memory:")
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE support_tickets (
	  id INTEGER PRIMARY KEY, status TEXT, severity TEXT, sla_due_at INTEGER);
	  INSERT INTO support_tickets VALUES
	  (2,'open','high',90), (3,'open','high',110), (4,'resolved','high',80);`)
	must(err)

	tickets := gql.From("support_tickets")
	escalate := func(id any) gql.Query {
		return tickets.ByID(id).Require(gql.And(gql.Eq("status", "open"), gql.Eq("severity", "high"))).
			Update(gql.Values{"severity": "urgent"}).Returning("id", "severity")
	}
	action, err := gql.Action("raiseOpenTicketToUrgent", escalate(gql.Param("id")), "id")
	must(err)
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true,
		Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}
	engine, err := core.NewGraphJin(&cfg, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetActions(action))
	must(err)
	defer engine.Close()
	ctx := context.WithValue(context.Background(), core.UserIDKey, "alice")

	const query = `query Overdue @outcome(at_most:0) @budget(max_db_calls:80) {
	  support_tickets(where:{status:{eq:"open"}, sla_due_at:{lt:$now}},
	                  want:{severity:"urgent"}) { count_id }
	}`
	result, err := engine.GraphQL(ctx, query, json.RawMessage(`{"now":100}`), nil)
	must(err)
	var report struct{ Outcome core.OutcomeReport }
	must(json.Unmarshal(result.Data, &report))
	row := report.Outcome.Contributions[0]
	fmt.Println("overdue", report.Outcome.Current.Total, "ticket", string(row.ID))
	fmt.Println("route", row.Route.Status, row.Route.Actions, "changes measure inputs", row.Route.MeasureInputs)

	overdue := tickets.Where(gql.And(gql.Eq("status", "open"), gql.Lt("sla_due_at", 100))).Select("count_id")
	result, err = gql.Outcome(overdue.Want(gql.Values{"status": "resolved"})).Run(ctx, engine)
	must(err)
	must(json.Unmarshal(result.Data, &report))
	fmt.Println("resolution", report.Outcome.Contributions[0].Route.Status)

	measure := gql.Outcome(overdue).AtMost(0)
	preview, err := escalate(2).PreviewImpact(ctx, engine, measure, nil, nil)
	must(err)
	impact := preview.Impact
	fmt.Println("delta", impact.Delta, "met", impact.Check.Met, "gap", impact.Check.Gap)
	// Even a trusted host cannot confirm an impact that missed its bound.
	_, err = engine.ApplyReviewedImpact(ctx, preview)
	fmt.Println("blocked", errors.Is(err, core.ErrOutcomeUnmet))
	// Output:
	// overdue 1 ticket 2
	// route found [raiseOpenTicketToUrgent] changes measure inputs []
	// resolution impossible
	// delta 0 met false gap 1
	// blocked true
}

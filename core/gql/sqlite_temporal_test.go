package gql_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestSQLiteTemporalMutationPreservesISOValues(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE deliveries (id INTEGER PRIMARY KEY, due DATE, pickup TIME, created DATETIME, shipped TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	engine, err := core.NewGraphJin(&core.Config{Sources: []core.SourceConfig{{
		Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"},
	}}}, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	deliveries := gql.From("deliveries")
	for _, q := range []gql.Query{
		deliveries.Insert(gql.Values{"id": 1, "due": "2026-03-01", "pickup": "14:30:00", "created": "2026-02-28 21:30:00"}),
		deliveries.Where(gql.Eq("id", 1)).Update(gql.Values{"due": "2026-03-02", "shipped": "2026-03-02T10:00:00Z"}).RequireOne(),
	} {
		if res, err := q.Returning("id").Run(ctx, engine); err != nil || len(res.Errors) > 0 {
			t.Fatal(res, err)
		}
	}
	// Inspect the stored representation without the driver's date coercion.
	var due, pickup, created, shipped string
	if err := db.QueryRow(`SELECT quote(due), quote(pickup), quote(created), quote(shipped) FROM deliveries WHERE id=1`).Scan(&due, &pickup, &created, &shipped); err != nil {
		t.Fatal(err)
	}
	if due != "'2026-03-02'" || pickup != "'14:30:00'" || created != "'2026-02-28 21:30:00'" || shipped != "'2026-03-02T10:00:00Z'" {
		t.Fatal(due, pickup, created, shipped)
	}
}

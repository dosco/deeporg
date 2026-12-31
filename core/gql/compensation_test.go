package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestRecoverableActionCompensatesAcrossSources(t *testing.T) {
	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	dbs := make(map[string]*sql.DB)
	for _, side := range []string{"east", "west"} {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT, visits INTEGER);
			INSERT INTO orders VALUES (1,'open',0);` + ddl); err != nil {
			t.Fatal(err)
		}
		dbs[side] = db
	}
	access := core.SourceAccessConfig{Read: "public", Write: "authenticated"}
	cfg := core.Config{Sources: []core.SourceConfig{
		{Name: "east", Kind: "database", Type: "sqlite", Default: true, Access: access},
		{Name: "west", Kind: "database", Type: "sqlite", Access: access},
	}}
	east := gql.From("orders").Database("east").ByID(1)
	west := gql.From("orders").Database("west").ByID(1)
	forward := gql.Roots(
		east.As("reserve").Require(gql.Eq("status", "open")).Update(gql.Values{"status": "reserved"}).Returning("id"),
		west.As("ship").Require(gql.Eq("status", "ready")).Update(gql.Values{"status": "shipped"}).Returning("id"),
	).Recoverable("east", gql.Param("key"))
	action, err := gql.CompensatingAction("placeOrder", forward, map[string]gql.Query{
		"reserve": east.Require(gql.Eq("status", "reserved")).Update(gql.Values{"status": "open", "visits": 1}).Returning("id"),
		"ship":    west.Require(gql.Eq("status", "shipped")).Update(gql.Values{"status": "ready"}).Returning("id"),
	}, "key")
	if err != nil {
		t.Fatal(err)
	}
	newEngine := func() *core.GraphJin {
		t.Helper()
		engine, err := core.NewGraphJin(&cfg, dbs["east"], core.OptionSetDatabases(dbs), core.OptionSetActions(action))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		return engine
	}
	ctx := context.WithValue(t.Context(), core.UserIDKey, "operator")
	check := func(engine *core.GraphJin, replay bool) {
		t.Helper()
		res, err := gql.Call(ctx, engine, "placeOrder", gql.Vars{"key": "order-1"})
		if !errors.Is(err, core.ErrMatchCount) || res == nil || res.Extensions == nil || len(res.Extensions.ChangeSetWrites) != 2 {
			t.Fatalf("recoverable action result %+v: %v", res, err)
		}
		writes := res.Extensions.ChangeSetWrites
		if writes[0].Status != core.SourceWriteApplied || writes[0].Compensation != core.SourceWriteApplied ||
			writes[0].CompensationReplay != replay || writes[1].Status != core.SourceWriteNotRun || writes[1].Replay != replay {
			t.Fatalf("unexpected recovery outcomes %+v", writes)
		}
	}
	engine := newEngine()
	check(engine, false)
	// If a repeated call could advance the failed step, this change would
	// allow it. The committed decision remains binding across engines.
	if _, err := dbs["west"].Exec("UPDATE orders SET status='ready' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	check(newEngine(), true)
	var status string
	var visits int
	if err := dbs["east"].QueryRow("SELECT status,visits FROM orders WHERE id=1").Scan(&status, &visits); err != nil || status != "open" || visits != 1 {
		t.Fatalf("compensation changed state to %q, %d: %v", status, visits, err)
	}
	if err := dbs["west"].QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "ready" {
		t.Fatalf("previously rejected step became %q: %v", status, err)
	}
	if _, err := dbs["west"].Exec("UPDATE orders SET status='open' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbs["east"].Exec(`CREATE TRIGGER postpone_restore BEFORE UPDATE OF status ON orders
		WHEN OLD.status='reserved' AND NEW.status='open' BEGIN SELECT RAISE(ABORT,'restore unavailable'); END;`); err != nil {
		t.Fatal(err)
	}
	args := gql.Vars{"key": "interrupted-order"}
	res, err := gql.Call(ctx, engine, "placeOrder", args)
	if !errors.Is(err, core.ErrMatchCount) || res == nil || res.Extensions == nil ||
		res.Extensions.ChangeSetWrites[0].Compensation != core.SourceWriteUnknown {
		t.Fatalf("interrupted compensation: %+v %v", res, err)
	}
	if _, err := dbs["east"].Exec("DROP TRIGGER postpone_restore"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbs["west"].Exec("UPDATE orders SET status='ready' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	res, err = gql.Call(ctx, newEngine(), "placeOrder", args)
	if !errors.Is(err, core.ErrMatchCount) || res == nil || res.Extensions == nil ||
		res.Extensions.ChangeSetWrites[0].Compensation != core.SourceWriteApplied || res.Extensions.ChangeSetWrites[0].CompensationReplay {
		t.Fatalf("resumed compensation: %+v %v", res, err)
	}
	if err := dbs["west"].QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "ready" {
		t.Fatalf("resumed compensation ran the rejected forward step: %q, %v", status, err)
	}
	for _, cases := range []struct {
		limit int
		err   error
	}{{1, core.ErrDatabaseCallBudgetExceeded}, {2, nil}} {
		query := gql.Roots(east.As("left").Select("id"), west.As("right").Select("id")).BudgetWithDatabaseCalls(0, 0, cases.limit)
		res, err := query.Run(ctx, engine)
		if !errors.Is(err, cases.err) || err == nil && string(res.Data) != `{"left":{"id":1},"right":{"id":1}}` {
			t.Fatalf("cross-source budget %d: %+v %v", cases.limit, res, err)
		}
	}
}

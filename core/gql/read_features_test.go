package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestDatabaseBudgetRollsBackGuardedMutation(t *testing.T) {
	engine, db, ctx := fixture(t)
	update := gql.From("orders").ByID(1).Require(gql.Eq("status", "new"))
	mutation := update.Update(gql.Values{"status": "closed"}).Returning("id")
	limited, err := core.WithDatabaseCallBudget(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	response, err := mutation.BudgetWithDatabaseCalls(1, 0, 100).Run(limited, engine)
	if !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) || response == nil || len(response.Errors) != 1 ||
		response.Errors[0].Extensions["code"] != "DATABASE_CALL_BUDGET_EXCEEDED" {
		t.Fatalf("parent budget was not enforced: %+v %v", response, err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
		t.Fatalf("budgeted mutation left status %q: %v", status, err)
	}
	if _, err := mutation.BudgetWithDatabaseCalls(1, 0, 100).Run(ctx, engine); err != nil {
		t.Fatalf("guarded mutation with adequate budget: %v", err)
	}
}

func TestTemporalAndComputed(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE ledger (id INTEGER PRIMARY KEY, valid_from INTEGER NOT NULL, valid_to INTEGER, price INTEGER, quantity INTEGER);
		INSERT INTO ledger VALUES (1,0,10,3,4),(2,10,NULL,5,4);`); err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite", Default: true, Access: core.SourceAccessConfig{Read: "public"}}},
		Roles: []core.Role{{Name: "limited"}},
		Tables: []core.Table{{Name: "ledger", Source: "main",
			Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"},
			Computed: map[string]string{"total": "{mul: [price, quantity]}"},
		}},
	}
	cfg.Sources[0].Access.Grants = []core.SourceAccessGrant{{Role: "limited", Tables: []core.SourceAccessGrantTable{
		{Name: "ledger", Columns: []string{"id", "quantity"}},
	}}}
	engine, err := core.NewGraphJin(&cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	limited := core.WithRequestAccess(context.WithValue(t.Context(), core.UserIDKey, 1), core.RequestAccess{
		Role: "limited", Sources: map[string]bool{"main": false},
	})
	for _, query := range []string{`query { ledger { id total } }`, `query { ledger(as_of: 10) { id } }`,
		`query { ledger(where: {total: {gt: 10}}) { id } }`} {
		if _, err := engine.GraphQL(limited, query, nil, nil); err == nil {
			t.Errorf("restricted caller read a hidden column through %s", query)
		}
	}
	for _, c := range []context.Context{limited, t.Context()} {
		r, err := engine.GraphQL(c, `query IntrospectionQuery { __schema { types { name } } }`, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"total", "as_of"} {
			if visible := strings.Contains(string(r.Data), `"name":"`+name+`"`); visible == (c == limited) {
				t.Errorf("limited=%v, unexpected visibility for %s", c == limited, name)
			}
		}
	}
	for _, tc := range []struct {
		at   int
		want string
	}{
		{-1, `{"ledger":[]}`},
		{9, `{"ledger":[{"id":1,"total":12}]}`},
		{10, `{"ledger":[{"id":2,"total":20}]}`},
	} {
		r, err := gql.From("ledger").Select("id", "total").AsOf(tc.at).Run(t.Context(), engine)
		if err != nil || string(r.Data) != tc.want {
			t.Fatalf("at %d got %+v, want %s: %v", tc.at, r, tc.want, err)
		}
	}
	filtered, err := gql.From("ledger").Select("id").
		Where(gql.Gte("total", gql.Bind(20)), gql.Lt("total", 21)).Run(t.Context(), engine)
	if err != nil || string(filtered.Data) != `{"ledger":[{"id":2}]}` {
		t.Fatalf("computed filter: %+v, %v", filtered, err)
	}
	if _, err := engine.GraphQL(t.Context(), `query { ledger(where: {total: {like: "20"}}) { id } }`, nil, nil); err == nil {
		t.Fatal("computed filter accepted a text operator")
	}
}

func TestContractAndExplain(t *testing.T) {
	engine, db, ctx := fixture(t)
	row := gql.From("orders").ByID(1).Select("id", "status")
	r, err := row.Contract().Run(ctx, engine)
	if err != nil || r.Extensions == nil || r.Extensions.Contract == nil ||
		!r.Extensions.Contract.Permissions.Visible || !r.Extensions.Contract.AtomicChangeSet {
		t.Fatalf("contract: %+v %v", r, err)
	}
	update := row.RequireOne().Update(gql.Values{"status": "changed"})
	p, err := update.Explain(ctx, engine)
	if err != nil || len(p.Roots) != 1 || !p.Roots[0].MatchOne || p.Roots[0].Source != "main" {
		t.Fatalf("plan: %+v %v", p, err)
	}
	var name string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&name); err != nil || name != "new" {
		t.Fatalf("explain wrote state %q, %v", name, err)
	}
}

func TestLiveQuery(t *testing.T) {
	engine, _, ctx := fixture(t)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows := gql.From("orders").Select("id", "status").OrderBy(gql.Asc("id"))
	events, err := rows.Live(ctx, engine, map[string]string{"orders": "id"}, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	first := <-events
	if first.Err != nil || !first.Changes.Reset || len(first.Changes.Roots["orders"].Upserted) != 2 {
		t.Fatalf("initial view: %+v", first)
	}
	if _, err := gql.From("orders").ByID(1).Update(gql.Values{"status": "closed"}).Returning("id").Run(ctx, engine); err != nil {
		t.Fatal(err)
	}
	select {
	case batch := <-events:
		got := batch.Changes.Roots["orders"].Upserted
		if batch.Err != nil || batch.Changes.Reset || len(got) != 1 || !strings.Contains(string(got[0]), "closed") {
			t.Fatalf("updated view: %+v", batch)
		}
	case <-ctx.Done():
		t.Fatal("committed write did not refresh the live view")
	}
}

func TestLiveQueryAttachedBeforeCommit(t *testing.T) {
	db, err := sql.Open("sqlite3", t.TempDir()+"/live.db?_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT); INSERT INTO items VALUES (1,'before')"); err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Sources: []core.SourceConfig{{Name: "main", Kind: "database", Type: "sqlite",
		Access: core.SourceAccessConfig{Read: "public", Write: "authenticated"}}}}
	engine, err := core.NewGraphJin(&cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, 1), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var events <-chan core.QueryChangeBatch
	err = core.RunCacheTransaction(ctx, tx, func(ctx context.Context) error {
		if _, err := engine.GraphQL(ctx, `mutation { items(id: 1, update: {val: "after"}) { id } }`, nil, &core.RequestConfig{Tx: tx}); err != nil {
			return err
		}
		events, err = engine.LiveQuery(ctx, `query { items { id val } }`, nil, map[string]string{"items": "id"}, nil, time.Hour)
		if err != nil {
			return err
		}
		initial := <-events
		if initial.Err != nil {
			return initial.Err
		}
		rows := initial.Changes.Roots["items"].Upserted
		if len(rows) != 1 || !strings.Contains(string(rows[0]), "before") {
			t.Fatalf("view observed an uncommitted change: %+v", initial)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case changed := <-events:
		rows := changed.Changes.Roots["items"].Upserted
		if changed.Err != nil || len(rows) != 1 || !strings.Contains(string(rows[0]), "after") {
			t.Fatalf("committed view: %+v", changed)
		}
	case <-ctx.Done():
		t.Fatal("view attached during the transaction missed the commit")
	}
}

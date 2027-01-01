package gql_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestAtomicChangeSet(t *testing.T) {
	engine, db, ctx := fixture(t)
	readStatus := func(id int, want string) {
		t.Helper()
		var status string
		if err := db.QueryRow("SELECT status FROM orders WHERE id=?", id).Scan(&status); err != nil || status != want {
			t.Fatalf("status(%d) = %q, want %q, err %v", id, status, want, err)
		}
	}
	row := gql.From("orders")
	update := row.As("updateOrder").ByID(1).RequireOne().
		Update(gql.Values{"status": "paid"}).Returning("id", "status")
	missing := row.As("checkMissing").ByID(200).RequireOne().Delete().Returning("id")
	insert := row.As("newOrder").Insert(gql.Values{"id": 10, "status": "new"}).Returning("id")
	nonatomic := gql.Roots(update, insert)
	if _, _, err := nonatomic.Build(); err == nil {
		t.Fatal("mixed writes without @atomic compiled")
	}
	if _, err := gql.ChangeSet(update, missing).Run(ctx, engine); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("expected rollback on stale second root: %v", err)
	}
	readStatus(1, "new")
	if err := core.RunSQLiteTransaction(ctx, db, nil, func(ctx context.Context, tx *sql.Tx) error {
		_, err := gql.ChangeSet(update, insert).RunWith(ctx, engine, nil, &core.RequestConfig{Tx: tx})
		return err
	}); !errors.Is(err, core.ErrAtomicChangeSetUnavailable) {
		t.Fatalf("ordinary caller joined a managed change set transaction: %v", err)
	}
	readStatus(1, "new")
	result, err := gql.ChangeSet(update, insert).Run(ctx, engine)
	if err != nil || !strings.Contains(string(result.Data), "newOrder") {
		t.Fatalf("mixed atomic mutation: %+v %v", result, err)
	}
	readStatus(1, "paid")
	readStatus(10, "new")

	ddl, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err := engine.Reload(); err != nil {
		t.Fatal(err)
	}
	second := row.As("second").ByID(2).RequireOne().Update(gql.Values{"status": "closed"}).Returning("id")
	batch := gql.ChangeSet(update, second).Receipt("change-set-1")
	for _, replay := range []bool{false, true} {
		result, err := batch.Run(ctx, engine)
		if err != nil || result.Extensions == nil || result.Extensions.Receipt == nil || result.Extensions.Receipt.Replay != replay {
			t.Fatalf("batch receipt replay=%t: %+v %v", replay, result, err)
		}
	}
	readStatus(2, "closed")

	_, err = engine.GraphQL(ctx, `mutation Review @atomic {
		first: orders(id: 1, require_one: true, update: {status: "closed"}) { id }
		next: orders(id: 1, require: {status: {eq: "closed"}}, update: {status: "new"}) { id }
	}`, nil, nil)
	if err != nil {
		t.Fatalf("text roots execute in document order: %v", err)
	}
	readStatus(1, "new")
}

func TestAtomicChangeSetReviewed(t *testing.T) {
	engine, db, ctx := fixture(t)
	row := gql.From("orders").Select("id", "status")
	review := row.OrderBy(gql.Asc("id"))
	a := row.As("one").ByID(1).RequireOne().Update(gql.Values{"status": "closed"})
	b := row.As("two").ByID(2).RequireOne().Update(gql.Values{"status": "closed"})
	write := gql.ChangeSet(a, b)
	preview, err := write.PreviewMutation(ctx, engine, review, nil, nil)
	if err != nil || strings.Count(string(preview.After), "closed") != 2 || len(preview.Targets) != 1 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	count := func(want int) {
		t.Helper()
		var got int
		if err := db.QueryRow("SELECT COUNT(*) FROM orders WHERE status='closed'").Scan(&got); err != nil || got != want {
			t.Fatalf("closed rows = %d, want %d, err %v", got, want, err)
		}
	}
	count(0)
	if _, err := engine.ApplyReviewedMutation(ctx, preview); err != nil {
		t.Fatal(err)
	}
	count(2)
}

func TestChangeSetBudget(t *testing.T) {
	engine, db, ctx := fixture(t)
	row := gql.From("orders").Select("id").Update(gql.Values{"status": "invalid"})
	if _, err := gql.ChangeSet(row.As("first").ByID(1), row.As("second").ByID(2)).Budget(1, 0).Run(ctx, engine); err == nil {
		t.Fatal("budget accepted too many roots")
	}
	var got int
	if err := db.QueryRow("SELECT COUNT(*) FROM orders WHERE status='invalid'").Scan(&got); err != nil || got != 0 {
		t.Fatalf("budget rejection executed writes: %d %v", got, err)
	}
}

package gql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestMutationTargets(t *testing.T) {
	for _, query := range []string{
		`query { orders { id } }`,
		`mutation {orders(insert:{id:3}){id}}`,
		`mutation {orders(where:{},delete:true){id}}`,
		`mutation {orders(where:{id:{eq:1}},where:{id:{eq:2}},delete:true){id}}`,
		`mutation {orders(where:{id:{eq:1}},limit:1,delete:true){id}}`,
		`mutation {x:orders(where:{id:{eq:1}},delete:true){id} y:orders(where:{id:{eq:2}},delete:true){id}}`,
	} {
		doc, err := core.ParseDocument(query)
		if err != nil {
			continue
		}
		if _, err := gql.MutationTargets(doc); !errors.Is(err, core.ErrMutationPreviewUnavailable) {
			t.Fatalf("accepted %s: %v", query, err)
		}
	}
	engine, _, ctx := fixture(t)
	doc, err := core.ParseDocument(`mutation Pick($id:Int=1) { chosen:orders(where:{and:[{id:{eq:$id}},{status:{neq:"done"}}]},update:{status:"changed"}) @database(name:"main") { id } }`)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := gql.MutationTargets(doc)
	if err != nil {
		t.Fatal(err)
	}
	read, _, err := targets.Select("id").Build()
	if err != nil || !strings.Contains(read.String(), "@database") || strings.Contains(read.String(), "update:") {
		t.Fatalf("derived read: %v %v", read, err)
	}
	for _, tc := range []struct{ vars, want string }{{"{}", `{"id":1}`}, {`{"id":2}`, `{"id":2}`}} {
		res, err := engine.Execute(ctx, read, json.RawMessage(tc.vars), nil)
		if err != nil || !strings.Contains(string(res.Data), tc.want) {
			t.Fatalf("%v: %v %v", read, res, err)
		}
	}
}

func TestDurableRowReview(t *testing.T) {
	engine, db, ctx := fixture(t)
	if _, err := db.Exec("UPDATE orders SET shop_id=9007199254740992 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	targets := gql.From("orders").Where(gql.Gte("id", gql.Param("min")))
	build := func(q gql.Query) core.Document {
		t.Helper()
		doc, _, err := q.Build()
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	r := core.RowReview{Source: "main", Root: "orders", Keys: []string{"id"}, Variables: json.RawMessage(`{"min":1}`),
		Count: build(targets.Select("count_id")), Rows: build(targets.Select("id", "shop_id").OrderBy(gql.Asc("id")).Limit(2))}
	begin := func() *sql.Tx {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		return tx
	}
	tx := begin()
	digest, err := engine.PreviewRowsTx(ctx, tx, r, func(ctx context.Context, rows []map[string]any) error {
		if len(rows) != 2 || rows[1]["shop_id"] != json.Number("9007199254740992") {
			t.Fatalf("reviewed rows %v", rows)
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM orders")
		return err
	})
	if err != nil || digest == "" {
		t.Fatalf("preview %s %v", digest, err)
	}
	apply := func() error {
		t.Helper()
		tx := begin()
		return core.RunCacheTransaction(ctx, tx, func(ctx context.Context) error {
			return engine.ApplyReviewedRowsTx(ctx, tx, r, digest, func(ctx context.Context) error {
				_, err := tx.ExecContext(ctx, "UPDATE orders SET shop_id=9007199254740993 WHERE id=2")
				return err
			})
		})
	}
	r.Rows = build(targets.Select("id", "shop_id").OrderBy(gql.Desc("id")).Limit(2))
	if err := apply(); err != nil {
		t.Fatalf("row order affected review: %v", err)
	}
	if err := apply(); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("lost integer precision: %v", err)
	}
	r.Rows = build(targets.Select("id", "shop_id").Limit(1))
	if err := apply(); !errors.Is(err, core.ErrMutationPreviewUnavailable) {
		t.Fatalf("incomplete selection: %v", err)
	}
}

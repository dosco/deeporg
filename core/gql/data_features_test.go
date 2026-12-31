package gql_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestFluentDataOperations(t *testing.T) {
	g, db, ctx := fixture(t)
	migration, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(migration); err != nil {
		t.Fatal(err)
	}
	if err := g.Reload(); err != nil {
		t.Fatal(err)
	}
	read := gql.From("orders").ByID(gql.Param("id")).Select("id", "status")
	vars := gql.Vars{"id": 1}
	p, err := read.Permissions().Fresh().Prepare(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	for _, caller := range []context.Context{ctx, t.Context()} {
		res, err := p.Run(caller, vars)
		if err != nil || res.Extensions == nil || res.Extensions.Permissions == nil || res.Extensions.Permissions.Update != (caller == ctx) || res.CacheHit() {
			t.Fatalf("permissions %+v %v", res, err)
		}
	}
	list := gql.From("orders").As("rows").Select("id", "status").OrderBy(gql.Asc("id"))
	keys := map[string]string{"rows": "id"}
	first, checkpoint, err := list.SyncQuery(ctx, g, keys, nil, nil, nil)
	if err != nil || !first.Reset || len(first.Roots["rows"].Upserted) != 2 {
		t.Fatalf("sync %+v %v", first, err)
	}
	write := gql.From("orders").ByID(gql.Param("id")).Require(gql.Eq("status", "new")).Update(gql.Values{"status": "paid"}).Returning("id", "status")
	preview, err := write.PreviewMutation(ctx, g, read, vars, nil)
	if err != nil || !strings.Contains(string(preview.After), "paid") {
		t.Fatalf("preview %+v %v", preview, err)
	}
	retry := write.Receipt("checkout-1")
	doc, raw, err := retry.Build(vars)
	if err != nil || strings.Contains(doc.String(), "checkout-1") {
		t.Fatalf("bound receipt %s %v", doc, err)
	}
	guarded := core.WithOperationJournal(ctx, doc.String(), nil, nil)
	if _, err := retry.Run(guarded, g, vars); !errors.Is(err, core.ErrIdempotencyUnavailable) {
		t.Fatalf("nested journal allowed %v", err)
	}
	res, err := retry.Run(ctx, g, vars)
	if err != nil || res.Extensions == nil || res.Extensions.Receipt == nil || res.Extensions.Receipt.ID == "" || res.Extensions.Receipt.Replay {
		t.Fatalf("receipt %+v %v", res, err)
	}
	replay, err := g.GraphQL(ctx, doc.String(), raw, nil)
	if err != nil || replay.Extensions == nil || replay.Extensions.Receipt == nil || !replay.Extensions.Receipt.Replay || replay.Extensions.Receipt.ID != res.Extensions.Receipt.ID || len(replay.Data) != 0 {
		t.Fatalf("replay %+v %v", replay, err)
	}
	if _, err := retry.Run(ctx, g, gql.Vars{"id": 2}); !errors.Is(err, core.ErrIdempotencyConflict) {
		t.Fatalf("conflict %v", err)
	}
	if _, err := g.ApplyReviewedMutation(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("stale review %v", err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	updates, err := list.WatchQueryChanges(watchCtx, g, keys, checkpoint, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case change := <-updates:
		if change.Err != nil || change.Changes.Reset || len(change.Changes.Roots["rows"].Upserted) != 1 {
			t.Fatalf("changes %+v", change)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no first poll")
	}
}

func TestInvalidDataDirectivesNeverWrite(t *testing.T) {
	g, db, ctx := fixture(t)
	for _, dir := range []string{"@fresh", "@permissions", "@history(revision:\"x\")", "@receipt", "@receipt(key:$missing)", "@receipt(key:1)", "@receipt(key:\"x\") @receipt(key:\"y\")", "@merge(base:\"x\") @receipt(key:\"y\")", "@merge(base:\"x\")", "@merge(base:\"x\",groups:$missing)"} {
		q := "mutation Edit " + dir + ` {orders(id:1,update:{status:"invalid"}){id}}`
		if _, err := g.GraphQL(ctx, q, nil, nil); err == nil {
			t.Errorf("accepted %s", dir)
		}
	}
	for _, action := range []string{"restore", "undo"} {
		if _, _, err := gql.From("orders").Arg(action, true).Select("id").Build(); err == nil {
			t.Errorf("untyped action %s", action)
		}
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
		t.Fatalf("unexpected write %q %v", status, err)
	}
}

func TestDataDirectiveDiscovery(t *testing.T) {
	g, db, ctx := fixture(t)
	response, err := g.GraphQL(ctx, `query IntrospectionQuery { __schema { directives { name locations } } }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var intro core.IntroResult
	if err := json.Unmarshal(response.Data, &intro); err != nil {
		t.Fatal(err)
	}
	for name, location := range map[string]string{"database": "FIELD", "permissions": "QUERY", "fresh": "QUERY", "history": "QUERY", "merge": "MUTATION", "receipt": "MUTATION"} {
		count := 0
		for _, d := range intro.Schema.Directives {
			if d.Name == name {
				count++
				if !slices.Equal(d.Locations, []string{location}) {
					t.Errorf("@%s on %v", name, d.Locations)
				}
			}
		}
		if count != 1 {
			t.Errorf("found @%s %d times", name, count)
		}
	}
	const saved = `query Details @permissions @fresh {orders(id:$id){id status}}`
	view, err := g.GraphQLBySavedQuery(ctx, &core.SavedQueryDetails{Name: "Details", Query: saved}, []byte(`{"id":1}`), nil)
	if err != nil || view.Extensions == nil || view.Extensions.Permissions == nil || !view.Extensions.Permissions.Update || view.CacheControl() != "private, no-store" {
		t.Fatalf("saved permissions %+v %v", view, err)
	}
	const write = `mutation Pay @receipt(key:$key) {orders(id:1,update:{status:"paid"}){id}}`
	exp, err := g.ExplainQuery(write, []byte(`{"key":"pay-1"}`), "user")
	if err != nil || exp == nil || len(exp.Errors) != 0 {
		t.Fatalf("explain receipt %+v %v", exp, err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM orders WHERE id=1").Scan(&status); err != nil || status != "new" {
		t.Fatalf("explain wrote %q %v", status, err)
	}
}

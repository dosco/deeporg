package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadAndMergeRowRevisions(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "merge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, user_id TEXT NOT NULL, title TEXT, note TEXT, revision TEXT NOT NULL);
		CREATE TABLE _gj_revision_items(gj_change TEXT NOT NULL, gj_phase TEXT, gj_previous TEXT, gj_undo TEXT, gj_actor TEXT, gj_role TEXT, gj_scope TEXT, gj_shape TEXT, gj_at TEXT, id INTEGER NOT NULL, title TEXT, note TEXT, PRIMARY KEY(gj_change,gj_phase));
		INSERT INTO items VALUES(1,'alice','old title','old note','start');`)
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite",
		Access: SourceAccessConfig{Read: "owner", Write: "owner"}}}, Tables: []Table{{Name: "items", Source: "app",
		Revision: &RevisionPolicy{Column: "revision", HistoryColumns: []string{"title", "note"}}}}},
		db, OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), UserIDKey, "alice")
	ctx = context.WithValue(ctx, IdentityVarsKey, map[string]any{"account_id": "one"})
	const read = `query MergeItem($id:ID!){items(id:$id){id title note revision}}`
	const update = `mutation Edit {items(id:1,if_revision:"start",update:{title:"new title"}){revision}}`
	vars := []byte(`{"id":1}`)
	if _, err := g.GraphQL(ctx, update, nil, nil); err != nil {
		t.Fatal(err)
	}
	var first string
	if err := db.QueryRow("SELECT revision FROM items WHERE id=1").Scan(&first); err != nil {
		t.Fatal(err)
	}
	before, err := g.ReadRowRevision(ctx, read, vars, nil, "start")
	if err != nil || !strings.Contains(string(before.After), "old title") {
		t.Fatalf("starting revision %+v: %v", before, err)
	}
	current, err := g.ReadRowRevision(ctx, read, vars, nil, first)
	if err != nil || !strings.Contains(string(current.Before), "old title") || !strings.Contains(string(current.After), "new title") {
		t.Fatalf("audited revision %+v: %v", current, err)
	}
	other := context.WithValue(ctx, IdentityVarsKey, map[string]any{"account_id": "two"})
	if _, err := g.ReadRowRevision(other, read, vars, nil, first); !errors.Is(err, ErrRevisionHistoryUnavailable) {
		t.Fatalf("cross-account history: %v", err)
	}
	if _, err := g.ReadRowRevision(context.WithValue(ctx, UserIDKey, "bob"), read, vars, nil, first); !errors.Is(err, ErrRevisionHistoryUnavailable) {
		t.Fatalf("unreadable row history: %v", err)
	}
	const view = `query History @history(revision:$token) @permissions {items(id:1){id title revision}}`
	doc, err := ParseDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := g.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, caller := range []context.Context{ctx, other, context.WithValue(ctx, UserIDKey, "bob"), ctx} {
		res, err := plan.Run(caller, []byte(`{"token":"start"}`), nil)
		if caller != ctx {
			if !errors.Is(err, ErrRevisionHistoryUnavailable) || res.Extensions != nil || len(res.Data) != 0 {
				t.Fatalf("leaked history %+v %v", res, err)
			}
			continue
		}
		if err != nil || res.Extensions == nil || res.Extensions.History == nil || res.Extensions.Permissions == nil || !strings.Contains(string(res.Data), "new title") || !strings.Contains(string(res.Extensions.History.After), "old title") || strings.Contains(string(res.Extensions.History.After), "note") {
			t.Fatalf("history projection %+v %v", res, err)
		}
	}
	if _, err := g.GraphQL(ctx, `mutation Edit @merge(base:"start") {items(id:1,update:{note:"blocked"}){note revision:title}}`, nil, nil); err == nil || !strings.Contains(err.Error(), "revision field") {
		t.Fatalf("accepted fake revision field %v", err)
	}
	const grouped = `mutation Edit @merge(base:"start",groups:[["title","note"]]) {items(id:1,update:{note:"blocked"}){id title note revision}}`
	for _, explain := range []func() (*QueryExplanation, error){
		func() (*QueryExplanation, error) { return g.ExplainQuery(grouped, nil, "user") },
		func() (*QueryExplanation, error) { return g.ExplainQueryForDatabase("app", grouped, nil, "user") },
	} {
		info, err := explain()
		if err != nil || info == nil || len(info.Errors) > 0 {
			t.Fatalf("explain merge %+v %v", info, err)
		}
	}
	rejected, err := g.GraphQL(ctx, grouped, nil, nil)
	if !errors.Is(err, ErrRevisionConflict) || len(rejected.Errors) != 1 || rejected.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" || rejected.Errors[0].Extensions["fields"] == nil {
		t.Fatalf("grouped merge %+v %v", rejected, err)
	}
	var conflict *MergeConflict
	if _, err := g.MergeRow(ctx, read, vars, nil, "start", json.RawMessage(`{"note":"grouped"}`), []string{"note", "title"}); !errors.As(err, &conflict) || len(conflict.Fields) != 1 || conflict.Fields[0] != "title" {
		t.Fatalf("atomic group conflict %+v %v", conflict, err)
	}
	result, err := g.MergeRow(ctx, read, vars, nil, "start", json.RawMessage(`{"note":"new note"}`))
	if err != nil || !strings.Contains(string(result.Data), "new title") || !strings.Contains(string(result.Data), "new note") {
		t.Fatalf("independent merge %+v: %v", result, err)
	}
	if _, err := g.MergeRow(ctx, read, vars, nil, "start", json.RawMessage(`{"title":"oops"}`)); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("overlapping merge: %v", err)
	}
}

func TestSoftDeleteAcrossReadsAndRestore(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "lifecycle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, user_id TEXT NOT NULL, val TEXT, archived BOOLEAN NOT NULL DEFAULT false);
		INSERT INTO items VALUES(1,'alice','keep',false),(2,'alice','also keep',false);`)
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite",
		Access: SourceAccessConfig{Read: "owner", Write: "owner", Delete: "owner"}}}, Tables: []Table{{Name: "items", Source: "app", SoftDelete: &SoftDeletePolicy{Column: "archived"}}}}, db, OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), UserIDKey, "alice")
	for _, operation := range []string{
		`mutation {items(where:{user_id:{eq:"alice"}},delete:true){id}}`,
		`mutation {items(id:1,update:{archived:true}){id}}`,
		`mutation {items(id:1,restore:true){id}}`,
	} {
		if _, err := g.GraphQL(ctx, operation, nil, nil); err == nil {
			t.Fatalf("unexpected %s", operation)
		}
	}
	const archive = `mutation {items(id:1,delete:true){id val}}`
	if res, err := g.GraphQL(ctx, archive, nil, nil); err != nil || !strings.Contains(string(res.Data), "keep") {
		t.Fatalf("archive %+v, %v", res, err)
	}
	hidden, err := g.GraphQL(ctx, `query {items(id:1){id} counted:items {count_id}}`, nil, nil)
	if err != nil || !strings.Contains(string(hidden.Data), `"items":null`) || !strings.Contains(string(hidden.Data), `"count_id":1`) {
		t.Fatalf("archived visibility %s %v", hidden.Data, err)
	}
	if _, err := g.GraphQL(context.WithValue(ctx, UserIDKey, "bob"), `mutation {items(id:1,restore:true){id}}`, nil, nil); !errors.Is(err, ErrMatchCount) {
		t.Fatalf("other owner restore %v", err)
	}
	if _, err := g.GraphQL(ctx, `mutation {items(id:1,restore:true){id val}}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	var archived bool
	if err := db.QueryRow("SELECT archived FROM items WHERE id=1").Scan(&archived); err != nil || archived {
		t.Fatalf("archived %v %v", archived, err)
	}
}

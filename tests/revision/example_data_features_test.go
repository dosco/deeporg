package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4"
	_ "github.com/mattn/go-sqlite3"
)

// Run with go test -count=1 ./tests/revision -run '^Example_dataFeatures$'.
// Use application migrations and a verified caller identity in a real service.
func Example_dataFeatures() {
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	dir, err := os.MkdirTemp("", "graphjin-example-")
	must(err)
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite3", filepath.Join(dir, "app.db"))
	must(err)
	defer db.Close()

	// Provision each private store once, before schema discovery.
	exec := func(stmt string) { _, err := db.Exec(stmt); must(err) }
	exec(`CREATE TABLE jobs(id INTEGER PRIMARY KEY, phase TEXT NOT NULL, note TEXT);
	INSERT INTO jobs VALUES(1,'open','queued');
	CREATE TABLE items(id INTEGER PRIMARY KEY, title TEXT, note TEXT, revision TEXT NOT NULL);
	INSERT INTO items VALUES(1,'draft','initial','start');
	CREATE TABLE _gj_revision_items(
	  gj_change TEXT NOT NULL, gj_phase TEXT NOT NULL, gj_previous TEXT, gj_undo TEXT,
	  gj_actor TEXT, gj_role TEXT, gj_scope TEXT, gj_shape TEXT, gj_at TIMESTAMP,
	  id INTEGER NOT NULL, title TEXT, note TEXT, PRIMARY KEY(gj_change,gj_phase));`)
	receipts, err := core.MutationReceiptDDL("sqlite")
	must(err)
	exec(receipts)
	events, err := core.MutationEventDDL("sqlite")
	must(err)
	for _, stmt := range events {
		exec(stmt)
	}

	cache, err := serv.NewMemoryCache(serv.CachingConfig{TTL: 120}, 128)
	must(err)
	defer cache.Close()
	cfg := core.Config{
		CacheTrackingEnabled: true,
		Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "sqlite",
			Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}},
		Tables: []core.Table{
			{Name: "jobs", Source: "app", WritePreconditions: &core.WritePreconditions{Update: `{phase:{eq:"open"}}`}},
			{Name: "items", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"title", "note"}}},
		},
	}
	engine, err := core.NewGraphJin(&cfg, db, core.OptionSetDBSchemaWatcherDisabled(true),
		core.OptionSetResponseCache(cache), core.OptionSetMutationEvents("app"))
	must(err)
	defer engine.Close()
	ctx := context.WithValue(context.Background(), core.UserIDKey, "alice")

	job := gql.From("jobs").ByID(1).Select("id", "phase", "note")
	read := job.Named("Job")
	for _, caller := range []context.Context{ctx, ctx, core.WithoutDataCache(ctx)} {
		result, err := read.Run(caller, engine)
		must(err)
		fmt.Println("cache hit", result.CacheHit())
	}
	actions, err := job.Permissions().Run(ctx, engine)
	must(err)
	fmt.Println("can edit", actions.Extensions.Permissions.Update)

	list := gql.From("jobs").Select("id", "note").OrderBy(gql.Asc("id"))
	keys := map[string]string{"jobs": "id"}
	_, checkpoint, err := list.SyncQuery(ctx, engine, keys, nil, nil, nil)
	must(err)
	write := job.Require(gql.Eq("phase", "open")).Update(gql.Values{"note": "ready"}).Receipt("job-1-ready")
	for range 2 {
		result, err := write.Run(ctx, engine)
		must(err)
		fmt.Println("replay", result.Extensions.Receipt.Replay)
	}
	after, err := read.Run(ctx, engine)
	must(err)
	fmt.Println("cache hit after edit", after.CacheHit())
	delta, _, err := list.SyncQuery(ctx, engine, keys, checkpoint, nil, nil)
	must(err)
	fmt.Println("changed jobs", len(delta.Roots["jobs"].Upserted))

	// Show preview.Before and preview.After and get approval before confirming.
	finish := job.RequireOne().Update(gql.Values{"phase": "done"})
	preview, err := finish.PreviewMutation(ctx, engine, job, nil, nil)
	must(err)
	_, err = engine.ApplyReviewedMutation(ctx, preview)
	must(err)
	_, err = engine.ApplyReviewedMutation(ctx, preview)
	fmt.Println("stale review", errors.Is(err, core.ErrReviewedDataChanged))

	// Two editors read the same item. They change different fields.
	item := gql.From("items").ByID(1).Select("id", "title", "note", "revision")
	token := func(r *core.Result, err error) string {
		must(err)
		var data struct{ Items struct{ Revision string } }
		must(json.Unmarshal(r.Data, &data))
		return data.Items.Revision
	}
	base := token(item.Run(ctx, engine))
	first := token(item.IfRevision(base).Update(gql.Values{"title": "final"}).Run(ctx, engine))
	snapshot, err := item.History(first).Run(ctx, engine)
	must(err)
	fmt.Println("history starts at base", snapshot.Extensions.History.Previous == base)
	latest := token(item.MergeFrom(base).Update(gql.Values{"note": "checked"}).Run(ctx, engine))
	_, err = item.Undo(first).Run(ctx, engine)
	fmt.Println("stale undo", errors.Is(err, core.ErrRevisionConflict))
	undone := token(item.Undo(latest).Run(ctx, engine))
	fmt.Println("undo created a revision", undone != latest && undone != first)

	// Only successful commits publish events. Persist the last processed position.
	changes, err := engine.ReadMutationEvents(ctx, "app", 0)
	must(err)
	fmt.Println("committed changes", len(changes))
	// Output:
	// cache hit false
	// cache hit true
	// cache hit false
	// can edit true
	// replay false
	// replay true
	// cache hit after edit false
	// changed jobs 1
	// stale review true
	// history starts at base true
	// stale undo true
	// undo created a revision true
	// committed changes 5
}

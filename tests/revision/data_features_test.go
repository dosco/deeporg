package revision_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/tests/v4/hostedemu"
	"github.com/dosco/graphjin/tests/v4/hostedemu/bigquery"
	"github.com/dosco/graphjin/tests/v4/hostedemu/redshift"
	"github.com/dosco/graphjin/tests/v4/hostedemu/snowflake"
)

func TestCoreDataFeaturesSQL(t *testing.T) {
	kind, dsn := os.Getenv("GJ_REVISION_DB"), os.Getenv("GJ_REVISION_DSN")
	driver := kind
	switch kind {
	case "", "sqlite":
		kind, driver, dsn = "sqlite", "sqlite3", filepath.Join(t.TempDir(), "features.db")+"?_busy_timeout=10000&_journal_mode=WAL"
	case "mariadb":
		driver = "mysql"
	case "mssql":
		driver = "sqlserver"
	}
	var adapter hostedemu.Adapter
	marker, tick := "BOOLEAN NOT NULL DEFAULT FALSE", "TIMESTAMP"
	switch kind {
	case "bigquery":
		adapter = bigquery.NewAdapter()
	case "snowflake":
		adapter = snowflake.NewAdapter()
	case "redshift":
		adapter = redshift.NewLegacyAdapter()
	case "mssql":
		marker, tick = "BIT NOT NULL DEFAULT 0", "DATETIME2"
	case "oracle":
		marker = "NUMBER(1) DEFAULT 0 NOT NULL"
	}
	writableTransactions := adapter == nil
	ddl := []string{
		"CREATE TABLE feature_jobs (id INTEGER NOT NULL PRIMARY KEY, phase VARCHAR(64), note VARCHAR(64))",
		"CREATE TABLE feature_archive (id INTEGER NOT NULL PRIMARY KEY, title VARCHAR(64), archived " + marker + ")",
		"CREATE TABLE feature_revisions (id INTEGER NOT NULL PRIMARY KEY, title VARCHAR(64), note VARCHAR(64), revision VARCHAR(64) NOT NULL)",
	}
	if kind == "bigquery" {
		for i, stmt := range ddl {
			ddl[i] = strings.NewReplacer("INTEGER", "INT64", "PRIMARY KEY", "PRIMARY KEY NOT ENFORCED", "VARCHAR(64)", "STRING", "BOOLEAN NOT NULL DEFAULT FALSE", "BOOL DEFAULT FALSE NOT NULL").Replace(stmt)
		}
	}
	var db *sql.DB
	var err error
	if adapter != nil {
		seed := filepath.Join(t.TempDir(), "seed.sql")
		if err := os.WriteFile(seed, []byte(strings.Join(ddl, ";\n")+";"), 0600); err != nil {
			t.Fatal(err)
		}
		db = sql.OpenDB(hostedemu.NewConnector(hostedemu.Config{SeedPath: seed, Backend: hostedemu.BackendDuckDB, Fallback: hostedemu.FallbackStrict}, adapter))
	} else {
		db, err = sql.Open(driver, dsn)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer db.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, "tester")
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if adapter == nil {
		names := []string{"feature_jobs", "feature_archive", "feature_revisions"}
		for i, stmt := range ddl {
			exec(stmt)
			defer db.Exec("DROP TABLE " + names[i])
		}
	}
	exec("INSERT INTO feature_jobs(id,phase,note) VALUES(1,'open','initial')")
	exec("INSERT INTO feature_jobs(id,phase,note) VALUES(2,'closed','other')")
	switch kind {
	case "sqlite", "postgres", "mysql", "mariadb":
		store, err := core.InspectStoreCompiler(ctx, db, kind, "", "feature_jobs")
		if err != nil {
			t.Fatal(err)
		}
		// Exercise the same row compiler used by samples and seed scripts.
		sum := gql.Field("total").Arg("expr", gql.Object(gql.Arg("sum", gql.Enum("id"))))
		doc, err := gql.Rows("feature_jobs").Select(sum).Build()
		if err != nil {
			t.Fatal(err)
		}
		var total int64
		if err := store.PrepareDocument(doc).Row(ctx, db).Scan(&total); err != nil || total != 3 {
			t.Fatalf("inspected store aggregate: %d, %v", total, err)
		}
		count := gql.Field("frequency").As("frequency").Arg("expr", gql.Object(gql.Arg("count", "*")))
		doc, err = gql.Rows("feature_jobs").Select("phase", count).GroupBy("phase").
			OrderBy(gql.Desc("frequency"), gql.Asc("phase")).Limit(1).Build()
		if err != nil {
			t.Fatal(err)
		}
		var phase string
		if err := store.PrepareDocument(doc).Row(ctx, db).Scan(&phase, &total); err != nil || phase != "closed" || total != 1 {
			t.Fatalf("inspected store grouping: %q, %d, %v", phase, total, err)
		}
		doc, err = gql.Rows("feature_archive").Select("id").Build()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.PrepareDocument(doc).Err(); err == nil {
			t.Fatal("inspected store accepted an unregistered table")
		}
	}
	active := "FALSE"
	if kind == "oracle" || kind == "mssql" {
		active = "0"
	}
	exec("INSERT INTO feature_archive(id,title,archived) VALUES(1,'active'," + active + ")")
	exec("INSERT INTO feature_revisions(id,title,note,revision) VALUES(1,'old title','old note','start')")
	conf := core.Config{
		CacheTrackingEnabled: true,
		Sources:              []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}}},
		Tables:               []core.Table{{Name: "feature_jobs", Source: "app", WritePreconditions: &core.WritePreconditions{Update: `{phase:{eq:"open"}}`}}},
	}
	quotePrivate := func(table string) string {
		if kind == "oracle" {
			return `"` + strings.ToUpper(table) + `"`
		}
		return table
	}
	conf.Tables = append(conf.Tables, core.Table{Name: "feature_archive", Source: "app", SoftDelete: &core.SoftDeletePolicy{Column: "archived"}})
	if writableTransactions {
		statements, err := core.MutationEventDDL(kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range statements {
			exec(stmt)
		}
		for _, table := range []string{"_graphjin_change_head", "_graphjin_change_events", "_graphjin_mutation_receipts", "_gj_revision_feature_revisions"} {
			defer db.Exec("DROP TABLE " + quotePrivate(table))
		}
		receipt, err := core.MutationReceiptDDL(kind)
		if err != nil {
			t.Fatal(err)
		}
		exec(receipt)
		exec("CREATE TABLE " + quotePrivate("_gj_revision_feature_revisions") + " (gj_change VARCHAR(64) NOT NULL, gj_phase VARCHAR(8) NOT NULL, gj_previous VARCHAR(64), gj_undo VARCHAR(64), gj_actor VARCHAR(128), gj_role VARCHAR(128), gj_scope VARCHAR(128), gj_shape VARCHAR(64), gj_at " + tick + ", id INTEGER NOT NULL,title VARCHAR(64), note VARCHAR(64),PRIMARY KEY(gj_change,gj_phase))")
		conf.Tables = append(conf.Tables, core.Table{Name: "feature_revisions", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"title", "note"}}})
	}
	options := []core.Option{core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)())}
	gj, err := core.NewGraphJin(&conf, db, options...)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	const visible = `query {feature_jobs(id:1){id phase}}`
	permission, err := gj.InspectRowPermissions(ctx, visible, nil, nil)
	if err != nil || !permission.Visible || !permission.Update {
		t.Fatalf("open job permission %+v: %v", permission, err)
	}
	closed, err := gj.InspectRowPermissions(ctx, `query {feature_jobs(id:2){id phase}}`, nil, nil)
	if err != nil || !closed.Visible || closed.Update {
		t.Fatalf("guarded job permission %+v: %v", closed, err)
	}
	for _, id := range []int{1, 2} {
		got, err := gql.From("feature_jobs").Database("app").ByID(id).Select("id", "phase").Permissions().Fresh().Run(ctx, gj)
		if err != nil || got.CacheHit() || got.Extensions == nil || got.Extensions.Permissions == nil || got.Extensions.Permissions.Update != (id == 1) {
			t.Fatalf("row permission %d %+v %v", id, got, err)
		}
	}
	const blocked = `mutation {feature_jobs(require:{phase:{eq:"closed"}},id:2,update:{note:"never"}){id}}`
	if _, err := gj.GraphQL(ctx, blocked, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("table guard: %v", err)
	}
	const list = `query FeatureView {feature_jobs(order_by:{id:asc}){id note}}`
	keys := map[string]string{"feature_jobs": "id"}
	initial, last, err := gj.SyncQuery(ctx, list, nil, nil, keys, nil)
	if err != nil || len(initial.Roots["feature_jobs"].Upserted) != 2 {
		t.Fatalf("initial sync %+v: %v", initial, err)
	}
	const edit = `mutation {feature_jobs(id:1,update:{note:"changed"},require:{phase:{eq:"open"}}){id note}}`
	if res, err := gj.GraphQL(ctx, edit, nil, nil); err != nil || !matchResultHas(t, res, `"note":"changed"`) {
		t.Fatalf("matched edit %+v: %v", res, err)
	}
	delta, _, err := gj.SyncQuery(ctx, list, nil, nil, keys, last)
	if err != nil || delta.Reset || len(delta.Roots["feature_jobs"].Upserted) != 1 {
		t.Fatalf("sync update %+v: %v", delta, err)
	}
	if !writableTransactions {
		for _, mut := range []string{`mutation {feature_archive(id:1,delete:true){id}}`, `mutation {feature_archive(id:1,restore:true){id}}`} {
			if res, err := gj.GraphQL(ctx, mut, nil, nil); err != nil || !matchResultHas(t, res, `"id":1`) {
				t.Fatalf("archive lifecycle result %+v: %v", res, err)
			}
		}
		if kind == "bigquery" {
			exec("INSERT INTO feature_archive(id,title,archived) VALUES(1,'duplicate',TRUE)")
			if _, err := gj.GraphQL(ctx, `mutation {feature_archive(id:1,delete:true){id title}}`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
				t.Fatalf("rejected delete returned its tentative preimage: %v", err)
			}
			var live int
			if err := db.QueryRow("SELECT count(*) FROM feature_archive WHERE id=1 AND archived=FALSE").Scan(&live); err != nil || live != 1 {
				t.Fatalf("rejected delete changed row count %d: %v", live, err)
			}
		}
		return
	}

	// The event-enabled engine uses the same two private tables for ordinary
	// writes, idempotent writes and speculative writes that must roll back.
	withEvents, err := core.NewGraphJin(&conf, db, append(options, core.OptionSetMutationEvents("app"))...)
	if err != nil {
		t.Fatal(err)
	}
	defer withEvents.Close()
	const commit = `mutation {feature_jobs(id:1,update:{note:$note},require:{phase:{eq:"open"}}){id note}}`
	review := core.ReviewQuery{Query: `query{feature_jobs(id:1){id note}}`}
	vars := []byte(`{"note":"confirmed"}`)
	preview, err := withEvents.PreviewMutation(ctx, review, commit, vars, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(preview.Before), "changed") || !strings.Contains(string(preview.After), "confirmed") {
		t.Fatalf("preview %+v", preview)
	}
	if out, err := withEvents.ReadMutationEvents(ctx, "app", 0); err != nil || len(out) != 0 {
		t.Fatalf("preview event %+v %v", out, err)
	}
	if _, err := withEvents.ApplyReviewedMutation(ctx, preview); err != nil {
		t.Fatal(err)
	}
	type receiptResult struct {
		receipt core.MutationReceipt
		err     error
	}
	receipts := make(chan receiptResult, 2)
	startReceipt := make(chan struct{})
	for range 2 {
		go func() {
			<-startReceipt
			_, receipt, err := withEvents.GraphQLWithReceipt(ctx, "new-note", commit, []byte(`{"note":"durable"}`), nil)
			receipts <- receiptResult{receipt: receipt, err: err}
		}()
	}
	close(startReceipt)
	firstReceipt, secondReceipt := <-receipts, <-receipts
	if firstReceipt.err != nil || secondReceipt.err != nil || firstReceipt.receipt.ID == "" ||
		firstReceipt.receipt.ID != secondReceipt.receipt.ID || firstReceipt.receipt.Replay == secondReceipt.receipt.Replay {
		t.Fatalf("concurrent receipts %+v, %+v", firstReceipt, secondReceipt)
	}
	events, err := withEvents.ReadMutationEvents(ctx, "app", 0)
	if err != nil || len(events) != 2 || events[0].Position != 1 || events[1].Position != 2 {
		t.Fatalf("events %+v: %v", events, err)
	}
	// Replaying the older review would overwrite a later write.
	if _, err := withEvents.ApplyReviewedMutation(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
		t.Fatalf("stale review %v", err)
	}
	if _, _, err := withEvents.GraphQLWithReceipt(ctx, "reuse-after-rollback", blocked, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("rejected receipt: %v", err)
	}
	if out, err := withEvents.ReadMutationEvents(ctx, "app", 2); err != nil || len(out) != 0 {
		t.Fatalf("failed mutation appended events %+v: %v", out, err)
	}
	if _, receipt, err := withEvents.GraphQLWithReceipt(ctx, "reuse-after-rollback", commit, vars, nil); err != nil || receipt.Replay {
		t.Fatalf("reused rolled-back key %+v: %v", receipt, err)
	}
	for _, mut := range []string{`mutation {feature_archive(id:1,delete:true){id}}`, `mutation {feature_archive(id:1,restore:true){id}}`} {
		if _, err := withEvents.GraphQL(ctx, mut, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	archiveEvents, err := withEvents.ReadMutationEvents(ctx, "app", 3)
	if err != nil || len(archiveEvents) != 2 || archiveEvents[0].Kind != "delete" || archiveEvents[1].Kind != "restore" {
		t.Fatalf("archive events %+v: %v", archiveEvents, err)
	}
	const revisionRead = `query{feature_revisions(id:1){id title note revision}}`
	if _, err := gj.GraphQL(ctx, `mutation{feature_revisions(id:1,if_revision:"start",update:{title:"new title"}){id}}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	start, err := gj.ReadRowRevision(ctx, revisionRead, nil, nil, "start")
	if err != nil || !strings.Contains(string(start.After), "old title") {
		t.Fatalf("revision %+v: %v", start, err)
	}
	row := gql.From("feature_revisions").ByID(1).Select("id", "title", "note", "revision")
	view, err := row.History("start").Run(ctx, gj)
	if err != nil || view.Extensions == nil || view.Extensions.History == nil || !strings.Contains(string(view.Extensions.History.After), "old title") {
		t.Fatalf("fluent history %+v %v", view, err)
	}
	past := gql.From("feature_revisions").ByID(1).Select("title", "note")
	latest, err := past.HistoryAt(time.Now().UTC().Add(time.Minute)).Run(ctx, gj)
	if err != nil || latest.Extensions == nil || latest.Extensions.History == nil || latest.Extensions.History.At == nil ||
		!matchResultHas(t, latest, `"title":"new title"`, `"note":"old note"`) {
		t.Fatalf("audit snapshot %+v: %v", latest, err)
	}
	if _, err := past.HistoryAt(time.Unix(0, 0)).Run(ctx, gj); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		t.Fatalf("unrecorded point returned history: %v", err)
	}
	editNote := row.Update(gql.Values{"note": "merged"})
	if _, err := editNote.MergeFrom("start", []string{"title", "note"}).Run(ctx, gj); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("dependent field merge %v", err)
	}
	merged, err := editNote.MergeFrom("start").Run(ctx, gj)
	if err != nil || !matchResultHas(t, merged, `"title":"new title"`, `"note":"merged"`) {
		t.Fatalf("merge %+v: %v", merged, err)
	}
	if kind == "sqlite" {
		exec("UPDATE _gj_revision_feature_revisions SET gj_at='2026-01-01 00:00:00' WHERE gj_previous='start'")
		exec("UPDATE _gj_revision_feature_revisions SET gj_at='2026-02-01 00:00:00' WHERE gj_previous<>'start'")
		previous, err := past.HistoryAt("2026-01-15T00:00:00Z").Run(ctx, gj)
		if err != nil || !matchResultHas(t, previous, `"title":"new title"`, `"note":"old note"`) {
			t.Fatalf("historical projection returned the current edit: %+v, %v", previous, err)
		}
	}
	const once = `mutation Save @receipt(key:$key) {feature_jobs(id:1,update:{note:"once"},require_one:true){id}}`
	for _, replay := range []bool{false, true} {
		res, err := withEvents.GraphQL(ctx, once, []byte(`{"key":"save-job"}`), nil)
		if err != nil || res.Extensions == nil || res.Extensions.Receipt == nil || res.Extensions.Receipt.Replay != replay {
			t.Fatalf("receipt replay=%v %+v %v", replay, res, err)
		}
	}
	if out, err := withEvents.ReadMutationEvents(ctx, "app", 5); err != nil || len(out) != 1 {
		t.Fatalf("duplicate events %+v %v", out, err)
	}
	switch kind {
	case "sqlite", "postgres", "mysql", "mariadb":
		t.Run("reviewed_receipt", func(t *testing.T) {
			testReviewedReceiptWithEvents(t, ctx, db, withEvents)
		})
	}
}

func testReviewedReceiptWithEvents(t *testing.T, ctx context.Context, db *sql.DB, engine *core.GraphJin) {
	t.Helper()
	write := gql.From("feature_jobs").Where(gql.Eq("id", 1), gql.Eq("phase", "open")).
		Update(gql.Values{"phase": "closed"}).Returning("id")
	doc, vars, err := write.Build()
	if err != nil {
		t.Fatal(err)
	}
	selection, err := gql.MutationTargets(doc)
	if err != nil {
		t.Fatal(err)
	}
	count, _, err := selection.Select("count_id").Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := selection.Select("id", "phase", "note").Build()
	if err != nil {
		t.Fatal(err)
	}
	review := core.RowReview{Source: "app", Root: "feature_jobs", Keys: []string{"id"}, Count: count, Rows: rows, Variables: vars}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := engine.PreviewRowsTx(ctx, tx, review, func(context.Context, []map[string]any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	query := doc.String()
	_, receipt, err := engine.GraphQLWithReviewedReceipt(ctx, "close-reviewed-job", query, vars, nil, review, digest)
	if err != nil || receipt.ID == "" || receipt.Replay {
		t.Fatalf("reviewed commit %+v: %v", receipt, err)
	}
	proof, err := engine.InspectReviewedMutationReceipt(ctx, "close-reviewed-job", query, vars, nil, "app", digest)
	if err != nil || proof.ID != receipt.ID || !proof.Replay {
		t.Fatalf("receipt lookup %+v: %v", proof, err)
	}
	if events, err := engine.ReadMutationEvents(ctx, "app", 6); err != nil || len(events) != 1 || events[0].Kind != "update" {
		t.Fatalf("reviewed commit events %+v: %v", events, err)
	}
}

func TestCoreFeaturesMixedSources(t *testing.T) {
	if os.Getenv("GJ_REVISION_DB") != "postgres" {
		t.Skip("requires the disposable PostgreSQL schema")
	}
	pg, err := sql.Open("postgres", os.Getenv("GJ_REVISION_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	lite, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "mixed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer lite.Close()
	exec := func(db *sql.DB, q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(pg, "CREATE TABLE feature_pg (id INTEGER PRIMARY KEY, val TEXT, archived BOOLEAN NOT NULL DEFAULT FALSE)")
	defer pg.Exec("DROP TABLE feature_pg")
	exec(lite, "CREATE TABLE feature_lite (id INTEGER PRIMARY KEY, val TEXT)")
	exec(pg, "INSERT INTO feature_pg(id,val) VALUES (1,'pg')")
	exec(lite, "INSERT INTO feature_lite VALUES (1,'sqlite')")
	access := core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}
	cfg := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{
		{Name: "pg", Kind: "database", Type: "postgres", Default: true, Access: access},
		{Name: "lite", Kind: "database", Type: "sqlite", Access: access},
	}, Tables: []core.Table{{Source: "pg", Name: "feature_pg", SoftDelete: &core.SoftDeletePolicy{Column: "archived"}}}}
	engine, err := core.NewGraphJin(&cfg, pg, core.OptionSetDatabases(map[string]*sql.DB{"pg": pg, "lite": lite}), core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)()))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, "tester")
	checkColdWarm(t, ctx, engine, "feature_pg", "pg")
	checkColdWarm(t, ctx, engine, "feature_lite", "sqlite")
	const crossDelete = `mutation {feature_pg(id:1,delete:true){id} feature_lite(id:1,delete:true){id}}`
	if _, err := engine.GraphQL(ctx, crossDelete, nil, nil); err == nil {
		t.Fatal("cross-source soft deletion must fail before writing")
	}
	var archived bool
	var otherRows int
	if err := pg.QueryRow("SELECT archived FROM feature_pg WHERE id=1").Scan(&archived); err != nil || archived {
		t.Fatalf("cross-source request archived the PostgreSQL row: %v", err)
	}
	if err := lite.QueryRow("SELECT count(*) FROM feature_lite WHERE id=1").Scan(&otherRows); err != nil || otherRows != 1 {
		t.Fatalf("cross-source request deleted the SQLite row: %v", err)
	}
	const query = `query Mixed {feature_pg(order_by:{id:asc}){id val} feature_lite(order_by:{id:asc}){id val}}`
	keys := map[string]string{"feature_pg": "id", "feature_lite": "id"}
	_, last, err := engine.SyncQuery(ctx, query, nil, nil, keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	update := gql.From("feature_pg").Database("pg").ByID(1).Require(gql.Eq("val", "pg")).
		Update(gql.Values{"val": "changed"}).Returning("id")
	if _, err := update.Run(ctx, engine); err != nil {
		t.Fatal(err)
	}
	checkColdWarm(t, ctx, engine, "feature_pg", "changed")
	stillWarm, err := engine.GraphQL(ctx, `query RevisionValue { feature_lite(id:1){val} }`, nil, nil)
	if err != nil || !stillWarm.CacheHit() || !matchResultHas(t, stillWarm, `"val":"sqlite"`) {
		t.Fatalf("PostgreSQL write disturbed the SQLite cache: %v, %v", stillWarm, err)
	}
	exec(lite, "DELETE FROM feature_lite WHERE id=1")
	current, _, err := engine.SyncQuery(ctx, query, nil, nil, keys, last)
	if err != nil || current.Reset || len(current.Roots["feature_pg"].Upserted) != 1 || len(current.Roots["feature_lite"].Deleted) != 1 {
		t.Fatalf("mixed delta %+v %v", current, err)
	}
	_, err = engine.PreviewMutation(ctx, core.ReviewQuery{Query: query}, `mutation{feature_pg(id:1,update:{val:"never"}){id}}`, nil, nil)
	if err == nil {
		t.Fatal("accepted review covering sources outside the write transaction")
	}
	var val string
	if err := pg.QueryRow("SELECT val FROM feature_pg WHERE id=1").Scan(&val); err != nil || val != "changed" {
		t.Fatalf("preview wrote %q %v", val, err)
	}
}

func checkRevisionDirectives(t *testing.T, ctx context.Context, engine *core.GraphJin, table, token, base string) {
	t.Helper()
	row := gql.From(table).ByID(1).Select("id", "val", "revision")
	for _, operation := range []gql.Query{row.History(token).Fresh(), row.MergeFrom(base).Update(gql.Values{"val": "blocked"})} {
		doc, vars, err := operation.Build()
		if err != nil {
			t.Fatal(err)
		}
		res, err := engine.GraphQL(ctx, doc.String(), vars, nil)
		if doc.IsQuery() {
			if err != nil || res.Extensions == nil || res.Extensions.History == nil || res.Extensions.History.Previous != base || res.CacheHit() || res.CacheControl() != "private, no-store" {
				t.Fatalf("revision query %s %+v %v", doc, res, err)
			}
		} else if !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("merge should detect overlapping changes %s %v", doc, err)
		}
	}
}

package revision_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/tests/v4/hostedemu"
	"github.com/dosco/graphjin/tests/v4/hostedemu/bigquery"
	"github.com/dosco/graphjin/tests/v4/hostedemu/redshift"
	"github.com/dosco/graphjin/tests/v4/hostedemu/snowflake"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	_ "github.com/microsoft/go-mssqldb"
	_ "github.com/sijms/go-ora/v2"
)

// Set GJ_REVISION_DB and GJ_REVISION_DSN to run the same contract on a
// disposable server schema. Each invocation owns two uniquely named tables.
func TestRevisionUpdates(t *testing.T) {
	kind, dsn := os.Getenv("GJ_REVISION_DB"), os.Getenv("GJ_REVISION_DSN")
	simulator := kind == "bigquery" || kind == "snowflake" || kind == "redshift"
	driverName := kind
	switch kind {
	case "", "sqlite":
		kind, driverName, dsn = "sqlite", "sqlite3", filepath.Join(t.TempDir(), "rev.db")+"?_busy_timeout=10000&_journal_mode=WAL"
	case "mariadb":
		driverName = "mysql"
	case "mssql":
		driverName = "sqlserver"
	case "mysql", "postgres", "oracle", "snowflake", "bigquery", "redshift":
	default:
		t.Fatalf("unknown revision test database %s", kind)
	}
	name := "rev_" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return 'g' + r - '0'
		}
		return r
	}, uuid.NewString()[:8])
	baseDDL := "CREATE TABLE " + name + " (id INTEGER NOT NULL PRIMARY KEY, val VARCHAR(200), revision VARCHAR(64) NOT NULL)"
	var extra, selectPayload string
	switch kind {
	case "postgres":
		extra = ", payload JSONB, numbers INTEGER[]"
		selectPayload = "payload::text, array_to_json(numbers)::text"
	case "snowflake":
		extra = ", payload VARIANT"
		selectPayload = "TO_JSON(payload)"
	case "bigquery":
		extra = ", payload JSON, numbers ARRAY<INT64>"
		selectPayload = "TO_JSON_STRING(payload), TO_JSON_STRING(numbers)"
	}
	addColumns := func(ddl string) string { return strings.TrimSuffix(ddl, ")") + extra + ")" }
	var connector driver.Connector
	if simulator {
		var adapter hostedemu.Adapter = snowflake.NewAdapter()
		if kind == "redshift" {
			adapter = redshift.NewLegacyAdapter()
		}
		if kind == "bigquery" {
			adapter = bigquery.NewAdapter()
			baseDDL = "CREATE TABLE " + name + " (id INT64 NOT NULL PRIMARY KEY NOT ENFORCED, val STRING, revision STRING NOT NULL)"
		}
		seed := filepath.Join(t.TempDir(), "seed.sql")
		if err := os.WriteFile(seed, []byte(addColumns(baseDDL)+";"), 0600); err != nil {
			t.Fatal(err)
		}
		connector = hostedemu.NewConnector(hostedemu.Config{CaptureDir: os.Getenv("GJ_REVISION_CAPTURE_DIR"), SeedPath: seed, Backend: hostedemu.BackendDuckDB, Fallback: hostedemu.FallbackStrict}, adapter)
	}
	open := func() *sql.DB {
		if connector != nil {
			return sql.OpenDB(connector)
		}
		db, err := sql.Open(driverName, dsn)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db, db2 := open(), open()
	defer db.Close()
	defer db2.Close()
	// Force the two engine instances through independent database connections.
	db.SetMaxOpenConns(1)
	db2.SetMaxOpenConns(1)
	if kind == "snowflake" {
		db.SetMaxOpenConns(4)
		db2.SetMaxOpenConns(4)
	}
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "Account-Å"})
	history := "_gj_revision_" + name
	if kind == "oracle" {
		history = `"` + strings.ToUpper(history) + `"`
	}
	ts := "TIMESTAMP"
	if kind == "mssql" {
		ts = "DATETIME2"
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise PostgreSQL's case-insensitive type when installed in the test
	// schema. Its equality operator folds case even under the C collation.
	var citext bool
	if kind == "postgres" {
		if err := db.QueryRow("SELECT to_regtype('citext') IS NOT NULL").Scan(&citext); err != nil {
			t.Fatal(err)
		}
		if citext {
			baseDDL = strings.Replace(baseDDL, "revision VARCHAR(64)", "revision CITEXT", 1)
		}
	}
	if !simulator {
		exec(addColumns(baseDDL))
	}
	defer db.Exec("DROP TABLE " + name)
	historyDDL := "CREATE TABLE " + history + " (gj_change VARCHAR(64) NOT NULL, gj_phase VARCHAR(8) NOT NULL, gj_previous VARCHAR(64), gj_undo VARCHAR(64), gj_actor VARCHAR(128), gj_role VARCHAR(128), gj_scope VARCHAR(128), gj_shape VARCHAR(64) NOT NULL, gj_at " + ts + ", id INTEGER NOT NULL, val VARCHAR(200), PRIMARY KEY(gj_change,gj_phase), CHECK(gj_phase <> 'after' OR val <> 'reject-audit'))"
	if citext {
		historyDDL = strings.Replace(historyDDL, "gj_scope VARCHAR(128)", "gj_scope CITEXT", 1)
	}
	if simulator {
		// Both warehouses enforce NOT NULL. The source accepts NULL, so
		// the failure occurs while writing the captured after-image.
		historyDDL = strings.Replace(historyDDL, "val VARCHAR(200),", "val VARCHAR(200) NOT NULL,", 1)
		historyDDL = historyDDL[:strings.Index(historyDDL, ", CHECK(")] + ")"
		if kind == "bigquery" {
			historyDDL = strings.NewReplacer("VARCHAR(200)", "STRING", "VARCHAR(128)", "STRING", "VARCHAR(64)", "STRING", "VARCHAR(8)", "STRING", "INTEGER", "INT64", "PRIMARY KEY(gj_change,gj_phase)", "PRIMARY KEY(gj_change,gj_phase) NOT ENFORCED").Replace(historyDDL)
		}
	}
	exec(strings.Replace(historyDDL, ", PRIMARY KEY(gj_change", extra+", PRIMARY KEY(gj_change", 1))
	defer db.Exec("DROP TABLE " + history)
	exec("INSERT INTO " + name + " (id,val,revision) VALUES(1,'initial','initial-revision')")
	cache := testCaches(t)
	newEngine := func(pool *sql.DB, fields []string) *core.GraphJin {
		conf := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}}}, Tables: []core.Table{{Name: name, Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: fields}}}}
		g, err := core.NewGraphJin(&conf, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(cache()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	fields := []string{"val"}
	a, b := newEngine(db, fields), newEngine(db2, fields)
	checkColdWarm(t, ctx, a, name, "initial")
	mutation := "mutation { " + name + "(id: 1, if_revision: $seen, update: $data) { id val revision } }"
	undo := "mutation { " + name + "(id: 1, undo: $seen) { id val revision } }"
	change := func(g *core.GraphJin, doc, seen, value string, tx *sql.Tx) (*core.Result, error) {
		var v any = value
		if simulator && value == "reject-audit" {
			v = nil
		}
		vars, _ := json.Marshal(map[string]any{"seen": seen, "data": map[string]any{"val": v}})
		return g.GraphQL(ctx, doc, vars, &core.RequestConfig{Tx: tx})
	}
	state := func() (string, string, int) {
		t.Helper()
		var val, rev string
		var n int
		if err := db.QueryRow("SELECT val,revision FROM "+name+" WHERE id=1").Scan(&val, &rev); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT count(*) FROM " + history).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return val, rev, n
	}
	for _, invalid := range []string{"(id:1,update:{val:\"blind\"})", "(id:1,if_revision:$seen,update:{revision:\"forged\"})", "(id:1,delete:true)", "(where:{id:{eq:1}},if_revision:$seen,update:{val:\"broad\"})"} {
		if _, err := change(a, "mutation { "+name+invalid+" { id } }", "initial-revision", "", nil); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if _, err := change(a, mutation, "INITIAL-REVISION", "wrong token", nil); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("accepted a different textual revision: %v", err)
	}
	emptyAccount := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": ""})
	if _, err := a.GraphQL(emptyAccount, mutation, json.RawMessage(`{"seen":"initial-revision","data":{"val":"invalid account"}}`), nil); err == nil {
		t.Fatal("recorded an edit for an explicitly empty account")
	}
	start := make(chan struct{})
	out := make(chan error, 2)
	for i, g := range []*core.GraphJin{a, b} {
		go func() {
			<-start
			_, err := change(g, mutation, "initial-revision", fmt.Sprint("writer", i), nil)
			out <- err
		}()
	}
	close(start)
	wins, stale := 0, 0
	for range 2 {
		err := <-out
		switch {
		case err == nil:
			wins++
		case errors.Is(err, core.ErrRevisionConflict):
			stale++
		default:
			t.Fatal(err)
		}
	}
	val, rev, n := state()
	if wins != 1 || stale != 1 || n != 2 || val == "initial" || rev == "initial-revision" {
		t.Fatalf("winners=%d stale=%d row=%s/%s snapshots=%d", wins, stale, val, rev, n)
	}
	checkColdWarm(t, ctx, a, name, val)
	selection := "query { " + name + "(id:1) { id val revision } }"
	audit, err := a.ReadRowRevision(ctx, selection, nil, nil, rev)
	if err != nil || !strings.Contains(string(audit.Before), "initial") || !strings.Contains(string(audit.After), val) {
		t.Fatalf("read current audit: %+v, %v", audit, err)
	}
	point := "query { " + name + "(id:1) { val } }"
	snapshot, err := a.ReadRowRevisionAt(ctx, point, nil, nil, time.Now().UTC().Add(time.Minute))
	if err != nil || snapshot.Revision != rev || snapshot.At == nil || !strings.Contains(string(snapshot.After), val) {
		t.Fatalf("read timed audit: %+v, %v", snapshot, err)
	}
	checkRevisionDirectives(t, ctx, a, name, rev, "initial-revision")
	if _, err := a.MergeRow(ctx, selection, nil, nil, "initial-revision", []byte(`{"val":"stale addition"}`)); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("merge against an earlier edited field: %v", err)
	}
	if _, err := change(a, mutation, rev, "reject-audit", nil); err == nil {
		t.Fatal("expected audit failure")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change(a, mutation, rev, "reject-audit", tx); err == nil {
		t.Fatal("expected nested audit failure")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if v, r, k := state(); v != val || r != rev || k != 2 {
		t.Fatalf("failed audit committed: %s/%s/%d", v, r, k)
	}
	res, err := change(a, mutation, rev, "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Data), "second") {
		t.Fatalf("bad mutation result %s", res.Data)
	}
	_, second, _ := state()
	checkColdWarm(t, ctx, a, name, "second")
	if _, err := change(a, undo, rev, "", nil); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("stale undo: %v", err)
	}
	vars, _ := json.Marshal(map[string]any{"seen": second})
	foreign := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "account-å"})
	if _, err := a.ReadRowRevision(foreign, selection, nil, nil, rev); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		t.Fatalf("read another account's history: %v", err)
	}
	if _, err := a.GraphQL(foreign, undo, vars, nil); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("cross-account undo: %v", err)
	}
	if _, err := change(a, undo, second, "", nil); err != nil {
		t.Fatal(err)
	}
	if v, r, k := state(); v != val || r == rev || r == second || k != 6 {
		t.Fatalf("undo produced %s/%s/%d", v, r, k)
	}
	checkColdWarm(t, ctx, a, name, val)
	var actor, linked string
	if err := db.QueryRow("SELECT gj_actor,gj_undo FROM "+history+" WHERE gj_undo IS NOT NULL AND gj_phase='after'").Scan(&actor, &linked); err != nil || actor != "alice" || linked != second {
		t.Fatalf("undo history %s/%s/%v", actor, linked, err)
	}
	if simulator {
		// Standard Snowflake and BigQuery tables allow duplicate declared
		// keys. A guarded operation must roll back when two rows match.
		exec("INSERT INTO " + name + " (id,val,revision) VALUES(2,'a','dup'),(2,'b','dup')")
		if _, err := change(a, strings.Replace(mutation, "id: 1", "id: 2", 1), "dup", "bad", nil); !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("duplicate key: %v", err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM " + name + " WHERE id=2 AND revision='dup'").Scan(&count); err != nil || count != 2 {
			t.Fatalf("duplicate rows changed: %d %v", count, err)
		}
		if _, _, n := state(); n != 6 {
			t.Fatalf("duplicate key added history: %d", n)
		}
		exec("UPDATE " + name + " SET revision='other' WHERE id=2 AND val='b'")
		if _, err := change(a, strings.Replace(mutation, "id: 1", "id: 2", 1), "dup", "ambiguous", nil); !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("duplicate key with distinct revisions: %v", err)
		}
		// Revision checks alone use a read-back guard, without copying any history.
		g := newEngine(db2, nil)
		_, token, _ := state()
		if _, err := change(g, mutation, token, "guard only", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := change(g, mutation, token, "stale", nil); !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("stale guard: %v", err)
		}
		if v, r, n := state(); v != "guard only" || r == token || n != 6 {
			t.Fatalf("revision-only write: %q/%s/%d", v, r, n)
		}

	}
	if extra != "" {
		fields := []string{"val", "payload"}
		patch := map[string]any{"payload": "a quoted JSON scalar"}
		if kind == "postgres" || kind == "bigquery" {
			fields = append(fields, "numbers")
			patch["numbers"] = []int{10, -4, 10}
		}
		typed := newEngine(db, fields)
		_, seen, _ := state()
		vars, _ := json.Marshal(map[string]any{"seen": seen, "data": patch})
		if _, err := typed.GraphQL(ctx, mutation, vars, nil); err != nil {
			t.Fatal(err)
		}
		var payload, numbers string
		dest := []any{&payload}
		if kind == "postgres" || kind == "bigquery" {
			dest = append(dest, &numbers)
		}
		if err := db.QueryRow("SELECT " + selectPayload + " FROM " + name + " WHERE id=1").Scan(dest...); err != nil {
			t.Fatal(err)
		}
		if payload != `"a quoted JSON scalar"` || (len(dest) == 2 && numbers != "[10,-4,10]") {
			t.Fatalf("typed patch became %q / %q", payload, numbers)
		}
		_, seen, _ = state()
		if _, err := change(typed, undo, seen, "", nil); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM " + name + " WHERE id=1 AND payload IS NULL").Scan(&count); err != nil || count != 1 {
			t.Fatalf("undo failed to restore SQL NULL: %d %v", count, err)
		}
	}

	// Field variables and whole-patch variables must store the same text.
	// Read it independently so response escaping cannot hide a changed byte.
	oldVal, seen, countBefore := state()
	const text = "line one\n\"quoted\" <&> " + "\\end"
	args, _ := json.Marshal(map[string]any{"r": seen, "v": text})
	fieldUpdate := "mutation { " + name + "(id:1, if_revision:$r, update:{val:$v}) { val revision } }"
	if _, err := a.GraphQL(ctx, fieldUpdate, args, nil); err != nil {
		t.Fatal(err)
	}
	got, seen, n := state()
	if got != text || n != countBefore+2 {
		t.Fatalf("field variable round trip: got %q, history count %d", got, n)
	}

	// An edit and an undo based on the same view may race on different pools.
	// The winner must be the only change reflected in the row and the history.
	editWon := raceEditUndo(t, func() error {
		_, err := change(a, mutation, seen, "edit-won", nil)
		return err
	}, func() error {
		_, err := change(b, undo, seen, "", nil)
		return err
	})
	want := oldVal
	if editWon {
		want = "edit-won"
	}
	value, current, n := state()
	if n != countBefore+4 || current == seen || value != want {
		t.Fatalf("racing edit and undo left %q/%s with %d snapshots", value, current, n)
	}
	// Warm the reader itself. A second pool can discover a different schema
	// fingerprint if another fixture runs DDL during engine initialization.
	checkColdWarm(t, ctx, b, name, value)

	if !simulator {
		// Keep a second engine reading the warm entry while the writer owns
		// the transaction. A failed audit must roll back only its savepoint.
		for _, commit := range []bool{false, true} {
			val, oldRevision, oldCount := state()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			rollback := errors.New("caller requested rollback")
			err = core.RunCacheTransaction(ctx, tx, func(c context.Context) error {
				args, _ := json.Marshal(map[string]any{"seen": oldRevision, "data": map[string]string{"val": "held edit"}})
				result, err := a.GraphQL(c, mutation, args, &core.RequestConfig{Tx: tx})
				if err != nil {
					return err
				}
				var updated map[string]struct{ Revision string }
				if err := json.Unmarshal(result.Data, &updated); err != nil {
					return err
				}
				token := updated[name].Revision
				if token == "" || token == oldRevision {
					return fmt.Errorf("missing pending revision in %s", result.Data)
				}
				if _, err := change(a, mutation, token, "reject-audit", tx); err == nil {
					return errors.New("audit unexpectedly succeeded")
				}
				query := "query RevisionValue { " + name + "(id:1){val} }"
				visible, err := b.GraphQL(ctx, query, nil, nil)
				if err != nil {
					return err
				}
				var rows map[string]struct{ Val string }
				if err := json.Unmarshal(visible.Data, &rows); err != nil {
					return err
				}
				if !visible.CacheHit() || rows[name].Val != val {
					return fmt.Errorf("uncommitted edit affected cached reader: %s, hit=%t", visible.Data, visible.CacheHit())
				}
				if !commit {
					return rollback
				}
				return nil
			})
			v, r, n := state()
			if !commit {
				if !errors.Is(err, rollback) || v != val || r != oldRevision || n != oldCount {
					t.Fatalf("caller rollback: %q/%s/%d err=%v", v, r, n, err)
				}
				continue
			}
			if err != nil || v != "held edit" || r == oldRevision || n != oldCount+2 {
				t.Fatalf("commit after failed audit: %q/%s/%d err=%v", v, r, n, err)
			}
			checkColdWarm(t, ctx, b, name, "held edit")
		}
	}
	v, before, receipts := state()
	restored := checkSameValueRevisions(t, ctx, b, a, name, v, before)
	if got, revision, count := state(); got != v || revision != restored || count != receipts+4 {
		t.Fatalf("same-value edit and undo left %q/%s with %d snapshots", got, revision, count)
	}
	if simulator {
		previewVars, _ := json.Marshal(map[string]any{"seen": restored, "data": map[string]string{"val": "reviewed"}})
		review := core.ReviewQuery{Query: selection}
		preview, err := a.PreviewMutation(ctx, review, mutation, previewVars, nil)
		if err != nil || !strings.Contains(string(preview.Before), restored) || !strings.Contains(string(preview.After), "reviewed") {
			t.Fatalf("warehouse revision preview %+v: %v", preview, err)
		}
		if got, revision, _ := state(); got != v || revision != restored {
			t.Fatalf("warehouse preview committed %s at %s", got, revision)
		}
		if _, err := a.PreviewMutation(ctx, core.ReviewQuery{Query: strings.Replace(selection, "id:1", "id:2", 1)}, mutation, previewVars, nil); !errors.Is(err, core.ErrMutationPreviewUnavailable) {
			t.Fatalf("preview accepted a different review row: %v", err)
		}
		if _, err := a.ApplyReviewedMutation(ctx, preview); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ApplyReviewedMutation(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
			t.Fatalf("stale warehouse review: %v", err)
		}
		checkColdWarm(t, ctx, b, name, "reviewed")
	}
}

// Both clients observed the same committed revision. Report which operation
// won so the caller can verify that specific value and receipt in the source.
func raceEditUndo(t *testing.T, edit, undo func() error) bool {
	t.Helper()
	start := make(chan struct{})
	editResult, undoResult := make(chan error, 1), make(chan error, 1)
	go func() { <-start; editResult <- edit() }()
	go func() { <-start; undoResult <- undo() }()
	close(start)
	writeErr, undoErr := <-editResult, <-undoResult
	switch {
	case writeErr == nil && errors.Is(undoErr, core.ErrRevisionConflict):
		return true
	case undoErr == nil && errors.Is(writeErr, core.ErrRevisionConflict):
		return false
	default:
		t.Fatalf("racing edit and undo: edit=%v undo=%v", writeErr, undoErr)
		return false
	}
}

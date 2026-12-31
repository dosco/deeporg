package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
)

// Keep the same assertions in the short package run and the larger matrix.
// Both engines have independent pools. Memory is shared in-process, whereas
// the Redis clients share only the server and their installation namespace.
func TestDataFeaturesLoad(t *testing.T) {
	if os.Getenv("GJ_DATA_STRESS") != "1" {
		testDataLoadServer(t, startTestStoreServer(t), false)
		return
	}
	// Share one disposable server of each kind between the single-source
	// and mixed-source cases. Each workload gets separate databases.
	var servers []testStoreServer
	if os.Getenv("GJ_TEST_MIXED_SOURCES") == "1" {
		servers = mixedTestServers(t)
	} else {
		servers = []testStoreServer{startTestStoreServer(t)}
	}
	for _, server := range servers {
		t.Run(server.kind, func(t *testing.T) {
			t.Parallel()
			testDataLoadServer(t, server, true)
		})
	}
	t.Run("cross", func(t *testing.T) {
		t.Parallel()
		testSourcePairs(t, servers, true)
	})
}

func dataTestRedisURL(t *testing.T, required bool) string {
	t.Helper()
	start := testredis.Start
	if required {
		start = testredis.Require
	}
	return "unix://" + start(t).Options().Addr
}

func testDataLoadServer(t *testing.T, server testStoreServer, stress bool) {
	t.Helper()
	rows, hot, clients, reads, versions := 256, 8, 8, 8, 2
	if stress {
		rows, hot, clients, reads, versions = 16384, 256, 64, 256, 64
	}
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			if stress {
				t.Parallel()
			}
			var engines [2]*core.GraphJin
			var caches [2]ResponseCache
			var redisURL string
			if backend == "redis" {
				redisURL = dataTestRedisURL(t, stress)
			}
			name := "load_" + backend
			if server.kind == "sqlite" {
				name = filepath.Join(t.TempDir(), name)
			}
			db := server.create(t, name)
			seedDataLoad(t, db, server.kind, rows, hot)
			for i, pool := range []*sql.DB{db, server.open(t, server.dsn(name, false))} {
				pool.SetMaxOpenConns(8)
				pool.SetMaxIdleConns(8)
				conf := CachingConfig{TTL: 600}
				var err error
				switch {
				case redisURL != "":
					caches[i], err = NewRedisCache(redisURL, conf)
				case i == 0:
					caches[i], err = NewMemoryCache(conf, 2*hot)
				default:
					caches[i] = caches[0]
				}
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 || redisURL != "" {
					t.Cleanup(func() { _ = caches[i].Close() })
				}
				cfg := core.Config{
					CacheTrackingEnabled: true,
					Sources:              []core.SourceConfig{{Name: "app", Kind: "database", Type: server.kind, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}}},
					Tables: []core.Table{
						{Name: "load_items", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"qty", "note"}}},
						{Name: "load_jobs", Source: "app", WritePreconditions: &core.WritePreconditions{Update: `{phase:{eq:0}}`}},
						{Name: "load_docs", Source: "app", SoftDelete: &core.SoftDeletePolicy{Column: "archived"}},
					},
				}
				engines[i], err = core.NewGraphJin(&cfg, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(caches[i]), core.OptionSetMutationEvents("app"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(engines[i].Close)
			}
			ctx := context.WithValue(t.Context(), core.UserIDKey, int64(42))
			ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "load"})
			t.Logf("db=%s rows=%d hot=%d clients=%d", server.kind, rows, hot, clients)
			testLoadEdits(t, ctx, engines, rows, hot, clients, reads)
			if server.kind == "mysql" || server.kind == "mariadb" {
				testLoadHistorySnapshot(t, ctx, db, engines[1])
			}
			testLoadRetries(t, ctx, engines, hot, clients)
			testLoadReviews(t, ctx, engines, hot)
			checkLoadCommits(t, ctx, db, engines[1], hot)
			testLoadConfig(t, ctx, server, backend, caches, versions)
		})
	}
}

// Use a bounded worker pool instead of one goroutine per request.
// Wait for all clients before checking the next committed state or cleaning up.
func dataLoadBatch(t *testing.T, phase string, n, clients int, work func(int) error) {
	t.Helper()
	start := make(chan struct{})
	var group sync.WaitGroup
	var first sync.Once
	var failure error
	began := time.Now()
	var next atomic.Int64
	for range min(n, clients) {
		group.Go(func() {
			<-start
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if err := work(i); err != nil {
					first.Do(func() { failure = fmt.Errorf("%s request %d: %w", phase, i, err) })
					return
				}
			}
		})
	}
	close(start)
	group.Wait()
	if failure != nil {
		t.Fatal(failure)
	}
	t.Logf("%s: %d in %s", phase, n, time.Since(began).Round(time.Millisecond))
}

// All values below are generated integers for a disposable test database.
func seedDataRange(t *testing.T, db *sql.DB, table string, n int, tuple func(int) string) {
	t.Helper()
	const batch = 512
	for base := 0; base < n; base += batch {
		values := make([]string, min(batch, n-base))
		for i := range values {
			values[i] = tuple(base + i + 1)
		}
		crashExec(t, db, "INSERT INTO "+table+" VALUES "+strings.Join(values, ","))
	}
}

func seedDataLoad(t *testing.T, db *sql.DB, kind string, rows, hot int) {
	t.Helper()
	events, err := core.MutationEventDDL(kind)
	if err != nil {
		t.Fatal(err)
	}
	receipts, err := core.MutationReceiptDDL(kind)
	if err != nil {
		t.Fatal(err)
	}
	crashExec(t, db, events...)
	crashExec(t, db, receipts,
		"CREATE TABLE load_items(id INTEGER PRIMARY KEY, qty INTEGER NOT NULL, note INTEGER NOT NULL, revision VARCHAR(64) NOT NULL)",
		`CREATE TABLE _gj_revision_load_items(
			gj_change VARCHAR(64) NOT NULL, gj_phase VARCHAR(8) NOT NULL, gj_previous VARCHAR(64),
			gj_undo VARCHAR(64), gj_actor VARCHAR(128), gj_role VARCHAR(128), gj_scope VARCHAR(128),
			gj_shape VARCHAR(64), gj_at TIMESTAMP, id INTEGER NOT NULL, qty INTEGER NOT NULL, note INTEGER NOT NULL,
			PRIMARY KEY(gj_change,gj_phase), CONSTRAINT load_audit_reject CHECK(gj_phase <> 'after' OR qty <> -99))`,
		"CREATE TABLE load_jobs(id INTEGER PRIMARY KEY, phase INTEGER NOT NULL)",
		"CREATE TABLE load_docs(id INTEGER PRIMARY KEY, archived BOOLEAN NOT NULL DEFAULT FALSE)")
	seedDataRange(t, db, "load_items", rows, func(id int) string { return fmt.Sprintf("(%d,0,0,'base-%d')", id, id) })
	seedDataRange(t, db, "load_jobs", 2*hot, func(id int) string { return fmt.Sprintf("(%d,0)", id) })
	seedDataRange(t, db, "load_docs", hot, func(id int) string { return fmt.Sprintf("(%d,FALSE)", id) })
}

type loadItem struct {
	ID, Qty, Note int
	Revision      string
}

func decodeLoadItem(res *core.Result, err error) (loadItem, error) {
	if err != nil {
		return loadItem{}, err
	}
	var payload struct{ Item loadItem }
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		return loadItem{}, err
	}
	if payload.Item.Revision == "" {
		return loadItem{}, fmt.Errorf("missing revision in %s", res.Data)
	}
	return payload.Item, nil
}

func testLoadEdits(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, rows, hot, clients, reads int) {
	t.Helper()
	item := gql.From("load_items").As("item").Select("id", "qty", "note", "revision")
	all := item.OrderBy(gql.Asc("id")).Limit(rows)
	keys := map[string]string{"item": "id"}
	start, state, err := all.SyncQuery(ctx, engines[0], keys, nil, nil, nil)
	if err != nil || !start.Reset || len(start.Roots["item"].Upserted) != rows {
		t.Fatalf("initial sync: %v, got %d rows", err, len(start.Roots["item"].Upserted))
	}
	var plans [2]*gql.Prepared
	for i, g := range engines {
		plans[i], err = item.ByID(gql.Param("id")).Named("LoadItem").Prepare(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
	}
	base := make([]loadItem, hot)
	winners := make([]atomic.Pointer[loadItem], hot)
	for i := range base {
		base[i] = loadItem{ID: i + 1, Revision: fmt.Sprintf("base-%d", i+1)}
	}
	read := func(engine, index int) (loadItem, bool, error) {
		res, err := plans[engine].Run(ctx, gql.Vars{"id": index + 1})
		row, err := decodeLoadItem(res, err)
		return row, res != nil && res.CacheHit(), err
	}
	dataLoadBatch(t, "warm", hot, clients, func(i int) error {
		row, _, err := read(0, i)
		if err != nil || row != base[i] {
			return fmt.Errorf("initial row %+v: %v", row, err)
		}
		return nil
	})
	// A read started before the winning acknowledgement can see either
	// version. A read started afterwards may never see the old version.
	const contenders = 8
	overlap := make([]loadItem, hot*contenders)
	dataLoadBatch(t, "revision contention", 2*hot*contenders, clients, func(i int) error {
		index := i / (2 * contenders)
		initial := base[index]
		client := (i / 2) % 2
		if i%2 == 0 {
			qty := 1 + (i/2)%contenders
			updated, err := decodeLoadItem(item.ByID(initial.ID).IfRevision(initial.Revision).Update(gql.Values{"qty": qty}).Run(ctx, engines[client]))
			if errors.Is(err, core.ErrRevisionConflict) {
				return nil
			}
			if err != nil || updated.ID != initial.ID || updated.Qty != qty || updated.Note != 0 || updated.Revision == initial.Revision {
				return fmt.Errorf("edit %+v: %v", updated, err)
			}
			if !winners[index].CompareAndSwap(nil, &updated) {
				return fmt.Errorf("two winners for id %d", initial.ID)
			}
			return nil
		}
		won := winners[index].Load()
		got, _, err := read(1-client, index)
		overlap[i/2] = got
		if err != nil || won != nil && got != *won {
			return fmt.Errorf("overlapping read %+v, committed %+v: %v", got, won, err)
		}
		return nil
	})
	for i := range winners {
		if winners[i].Load() == nil {
			t.Fatalf("no winner for %d", i+1)
		}
		for _, row := range overlap[i*contenders : (i+1)*contenders] {
			if row != base[i] && row != *winners[i].Load() {
				t.Fatalf("read uncommitted revision %+v for row %d", row, i+1)
			}
		}
	}
	// Interleave keys across clients, including a read of every committed
	// value on both engines. Check actual hits so a disabled cache cannot pass.
	var hits atomic.Int64
	dataLoadBatch(t, "committed reads", hot*reads, clients, func(i int) error {
		index := i % hot
		got, hit, err := read((i/hot)%2, index)
		if err != nil || got != *winners[index].Load() {
			return fmt.Errorf("got %+v, winner %+v: %v", got, winners[index].Load(), err)
		}
		if hit {
			hits.Add(1)
		}
		return nil
	})
	if hits.Load() < int64(hot*reads)/2 {
		t.Fatalf("only %d/%d cache hits", hits.Load(), hot*reads)
	}
	t.Logf("cache hits %d/%d", hits.Load(), hot*reads)
	final := make([]loadItem, hot)
	dataLoadBatch(t, "audit failure, merge and undo", hot, min(clients, 8), func(i int) error {
		won := *winners[i].Load()
		g, other := engines[i%2], engines[1-i%2]
		row := item.ByID(won.ID)
		if _, err := row.IfRevision(won.Revision).Update(gql.Values{"qty": -99}).Run(ctx, g); err == nil || !strings.Contains(err.Error(), "load_audit_reject") {
			return fmt.Errorf("expected the audit constraint to reject the update, got %v", err)
		}
		patch := row.Update(gql.Values{"note": won.ID})
		if _, err := patch.MergeFrom(base[i].Revision, []string{"qty", "note"}).Run(ctx, other); !errors.Is(err, core.ErrRevisionConflict) {
			return fmt.Errorf("grouped merge: %v", err)
		}
		merged, err := decodeLoadItem(patch.MergeFrom(base[i].Revision).Run(ctx, g))
		if err != nil || merged.Note != won.ID || merged.ID != won.ID || merged.Qty != won.Qty || merged.Revision == won.Revision {
			return fmt.Errorf("merge %+v: %v", merged, err)
		}
		if _, err := row.Undo(won.Revision).Run(ctx, other); !errors.Is(err, core.ErrRevisionConflict) {
			return fmt.Errorf("stale undo: %v", err)
		}
		undone, err := decodeLoadItem(row.Undo(merged.Revision).Run(ctx, other))
		if err != nil || undone.Revision == merged.Revision || undone.Revision == won.Revision || undone.ID != won.ID || undone.Qty != won.Qty || undone.Note != 0 {
			return fmt.Errorf("undo %+v: %v", undone, err)
		}
		view, err := row.History(undone.Revision).Run(ctx, g)
		if err != nil || view.Extensions == nil || view.Extensions.History == nil || view.Extensions.History.Previous != merged.Revision || view.CacheHit() {
			return fmt.Errorf("undo history: %v", err)
		}
		var before, after loadItem
		h := view.Extensions.History
		if json.Unmarshal(h.Before, &before) != nil || json.Unmarshal(h.After, &after) != nil || before.Qty != won.Qty || after.Qty != won.Qty || before.Note != won.ID || after.Note != 0 {
			return fmt.Errorf("history %+v", h)
		}
		final[i] = undone
		return nil
	})
	dataLoadBatch(t, "post-undo reads", 2*hot, clients, func(i int) error {
		got, _, err := read(i/hot, i%hot)
		if err != nil || got != final[i%hot] {
			return fmt.Errorf("undo returned %+v, want %+v: %v", got, final[i%hot], err)
		}
		return nil
	})
	watchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	watch, err := all.WatchQueryChanges(watchCtx, engines[0], keys, state, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	change, ok := <-watch
	if !ok {
		t.Fatalf("watch ended before returning its first change: %v", watchCtx.Err())
	}
	cancel()
	delta := change.Changes.Roots["item"]
	if change.Err != nil || change.Changes.Reset || len(delta.Upserted) != hot || len(delta.Deleted) != 0 || len(delta.Order) != rows {
		t.Fatalf("delta got %d updates, %d deletes and %d positions: %v", len(delta.Upserted), len(delta.Deleted), len(delta.Order), change.Err)
	}
	for i, id := range delta.Order {
		if string(id) != strconv.Itoa(i+1) {
			t.Fatalf("order[%d] = %s", i, id)
		}
	}
	for i, raw := range delta.Upserted {
		var got loadItem
		if err := json.Unmarshal(raw, &got); err != nil || got != final[i] {
			t.Fatalf("delta[%d]=%s, want %+v", i, raw, final[i])
		}
	}
}

// InnoDB history reads must see the committed image even when a writer
// holds the history record. Keeping the writer open makes lock waits
// reproducible without relying on a particular goroutine interleaving.
func testLoadHistorySnapshot(t *testing.T, ctx context.Context, db *sql.DB, reader *core.GraphJin) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE _gj_revision_load_items SET note=-1 WHERE id=1 AND gj_phase='before' AND gj_previous='base-1'")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("locked %d snapshots: %v", n, err)
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	view, err := reader.ReadRowRevision(c, `query {load_items(id:1){note revision}}`, nil, nil, "base-1")
	if err != nil || string(view.After) != `{"note":0}` {
		t.Fatalf("expected committed history without waiting for the writer, got %s: %v", view.After, err)
	}
}

func testLoadRetries(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, hot, clients int) {
	t.Helper()
	for _, id := range []int{0, 2*hot + 1} {
		if _, err := gql.From("load_jobs").Where(gql.Lt("id", id)).RequireOne().Update(gql.Values{"phase": 9}).Returning("id").Run(ctx, engines[0]); !errors.Is(err, core.ErrMatchCount) {
			t.Fatalf("guard id < %d: %v", id, err)
		}
	}
	const claim = `mutation Claim @receipt(key:$key) {load_jobs(id:$id,require:{phase:{eq:0}},update:{phase:1}){id phase}}`
	const attempts = 4
	receipts := make([]core.MutationReceipt, hot*attempts)
	dataLoadBatch(t, "concurrent receipt retries", len(receipts), clients, func(i int) error {
		id := 1 + i/attempts
		res, err := engines[i%2].GraphQL(ctx, claim, []byte(fmt.Sprintf(`{"key":"claim-%d","id":%d}`, id, id)), nil)
		if err != nil || res.Extensions == nil || res.Extensions.Receipt == nil {
			return fmt.Errorf("receipt: %v", err)
		}
		receipts[i] = *res.Extensions.Receipt
		if receipts[i].ID == "" || receipts[i].Replay != (len(res.Data) == 0) {
			return fmt.Errorf("invalid receipt %+v with data %s", receipts[i], res.Data)
		}
		return nil
	})
	seen := map[string]bool{}
	for i := range hot {
		id := receipts[i*attempts].ID
		wins := 0
		for _, r := range receipts[i*attempts : (i+1)*attempts] {
			if r.ID != id || seen[id] {
				t.Fatalf("receipt collision or inconsistent retry for job %d", i+1)
			}
			if !r.Replay {
				wins++
			}
		}
		if wins != 1 {
			t.Fatalf("job %d committed %d times", i+1, wins)
		}
		seen[id] = true
	}
	if _, err := engines[1].GraphQL(ctx, claim, []byte(`{"key":"claim-1","id":2}`), nil); !errors.Is(err, core.ErrIdempotencyConflict) {
		t.Fatalf("key reuse: %v", err)
	}
}

// Confirmation uses a serializable review transaction. Check both successful
// and stale decisions without overlapping unrelated reviews on the same head.
func testLoadReviews(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, hot int) {
	t.Helper()
	start := time.Now()
	for i := range hot {
		g := engines[i%2]
		job := gql.From("load_jobs").ByID(hot+i+1).Select("id", "phase")
		write := job.RequireOne().Update(gql.Values{"phase": 2})
		preview, err := write.PreviewMutation(ctx, g, job, nil, nil)
		if err != nil {
			t.Fatalf("preview %d: %v", i, err)
		}
		allowed := func(want bool) {
			t.Helper()
			r, err := job.Permissions().Run(ctx, engines[1-i%2])
			if err != nil || r.Extensions == nil || r.Extensions.Permissions == nil || !r.Extensions.Permissions.Visible || r.Extensions.Permissions.Update != want {
				t.Fatalf("job %d, expected update permission %t: %v", i, want, err)
			}
		}
		allowed(true)
		if _, err := g.ApplyReviewedMutation(ctx, preview); err != nil {
			t.Fatalf("confirm %d: %v", i, err)
		}
		allowed(false)
		if _, err := g.ApplyReviewedMutation(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
			t.Fatalf("stale review %d: %v", i, err)
		}
	}
	t.Logf("preview, confirm and reject stale: %d in %s", hot, time.Since(start).Round(time.Millisecond))
	dataLoadBatch(t, "archive and restore", hot, 8, func(i int) error {
		doc := gql.From("load_docs").ByID(i + 1).Select("id")
		visible := doc.Named("VisibleDocument")
		for step, edit := range []gql.Query{doc.Delete(), doc.Restore()} {
			if _, err := visible.Run(ctx, engines[0]); err != nil {
				return err
			}
			if _, err := edit.Run(ctx, engines[1]); err != nil {
				return err
			}
			res, err := visible.Run(ctx, engines[0])
			var data struct {
				Doc *struct{ ID int } `json:"load_docs"`
			}
			if err != nil {
				return err
			}
			if err := json.Unmarshal(res.Data, &data); err != nil || res.CacheHit() || (data.Doc == nil) != (step == 0) || data.Doc != nil && data.Doc.ID != i+1 {
				return fmt.Errorf("archive step %d: %s, cache hit %t, error %v", step, res.Data, res.CacheHit(), err)
			}
		}
		return nil
	})
}

func checkLoadCommits(t *testing.T, ctx context.Context, db *sql.DB, g *core.GraphJin, hot int) {
	t.Helper()
	want := map[string]int{"load_items/update": 2 * hot, "load_items/undo": hot, "load_jobs/update": 2 * hot, "load_docs/delete": hot, "load_docs/restore": hot}
	var pos int64
	for {
		page, err := g.ReadMutationEvents(ctx, "app", pos)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, event := range page {
			pos++
			if event.Position != pos || event.Source != "app" || len(event.Targets) != 1 || len(event.CacheRefs()) != 1 {
				t.Fatalf("event at %d: %+v", pos, event)
			}
			key := event.Targets[0].Table + "/" + event.Kind
			want[key]--
			if want[key] < 0 {
				t.Fatalf("extra event %d for %s", pos, key)
			}
		}
	}
	for key, n := range want {
		if n != 0 {
			t.Fatalf("missing %d events for %s", n, key)
		}
	}
	for q, expected := range map[string]int{
		"SELECT count(*) FROM _gj_revision_load_items":        6 * hot,
		"SELECT count(*) FROM _graphjin_mutation_receipts":    hot,
		"SELECT count(*) FROM load_jobs WHERE phase=1":        hot,
		"SELECT count(*) FROM load_jobs WHERE phase=2":        hot,
		"SELECT count(*) FROM load_docs WHERE archived=FALSE": hot,
	} {
		var n int
		if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != expected {
			t.Fatalf("%s: got %d, want %d: %v", q, n, expected, err)
		}
	}
	t.Logf("%d committed events, %d audit images, %d receipts", pos, 6*hot, hot)
}

func testLoadConfig(t *testing.T, ctx context.Context, server testStoreServer, backend string, caches [2]ResponseCache, rounds int) {
	t.Helper()
	defer func(start time.Time) {
		t.Logf("configuration contention: %d writes in %s", rounds*4, time.Since(start).Round(time.Millisecond))
	}(time.Now())
	name := "load_config_" + backend
	if server.kind == "sqlite" {
		name = filepath.Join(t.TempDir(), name)
	}
	st, err := initSQLAuthStore(ctx, server.create(t, name), server.kind, defaultStoreSchema, name)
	if err != nil {
		t.Fatal(err)
	}
	stores := [2]*sqlAuthStore{st, newSQLAuthStore(server.open(t, server.dsn(name, false)), server.kind, st.schema)}
	for i, s := range stores {
		s.configCache = newStoredConfigCache(caches[i], name, st.schema)
	}
	const seed = "sources: []\n"
	if v, err := writeStoredConfigIfVersion(ctx, st, testSealKey, seed, storedConfigNoVersion); err != nil || v != "0" {
		t.Fatalf("config seed %q: %v", v, err)
	}
	for version := 1; version <= rounds; version++ {
		old, next := strconv.Itoa(version-1), strconv.Itoa(version)
		// An even round undoes to the baseline. Every other writer uses
		// a distinct document, so the winner also identifies the correct cache value.
		start := make(chan struct{})
		type outcome struct {
			doc, revision string
			err           error
		}
		var results [4]outcome
		var writers sync.WaitGroup
		for i := range results {
			writers.Go(func() {
				<-start
				s := stores[i%2]
				o := outcome{doc: seed}
				if version%2 == 0 {
					o.revision, o.err = s.undoConfig(ctx, testSealKey, "0", old, nil)
				} else {
					o.doc = fmt.Sprintf("sources: [{name: source_%d_%d, kind: database, type: sqlite}]\n", version, i)
					o.revision, o.err = writeStoredConfigIfVersion(ctx, s, testSealKey, o.doc, old)
				}
				results[i] = o
			})
		}
		close(start)
		writers.Wait()
		winner := ""
		for _, o := range results {
			if errors.Is(o.err, ErrStoredConfigChanged) {
				continue
			}
			if o.err != nil || o.revision != next || winner != "" {
				t.Fatalf("config %s: revision %s, multiple winners %t: %v", next, o.revision, winner != "", o.err)
			}
			winner = o.doc
		}
		if winner == "" {
			t.Fatalf("no winner for config revision %s", next)
		}
		for _, s := range stores {
			doc, v, err := readStoredConfigWithVersion(ctx, s, testSealKey)
			if err != nil || v != next || !sameStoredSettings(doc, winner) {
				t.Fatalf("stale config at %s: revision %s: %v", next, v, err)
			}
		}
	}
	for before, n := "", rounds; n >= 0; {
		page, err := st.configHistory(ctx, before)
		if err != nil || page.CurrentRevision != strconv.Itoa(rounds) || len(page.Revisions) == 0 {
			t.Fatalf("config history before %s: %v", before, err)
		}
		for _, r := range page.Revisions {
			if r.Revision != strconv.Itoa(n) || n > 0 && r.Previous != strconv.Itoa(n-1) || n > 0 && n%2 == 0 && (r.Operation != "undo" || r.Restored != "0") {
				t.Fatalf("config revision %d: %+v", n, r)
			}
			n--
		}
		if (page.NextBefore == "") != (n < 0) {
			t.Fatalf("incorrect config history continuation at %d", n)
		}
		before = page.NextBefore
	}
}

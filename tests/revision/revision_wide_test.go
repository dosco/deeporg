package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/dosco/graphjin/cassandradriver"
	"github.com/dosco/graphjin/clickhousedriver"
	"github.com/dosco/graphjin/core/v4"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
)

func TestWideRevisionUpdates(t *testing.T) {
	for _, kind := range []string{"cassandra", "clickhouse"} {
		t.Run(kind, func(t *testing.T) {
			addr := os.Getenv("GJ_REVISION_" + strings.ToUpper(kind) + "_ADDR")
			if addr == "" {
				t.Skip("disposable database address required")
			}
			schema := "revision" + strings.ReplaceAll(uuid.NewString(), "-", "")
			var connect func() *sql.DB
			var state func() (string, string, string)
			var setLog func(string)
			var probeHidden func()
			ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
			switch kind {
			case "cassandra":
				cl := gocql.NewCluster(addr)
				cl.ProtoVersion = 4
				session, err := cl.CreateSession()
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				exec := func(q string, args ...any) {
					t.Helper()
					if err := session.Query(q, args...).Exec(); err != nil {
						t.Fatal(err)
					}
				}
				exec("CREATE KEYSPACE " + schema + " WITH replication={'class':'SimpleStrategy','replication_factor':1}")
				defer exec("DROP KEYSPACE " + schema)
				table := schema + ".items"
				exec("CREATE TABLE " + table + `(id int PRIMARY KEY,val text,revision text,"_gj_revision_history" text)`)
				exec("INSERT INTO " + table + `(id,val,revision,"_gj_revision_history") VALUES(1,'old','start','{}')`)
				connect = func() *sql.DB { return sql.OpenDB(cassandradriver.NewConnector(session, schema)) }
				state = func() (string, string, string) {
					var val, rev, h string
					if err := session.Query(`SELECT val, revision, "_gj_revision_history" FROM `+table+" WHERE id=1").Scan(&val, &rev, &h); err != nil {
						t.Fatal(err)
					}
					return val, rev, h
				}
				setLog = func(v string) { exec("UPDATE "+table+` SET "_gj_revision_history"=? WHERE id=1`, v) }
			case "clickhouse":
				sqlDB, err := sql.Open("clickhouse", "clickhouse://"+addr)
				if err != nil {
					t.Fatal(err)
				}
				defer sqlDB.Close()
				exec := func(q string, args ...any) {
					t.Helper()
					if _, err := sqlDB.Exec(q, args...); err != nil {
						t.Fatal(err)
					}
				}
				exec("CREATE DATABASE " + schema)
				defer exec("DROP DATABASE " + schema)
				table := schema + ".items"
				exec("CREATE TABLE " + table + "(id Int32,val String,revision String,_gj_revision_history String) ENGINE=MergeTree ORDER BY id")
				exec("INSERT INTO " + table + " VALUES(1,'old','start','{}')")
				connect = func() *sql.DB { return sql.OpenDB(clickhousedriver.NewConnector(sqlDB, schema)) }
				state = func() (string, string, string) {
					var val, rev, h string
					if err := sqlDB.QueryRow("SELECT val,revision,_gj_revision_history FROM "+table+" WHERE id=1").Scan(&val, &rev, &h); err != nil {
						t.Fatal(err)
					}
					return val, rev, h
				}
				setLog = func(v string) {
					exec("ALTER TABLE "+table+" UPDATE _gj_revision_history=? WHERE id=1 SETTINGS mutations_sync=1", v)
				}
			}
			cache := testCaches(t)
			newEngine := func(fields ...string) *core.GraphJin {
				pool := connect()
				t.Cleanup(func() { pool.Close() })
				cfg := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}, Tables: []core.Table{{Name: "items", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: fields}}}}
				g, err := core.NewGraphJin(&cfg, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(cache()))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(g.Close)
				return g
			}
			a, b := newEngine("val"), newEngine("val")
			checkColdWarm(t, ctx, a, "items", "old")
			probeHidden = func() {
				res, _ := a.GraphQL(ctx, `{items(id:1){_gj_revision_history}}`, nil, nil)
				if res != nil && strings.Contains(string(res.Data), "previous") {
					t.Fatal("private history is visible")
				}
			}
			change := func(g *core.GraphJin, seen, val string, undo bool) error {
				op := `mutation {items(id:1,if_revision:$r,update:$patch){id val revision}}`
				if undo {
					op = `mutation {items(id:1,undo:$r){id val revision}}`
				}
				vars, _ := json.Marshal(map[string]any{"r": seen, "patch": map[string]string{"val": val}})
				_, err := g.GraphQL(ctx, op, vars, nil)
				return err
			}
			start := make(chan struct{})
			out := make(chan error, 2)
			for _, g := range []*core.GraphJin{a, b} {
				go func() { <-start; out <- change(g, "start", "win", false) }()
			}
			close(start)
			won, lost := 0, 0
			for range 2 {
				err := <-out
				if err == nil {
					won++
				} else if errors.Is(err, core.ErrRevisionConflict) {
					lost++
				} else {
					t.Fatal(err)
				}
			}
			if won != 1 || lost != 1 {
				t.Fatalf("wins %d losses %d", won, lost)
			}
			checkColdWarm(t, ctx, a, "items", "win")
			val, first, history := state()
			if val != "win" {
				t.Fatalf("winner value %q", val)
			}
			const point = `query {items(id:1){id val revision}}`
			snapshot, err := a.ReadRowRevision(ctx, point, nil, nil, first)
			if err != nil || string(snapshot.Before) != `{"val":"old"}` || string(snapshot.After) != `{"val":"win"}` || snapshot.Previous != "start" {
				t.Fatalf("revision snapshot %+v: %v", snapshot, err)
			}
			timed, err := a.ReadRowRevisionAt(ctx, `query {items(id:1){val}}`, nil, nil, time.Now().UTC().Add(time.Minute))
			if err != nil || timed.Revision != first || string(timed.After) != `{"val":"win"}` {
				t.Fatalf("timed revision snapshot %+v: %v", timed, err)
			}
			checkRevisionDirectives(t, ctx, a, "items", first, "start")
			if _, err := a.MergeRow(ctx, point, nil, nil, "start", []byte(`{"val":"conflict"}`)); !errors.Is(err, core.ErrRevisionConflict) {
				t.Fatalf("stale overlapping merge: %v", err)
			}
			other := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "other"})
			if _, err := a.ReadRowRevision(other, point, nil, nil, first); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
				t.Fatalf("history returned under a different account: %v", err)
			}
			setLog("broken")
			if err := change(a, first, "bad", false); err == nil {
				t.Fatal("expected audit failure")
			}
			if v, r, h := state(); v != val || r != first || h != "broken" {
				t.Fatal("audit failure changed row")
			}
			setLog(history)
			if err := change(a, first, "second <&>", false); err != nil {
				t.Fatal(err)
			}
			_, second, _ := state()
			checkColdWarm(t, ctx, a, "items", "second <&>")
			if err := change(b, first, "", true); !errors.Is(err, core.ErrRevisionConflict) {
				t.Fatalf("stale undo: %v", err)
			}
			if err := change(b, second, "", true); err != nil {
				t.Fatal(err)
			}
			v, r, h := state()
			var entries map[string]struct{ Undo string }
			if err := json.Unmarshal([]byte(h), &entries); err != nil {
				t.Fatal(err)
			}
			if len(entries) != 3 || v != "win" || entries[r].Undo != second {
				t.Fatalf("unexpected history %q", h)
			}
			checkColdWarm(t, ctx, a, "items", "win")
			probeHidden()
			editWon := raceEditUndo(t, func() error { return change(a, r, "edit-won", false) }, func() error { return change(b, r, "", true) })
			want := "second <&>"
			if editWon {
				want = "edit-won"
			}
			v, newToken, h := state()
			if err := json.Unmarshal([]byte(h), &entries); err != nil || v != want || newToken == r || len(entries) != 4 || (!editWon && entries[newToken].Undo != r) {
				t.Fatalf("racing edit and undo left %q/%s/%s: %v", v, newToken, h, err)
			}
			r = newToken
			checkColdWarm(t, ctx, a, "items", want)
			revisionOnly := newEngine()
			if err := change(revisionOnly, r, "guard only", false); err != nil {
				t.Fatal(err)
			}
			_, next, body := state()
			var receipts map[string]json.RawMessage
			if err := json.Unmarshal([]byte(body), &receipts); err != nil {
				t.Fatal(err)
			}
			if kind == "clickhouse" {
				if string(receipts[next]) != "{}" {
					t.Fatal("revision-only mutation stored audit data")
				}
			} else if _, ok := receipts[next]; ok {
				t.Fatal("revision-only mutation added history")
			}
			restored := checkSameValueRevisions(t, ctx, a, b, "items", "guard only", next)
			v, token, body := state()
			var updated map[string]json.RawMessage
			if err := json.Unmarshal([]byte(body), &updated); err != nil || token != restored || v != "guard only" || len(updated) != len(receipts)+2 {
				t.Fatalf("same-value edit and undo left %q/%s/%s: %v", v, token, body, err)
			}
		})
	}
}

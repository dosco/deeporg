package revision_test

import (
	"bytes"
	"context"
	"database/sql"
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
	"github.com/google/uuid"
)

func TestRequireOneSQL(t *testing.T) {
	kind, dsn := os.Getenv("GJ_REVISION_DB"), os.Getenv("GJ_REVISION_DSN")
	driverName := kind
	switch kind {
	case "", "sqlite":
		kind, driverName, dsn = "sqlite", "sqlite3", filepath.Join(t.TempDir(), "match.db")+"?_busy_timeout=10000&_journal_mode=WAL"
	case "mariadb":
		driverName = "mysql"
	case "mssql":
		driverName = "sqlserver"
	case "mysql", "postgres", "oracle", "snowflake", "bigquery", "redshift":
	default:
		t.Fatalf("unknown match test database %s", kind)
	}
	name := "match_" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return 'g' + r - '0'
		}
		return r
	}, uuid.NewString()[:8])
	ddl := "CREATE TABLE " + name + " (id INTEGER NOT NULL PRIMARY KEY, grp VARCHAR(60), val VARCHAR(60), account_id VARCHAR(60))"
	var adapter hostedemu.Adapter
	switch kind {
	case "snowflake":
		adapter = snowflake.NewAdapter()
	case "bigquery":
		adapter = bigquery.NewAdapter()
		ddl = "CREATE TABLE " + name + " (id INT64 NOT NULL PRIMARY KEY NOT ENFORCED, grp STRING, val STRING, account_id STRING)"
	case "redshift":
		adapter = redshift.NewLegacyAdapter()
	}
	var db *sql.DB
	if adapter != nil {
		seed := filepath.Join(t.TempDir(), "seed.sql")
		if err := os.WriteFile(seed, []byte(ddl+";"), 0600); err != nil {
			t.Fatal(err)
		}
		db = sql.OpenDB(hostedemu.NewConnector(hostedemu.Config{SeedPath: seed, Backend: hostedemu.BackendDuckDB, Fallback: hostedemu.FallbackStrict}, adapter))
	} else {
		var err error
		db, err = sql.Open(driverName, dsn)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer db.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "ours"})
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if adapter == nil {
		exec(ddl)
	}
	defer db.Exec("DROP TABLE " + name)
	for id, group := range []string{"single", "multiple", "multiple", "race"} {
		exec(fmt.Sprintf("INSERT INTO %s (id, grp, val, account_id) VALUES (%d, '%s', 'original', 'ours')", name, id+1, group))
	}
	exec("INSERT INTO " + name + " (id, grp, val, account_id) VALUES (5, 'single', 'original', 'theirs')")
	exec("INSERT INTO " + name + " (id, grp, val, account_id) VALUES (6, 'foreign', 'original', 'theirs')")
	conf := core.Config{
		CacheTrackingEnabled: true,
		Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind,
			Access: core.SourceAccessConfig{Read: "account", Write: "account", Delete: "account"}}},
	}
	gj, err := core.NewGraphJin(&conf, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)()))
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	cached := func(value string, hit bool) {
		t.Helper()
		q := "query CachedMatch { " + name + "(id:1){val} }"
		result, err := gj.GraphQL(ctx, q, nil, nil)
		if err != nil || !matchResultHas(t, result, `"val":"`+value+`"`) || result.CacheHit() != hit {
			t.Fatalf("wanted %q (hit %t), got %v, %v", value, hit, result, err)
		}
	}
	write := func(group, value string, wantConflict bool) {
		t.Helper()
		q := "mutation Edit { edited: " + name + "(where:{grp:{eq:$group}},require_one:true,update:$patch) { id grp val } }"
		result, err := gj.GraphQL(ctx, q, []byte(fmt.Sprintf(`{"group":%q,"patch":{"grp":"edited","val":%q}}`, group, value)), nil)
		if wantConflict {
			if !errors.Is(err, core.ErrMatchCount) || result == nil || len(result.Errors) != 1 || result.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" {
				t.Fatalf("%s: expected precondition failure, got %v, %v", group, result.Errors, err)
			}
		} else if err != nil || !matchResultHas(t, result, `"val":"`+value+`"`, `"id":1`) {
			t.Fatalf("%s: expected updated row, got %v, %v", group, result.Errors, err)
		}
	}
	state := func(group, value string, want int) {
		t.Helper()
		q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE grp='%s' AND val='%s' AND account_id='ours'", name, group, value)
		var n int
		if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s/%s: found %d, want %d (%v)", group, value, n, want, err)
		}
	}
	cached("original", false)
	cached("original", true)
	write("none", "never", true)
	write("foreign", "never", true)
	write("multiple", "never", true)
	state("multiple", "original", 2)
	state("single", "original", 1)
	cached("original", true)
	write("single", "done", false)
	state("edited", "done", 1)
	cached("done", false)
	cached("done", true)
	write("edited", "done", false) // A same-value mutation still matches.
	var foreign string
	if err := db.QueryRowContext(ctx, "SELECT val FROM "+name+" WHERE id=5").Scan(&foreign); err != nil || foreign != "original" {
		t.Fatalf("row from another account changed: %q, %v", foreign, err)
	}
	t.Run("concurrent", func(t *testing.T) {
		raceCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		start := make(chan struct{})
		outcome := make(chan error, 2)
		for _, next := range []string{"first", "second"} {
			go func() {
				<-start
				q := "mutation Race { " + name + `(where:{grp:{eq:"race"}},require_one:true,update:{grp:$next}) { id grp } }`
				_, err := gj.GraphQL(raceCtx, q, []byte(fmt.Sprintf(`{"next":%q}`, next)), nil)
				outcome <- err
			}()
		}
		close(start)
		first, second := <-outcome, <-outcome
		if (first == nil) == (second == nil) {
			t.Fatalf("expected one winner from concurrent updates: %v, %v", first, second)
		}
		state("race", "original", 0)
	})
	if kind != "bigquery" {
		del := func(group string, wantConflict bool) {
			t.Helper()
			q := "mutation Drop { " + name + "(where:{grp:{eq:$group}},require_one:true,delete:true) { id val } }"
			result, err := gj.GraphQL(ctx, q, []byte(fmt.Sprintf(`{"group":%q}`, group)), nil)
			if wantConflict {
				if !errors.Is(err, core.ErrMatchCount) {
					t.Fatalf("delete %s: expected precondition failure, got %v", group, err)
				}
			} else if err != nil || !matchResultHas(t, result, `"id":1`) {
				t.Fatalf("delete %s: expected deleted row, got %v, %v", group, result.Errors, err)
			}
		}
		del("none", true)
		del("multiple", true)
		state("multiple", "original", 2)
		del("edited", false)
		state("edited", "done", 0)
	}
}

func matchResultHas(t *testing.T, result *core.Result, fields ...string) bool {
	t.Helper()
	if result == nil {
		return false
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, result.Data); err != nil {
		return false
	}
	for _, field := range fields {
		if !strings.Contains(compact.String(), field) {
			return false
		}
	}
	return true
}

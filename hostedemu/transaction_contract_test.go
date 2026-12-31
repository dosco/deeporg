package hostedemu_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/dosco/graphjin/hostedemu"
	"github.com/dosco/graphjin/hostedemu/bigquery"
	"github.com/dosco/graphjin/hostedemu/snowflake"
)

func TestWarehouseTransactions(t *testing.T) {
	for _, adapter := range []hostedemu.Adapter{bigquery.NewAdapter(), snowflake.NewAdapter()} {
		t.Run(adapter.Name(), func(t *testing.T) {
			seed := "CREATE TABLE items (id INTEGER NOT NULL PRIMARY KEY, val VARCHAR NOT NULL);"
			if adapter.Name() == "bigquery" {
				seed = "CREATE TABLE items (id INT64 NOT NULL PRIMARY KEY NOT ENFORCED, val STRING NOT NULL);"
			}
			db := sql.OpenDB(hostedemu.NewConnector(hostedemu.Config{Backend: "duckdb", Fallback: "strict", SeedSQL: seed}, adapter))
			defer db.Close()
			const literal = "HEX_ENCODE(a) COLLATE(x, y)"
			var got string
			if err := db.QueryRow("SELECT '" + literal + "'").Scan(&got); err != nil || got != literal {
				t.Fatalf("function names inside text: %q, %v", got, err)
			}
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO items VALUES(1,'old'),(2,'old'),(2,'other')")
			ddl := "CREATE TABLE more (id INTEGER NOT NULL PRIMARY KEY, tag VARCHAR DEFAULT 'PRIMARY KEY', UNIQUE(tag))"
			if adapter.Name() == "bigquery" {
				ddl = "CREATE TABLE more (id INT64 NOT NULL, tag STRING DEFAULT 'PRIMARY KEY', PRIMARY KEY(id) NOT ENFORCED)"
			}
			exec(ddl)
			exec("INSERT INTO more (id) VALUES(1),(1)")
			if adapter.Name() == "snowflake" {
				exec("CREATE TABLE archive (id INTEGER, payload VARIANT)")
				exec("INSERT INTO archive(id,payload) SELECT 1,NULL UNION ALL SELECT 2,PARSE_JSON('null')")
				var n int
				if err := db.QueryRow("SELECT count(*) FROM archive WHERE payload IS NULL").Scan(&n); err != nil || n != 1 {
					t.Fatalf("SQL NULL and VARIANT null: %d %v", n, err)
				}
			}

			ctx := t.Context()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("UPDATE items SET val='pending' WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			if adapter.Name() == "snowflake" {
				var quoted string
				if err := db.QueryRow(`SELECT TO_JSON(PARSE_JSON('"scalar"'))`).Scan(&quoted); err != nil || quoted != `"scalar"` {
					t.Fatalf("serialized VARIANT: %q, %v", quoted, err)
				}
				other, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer other.Rollback()
				var val string
				if err := other.QueryRow("SELECT val FROM items WHERE id=1").Scan(&val); err != nil || val != "old" {
					t.Fatalf("uncommitted read: %q %v", val, err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if err := other.QueryRow("SELECT val FROM items WHERE id=1").Scan(&val); err != nil || val != "pending" {
					t.Fatalf("read after other writer committed: %q %v", val, err)
				}
				if err := other.Rollback(); err != nil {
					t.Fatal(err)
				}
				exec("UPDATE items SET val='old' WHERE id=1")
				tx, err = db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.Exec("UPDATE items SET val='pending' WHERE id=1"); err != nil {
					t.Fatal(err)
				}
			}
			if adapter.Name() == "bigquery" {
				other, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = other.Exec("INSERT INTO more(id) VALUES(99)"); err != nil {
					t.Fatal(err)
				}
				if _, err = other.Exec("UPDATE items SET val='other' WHERE id=2"); err == nil || !strings.Contains(err.Error(), "aborted due to concurrent update") {
					t.Fatalf("expected conflicting table writes to abort: %v", err)
				}
				if err := other.Commit(); err == nil {
					t.Fatal("committed an aborted transaction")
				}
				var count int
				if err := db.QueryRow("SELECT COUNT(*) FROM more WHERE id=99").Scan(&count); err != nil || count != 0 {
					t.Fatalf("aborted write survived: %d %v", count, err)
				}
			}
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			var val string
			if err = db.QueryRowContext(context.Background(), "SELECT val FROM items WHERE id=1").Scan(&val); err != nil || val != "old" {
				t.Fatalf("after rollback: %q, %v", val, err)
			}
			if adapter.Name() == "snowflake" {
				// Snowflake lets its caller commit successful statements that
				// precede a failed statement in the same transaction.
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.Exec("UPDATE items SET val='keep' WHERE id=1"); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec("INSERT INTO items(id,val) SELECT 3,NULL"); err == nil {
					t.Fatal("accepted a NULL in a required column")
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow("SELECT val FROM items WHERE id=1").Scan(&val); err != nil || val != "keep" {
					t.Fatalf("earlier write after failed statement: %q, %v", val, err)
				}
			}
			if adapter.Name() == "bigquery" {
				reader, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Rollback()
				if err := reader.QueryRow("SELECT val FROM items WHERE id=1").Scan(&val); err != nil {
					t.Fatal(err)
				}
				exec("UPDATE items SET val='committed' WHERE id=1")
				if _, err := reader.Exec("UPDATE items SET val='stale snapshot' WHERE id=1"); err == nil || !strings.Contains(err.Error(), "aborted due to concurrent update") {
					t.Fatalf("stale snapshot write: %v", err)
				}
				if err := reader.Commit(); err == nil {
					t.Fatal("stale snapshot committed")
				}
			}

		})
	}
}

package ddl_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/ddl"
)

func TestUnsafePlanIsReadOnly(t *testing.T) {
	for _, tc := range []struct{ name, definition, reason string }{
		{"type", "type items {id: Integer @id title: Integer}", "type mismatch"},
		{"null", "type items {id: Integer @id title: Text cost: Integer!}", "constant default"},
		{"unique", "type items {id: Integer @id title: Text @unique}", "duplicate values"},
		{"newUnique", "type items {id: Integer @id title: Text enabled: Boolean! @default(value:\"TRUE\") @unique}", "duplicate values"},
		{"index", `type items @index(name:"existing",columns:"title") {id: Integer @id title: Text}`, "index mismatch"},
		{"taken", `type items @index(name:"other_idx",columns:"title") {id: Integer @id title: Text}`, "already in use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := open(t)
			exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,title TEXT);INSERT INTO items VALUES(1,'x'),(2,'x'); CREATE INDEX existing ON items(id);CREATE TABLE other(n INTEGER);CREATE INDEX other_idx ON other(n)")
			m := ddl.Migrate(db, "sqlite").FromDDL([]byte("type first {id: Integer}"), []byte(tc.definition))
			p, err := m.Plan(t.Context())
			if !errors.Is(err, ddl.ErrUnsafeMigration) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want %s, got %v", tc.reason, err)
			}
			if !errors.Is(p.Apply(t.Context()), ddl.ErrUnsafeMigration) || !errors.Is(m.Apply(t.Context()), ddl.ErrUnsafeMigration) {
				t.Fatal("unsafe apply")
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='first'").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestReviewedPlan(t *testing.T) {
	db := open(t)
	exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,title TEXT);INSERT INTO items VALUES(1,NULL),(2,NULL)")
	m := ddl.Migrate(db, "sqlite").FromDDL([]byte(`type items { id: Integer @id title: Text @unique extra: Text @unique }`))
	p, err := m.Plan(t.Context())
	if err != nil || len(p.Changes()) != 3 {
		t.Fatal(err, p.Changes())
	}
	p.Changes()[0].SQL = "invalid"
	stop := errors.New("stop")
	if err = p.Apply(t.Context(), func(ddl.Change) error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	p2, err := m.Plan(t.Context())
	if err != nil || len(p2.Changes()) != 3 {
		t.Fatal("incomplete rollback", err)
	}
	if err = p.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = p.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	clean, err := m.Plan(t.Context())
	if err != nil || len(clean.Changes()) != 0 {
		t.Fatal(err)
	}
	exec(t, db, "ALTER TABLE items RENAME TO old_items")
	if err = clean.Apply(t.Context()); !errors.Is(err, ddl.ErrPlanChanged) {
		t.Fatal(err)
	}
}

func TestApplicationPreflightRechecked(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	exec(t, db, "CREATE TABLE app(version INTEGER);INSERT INTO app VALUES(1)")
	incompatible := errors.New("unsupported format")
	schema := ddl.Table("events").Column("id", ddl.Integer().PrimaryKey())
	m := ddl.Migrate(db, "sqlite").Tables(schema).Preflight(func(ctx context.Context, db ddl.Inspector) error {
		var version int
		if err := db.QueryRowContext(ctx, "SELECT version FROM app").Scan(&version); err != nil {
			return err
		}
		if version != 1 {
			return incompatible
		}
		return nil
	})
	plan, err := m.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, db, "UPDATE app SET version=2")
	if err := plan.Apply(ctx); !errors.Is(err, incompatible) {
		t.Fatal(err)
	}
	d, err := m.Compare(ctx)
	if err != nil || len(d) != 1 || d[0].Kind != "missing_table" {
		t.Fatal(d, err)
	}
	exec(t, db, "CREATE TEMP TABLE events(id INTEGER PRIMARY KEY)")
	if err := ddl.Migrate(db, "sqlite").Tables(schema).Apply(ctx); err == nil {
		t.Fatal("accepted shadowing temp table")
	}
}

func TestBackfillPreflightRejectsNullSources(t *testing.T) {
	db := open(t)
	exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,a INTEGER,b INTEGER); INSERT INTO items VALUES(1,NULL,NULL)")
	m := ddl.Migrate(db, "sqlite").FromDDL([]byte(`type items {id: Integer @id a: Integer b: Integer result: Integer}`)).
		With(ddl.Migration("missing_values").Table("items").Backfill("result", ddl.Coalesce("a", "b")))
	if err := m.Apply(t.Context()); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM main.sqlite_schema WHERE name='schema_migrations'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	changes, err := m.Compare(t.Context())
	if err != nil || len(changes) != 1 || changes[0].Kind != "missing_column" {
		t.Fatal(changes, err)
	}
}

func TestMigrationCanceledAfterDDL(t *testing.T) {
	db := open(t)
	m := ddl.Migrate(db, "sqlite").Tables(ddl.Table("events").Column("id", ddl.Integer().PrimaryKey()))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := m.Apply(ctx, func(ddl.Change) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	plan, err := m.Plan(t.Context())
	if err != nil || len(plan.Changes()) != 1 {
		t.Fatalf("failed to roll back: %v", err)
	}
	if err := plan.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
}

package serv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func migrationDB(t *testing.T) (testStoreServer, *sql.DB) {
	t.Helper()
	s := startTestStoreServer(t)
	name := "store_upgrade"
	if s.kind == "sqlite" {
		name = filepath.Join(t.TempDir(), name)
	}
	db := s.create(t, name)
	if err := ensureStoreSchema(t.Context(), db, s.kind, defaultStoreSchema); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func TestStoreDefinitionComparison(t *testing.T) {
	s, db := migrationDB(t)
	ctx := t.Context()
	for _, group := range storeschema.Names() {
		if (group == "metadata" || group == "anchor") && s.kind != "sqlite" {
			continue
		}
		plans, err := storePlans(s.kind, defaultStoreSchema, group)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range plans {
			if _, err := db.ExecContext(ctx, p.Create); err != nil {
				t.Fatal(err)
			}
			for _, idx := range p.Indexes {
				if _, err := db.ExecContext(ctx, idx.SQL); err != nil {
					t.Fatal(err)
				}
			}
		}
		verifyDefinitions(t, ctx, db, s.kind, group)
	}
}

func verifyDefinitions(t *testing.T, ctx context.Context, db *sql.DB, kind, group string) {
	t.Helper()
	tables, err := storeschema.Group(group)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := ddl.Migrate(db, kind).Schema(defaultStoreSchema).Tables(tables...).Compare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Kind != "extra_index" {
			t.Errorf("%s %s: %+v", kind, group, c)
		}
	}
}

func TestStoreMigrationPlanning(t *testing.T) {
	s, db := migrationDB(t)
	ctx := t.Context()
	base := ddl.Migrate(db, s.kind).Schema(defaultStoreSchema).AdditiveOnly()
	things := ddl.Table("things").Column("id", ddl.Integer().PrimaryKey()).Column("n", ddl.Integer())
	v1 := base.Tables(things)
	if err := v1.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	table := artifactTableName(s.kind, defaultStoreSchema, "things")
	if _, err := db.Exec("INSERT INTO " + table + " (id,n) VALUES (1,3),(2,3)"); err != nil {
		t.Fatal(err)
	}
	v2 := base.Tables(things.Column("new_col", ddl.Integer().NotNull().Default(5)).UniqueIndex("by_n", "n"))
	p, err := v2.Plan(ctx)
	if !errors.Is(err, ddl.ErrUnsafeMigration) || len(p.Changes()) != 2 {
		t.Fatalf("missing preflight failure: %v", err)
	}
	if err := v2.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatalf("allowed duplicates: %v", err)
	}
	cols, err := storeColumns(ctx, db, table)
	if err != nil || cols["new_col"] {
		t.Fatalf("partial migration: %v", err)
	}
	if _, err := db.Exec("UPDATE " + table + " SET n=4 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	p, err = v2.Plan(ctx)
	if err != nil || len(p.Changes()) != 2 {
		t.Fatalf("plan: %v", err)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := p.Apply(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	p, err = v2.Plan(ctx)
	if err != nil || len(p.Changes()) != 0 {
		t.Fatalf("non-convergent plan: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT SUM(new_col) FROM " + table).Scan(&n); err != nil || n != 10 {
		t.Fatalf("old data: %v %v", n, err)
	}
	bad := base.Tables(ddl.Table("things").Column("id", ddl.Integer().PrimaryKey()).Column("n", ddl.Text().NotNull()).Column("new_col", ddl.Integer().NotNull().Default(9)).Index("by_n", "id"))
	differences, err := bad.Compare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, d := range differences {
		seen[d.Kind] = true
	}
	for _, kind := range []string{"type", "default", "required", "index"} {
		if !seen[kind] {
			t.Errorf("missing %s difference: %+v", kind, differences)
		}
	}
	if err := bad.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatalf("accepted drift: %v", err)
	}
	if err := v1.Apply(ctx); err != nil {
		t.Fatal("older definition must leave newer columns and indexes intact", err)
	}
}

func TestStoreVersionedMigration(t *testing.T) {
	s, db := migrationDB(t)
	ctx := t.Context()
	base := ddl.Migrate(db, s.kind).Schema(defaultStoreSchema)
	v1 := ddl.Table("events").Column("id", ddl.Integer().PrimaryKey()).Column("created", ddl.Integer().NotNull()).Column("updated", ddl.Integer())
	if err := base.Tables(v1).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	table := artifactTableName(s.kind, defaultStoreSchema, "events")
	crashExec(t, db, "INSERT INTO "+table+" (id,created,updated) VALUES (1,10,NULL),(2,11,12)")
	v2 := v1.Column("seen", ddl.Integer()).Column("visible", ddl.Boolean().Default(true).NotNull()).Index("by_seen", "seen")
	step := ddl.Migration("events_seen").Table("events").AddColumn("seen").Backfill("seen", ddl.Coalesce("updated", "created")).ValidateNotNull("seen")
	m := base.Tables(v2).With(step)
	stop := errors.New("interruption")
	if err := m.Apply(ctx, func(c ddl.Change) error {
		if c.Kind == "backfill" {
			return stop
		}
		return nil
	}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	changed := base.Tables(v2).With(ddl.Migration("events_seen").Table("events").Backfill("seen", ddl.Value(40)))
	if s.kind == "mysql" || s.kind == "mariadb" {
		if err := changed.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
			t.Fatalf("allowed pending migration checksum change: %v", err)
		}
	}
	if err := m.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if err := changed.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatalf("allowed completed migration checksum change: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT SUM(seen) FROM " + table + " WHERE visible").Scan(&n); err != nil || n != 22 {
		t.Fatalf("unexpected data %v %v", n, err)
	}
	p, err := m.Plan(ctx)
	if err != nil || len(p.Changes()) != 0 {
		t.Fatalf("not converged: %v", err)
	}
	v3 := v1.Column("viewed", ddl.Integer()).Column("visible", ddl.Boolean().Default(true).NotNull()).Index("by_seen", "viewed")
	rename := base.Tables(v3).With(ddl.Migration("events_viewed").Table("events").RenameColumn("seen", "viewed"))
	if err := rename.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
		t.Fatalf("allowed rename by default: %v", err)
	}
	if err := rename.AllowRenames().Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rename.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT SUM(viewed) FROM " + table).Scan(&n); err != nil || n != 22 {
		t.Fatal(n, err)
	}
	v4 := v3.Column("score", ddl.Integer().NotNull())
	required := base.Tables(v4).With(ddl.Migration("events_score").Table("events").Backfill("score", ddl.Value(42)).RequireNotNull("score"))
	if s.kind == "sqlite" {
		if err := required.Apply(ctx); !errors.Is(err, ddl.ErrUnsafeMigration) {
			t.Fatalf("unsupported alteration: %v", err)
		}
		required = base.Tables(v3.Column("score", ddl.Integer().NotNull().Default(42))).With(ddl.Migration("events_score").Table("events").RequireNotNull("score"))
	}
	if err := required.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT SUM(score) FROM " + table).Scan(&n); err != nil || n != 84 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec("UPDATE " + table + " SET score=NULL"); err == nil {
		t.Fatal("expected NOT NULL enforcement")
	}
}

// The child dies inside the migrator without running any connection cleanup.
// The parent opens a new pool and uses the normal installation startup path.
func TestStoreMigrationSIGKILL(t *testing.T) {
	if at := os.Getenv("GJ_TEST_DDL_STOP"); at != "" {
		s := testStoreServer{kind: os.Getenv("GJ_TEST_CHAT_DB"), addr: os.Getenv("GJ_TEST_CHAT_ADDR")}
		db := s.open(t, s.dsn(os.Getenv("GJ_TEST_DDL_DB"), false))
		m, err := storeMigration(db, s.kind, defaultStoreSchema, "threads")
		if err != nil {
			t.Fatal(err)
		}
		err = m.Apply(t.Context(), func(c ddl.Change) error {
			if c.Kind == at {
				proc, err := os.FindProcess(os.Getpid())
				if err != nil {
					return err
				}
				fmt.Println("interrupting", at)
				if err := proc.Kill(); err != nil {
					return err
				}
				// Never race the pending signal by returning to the commit path.
				select {}
			}
			return nil
		})
		t.Fatalf("did not reach %s: %v", at, err)
	}
	s := startTestStoreServer(t)
	tables, err := storeschema.Group("threads")
	if err != nil {
		t.Fatal(err)
	}
	// An independent snapshot of the thread table before the owner index and
	// last_seen_at. Keep this fixture unchanged when the live schema evolves.
	empty := ddl.Text().NotNull().MySQLVarchar(191).Default("")
	old := ddl.Table("threads").
		Column("id", ddl.Text().PrimaryKey().MySQLVarchar(191)).
		Column("title", ddl.Text().NotNull().MySQLVarchar(255).Default("")).
		Column("profile", empty).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("open")).
		Column("channel", ddl.Text().NotNull().MySQLVarchar(32).Default("web")).
		Column("channel_ref", empty).
		Column("active_run_id", empty).
		Column("account_id", empty).
		Column("owner_id", empty).
		Column("owner_role", ddl.Text().NotNull().MySQLVarchar(64).Default("user")).
		Column("last_message_at", ddl.Timestamptz()).
		Column("created_at", ddl.Timestamptz().NotNull().Now()).
		Column("updated_at", ddl.Timestamptz().NotNull().Now()).
		Index("idx_graphjin_threads_channel", "channel", "channel_ref")
	for _, at := range []string{"add_column", "create_index", "backfill", "finish_migration"} {
		t.Run(at, func(t *testing.T) {
			ctx := t.Context()
			name := "ddl_" + at
			if s.kind == "sqlite" {
				name = filepath.Join(t.TempDir(), name)
			}
			db := s.create(t, name)
			if err := ensureStoreSchema(ctx, db, s.kind, defaultStoreSchema); err != nil {
				t.Fatal(err)
			}
			if err := ddl.Migrate(db, s.kind).Schema(defaultStoreSchema).Tables(old).Apply(ctx); err != nil {
				t.Fatal(err)
			}
			table := artifactTableName(s.kind, defaultStoreSchema, "threads")
			history := artifactTableName(s.kind, defaultStoreSchema, ddl.HistoryTable)
			var values []string
			for i := range 260 {
				last := "NULL"
				if i%2 == 0 {
					last = "'2026-03-02'"
				}
				values = append(values, fmt.Sprintf("('old_%03d','2026-03-01','2026-03-01',%s)", i, last))
			}
			crashExec(t, db, "CREATE TABLE customer_data(id INTEGER PRIMARY KEY)", "INSERT INTO customer_data VALUES(42)",
				"CREATE INDEX old_status ON "+table+" (status)",
				"INSERT INTO "+table+" (id,created_at,updated_at,last_message_at) VALUES "+strings.Join(values, ","))
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStoreMigrationSIGKILL$")
			cmd.Env = append(os.Environ(), "GJ_TEST_CHAT_DB="+s.kind, "GJ_TEST_CHAT_ADDR="+s.addr, "GJ_TEST_DDL_DB="+name, "GJ_TEST_DDL_STOP="+at)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "interrupting "+at) || cmd.ProcessState.ExitCode() != -1 {
				t.Fatalf("expected process kill at %s: %v %s", at, err, out)
			}
			db = s.open(t, s.dsn(name, false))
			count := func(q string, want int) {
				t.Helper()
				var n int
				if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != want {
					t.Fatalf("%s: want %d, got %d (%v)", q, want, n, err)
				}
			}
			transactional := s.kind == "postgres" || s.kind == "sqlite"
			cols, err := storeColumns(ctx, db, table)
			if err != nil || cols["last_seen_at"] == transactional {
				t.Fatalf("unexpected pre-recovery columns: %v, %v", cols, err)
			}
			if !transactional {
				switch at {
				case "backfill":
					count("SELECT COUNT(*) FROM "+table+" WHERE last_seen_at IS NOT NULL", 128)
				case "finish_migration":
					count("SELECT COUNT(*) FROM "+history+" WHERE applied_at IS NOT NULL", 1)
				default:
					count("SELECT COUNT(*) FROM "+history+" WHERE applied_at IS NULL", 1)
				}
			}
			for range 2 {
				if err := migrateStore(ctx, db, s.kind, defaultStoreSchema, "threads"); err != nil {
					t.Fatal(err)
				}
				count("SELECT COUNT(*) FROM "+table+" WHERE last_seen_at=COALESCE(last_message_at,created_at)", 260)
				count("SELECT COUNT(*) FROM "+history+" WHERE applied_at IS NOT NULL", 1)
				count("SELECT id FROM customer_data", 42)
			}
			changes, err := ddl.Migrate(db, s.kind).Schema(defaultStoreSchema).Tables(tables...).Compare(ctx)
			if err != nil || len(changes) != 1 || changes[0].Kind != "extra_index" || changes[0].Name != "old_status" {
				t.Fatalf("unexpected post-recovery schema: %+v, %v", changes, err)
			}
			crashExec(t, db, "UPDATE "+table+" SET last_seen_at='2026-03-04' WHERE id='old_000'", "UPDATE "+table+" SET last_seen_at=NULL WHERE id='old_001'")
			if err := migrateThreadSchema(ctx, db, s.kind, defaultStoreSchema); err != nil {
				t.Fatal(err)
			}
			count("SELECT COUNT(*) FROM "+table+" WHERE id='old_000' AND last_seen_at='2026-03-04' OR id='old_001' AND last_seen_at=created_at", 2)
		})
	}
}

package serv

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func testStoreDDL(t testing.TB, group, schema string) []string {
	t.Helper()
	plans, err := storePlans("sqlite", schema, group)
	if err != nil {
		t.Fatal(err)
	}
	var stmts []string
	for _, plan := range plans {
		stmts = append(stmts, plan.Create)
		for _, i := range plan.Indexes {
			stmts = append(stmts, i.SQL)
		}
	}
	return stmts
}

func TestStoreSchemaCompilation(t *testing.T) {
	for _, kind := range []string{"postgres", "mysql", "mariadb", "sqlite"} {
		for _, name := range storeschema.Names() {
			plans, err := storePlans(kind, "_graphjin", name)
			if err != nil || len(plans) == 0 {
				t.Fatalf("%s %s: %v", kind, name, err)
			}
			for _, plan := range plans {
				if plan.Qualified != artifactTableName(kind, "_graphjin", plan.Name) {
					t.Fatalf("bad name %s", plan.Qualified)
				}
			}
		}
	}
}

func sqliteColumnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Exercise the complete installation schema, including composite keys and
// indexes, alongside unrelated application data. Startup must be repeatable.
func TestInstallationStoreMigrations(t *testing.T) {
	server := startTestStoreServer(t)
	if server.kind != "sqlite" {
		testInstallationStoreMigrations(t, server.create(t, "ddl_install"), server.kind)
		return
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	testInstallationStoreMigrations(t, db, "sqlite")
}

func testInstallationStoreMigrations(t *testing.T, db *sql.DB, kind string) {
	t.Helper()
	ctx := t.Context()
	const schema = "_graphjin"
	// Real bootstrap, including compatibility checks and namespace creation,
	// must work on the one connection held by the migration lock.
	maxOpen := db.Stats().MaxOpenConnections
	db.SetMaxOpenConns(1)
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for range 2 {
		if _, err := initSQLAuthStore(startup, db, kind, schema, "test"); err != nil {
			t.Fatal(err)
		}
		directory := workspaceDirectory{db: db, dbType: kind, schema: schema}
		if err := directory.init(startup); err != nil {
			t.Fatal(err)
		}
	}
	db.SetMaxOpenConns(maxOpen)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE customer_data (id INTEGER PRIMARY KEY)")
	exec("INSERT INTO customer_data VALUES (42)")
	threads := artifactTableName(kind, schema, "threads")
	messages := artifactTableName(kind, schema, "messages")
	mysql := kind == "mysql" || kind == "mariadb"
	contributions := artifactTableName(kind, schema, "metric_contributions")
	// Start with a real pre-capabilities grant. Upgrading must preserve the
	// ciphertext and keep unknown account and membership values empty.
	priorGrant := ddl.Table("mcp_connector_grants").
		Column("connector_id", ddl.Varchar(64).NotNull()).
		Column("owner", ddl.Varchar(64).NotNull()).
		Column("revision", ddl.Varchar(64).NotNull()).
		Column("sealed", ddl.Text().NotNull().MySQLLongText()).
		PrimaryKey("connector_id", "owner")
	// Retain a pre-tracking decision. A settlement timestamp alone
	// cannot establish an earlier wait or identify the proposing bot.
	// Include all original text columns that MySQL cannot add with
	// a portable default once the table has data.
	emptyText := ddl.Text().NotNull().Default("")
	priorApprovals := ddl.Table("approvals").
		Column("id", ddl.Text().PrimaryKey().MySQLVarchar(191)).
		Column("query", ddl.Text().NotNull().MySQLLongText()).
		Column("variables_json", emptyText.MySQLLongText()).
		Column("actions", emptyText).
		Column("summary_json", emptyText.MySQLLongText()).
		Column("preview_json", emptyText.MySQLLongText()).
		Column("result_json", emptyText.MySQLLongText()).
		Column("error", emptyText).
		Column("hash", ddl.Text().NotNull().MySQLVarchar(64)).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("pending")).
		Column("decided_at", ddl.Text().NotNull().MySQLVarchar(64).Default(""))
	if err := ddl.Migrate(db, kind).Schema(schema).Tables(priorGrant, priorApprovals).AdditiveOnly().Apply(ctx); err != nil {
		t.Fatal(err)
	}
	st := extensionStore{db: db, kind: kind, schema: schema}
	a := approvalCols
	insertApproval := testRows(t, insertColumns(a.Table, a.ID, a.Query, a.Hash, a.Status, a.DecidedAt, a.VariablesJSON, a.Actions, a.SummaryJSON, a.PreviewJSON, a.ResultJSON, a.Error))
	if _, err := st.stmt(insertApproval).Exec(ctx, db, "legacy", "old", "h", "executed", "2026-01-01T00:00:00Z", "{}", "[]", "{}", "{}", "{}", ""); err != nil {
		t.Fatal(err)
	}
	insertPrior := testRows(t, insertColumns(cg.Table, cg.ConnectorID, cg.Owner, cg.Revision, cg.Sealed))
	if _, err := st.stmt(insertPrior).Exec(ctx, db, "legacy", "owner", "revision", "ciphertext"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateStore(ctx, db, kind, schema, "auth", "config", "workspace", "artifacts", "documents", "watches", "tasks", "approvals", "notifications", "usage", "receipt"); err != nil {
			t.Fatal(err)
		}
		if err := InitAdmin(db, kind); err != nil {
			t.Fatal(err)
		}
		if err := migrateThreadSchema(ctx, db, kind, schema); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// A message from the pre-inspection schema must survive the additive
			// upgrade without acquiring any history or changing its answer.
			exec("ALTER TABLE " + messages + " DROP COLUMN plan_checks")
			exec("INSERT INTO " + messages + " (id,thread_id,seq,role,content,catalog_ids,response_json) VALUES ('prior-msg','prior',1,'assistant','original','','{}')")
			exec("INSERT INTO " + threads + " (id,created_at,updated_at) VALUES ('prior','2026-01-01','2026-01-01')")
			if mysql {
				// Recreate the unnamed index used before the DDL migration.
				exec("ALTER TABLE " + contributions + " DROP INDEX idx_metric_term, ADD INDEX (team_scope,term)")
				exec("INSERT INTO " + threads + " (id) VALUES ('defaults')")
			}
		}
	}
	readApproval := testRows(t, gql.Rows(a).Where(gql.Match(a.ID, "eq", gql.Param("v1"))).
		Select(a.Status, a.DecidedAt, a.OriginBotID, a.OriginBlueprint, a.OriginRevision, a.WaitFromUs, a.WaitUntilUs, a.WaitEnd))
	var state, decided, bot, blueprint, revision, end string
	var from, until int64
	if err := st.stmt(readApproval).Row(ctx, db, "legacy").Scan(&state, &decided, &bot, &blueprint, &revision, &from, &until, &end); err != nil ||
		state != "executed" || decided != "2026-01-01T00:00:00Z" || bot+blueprint+revision+end != "" || from != 0 || until != 0 {
		t.Fatalf("legacy approval lost or assigned speculative history: %v", err)
	}
	var rev, sealed, account, member string
	readPrior := testRows(t, ownerGrant.Select(cg.Revision, cg.Sealed, cg.AccountID, cg.MemberID))
	if err := st.stmt(readPrior).Row(ctx, db, "legacy", "owner").Scan(&rev, &sealed, &account, &member); err != nil || rev != "revision" || sealed != "ciphertext" || account != "" || member != "" {
		t.Fatalf("grant upgrade failed: %v", err)
	}
	var id int
	if err := db.QueryRow("SELECT id FROM customer_data").Scan(&id); err != nil || id != 42 {
		t.Fatalf("application row %d, %v", id, err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + messages + " WHERE id='prior-msg' AND plan_checks IS NULL AND content='original' AND response_json='{}'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("message upgrade: %d, %v", n, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM " + threads + " WHERE id='prior' AND last_seen_at=created_at").Scan(&n); err != nil || n != 1 {
		t.Fatalf("thread backfill: %d, %v", n, err)
	}
	if mysql {
		if err := db.QueryRow("SELECT COUNT(DISTINCT index_name) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='_graphjin_metric_contributions' AND column_name='term'").Scan(&n); err != nil || n != 1 {
			t.Fatalf("term indexes: %d, %v", n, err)
		}
	}

	testStoreCommands(t, db, kind)
	t.Run("coordination", func(t *testing.T) {
		testStoreCoordination(t, db, kind)
	})
	t.Run("config_revisions", func(t *testing.T) {
		testStoreConfigRevisions(t, newSQLAuthStore(db, kind, schema))
	})
}

// Run against a disposable database immediately after testing upgrades.
func testRows(t testing.TB, q gql.RowQuery) core.Document {
	t.Helper()
	doc, err := q.Build()
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func testStoreCommands(t *testing.T, db *sql.DB, kind string) {
	t.Helper()
	ctx := t.Context()
	st := newSQLAuthStore(db, kind, defaultStoreSchema)
	for i := range 2 {
		inserted, err := st.insertIfAbsent(ctx, "ticket", "one", "first", time.Time{})
		if err != nil || inserted != (i == 0) {
			t.Fatalf("insert %d: inserted %v, %v", i, inserted, err)
		}
	}
	if err := st.upsert(ctx, "ticket", "one", "next", time.Time{}); err != nil {
		t.Fatal(err)
	}
	const contenders = 6
	var wg sync.WaitGroup
	wins := make(chan bool, contenders)
	for i := range contenders {
		wg.Go(func() {
			won, err := st.updateIfVersion(ctx, "ticket", "one", i, 1, time.Time{})
			if err != nil {
				t.Error(err)
			}
			wins <- won
		})
	}
	wg.Wait()
	close(wins)
	count := 0
	for won := range wins {
		if won {
			count++
		}
	}
	row, err := st.get(ctx, "ticket", "one")
	if err != nil || row == nil || row.version != 2 || count != 1 {
		t.Fatalf("expected exactly one winner and version 2, got %d winners and %#v: %v", count, row, err)
	}
	// Prove the command participates in the caller's transaction.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if kind != "sqlite" {
		var version int
		lock := testRows(t, gql.Rows(authCols).
			Where(gql.Match(authCols.Kind, "eq", gql.Param("v1")), gql.Match(authCols.ID, "eq", gql.Param("v2"))).
			Select(authCols.Version).LockForUpdate())
		if err := st.statement(lock).Row(ctx, tx, "ticket", "one").Scan(&version); err != nil || version != 2 {
			t.Fatalf("lock: %d, %v", version, err)
		}
	}
	if _, err := st.statement(privateWriteReceipt).Exec(ctx, tx, "one", "proof", storeNow()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var id, proof string
	if err := st.statement(privateReadReceipt).Row(ctx, db, "one").Scan(&id, &proof); err != sql.ErrNoRows {
		t.Fatalf("rolled-back receipt: %v", err)
	}
	if won, err := st.cas(ctx, "ticket", row, "updated", "ready"); err != nil || !won {
		t.Fatalf("state update: won=%v err=%v", won, err)
	}
	if won, err := st.cas(ctx, "ticket", row, "stale", "lost"); err != nil || won {
		t.Fatalf("stale state update: won=%v err=%v", won, err)
	}
	updated, err := st.get(ctx, "ticket", "one")
	if err != nil || updated == nil || updated.version != 3 || updated.stateKey != "ready" || string(updated.data) != `"updated"` {
		t.Fatalf("unexpected state after competing updates: %#v, %v", updated, err)
	}
	d := workspaceDirectory{db: db, dbType: kind, schema: defaultStoreSchema}
	if _, err := d.statement(wsRegisterUser).Exec(ctx, db, "key", "local"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.statement(wsInsertAccount).Exec(ctx, db, "key", "Team", ""); err != nil {
		t.Fatal(err)
	}
	var user, account int64
	if err := d.statement(wsUserID).Row(ctx, db, "key").Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := d.statement(wsAccountKey).Row(ctx, db, "key").Scan(&account); err != nil {
		t.Fatal(err)
	}
	var old string
	for _, role := range []string{"admin", "", "member"} {
		changed, err := d.setMember(ctx, account, user, role, 0)
		if err != nil || !changed {
			t.Fatalf("change membership to %q: %v, %v", role, changed, err)
		}
		members, err := d.membersPage(ctx, db, account, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if role == "" {
			if len(members) != 0 {
				t.Fatal("retired grant is still active")
			}
		} else {
			if len(members) != 1 || members[0].Role != role || members[0].ID == old {
				t.Fatalf("wrong or reused membership: %+v", members)
			}
			old = members[0].ID
		}
	}
	history, err := d.accessHistory(ctx, account, 0, 10)
	if err != nil || len(history) != 3 {
		t.Fatalf("audit events: %d, %v", len(history), err)
	}
}

func TestRetiredQueryDependencyTableStaysPrivate(t *testing.T) {
	db, s := newSQLiteWatchService(t, 20)
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	const legacy = "_graphjin_query_dependencies"
	// A fresh store no longer creates the retired table.
	if exists, err := sqliteColumnExists(t.Context(), db, legacy, "plan_json"); err != nil || exists {
		t.Fatalf("retired index on fresh install: exists=%v, err=%v", exists, err)
	}

	// An upgraded store may already hold private records from the previous build.
	crashExec(t, db, "CREATE TABLE "+legacy+" (id TEXT PRIMARY KEY, plan_json TEXT NOT NULL)",
		"INSERT INTO "+legacy+" VALUES ('id', 'private dependency')")
	startSQLiteWatchCore(t, s, db)
	t.Cleanup(s.gj().Close)
	ctx := artifactUserCtx("user_1")
	if result, err := s.gj().GraphQL(ctx, `query { _graphjin_query_dependencies { plan_json } }`, nil, nil); err == nil {
		t.Fatalf("legacy private table was queryable: %+v", result)
	}
	var contents string
	if err := db.QueryRowContext(t.Context(), "SELECT plan_json FROM "+legacy).Scan(&contents); err != nil || contents != "private dependency" {
		t.Fatalf("legacy data was changed: %q, %v", contents, err)
	}
}

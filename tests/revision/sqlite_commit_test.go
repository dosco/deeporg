package revision_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"modernc.org/sqlite"
)

const editDraft = `mutation { drafts(id:1,if_revision:"start",update:{title:"new"}){id revision} }`

func sqliteCommitEngine(t *testing.T, ctx context.Context, db *sql.DB, opts ...core.Option) *core.GraphJin {
	t.Helper()
	receiptDDL, err := core.MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"CREATE TABLE jobs(id INTEGER PRIMARY KEY, note TEXT)",
		"INSERT INTO jobs VALUES(1,'open')",
		"CREATE TABLE drafts(id INTEGER PRIMARY KEY, title TEXT, revision TEXT NOT NULL)",
		"INSERT INTO drafts VALUES(1,'old','start')",
		`CREATE TABLE _gj_revision_drafts(gj_change TEXT NOT NULL, gj_phase TEXT NOT NULL,
			gj_previous TEXT, gj_undo TEXT, gj_actor TEXT, gj_role TEXT, gj_scope TEXT,
			gj_shape TEXT, gj_at TIMESTAMP, id INTEGER NOT NULL, title TEXT, PRIMARY KEY(gj_change,gj_phase))`,
		receiptDDL,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	gj, err := core.NewGraphJin(&core.Config{
		Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}},
		Tables:  []core.Table{{Name: "drafts", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"title"}}}},
	}, db, append(opts, core.OptionSetDBSchemaWatcherDisabled(true))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gj.Close() })
	return gj
}

// A reader in rollback-journal mode allows a writer to run all its statements
// but prevents COMMIT. Unlike go-sqlite3, modernc leaves that transaction open.
// Limit the writer pool to one connection so the next borrower exposes a leak.
func TestSQLiteCommitCleanup(t *testing.T) {
	const change = `mutation { jobs(id:1,update:{note:"done"},require_one:true){id note} }`
	for _, name := range []string{"receipt", "goal", "recovery manifest", "review", "revision", "revision budget", "migration"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, "tester"), 10*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "commit.db") + "?_pragma=busy_timeout(10)"
			open := func() *sql.DB {
				t.Helper()
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				db.SetMaxOpenConns(1)
				t.Cleanup(func() { db.Close() })
				return db
			}
			db, reader := open(), open()
			var opts []core.Option
			if name == "goal" {
				opts = append(opts, core.OptionSetStateMachines(core.StateMachine{Source: "app", Table: "jobs", Column: "note", Initial: "open",
					Transitions: []core.StateTransition{{Name: "finishJob", From: "open", To: "done"}}}))
			}
			gj := sqliteCommitEngine(t, ctx, db, opts...)
			wantReceipts := 0
			var attempt func(context.Context) error
			switch name {
			case "goal":
				const goal = `query @goal {jobs(id:1,want:{note:"done"})}`
				plan, err := gj.PlanGoal(ctx, goal, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				run, err := gj.PrepareGoalRun(ctx, goal, nil, nil, plan.Fingerprint, "failed-commit")
				if err != nil {
					t.Fatal(err)
				}
				wantReceipts = 1 // reservation only
				attempt = func(ctx context.Context) error {
					res, err := gj.ResumeGoal(ctx, goal, nil, nil, run)
					if res.Unconfirmed != nil || (err == nil) != res.Verified || res.Verified != (len(res.Completed) == 1) {
						t.Fatalf("goal after commit %+v: %v", res, err)
					}
					return err
				}
			case "receipt":
				attempt = func(ctx context.Context) error {
					_, receipt, err := gj.GraphQLWithReceipt(ctx, "key", change, nil, nil)
					if receipt.Replay || (err == nil) != (receipt.ID != "") {
						t.Fatalf("unexpected receipt %+v: %v", receipt, err)
					}
					return err
				}
			case "recovery manifest":
				const recoverJobs = `mutation Save @recover(key:"save", coordinator:"app") {
					first: jobs(id:1,update:{note:"started"},require_one:true){id}
					last: jobs(id:1,update:{note:"done"},require_one:true){id}
				}`
				attempt = func(ctx context.Context) error {
					_, err := gj.GraphQL(ctx, recoverJobs, nil, nil)
					return err
				}
			case "review":
				preview, err := gj.PreviewMutation(ctx, core.ReviewQuery{Query: `query { jobs(id:1){id note} }`}, change, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				attempt = func(ctx context.Context) error {
					_, err := gj.ApplyReviewedMutation(ctx, preview)
					return err
				}
			case "revision", "revision budget":
				attempt = func(ctx context.Context) error {
					_, err := gj.GraphQL(ctx, editDraft, nil, nil)
					return err
				}
			case "migration":
				m := ddl.Migrate(db, "sqlite").Tables(ddl.Table("added").Column("id", ddl.Integer().PrimaryKey()))
				attempt = func(ctx context.Context) error { return m.Apply(ctx) }
			}

			if name == "revision budget" {
				// BEGIN, before image, UPDATE, after image and result fit. COMMIT does not.
				limited, err := core.WithDatabaseCallBudget(ctx, 5)
				if err != nil {
					t.Fatal(err)
				}
				if err := attempt(limited); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
					t.Fatalf("expected denied commit, got %v", err)
				}
			} else {
				hold, err := reader.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer hold.Rollback()
				var note string
				if err := hold.QueryRowContext(ctx, "SELECT note FROM jobs WHERE id=1").Scan(&note); err != nil {
					t.Fatal(err)
				}
				if err := attempt(ctx); err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") {
					t.Fatalf("expected busy commit, got %v", err)
				}
				if err := hold.Rollback(); err != nil {
					t.Fatal(err)
				}
			}
			if n := db.Stats().InUse; n != 0 {
				t.Fatalf("pool still has %d connection(s) in use", n)
			}
			var note, title, revision string
			var receipts, history, added int
			if err := db.QueryRowContext(ctx, `SELECT note,title,revision,
				(SELECT count(*) FROM _graphjin_mutation_receipts),
				(SELECT count(*) FROM _gj_revision_drafts),
				(SELECT count(*) FROM sqlite_schema WHERE name='added')
				FROM jobs,drafts`).Scan(&note, &title, &revision, &receipts, &history, &added); err != nil {
				t.Fatal(err)
			}
			if note != "open" || title != "old" || revision != "start" || receipts != wantReceipts || history != 0 || added != 0 {
				t.Fatalf("pooled connection leaked note=%s title=%s revision=%s receipts=%d history=%d added=%d", note, title, revision, receipts, history, added)
			}
			if err := attempt(ctx); err != nil {
				t.Fatalf("fresh attempt after failure: %v", err)
			}
			switch name {
			case "receipt":
				if _, receipt, err := gj.GraphQLWithReceipt(ctx, "key", change, nil, nil); err != nil || !receipt.Replay {
					t.Fatalf("replay %+v: %v", receipt, err)
				}
			case "recovery manifest":
				if err := db.QueryRowContext(ctx, "SELECT count(*) FROM _graphjin_mutation_receipts").Scan(&receipts); err != nil || receipts != 3 {
					t.Fatalf("expected one manifest and two receipts, got %d: %v", receipts, err)
				}
			case "review":
				if err := attempt(ctx); !errors.Is(err, core.ErrReviewedDataChanged) {
					t.Fatalf("stale review: %v", err)
				}
			case "revision", "revision budget":
				if err := attempt(ctx); !errors.Is(err, core.ErrRevisionConflict) {
					t.Fatalf("stale revision: %v", err)
				}
			}
		})
	}
}

// A pure snapshot normally commits without taking a write lock. Fail only
// the marked COMMIT, leaving the real SQLite read transaction open.
type snapshotConnector string
type snapshotConn struct{ driver.Conn }
type snapshotTx struct{ driver.Tx }
type failSnapshotCommit struct{}

var errSnapshotCommit = errors.New("injected snapshot commit failure")

func (c snapshotConnector) Driver() driver.Driver { return &sqlite.Driver{} }
func (c snapshotConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(string(c))
	if err != nil {
		return nil, err
	}
	return snapshotConn{conn}, nil
}
func (c snapshotConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err == nil && ctx.Value(failSnapshotCommit{}) != nil {
		return snapshotTx{tx}, nil
	}
	return tx, err
}
func (snapshotTx) Commit() error { return errSnapshotCommit }

func TestSQLiteHistoryCommitCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), core.UserIDKey, "tester"), 10*time.Second)
	defer cancel()
	db := sql.OpenDB(snapshotConnector(filepath.Join(t.TempDir(), "history.db")))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	gj := sqliteCommitEngine(t, ctx, db)
	if _, err := gj.GraphQL(ctx, editDraft, nil, nil); err != nil {
		t.Fatal(err)
	}
	const read = `query { drafts(id:1){id title revision} }`
	failing := context.WithValue(ctx, failSnapshotCommit{}, true)
	if row, err := gj.ReadRowRevision(failing, read, nil, nil, "start"); !errors.Is(err, errSnapshotCommit) || len(row.After) != 0 {
		t.Fatalf("failed history commit returned %+v: %v", row, err)
	}
	if row, err := gj.ReadRowRevision(ctx, read, nil, nil, "start"); err != nil || !strings.Contains(string(row.After), "old") {
		t.Fatalf("next history read returned %+v: %v", row, err)
	}
}

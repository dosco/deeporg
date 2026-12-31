package core

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

// The sqlite3 driver rolls back a failed commit itself. Discarding its
// already-clean connection would also discard this entire in-memory database.
func TestSQLiteWriteTransactionRecovery(t *testing.T) {
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec(`PRAGMA foreign_keys=ON;
		CREATE TABLE parent(id INTEGER PRIMARY KEY);
		CREATE TABLE child(id INTEGER PRIMARY KEY REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
		INSERT INTO parent VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	db := dbContext{dbtype: "sqlite", db: pool}
	for _, tc := range []struct {
		name             string
		id, budget, want int
	}{
		{"deferred constraint", 2, 3, 0},
		{"commit over budget", 1, 2, 0},
		{"success", 1, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := WithDatabaseCallBudget(t.Context(), tc.budget)
			if err != nil {
				t.Fatal(err)
			}
			seen := -1
			unconfirmed, err := db.runWriteTransaction(ctx, nil, func(ctx context.Context, tx *sql.Tx) error {
				if _, err := databaseExec(ctx, tx, "INSERT INTO child VALUES(?)", tc.id); err != nil {
					return err
				}
				// A cache callback may need the only connection in the pool.
				entry, _ := cacheTransactions.Load(tx)
				pending := entry.(*cacheTransaction)
				pending.writes = append(pending.writes, func(c context.Context) {
					c, cancel := context.WithTimeout(c, 2*time.Second)
					defer cancel()
					if err := pool.QueryRowContext(c, "SELECT count(*) FROM child").Scan(&seen); err != nil {
						t.Error(err)
					}
				})
				return nil
			})
			switch tc.name {
			case "deferred constraint":
				if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
					t.Fatalf("expected commit error, got %v", err)
				}
			case "commit over budget":
				if !errors.Is(err, ErrDatabaseCallBudgetExceeded) || unconfirmed {
					t.Fatalf("budget result unconfirmed=%v err=%v", unconfirmed, err)
				}
			default:
				if err != nil || unconfirmed {
					t.Fatalf("commit unconfirmed=%v err=%v", unconfirmed, err)
				}
			}
			if seen != tc.want {
				t.Fatalf("cache callback saw %d rows, want %d", seen, tc.want)
			}
		})
	}
}

// Exercise the fallback when both COMMIT and the connection-level recovery
// fail. The driver cannot attest that the connection is safe to reuse.
func TestSQLiteWriteTransactionDiscardsUncertainConnection(t *testing.T) {
	f := &failedCommitConnector{commitErr: errors.New("commit failed")}
	pool := sql.OpenDB(f)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	db := dbContext{dbtype: "sqlite", db: pool}
	calls := 0
	unknown, err := db.runWriteTransaction(t.Context(), nil, func(context.Context, *sql.Tx) error {
		calls++
		return nil
	})
	if !errors.Is(err, f.commitErr) || !unknown || calls != 1 || !f.recovery || !f.closed || pool.Stats().OpenConnections != 0 {
		t.Fatalf("err=%v unknown=%v calls=%d recovery=%v closed=%v pool=%+v", err, unknown, calls, f.recovery, f.closed, pool.Stats())
	}
}

// A failed callback or a denied commit can leave a live sql.Tx. If driver
// rollback and connection recovery both fail, never lend that connection out.
func TestSQLiteRollbackFailureDiscardsConnection(t *testing.T) {
	for _, name := range []string{"callback", "commit budget"} {
		t.Run(name, func(t *testing.T) {
			f := &failedCommitConnector{}
			pool := sql.OpenDB(f)
			defer pool.Close()
			ctx, err := WithDatabaseCallBudget(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			want := ErrDatabaseCallBudgetExceeded
			var callbackErr error
			if name == "callback" {
				callbackErr = errors.New("stop before commit")
				want = callbackErr
			}
			calls := 0
			err = RunSQLiteTransaction(ctx, pool, nil, func(context.Context, *sql.Tx) error {
				calls++
				return callbackErr
			})
			if !errors.Is(err, want) || calls != 1 || !f.recovery || !f.closed || pool.Stats().OpenConnections != 0 {
				t.Fatalf("err=%v calls=%d recovery=%v closed=%v pool=%+v", err, calls, f.recovery, f.closed, pool.Stats())
			}
		})
	}
}

type failedCommitConnector struct {
	commitErr        error
	recovery, closed bool
}

func (f *failedCommitConnector) Driver() driver.Driver                        { return nil }
func (f *failedCommitConnector) Connect(context.Context) (driver.Conn, error) { return f, nil }
func (f *failedCommitConnector) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (f *failedCommitConnector) Close() error              { f.closed = true; return nil }
func (f *failedCommitConnector) Begin() (driver.Tx, error) { return f, nil }
func (f *failedCommitConnector) Commit() error             { return f.commitErr }
func (f *failedCommitConnector) Rollback() error           { return errors.New("transaction already ended") }
func (f *failedCommitConnector) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	f.recovery = query == "ROLLBACK" && ctx.Err() == nil
	return nil, errors.New("recovery failed")
}

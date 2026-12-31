package core

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"
)

// RunSQLiteTransaction runs one attempt with cache invalidation after commit.
// It pins the connection before BEGIN so a failed SQLite COMMIT can be
// rolled back before the pool reuses it. Pass the callback context and tx
// to each operation. The callback must leave commit and rollback to Core.
func RunSQLiteTransaction(ctx context.Context, pool *sql.DB, opts *sql.TxOptions, run func(context.Context, *sql.Tx) error) error {
	db := dbContext{db: pool, dbtype: "sqlite"}
	_, err := db.runWriteTransaction(ctx, opts, run)
	return err
}

// ownedTransaction holds a connection when the driver needs explicit cleanup.
// Callers defer rollback after a successful begin, including for read snapshots.
type ownedTransaction struct {
	tx                *sql.Tx
	conn              *sql.Conn
	stopRollback      func() bool
	sqlServerRollback func() error
}

func (db *dbContext) beginOwnedTransaction(ctx context.Context, opts *sql.TxOptions) (*ownedTransaction, error) {
	var t ownedTransaction
	var err error
	sqlServer := db.dbtype == "mssql"
	if db.dbtype == "sqlite" || db.dbtype == "sqlite3" || sqlServer {
		// SQLite can leave a transaction open on failed COMMIT. Keep
		// the connection out of the pool until cleanup has finished.
		t.conn, err = db.db.Conn(ctx)
		if err != nil {
			return nil, err
		}
		beginCtx := ctx
		if sqlServer {
			// go-mssqldb reuses the BEGIN context for ROLLBACK. If it is
			// cancelled, the driver can release its buffer while still
			// reading the response. Only detach transaction control.
			// Pool acquisition and statements keep the caller's context.
			beginCtx = context.WithoutCancel(ctx)
		}
		t.tx, err = databaseBegin(beginCtx, t.conn, opts)
		if err != nil {
			_ = t.conn.Close()
			return nil, err
		}
		if sqlServer {
			// Replace database/sql's automatic rollback on cancellation.
			// Join it before releasing the connection, including on panic.
			rollback := sync.OnceValue(t.tx.Rollback)
			t.sqlServerRollback = rollback
			t.stopRollback = context.AfterFunc(ctx, func() { _ = rollback() })
			if err := ctx.Err(); err != nil {
				_ = t.rollback()
				return nil, err
			}
		}
	} else {
		t.tx, err = databaseBegin(ctx, db.db, opts)
		if err != nil {
			return nil, err
		}
	}
	return &t, nil
}

func (t *ownedTransaction) discard() {
	// Returning ErrBadConn from Raw retires the physical connection.
	_ = t.conn.Raw(func(any) error { return driver.ErrBadConn })
}

func (t *ownedTransaction) release() {
	t.tx = nil
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}
}

func (t *ownedTransaction) rollback() error {
	if t.tx == nil {
		return nil
	}
	if t.sqlServerRollback != nil {
		t.stopRollback()
		err := t.sqlServerRollback()
		if err != nil {
			t.discard()
		}
		t.release()
		return err
	}
	err := t.tx.Rollback()
	if t.conn != nil && err != nil && !errors.Is(err, sql.ErrTxDone) {
		recoverSQLiteTransaction(t.conn)
	}
	t.release()
	return err
}

// Release the connection before cache callbacks, even on a failed commit.
// The boolean reports a commit whose outcome could not be confirmed.
func (t *ownedTransaction) commit(ctx context.Context) (bool, error) {
	if t.stopRollback != nil {
		t.stopRollback()
		if err := ctx.Err(); err != nil {
			_ = t.rollback()
			return false, err
		}
	}
	err := databaseCommit(ctx, t.tx)
	unconfirmed := err != nil && !errors.Is(err, ErrDatabaseCallBudgetExceeded)
	if err != nil {
		// Cancellation or the call budget can prevent Commit from reaching
		// the driver, leaving a live sql.Tx.
		if rb := t.tx.Rollback(); rb == nil {
			unconfirmed = false
		} else if t.sqlServerRollback != nil {
			// Discarding a connection cannot prove a commit failed.
			t.discard()
		} else if t.conn != nil && (unconfirmed || !errors.Is(rb, sql.ErrTxDone)) {
			rolledBack := recoverSQLiteTransaction(t.conn)
			unconfirmed = unconfirmed && !rolledBack
		}
	}
	t.release()
	return unconfirmed, err
}

// runWriteTransaction owns one attempt, including cache invalidation. A caller
// already inside a transaction must keep using that transaction instead.
func (db *dbContext) runWriteTransaction(ctx context.Context, opts *sql.TxOptions, run func(context.Context, *sql.Tx) error) (bool, error) {
	t, err := db.beginOwnedTransaction(ctx, opts)
	if err != nil {
		return false, err
	}
	return t.runWrite(ctx, run)
}

// Only a successful rollback proves the write did not commit. Recovery is
// independent of the request deadline and does not spend its call budget.
func recoverSQLiteTransaction(conn *sql.Conn) bool {
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(cleanup, "ROLLBACK"); err == nil {
		return true
	}
	_ = conn.Raw(func(c any) error {
		// Some drivers (go-sqlite3) already roll back on commit failure.
		// Keep a known clean connection, which may own an in-memory DB.
		if state, ok := c.(interface{ AutoCommit() bool }); ok && state.AutoCommit() {
			return nil
		}
		return driver.ErrBadConn
	})
	return false
}

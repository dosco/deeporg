package core

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"time"
)

// runWriteTransaction owns one attempt, including cache invalidation. The
// boolean reports a commit whose outcome could not be confirmed. A caller
// already inside a transaction must keep using that transaction instead.
func (db *dbContext) runWriteTransaction(ctx context.Context, opts *sql.TxOptions, run func(context.Context, *sql.Tx) error) (unconfirmed bool, err error) {
	var tx *sql.Tx
	var conn *sql.Conn
	if db.dbtype == "sqlite" || db.dbtype == "sqlite3" {
		// SQLite can leave a transaction open on a failed COMMIT, but
		// database/sql marks the Tx done. Keep the physical connection out
		// of the pool until recovery has finished.
		conn, err = db.db.Conn(ctx)
		if err != nil {
			return false, err
		}
		defer conn.Close() //nolint:errcheck
		tx, err = databaseBegin(ctx, conn, opts)
	} else {
		tx, err = databaseBegin(ctx, db.db, opts)
	}
	if err != nil {
		return false, err
	}
	commit := func() error {
		err := databaseCommit(ctx, tx)
		unconfirmed = err != nil && !errors.Is(err, ErrDatabaseCallBudgetExceeded)
		if conn != nil {
			if err != nil {
				// Cancellation or the call budget can prevent Commit from
				// reaching the driver, leaving a live sql.Tx.
				_ = tx.Rollback()
				if unconfirmed {
					unconfirmed = !rollbackSQLiteCommit(conn)
				}
			}
			// Return the connection before invalidating caches, including
			// for a single-connection pool. The defer covers early exits.
			_ = conn.Close()
		}
		return err
	}
	err = runCacheTransaction(ctx, tx, func(c context.Context) error { return run(c, tx) }, commit)
	return unconfirmed, err
}

// Only a successful rollback proves the write did not commit. Recovery is
// independent of the request deadline and does not spend its call budget.
func rollbackSQLiteCommit(conn *sql.Conn) bool {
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

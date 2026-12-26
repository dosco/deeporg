package serv

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
)

// Check before provisioning a directory. A v3 owner might itself be a decimal
// string. Treating that store as empty could give its work to the first login.
var errWorkspaceFormat = errors.New("DeepORG 4 requires a fresh control store for accounts and users. Keep the old store with DeepORG 3 and configure a new store for DeepORG 4")

func (d *workspaceDirectory) checkFormat(ctx context.Context) error {
	var query string
	var args []any
	prefix := d.schema + "_"
	switch d.dbType {
	case "sqlite", "sqlite3":
		query = "SELECT name FROM sqlite_master WHERE type='table'"
	case "mysql", "mariadb":
		query = "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE()"
	default:
		prefix = ""
		query = "SELECT table_name FROM information_schema.tables WHERE table_schema=$1"
		args = []any{d.schema}
	}
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck
	tables := map[string]bool{}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return err
		}
		if strings.HasPrefix(table, prefix) {
			tables[strings.TrimPrefix(table, prefix)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if tables[workspaceMembers] {
		// These columns were introduced together with numeric work ownership.
		check, err := d.db.QueryContext(ctx, d.bind(`SELECT m.id, m.source_user, a.account_key, a.home, u.credential_key
			FROM {members} m JOIN {users} u ON u.id=m.user_id JOIN {accounts} a ON a.id=m.account_id WHERE 1=0`))
		if err != nil {
			return errors.Join(errWorkspaceFormat, err)
		}
		return check.Close()
	}
	// Interrupted v4 directory creation is retryable, but v3 required
	// additional columns even in a directory that had no users yet.
	for name, key := range map[string]string{workspaceUsers: "credential_key", workspaceAccounts: "account_key"} {
		if tables[name] {
			check, err := d.db.QueryContext(ctx, "SELECT "+key+" FROM "+d.table(name)+" WHERE 1=0")
			if err != nil {
				return errors.Join(errWorkspaceFormat, err)
			}
			if err := check.Close(); err != nil {
				return err
			}
		}
	}
	// Allow retries after interrupted DDL on an empty store only.
	for _, name := range []string{workspaceUsers, workspaceAccounts, authStoreTable, "artifacts", "threads", "messages",
		"runs", "run_events", "tasks", "task_entries", "watches", "watch_events", "notifications", "approvals",
		"agent_usage", "human_reviews", "personal_metrics", "metric_contributions", "metric_publications",
		"workflow_receipts", "review_rules", "work_metrics"} {
		if !tables[name] {
			continue
		}
		stmt := "SELECT EXISTS (SELECT 1 FROM " + d.table(name)
		if name == authStoreTable {
			stmt += " WHERE kind IN ('account','invite','password_reset','routine_audience')"
		}
		var used bool
		if err := d.db.QueryRowContext(ctx, stmt+")").Scan(&used); err != nil {
			return err
		}
		if used {
			return errWorkspaceFormat
		}
	}
	return nil
}

// A busy SQLite COMMIT can leave the transaction open after database/sql
// marks the Tx done. Keep the connection pinned until the transaction has
// either committed or been rolled back before another request can use it.
func (d *workspaceDirectory) write(ctx context.Context, change func(*sql.Tx) error) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err = change(tx); err != nil {
		return err
	}
	err = tx.Commit()
	if (d.dbType == "sqlite" || d.dbType == "sqlite3") && isInternalStoreSQLiteBusyError(err) {
		if _, rollbackErr := conn.ExecContext(context.Background(), "ROLLBACK"); rollbackErr != nil {
			// Never return a connection with uncertain transaction state.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}
	return err
}

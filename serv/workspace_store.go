package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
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
		check, err := d.db.QueryContext(ctx, d.bind(`SELECT m.id, m.source_user, a.account_key, u.credential_key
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

// Keep numeric grants and their work when opening a v4.0.0 store.
func (d *workspaceDirectory) upgradeMemberships(ctx context.Context) error {
	rows, err := d.db.QueryContext(ctx, d.bind(`SELECT * FROM {accounts} WHERE 1=0`))
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil || !slices.Contains(columns, "home") {
		return err
	}
	var initial int64
	err = d.db.QueryRowContext(ctx, d.bind(`SELECT id FROM {accounts} WHERE home=1 AND account_key=?`),
		(workspacePrincipal{authority: workspaceKey("local")}).sourceKey()).Scan(&initial)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var admins []string
	if initial != 0 {
		store := newSQLAuthStore(d.db, d.dbType, d.schema)
		people, err := store.list(ctx, accountKind, 2147483647)
		if err != nil {
			return err
		}
		for _, row := range people {
			var person localAccount
			if err := json.Unmarshal(row.data, &person); err != nil {
				return err
			}
			if person.Role == accountRoleAdmin && !person.Disabled {
				admins = append(admins, workspaceKey("local", person.ID, person.InstanceID))
			}
		}
	}
	return storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
		for _, key := range admins {
			_, err := tx.ExecContext(ctx, d.bind(`UPDATE {members} SET role='admin' WHERE active=1 AND account_id=?
				AND user_id IN (SELECT id FROM {users} WHERE credential_key=?)`), initial, key)
			if err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, d.bind(`ALTER TABLE {accounts} DROP COLUMN home`))
		return err
	})
}

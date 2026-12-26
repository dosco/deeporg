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
var errWorkspaceFormat = errors.New("DeepORG requires a fresh installation store for this access format. Keep the old store with its original binary and configure a new store")

func (d *workspaceDirectory) workspaceTables(ctx context.Context) (map[string]bool, error) {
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
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	tables := map[string]bool{}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		if strings.HasPrefix(table, prefix) {
			tables[strings.TrimPrefix(table, prefix)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return tables, nil
}

func (d *workspaceDirectory) checkFormat(ctx context.Context) error {
	tables, err := d.workspaceTables(ctx)
	if err != nil {
		return err
	}

	if tables["workspace_policy"] {
		return errWorkspaceFormat
	}
	if tables[authStoreTable] {
		store := newSQLAuthStore(d.db, d.dbType, d.schema)
		var raw string
		err := d.db.QueryRowContext(ctx, store.q(`SELECT data FROM {t} WHERE kind=? AND id=?`), storedConfigKind, storedConfigID).Scan(&raw)
		if err == nil {
			var record struct{ Format int }
			if err := json.Unmarshal([]byte(raw), &record); err != nil || record.Format != storedConfigurationFormat {
				return errWorkspaceFormat
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return errors.Join(errWorkspaceFormat, err)
		}
	}
	if tables[workspaceUsers] {
		rows, err := d.db.QueryContext(ctx, d.bind(`SELECT credential_key FROM {users} WHERE 1=0`))
		if err != nil {
			return errors.Join(errWorkspaceFormat, err)
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	if tables[workspaceAccounts] {
		rows, err := d.db.QueryContext(ctx, d.bind(`SELECT * FROM {accounts} WHERE 1=0`))
		if err != nil {
			return err
		}
		columns, err := rows.Columns()
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if !slices.Contains(columns, "account_key") || !slices.Contains(columns, "description") ||
			slices.Contains(columns, "home") || slices.Contains(columns, "source_namespace") {
			return errWorkspaceFormat
		}
	}
	if tables[workspaceMembers] {
		check, err := d.db.QueryContext(ctx, d.bind(`SELECT m.id,a.account_key,u.credential_key
   FROM {members} m JOIN {accounts} a ON a.id=m.account_id JOIN {users} u ON u.id=m.user_id WHERE 1=0`))
		if err != nil {
			return errors.Join(errWorkspaceFormat, err)
		}
		return check.Close()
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

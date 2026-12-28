package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dosco/graphjin/core/v4/ddl"
)

// Check before provisioning a directory. A v3 owner might itself be a decimal
// string. Treating that store as empty could give its work to the first login.
var errWorkspaceFormat = errors.New("DeepORG requires a fresh installation store for this access format. Keep the old store with its original binary and configure a new store")

func (d *workspaceDirectory) workspaceTables(ctx context.Context, db ddl.Inspector) (map[string]bool, error) {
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
	rows, err := db.QueryContext(ctx, query, args...)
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

func (d *workspaceDirectory) checkFormat(ctx context.Context, db ddl.Inspector) error {
	tables, err := d.workspaceTables(ctx, db)
	if err != nil {
		return err
	}

	if tables["workspace_policy"] {
		return errWorkspaceFormat
	}
	if tables[authStoreTable] {
		store := newSQLAuthStore(d.db, d.dbType, d.schema)
		var raw string
		err := store.statement(configGet).Row(ctx, db, storedConfigKind, storedConfigID).Scan(&raw)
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
		columns, err := storeColumns(ctx, db, d.table(workspaceUsers))
		if err != nil || !columns["credential_key"] {
			return errors.Join(errWorkspaceFormat, err)
		}
	}
	if tables[workspaceAccounts] {
		columns, err := storeColumns(ctx, db, d.table(workspaceAccounts))
		if err != nil {
			return err
		}
		if !columns["account_key"] || !columns["description"] || columns["home"] || columns["source_namespace"] {
			return errWorkspaceFormat
		}
	}
	if tables[workspaceMembers] {
		if !tables[workspaceAccounts] || !tables[workspaceUsers] {
			return errWorkspaceFormat
		}
		columns, err := storeColumns(ctx, db, d.table(workspaceMembers))
		if err != nil || !columns["id"] || !columns["user_id"] || !columns["account_id"] {
			return errors.Join(errWorkspaceFormat, err)
		}
		return nil
	}

	// Allow retries after interrupted DDL on an empty store only.
	for _, name := range []string{workspaceUsers, workspaceAccounts, authStoreTable, "artifacts", "threads", "messages",
		"runs", "run_events", "tasks", "task_entries", "watches", "watch_events", "notifications", "approvals",
		"agent_usage", "human_reviews", "personal_metrics", "metric_contributions", "metric_publications",
		"workflow_receipts", "review_rules", "work_metrics"} {
		if !tables[name] {
			continue
		}
		filter := ""
		if name == authStoreTable {
			filter = `,where:{or:[{kind:{eq:"account"}},{kind:{eq:"invite"}},{kind:{eq:"password_reset"}},{kind:{eq:"routine_audience"}}]}`
		}
		var used int
		err := d.gql(`query { `+name+`(limit:1`+filter+`) { present(expr:1) } }`).Row(ctx, db).Scan(&used)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if used != 0 {
			return errWorkspaceFormat
		}
	}
	return nil
}

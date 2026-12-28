package serv

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func storePlans(kind, schema, group string) ([]core.StoreTableDDL, error) {
	tables, err := storeschema.Group(group)
	if err != nil {
		return nil, err
	}
	return ddl.Compile(normalizeDBType(kind), schema, tables...)
}

// Preflight every requested group before changing any of its tables.
func storeMigration(db *sql.DB, kind, schema string, groups ...string) (ddl.Migrator, error) {
	m := ddl.Migrate(db, normalizeDBType(kind)).Schema(schema).AdditiveOnly()
	if slices.Contains(groups, "workspace") || slices.Contains(groups, "config") {
		directory := workspaceDirectory{db: db, dbType: kind, schema: schema}
		m = m.Preflight(directory.checkFormat)
	}
	for _, group := range groups {
		tables, err := storeschema.Group(group)
		if err != nil {
			return m, err
		}
		m = m.Tables(tables...)
		if group == "threads" {
			// Older replicas can still create unread threads without a last_seen_at.
			// Revisit only NULL values, preserving every explicit read timestamp.
			m = m.With(
				ddl.Migration("threads_last_seen_v1").Table("threads").
					AddColumn("last_seen_at").
					Backfill("last_seen_at", ddl.Coalesce("last_message_at", "created_at")).
					Repeatable())
		}
	}
	return m, nil
}

func migrateStore(ctx context.Context, db *sql.DB, kind, schema string, groups ...string) error {
	m, err := storeMigration(db, kind, schema, groups...)
	if err != nil {
		return err
	}
	if err := m.Apply(ctx); err != nil {
		return fmt.Errorf("migrate store %s: %w", strings.Join(groups, ", "), err)
	}
	return nil
}

func storeColumns(ctx context.Context, db ddl.Inspector, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT * FROM "+table+" WHERE 1=0")
	if err != nil {
		return nil, err
	}
	names, err := rows.Columns()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	existing := make(map[string]bool, len(names))
	for _, name := range names {
		existing[strings.ToLower(name)] = true
	}
	return existing, nil
}

func createStoreTable(ctx context.Context, db *sql.DB, kind string, plan core.StoreTableDDL) error {
	_, err := storeWithBusyRetry(ctx, kind, func() (sql.Result, error) { return db.ExecContext(ctx, plan.Create) })
	return err
}

func migrateThreadSchema(ctx context.Context, db *sql.DB, kind, schema string) error {
	return migrateStore(ctx, db, kind, schema, "threads")
}

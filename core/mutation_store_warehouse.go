package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/psql"
)

func warehouseMutationJournal(kind string) bool {
	return kind == "bigquery" || kind == "snowflake" || kind == "redshift"
}

const warehouseReceiptFence = "_gj_receipt_fence"

func warehouseReceiptDDL(kind string) string {
	d := psql.NewCompiler(psql.Config{DBType: kind}).GetDialect()
	q := d.QuoteIdentifier
	number, text := "BIGINT", "VARCHAR(64)"
	if kind == "bigquery" {
		number, text = "INT64", "STRING"
	}
	return "CREATE TABLE " + q(mutationReceiptTable) + " AS SELECT CAST('" + warehouseReceiptFence +
		"' AS " + text + ") AS " + q("receipt_id") + ", CAST('' AS " + text + ") AS " + q("request_hash") +
		", CAST(0 AS " + number + ") AS " + q("fence")
}

func warehouseEventDDL(kind string) []string {
	d := psql.NewCompiler(psql.Config{DBType: kind}).GetDialect()
	q := d.QuoteIdentifier
	number, source, body := "BIGINT", "VARCHAR(128)", "TEXT"
	switch kind {
	case "bigquery":
		number, source, body = "INT64", "STRING", "STRING"
	case "redshift":
		body = "VARCHAR(65535)"
	}
	return []string{
		"CREATE TABLE " + q("_graphjin_change_head") + " AS SELECT 'changes' AS " + q("stream") + ", CAST(0 AS " + number + ") AS " + q("seq"),
		"CREATE TABLE " + q("_graphjin_change_events") + " (" + q("position") + " " + number + " NOT NULL, " + q("source") + " " + source + " NOT NULL, " + q("body") + " " + body + " NOT NULL)",
	}
}

func (db *dbContext) warehouseJournalTable(ctx context.Context, name string) (string, error) {
	if db.dbtype == "redshift" && db.dbinfo.Version == 1 {
		return "", errors.New("the native Redshift connector is read-only")
	}
	table, err := db.schema.Find(db.schema.DBSchema(), name)
	if err != nil {
		return "", fmt.Errorf("discover the warehouse journal table %s: %w", name, err)
	}
	if table.Schema != db.schema.DBSchema() || table.Type != "" || !db.baseRelation(ctx, table) {
		return "", fmt.Errorf("warehouse journal %s.%s must be a base table", table.SQLSchema(), table.SQLName())
	}
	quote := db.psqlCompiler.GetDialect().QuoteIdentifier
	qualified := quote(table.SQLName())
	if schema := table.SQLSchema(); schema != "" {
		qualified = quote(schema) + "." + qualified
	}
	return qualified, nil
}

var errWarehouseReceiptReplay = errors.New("warehouse mutation receipt already committed")

func (db *dbContext) warehouseReceiptCommands(ctx context.Context) (mutationReceiptCommands, error) {
	var commands mutationReceiptCommands
	table, err := db.warehouseJournalTable(ctx, mutationReceiptTable)
	if err != nil {
		return commands, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
	}
	q := db.psqlCompiler.GetDialect().QuoteIdentifier
	lookup := "SELECT " + q("request_hash") + " FROM " + table + " WHERE " + q("receipt_id") + " = ?"
	commands.claim = func(ctx context.Context, tx *sql.Tx, id, request string) error {
		// Warehouse key declarations may be informational. An actual write
		// to the pre-existing fence serializes all claims in this table.
		update := "UPDATE " + table + " SET " + q("fence") + " = " + q("fence") + " + 1 WHERE " + q("receipt_id") + " = ?"
		result, err := databaseExec(ctx, tx, update, warehouseReceiptFence)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.Join(ErrIdempotencyUnavailable, err)
		}
		rows, err := databaseQuery(ctx, tx, lookup, id)
		if err != nil {
			return err
		}
		committed, err := scanWarehouseClaim(rows)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			insert := "INSERT INTO " + table + " (" + q("receipt_id") + ", " + q("request_hash") + ", " + q("fence") + ") VALUES (?, ?, 0)"
			_, err = databaseExec(ctx, tx, insert, id, request)
			return err
		case err != nil:
			return err
		case committed != request:
			return ErrIdempotencyConflict
		default:
			return errWarehouseReceiptReplay
		}
	}
	commands.lookup = func(ctx context.Context, pool *sql.DB, id string) (string, error) {
		rows, err := databaseQuery(ctx, pool, lookup, id)
		if err != nil {
			return "", err
		}
		return scanWarehouseClaim(rows)
	}
	return commands, nil
}

func scanWarehouseClaim(rows *sql.Rows) (string, error) {
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", sql.ErrNoRows
	}
	var hash string
	if err := rows.Scan(&hash); err != nil {
		return "", err
	}
	if rows.Next() {
		return "", ErrIdempotencyUnavailable
	}
	return hash, rows.Err()
}

func (db *dbContext) warehouseEventStatements(ctx context.Context) (*mutationEventStatements, error) {
	head, err := db.warehouseJournalTable(ctx, "_graphjin_change_head")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
	}
	events, err := db.warehouseJournalTable(ctx, "_graphjin_change_events")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
	}
	q := db.psqlCompiler.GetDialect().QuoteIdentifier
	seq := q("seq")
	pos, source, body := q("position"), q("source"), q("body")
	filter := " WHERE " + q("stream") + " = 'changes'"
	out := &mutationEventStatements{
		warehouse: true,
		advance:   StoreStatement{query: "UPDATE " + head + " SET " + seq + " = " + seq + " + 1" + filter, mutation: true},
		position:  StoreStatement{query: "SELECT " + seq + " FROM " + head + filter},
		append:    StoreStatement{query: "INSERT INTO " + events + " (" + pos + ", " + source + ", " + body + ") VALUES (?, ?, ?)", argc: 3, indices: []int{0, 1, 2}, mutation: true},
		read:      StoreStatement{query: "SELECT " + pos + ", " + source + ", " + body + " FROM " + events + " WHERE " + source + " = ? AND " + pos + " > ? ORDER BY " + pos + " ASC LIMIT 100", argc: 2, indices: []int{0, 1}},
	}
	var seqValue int64
	if err := out.position.Row(ctx, db.db).Scan(&seqValue); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
	}
	return out, nil
}

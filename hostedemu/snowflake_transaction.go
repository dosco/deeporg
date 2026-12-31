package hostedemu

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// DuckDB invalidates an entire transaction on a constraint violation.
// Snowflake rejects the offending statement and lets the caller commit its
// other writes. Materialize INSERT inputs once, preserving volatile values,
// and check required columns before asking DuckDB to modify the target.
const warehouseIdent = `(?:"(?:[^"]|"")+"|[A-Za-z_][A-Za-z0-9_$]*)`

var transactionInsert = regexp.MustCompile(`(?is)^INSERT\s+INTO\s+(` + warehouseIdent + `(?:\s*\.\s*` + warehouseIdent + `){0,2})\s*\((` + warehouseIdent + `(?:\s*,\s*` + warehouseIdent + `)*)\)\s*(SELECT\b.+|VALUES\s*\(.+)$`)
var warehouseIdentRE = regexp.MustCompile(warehouseIdent)
var stageID atomic.Uint64

func snowflakeTransactionExec(ctx context.Context, tx *sql.Tx, stmt string, args []any) (sql.Result, error) {
	match := transactionInsert.FindStringSubmatch(stmt)
	if match == nil {
		return tx.ExecContext(ctx, stmt, args...)
	}
	table, cols, input := match[1], match[2], strings.TrimSuffix(match[3], ";")
	listed := map[string]bool{}
	for _, raw := range warehouseIdentRE.FindAllString(cols, -1) {
		name := strings.ReplaceAll(strings.Trim(raw, "\""), "\"\"", "\"")
		listed[strings.ToLower(name)] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT name, dflt_value IS NULL FROM pragma_table_info(?) WHERE "notnull" ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	var tests []string
	for rows.Next() {
		var name string
		var noDefault bool
		if err := rows.Scan(&name, &noDefault); err != nil {
			rows.Close()
			return nil, err
		}
		if listed[strings.ToLower(name)] {
			tests = append(tests, `"`+strings.ReplaceAll(name, `"`, `""`)+`" IS NULL`)
		} else if noDefault {
			tests = append(tests, "TRUE")
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(tests) == 0 {
		return tx.ExecContext(ctx, stmt, args...)
	}
	stage := "_gj_sf_insert_" + strconv.FormatUint(stageID.Add(1), 10)
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE "+stage+" AS SELECT * FROM ("+input+") AS input_rows("+cols+")", args...); err != nil {
		return nil, err
	}
	defer tx.ExecContext(context.WithoutCancel(ctx), "DROP TABLE "+stage)
	var invalid bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+stage+" WHERE "+strings.Join(tests, " OR ")+")").Scan(&invalid); err != nil {
		return nil, err
	}
	if invalid {
		return nil, fmt.Errorf("NULL result in a non-nullable column of %s", table)
	}
	return tx.ExecContext(ctx, "INSERT INTO "+table+" ("+cols+") SELECT * FROM "+stage)
}

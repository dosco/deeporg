package hostedemu

import (
	"context"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/hostedemu/snowflake/catalog"
)

var (
	declareString = regexp.MustCompile(`(?i)^DECLARE\s+([a-z_][a-z0-9_]*)\s+STRING$`)
	blockStart    = regexp.MustCompile(`(?is)^([a-z_][a-z0-9_]*):\s*BEGIN\s+(.+)$`)
	rollbackGuard = regexp.MustCompile(`(?i)^IF\s+@@row_count\s*(?:!=|<>)\s*(\d+)\s+THEN\s+ROLLBACK\s+TRANSACTION$`)
	queryGuard    = regexp.MustCompile(`(?is)^IF\s+\((SELECT\s+.+)\)\s*(?:!=|<>)\s*(\d+)\s+THEN\s+ROLLBACK\s+TRANSACTION$`)
	assignSelect  = regexp.MustCompile(`(?is)^SET\s+([a-z_][a-z0-9_]*)\s*=\s*\((SELECT\s+.+)\)$`)
	mutatingTable = regexp.MustCompile("(?i)^\\s*(?:UPDATE|DELETE\\s+FROM|MERGE(?:\\s+INTO)?)\\s+([a-z0-9_.`\"-]+)")
)

// A BigQuery transaction that updates an already-locked table is cancelled,
// even if it targets a different row. INSERT does not take this lock.
func bigQueryWriteTable(q string) string {
	m := mutatingTable.FindStringSubmatch(q)
	if m == nil {
		return ""
	}
	return strings.ToLower(strings.NewReplacer("`", "", "\"", "").Replace(m[1]))
}

func (c *conn) lockBigQueryMutation(q string) error {
	name := bigQueryWriteTable(q)
	if name == "" {
		return nil
	}
	if owner, ok := c.state.writeLocks.LoadOrStore(name, c); ok {
		if owner != c {
			return c.abortBigQueryWrite(name)
		}
		return nil
	}
	c.lockedTables = append(c.lockedTables, name)
	return nil
}
func (c *conn) abortBigQueryWrite(table string) error {
	_ = c.active.Rollback()
	c.unlockTables()
	return fmt.Errorf("Transaction is aborted due to concurrent update against table %s", table)
}

func (c *conn) unlockTables() {
	for _, name := range c.lockedTables {
		c.state.writeLocks.CompareAndDelete(name, c)
	}
	c.lockedTables = nil
}

// Execute the GoogleSQL transaction-script subset emitted by core against
// DuckDB. Each DML statement and the result query go through the BigQuery
// adapter. Unsupported control flow fails the test.
func (c *conn) transactionScript(ctx context.Context, script string, args []driver.NamedValue) (driver.Rows, error) {
	if c.active != nil || c.state.duck == nil {
		return nil, fmt.Errorf("script requires an available DuckDB transaction")
	}
	stmts := catalog.SplitStatements(script)
	for i := range stmts {
		stmts[i] = strings.TrimSpace(stmts[i])
	}
	if len(stmts) < 10 {
		return nil, fmt.Errorf("incomplete transaction script")
	}
	decl := declareString.FindStringSubmatch(stmts[0])
	block := blockStart.FindStringSubmatch(stmts[2])
	if decl == nil || block == nil || !strings.EqualFold(stmts[1], "BEGIN TRANSACTION") || !strings.EqualFold(stmts[len(stmts)-3], "COMMIT TRANSACTION") || !strings.EqualFold(stmts[len(stmts)-2], "END "+block[1]) || !strings.EqualFold(stmts[len(stmts)-1], "SELECT "+decl[1]) {
		return nil, fmt.Errorf("unsupported transaction script framing")
	}
	stmts[2] = block[2]
	tx, err := c.BeginTx(ctx, driver.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() {
		if c.active != nil {
			_ = tx.Rollback()
		}
	}()
	end := len(stmts) - 3
	afterRollback := func(i int) (int, error) {
		if i < end && strings.EqualFold(stmts[i], "SET "+decl[1]+" = NULL") {
			i++
		}
		if i+1 >= end || !strings.EqualFold(stmts[i], "LEAVE "+block[1]) || !strings.EqualFold(stmts[i+1], "END IF") {
			return 0, fmt.Errorf("incomplete conditional rollback")
		}
		return i + 2, nil
	}
	var value []driver.Value
	for i := 2; i < end; {
		if assignment := assignSelect.FindStringSubmatch(stmts[i]); assignment != nil {
			n := countBinds(assignment[2])
			if value != nil || !strings.EqualFold(assignment[1], decl[1]) || n > len(args) {
				return nil, fmt.Errorf("invalid script result assignment")
			}
			rs, err := c.QueryContext(ctx, assignment[2], args[:n])
			if err != nil {
				return nil, err
			}
			args = args[n:]
			value = make([]driver.Value, 1)
			err = rs.Next(value)
			rs.Close()
			if err != nil {
				return nil, err
			}
			i++
			continue
		}
		if guard := queryGuard.FindStringSubmatch(stmts[i]); guard != nil {
			next, err := afterRollback(i + 1)
			if err != nil {
				return nil, err
			}
			n := countBinds(guard[1])
			if n > len(args) {
				return nil, fmt.Errorf("missing comparison parameters")
			}
			rs, err := c.QueryContext(ctx, guard[1], args[:n])
			if err != nil {
				return nil, err
			}
			args = args[n:]
			values := make([]driver.Value, 1)
			err = rs.Next(values)
			rs.Close()
			if err != nil {
				return nil, err
			}
			if fmt.Sprint(values[0]) != guard[2] {
				if err := tx.Rollback(); err != nil {
					return nil, err
				}
				return NewRows([]string{decl[1]}, []driver.Value{nil}), nil
			}
			i = next
			continue
		}
		stmt := stmts[i]
		if i+1 >= end {
			return nil, fmt.Errorf("incomplete row count guard")
		}
		guard := rollbackGuard.FindStringSubmatch(stmts[i+1])
		if guard == nil {
			return nil, fmt.Errorf("unsupported row count guard")
		}
		next, err := afterRollback(i + 2)
		if err != nil {
			return nil, err
		}
		n := countBinds(stmt)
		if n > len(args) {
			return nil, fmt.Errorf("missing DML parameters")
		}
		result, err := c.ExecContext(ctx, stmt, args[:n])
		if err != nil {
			return nil, err
		}
		args = args[n:]
		i = next
		rows, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		want, err := strconv.ParseInt(guard[1], 10, 64)
		if err != nil {
			return nil, err
		}
		if rows != want {
			if err := tx.Rollback(); err != nil {
				return nil, err
			}
			return NewRows([]string{decl[1]}, []driver.Value{nil}), nil
		}
	}
	if value == nil || len(args) != 0 {
		return nil, fmt.Errorf("incomplete script result")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return NewRows([]string{decl[1]}, value), nil
}
func countBinds(s string) int {
	var quote byte
	n := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '?':
			n++
		}
	}
	return n
}

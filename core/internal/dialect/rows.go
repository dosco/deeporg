package dialect

// RowDialect covers the extra clauses used by the trusted row-result
// compiler. MariaDB inherits the MySQL implementation.
type RowDialect interface {
	RowLock() string
	ImplicitConflictTarget() bool
	RowConflict(target, first string, ignore bool) string
	IncomingColumn(quoted string) string
	ExactColumn(qualified string) string
}

func (*PostgresDialect) RowLock() string { return " FOR UPDATE" }
func (*MySQLDialect) RowLock() string    { return " FOR UPDATE" }
func (*SQLiteDialect) RowLock() string   { return "" }
func (*PostgresDialect) RowConflict(target, _ string, ignore bool) string {
	prefix := " ON CONFLICT (" + target + ") DO "
	if ignore {
		return prefix + "NOTHING"
	}
	return prefix + "UPDATE SET "
}
func (*SQLiteDialect) RowConflict(target, first string, ignore bool) string {
	return (&PostgresDialect{}).RowConflict(target, first, ignore)
}
func (*MySQLDialect) RowConflict(_, first string, ignore bool) string {
	prefix := " ON DUPLICATE KEY UPDATE "
	if ignore {
		return prefix + first + "=" + first
	}
	return prefix
}
func (*PostgresDialect) IncomingColumn(q string) string { return "excluded." + q }
func (*SQLiteDialect) IncomingColumn(q string) string   { return "excluded." + q }
func (*MySQLDialect) IncomingColumn(q string) string    { return "VALUES(" + q + ")" }
func (*PostgresDialect) ExactColumn(q string) string    { return q + ` COLLATE "C"` }
func (*SQLiteDialect) ExactColumn(q string) string      { return q + " COLLATE BINARY" }
func (*MySQLDialect) ExactColumn(q string) string       { return "BINARY " + q }

// MySQL and MariaDB cannot name a specific conflict target. The compiler
// checks that the supplied columns cannot match another unique key.
func (*MySQLDialect) ImplicitConflictTarget() bool    { return true }
func (*PostgresDialect) ImplicitConflictTarget() bool { return false }
func (*SQLiteDialect) ImplicitConflictTarget() bool   { return false }

func (*MSSQLDialect) RowLock() string                        { return "" }
func (*MSSQLDialect) ImplicitConflictTarget() bool           { return false }
func (*MSSQLDialect) RowConflict(_, _ string, _ bool) string { return "" }
func (*MSSQLDialect) IncomingColumn(q string) string         { return q }
func (*MSSQLDialect) ExactColumn(q string) string            { return "CONVERT(varbinary(max)," + q + ")" }

func (*OracleDialect) RowLock() string                        { return " FOR UPDATE" }
func (*OracleDialect) ImplicitConflictTarget() bool           { return false }
func (*OracleDialect) RowConflict(_, _ string, _ bool) string { return "" }
func (*OracleDialect) IncomingColumn(q string) string         { return q }
func (*OracleDialect) ExactColumn(q string) string            { return "UTL_RAW.CAST_TO_RAW(" + q + ")" }

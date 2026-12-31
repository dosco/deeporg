package dialect

// MatchSQL describes the SQL forms used to check how many authorized rows a
// write targets. MySQL locks the selected range in a serializable InnoDB
// transaction. Its driver may report zero changed rows for a matching no-op.
type MatchSQL struct {
	SelectPrefix, SelectSuffix string
	LockRange                  bool
	Serializable               bool
}

func MatchSQLFor(name string) (MatchSQL, bool) {
	limit := MatchSQL{SelectPrefix: "SELECT ", SelectSuffix: " LIMIT 2"}
	switch name {
	case "postgres", "sqlite", "snowflake", "bigquery", "redshift":
		return limit, true
	case "mysql", "mariadb":
		return MatchSQL{SelectPrefix: "SELECT ", SelectSuffix: " LIMIT 2 FOR UPDATE", LockRange: true, Serializable: true}, true
	case "mssql":
		return MatchSQL{SelectPrefix: "SELECT TOP (2) ", Serializable: true}, true
	case "oracle":
		return MatchSQL{SelectPrefix: "SELECT ", SelectSuffix: " FETCH FIRST 2 ROWS ONLY"}, true
	default:
		return MatchSQL{}, false
	}
}

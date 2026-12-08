package serv

import (
	"github.com/dosco/graphjin/core/v3/whereop"
)

// normalizeColumnType maps a database-specific column type to the operator
// family it belongs to: "numeric", "timestamp", "text", "boolean", "json",
// "uuid", "geometry", "array" or "other".
func normalizeColumnType(dbType string) string {
	return string(whereop.Classify(dbType, false))
}

// getValidOperators returns the canonical where operators that fit a column.
func getValidOperators(dbType string, isArray bool) []string {
	return whereop.Operators(dbType, isArray)
}

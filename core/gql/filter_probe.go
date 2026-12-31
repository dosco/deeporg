package gql

import (
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// FilterProbe builds a bounded read for compile-time validation of a where
// clause. A GraphQL literal is parsed as one complete object.
func FilterProbe(table, database, field, literal string, where map[string]any) (string, error) {
	if !graph.ValidName(table) {
		return "", fmt.Errorf("unsupported table name %q", table)
	}
	if !graph.ValidName(field) {
		return "", fmt.Errorf("no selectable scalar field found for table %q", table)
	}
	q := From(table).Named("__gj_validate_where").Select(field)
	if database != "" {
		q = q.Database(database)
	}
	if where == nil {
		node, err := graph.ParseArgValue(literal, false)
		if err != nil {
			return "", err
		}
		if node.Type != graph.NodeObj {
			return "", fmt.Errorf("where literal must be an object")
		}
		q = q.Arg("where", parsedLiteral{node})
	} else {
		q = q.Arg("where", where)
	}
	doc, _, err := q.Arg("limit", 1).Build()
	if err != nil {
		return "", err
	}
	return doc.String(), nil
}

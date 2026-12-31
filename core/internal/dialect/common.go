package dialect

import (
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// RenderStandardArithOp returns the standard SQL infix token for the
// given scalar arithmetic op. Used by every dialect that supports inline
// arithmetic (postgres, mysql, mariadb, mssql, oracle, sqlite, snowflake)
// — mongodb routes to a different renderer because its aggregation
// pipeline uses operators like $multiply rather than infix tokens.
//
// Note: integer division semantics differ across dialects (Postgres /
// Oracle return int when both operands are int; MySQL / MSSQL return
// float). v1 follows the underlying DB's semantics — users wanting a
// specific behavior wrap operands with `cast`.
func RenderStandardArithOp(op qcode.ExpOp) (string, error) {
	switch op {
	case qcode.OpAdd:
		return "+", nil
	case qcode.OpSub:
		return "-", nil
	case qcode.OpMul:
		return "*", nil
	case qcode.OpDiv:
		return "/", nil
	case qcode.OpMod:
		return "%", nil
	}
	return "", fmt.Errorf("not an arithmetic op: %s", op)
}

// The wide-column drivers need physical column names for cursor and
// relationship lookups. Apply output names only after those lookups finish.
// Include identity mappings when the same column is selected twice.
func outputColumns(sel *qcode.Select) map[string]string {
	for _, f := range sel.Fields {
		if f.Type == qcode.FieldTypeCol && f.FieldName != f.Col.Name {
			out := make(map[string]string, len(sel.Fields))
			for _, field := range sel.Fields {
				if field.Type == qcode.FieldTypeCol {
					out[field.FieldName] = field.Col.Name
				}
			}
			return out
		}
	}
	return nil
}

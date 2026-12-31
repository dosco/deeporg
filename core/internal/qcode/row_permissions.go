package qcode

import (
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// RowWritePermission is the row predicate and editable columns for one write
// operation. Source scope and table mutability are checked by the engine.
type RowWritePermission struct {
	Allowed bool
	Filter  *Exp
	Columns []string
}

func (co *Compiler) RowWritePermission(sel Select, role string, op QType) RowWritePermission {
	rule := co.getRole(role, sel.Ti.Schema, sel.Ti.Name, sel.Table)
	if rule.isBlocked(op) || sel.Ti.Blocked {
		return RowWritePermission{}
	}
	predicate, needsUser := rule.filter(op)
	if needsUser && role == "anon" {
		return RowWritePermission{}
	}
	p := RowWritePermission{Allowed: true, Filter: predicate}
	revision, protected := co.RevisionPolicy(sel.Ti.Schema, sel.Ti.Name)
	if op == QTDelete {
		p.Allowed = !protected
		return p
	}
	qc := QCode{SType: QTUpdate}
	read := QCode{SType: QTQuery}
	presets := rule.getPresets(MTUpdate)
	soft, _ := co.SoftDeletePolicy(sel.Ti.Schema, sel.Ti.Name)
	for _, c := range sel.Ti.Columns {
		if c.Blocked || c.CodeSQLVirtual != "" || c.PrimaryKey || c.MergeOnUpdate ||
			!rule.columnAllowed(&qc, c.Name) || !rule.columnAllowed(&read, c.Name) || presets[c.Name] != "" || soft.Column == c.Name {
			continue
		}
		if protected && (c.Name == revision.Column || len(revision.HistoryColumns) > 0 && !slices.Contains(revision.HistoryColumns, c.Name)) {
			continue
		}
		p.Columns = append(p.Columns, c.Name)
	}
	p.Allowed = len(p.Columns) > 0
	return p
}

func AddRowWriteFilter(sel *Select, predicate *Exp) {
	addAndFilterLast(&sel.Where, predicate)
}

// CompileRowKey compiles only the caller's complete primary key. It omits
// authorization filters so that the key can address a validated history row.
func (co *Compiler) CompileRowKey(sel Select, arg graph.Arg) (*Exp, error) {
	sel.Where = Filter{}
	if err := co.compileArgID(&sel, arg); err != nil {
		return nil, err
	}
	return sel.Where.Exp, nil
}

package qcode

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// ComputedFields lists only projections whose inputs the caller can read.
func (co *Compiler) ComputedFields(schema, table, role string) []string {
	fields := co.c.Computed[[2]string{schema, table}]
	if len(fields) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(fields))
	rule := co.getRole(role, schema, table, table)
	if len(rule.query.cols) == 0 {
		return names
	}
	ti, err := co.s.Find(schema, table)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(names, func(name string) bool {
		expr, err := co.computedExpression(&Select{Ti: ti}, fields[name])
		return err != nil || validateExprTree(expr, ti, rule.query.cols) != nil
	})
}

// ValidateComputedFields validates the expression definitions during setup.
func (co *Compiler) ValidateComputedFields() error {
	for key, fields := range co.c.Computed {
		table, err := co.s.Find(key[0], key[1])
		if err != nil {
			return err
		}
		for name, expr := range fields {
			if !graph.ValidName(name) {
				return fmt.Errorf("invalid computed field name %q", name)
			}
			if _, ok := table.ColumnExists(name); ok {
				return fmt.Errorf("computed field %q duplicates a physical column", name)
			}
			if _, err := co.computedExpression(&Select{Ti: table}, expr); err != nil {
				return fmt.Errorf("computed field %s.%s: %w", table.Name, name, err)
			}
		}
	}
	return nil
}

func (co *Compiler) computedExpression(sel *Select, text string) (*Exp, error) {
	op, err := ParseOperation([]byte("query { expression(value: " + text + ") { id } }"))
	if err != nil {
		return nil, err
	}
	if len(op.Fields) != 2 || len(op.Fields[0].Args) != 1 || len(op.Directives) != 0 || len(op.Frags) != 0 {
		return nil, errors.New("expected one computed field expression")
	}
	expr, err := co.compileExprArg(sel, op.Fields[0].Args[0].Val)
	if err != nil {
		return nil, err
	}
	if !localComputedExpression(expr) {
		return nil, errors.New("computed fields use numeric literals, local columns and arithmetic")
	}
	return expr, validateExprTree(expr, sel.Ti, nil)
}

func localComputedExpression(ex *Exp) bool {
	switch ex.Op {
	case OpColRef:
		return len(ex.RelPath) == 0 && len(ex.Left.Path) == 0 && !ex.Left.Col.Blocked && isNumericSQLType(ex.Left.Col.Type)
	case OpLiteral:
		return ex.Lit.ValType == ValNum
	case OpAdd, OpSub, OpMul, OpDiv, OpMod, OpNeg:
		for _, child := range ex.Children {
			if !localComputedExpression(child) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (co *Compiler) compileComputed(sel *Select, name string, args []graph.Arg) (Function, bool, error) {
	text, ok := co.c.Computed[[2]string{sel.Ti.Schema, sel.Ti.Name}][name]
	if !ok {
		return Function{}, false, nil
	}
	if len(args) != 0 {
		return Function{}, true, errors.New("computed fields do not accept arguments")
	}
	switch co.s.DBType() {
	case "mongodb", "cassandra", "clickhouse":
		return Function{}, true, errors.New("computed SQL projections are unavailable on this source")
	}
	expr, err := co.computedExpression(sel, text)
	return Function{Name: name, Func: sdata.DBFunction{Type: "numeric"},
		Args: []Arg{{Type: ArgTypeExpr, Expr: expr}}}, true, err
}

func (ast *aexpst) computedField(table sdata.DBTable, name string) bool {
	if !ast.computed {
		return false
	}
	_, ok := ast.co.c.Computed[[2]string{table.Schema, table.Name}][name]
	return ok
}

func validateComputedComparison(ex *Exp) error {
	switch ex.Op {
	case OpIsNull, OpIsNotNull:
		if ex.Right.ValType == ValBool {
			return nil
		}
	case OpEquals, OpNotEquals, OpGreaterThan, OpGreaterOrEquals, OpLesserThan, OpLesserOrEquals:
		if ex.CastType == "" && (ex.Right.ValType == ValNum || ex.Right.ValType == ValVar) {
			return nil
		}
	}
	return fmt.Errorf("computed field %q requires a numeric comparison or a null check", ex.Left.Col.Name)
}

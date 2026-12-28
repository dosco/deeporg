package qcode

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// RowExpression shares the expression grammar and validation with aggregate
// arguments. The private row mode has no relationship graph or user roles.
func RowExpression(t sdata.DBTable, n *graph.Node) (*Exp, error) {
	var check func(*graph.Node) error
	check = func(v *graph.Node) error {
		if (v.Type == graph.NodeLabel || v.Type == graph.NodeStr) && v.Name != "str" && strings.Contains(v.Val, ".") {
			return fmt.Errorf("row expressions require local columns")
		}
		if v.Type == graph.NodeObj && len(v.Children) > 0 {
			switch v.Children[0].Name {
			case "col", "add", "sub", "mul", "div", "mod", "neg", "coalesce", "nullif", "str", "num":
			default:
				return fmt.Errorf("unsupported row expression %q", v.Children[0].Name)
			}
		}
		for _, c := range v.Children {
			if err := check(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(n); err != nil {
		return nil, err
	}
	ex, err := new(Compiler).compileExprArg(&Select{Ti: t}, n)
	if err != nil {
		return nil, err
	}
	return ex, validateExprTree(ex, t, nil)
}

// RowComparison resolves both sides before the backend renders the predicate.
func RowComparison(left sdata.DBColumn, n *graph.Node, resolve func(string) (sdata.DBColumn, error)) (*Exp, error) {
	op, ok := colRefOpFor(n.Name)
	if n.Name == "is_null" && n.Type == graph.NodeBool {
		op, ok = OpIsNull, true
	}
	if !ok {
		return nil, fmt.Errorf("unknown row operator %q", n.Name)
	}
	ex := newExpOp(op)
	ex.Left.Col = left
	ex.Left.ID = -1
	ex.Right.Val = n.Val
	switch n.Type {
	case graph.NodeNum:
		ex.Right.ValType = ValNum
	case graph.NodeBool:
		ex.Right.ValType = ValBool
	case graph.NodeStr:
		ex.Right.ValType = ValStr
	case graph.NodeVar:
		ex.Right.ValType = ValVar
	case graph.NodeObj:
		if len(n.Children) != 1 || n.Children[0].Name != "col" {
			return nil, fmt.Errorf("expected column reference")
		}
		col, err := resolve(n.Children[0].Val)
		if err != nil {
			return nil, err
		}
		ex.Right.ValType = ValRef
		ex.Right.Col = col
	default:
		return nil, fmt.Errorf("invalid comparison value for %s", left.Name)
	}
	return ex, nil
}

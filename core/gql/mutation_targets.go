package gql

import (
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// parsedLiteral reuses an immutable subtree from the original operation.
// Only the compiler can supply it, never an application argument.
type parsedLiteral struct{ node *graph.Node }

// MutationTargets derives a read from one filtered update or delete.
// Preserve the parsed predicate, defaults and source routing. Reject other
// modifiers rather than silently broadening a preview. Call Select to choose
// the projection and pass the original variables when executing the read.
func MutationTargets(doc core.Document) (Query, error) {
	op := graph.Unwrap(doc)
	if op == nil || op.Type != graph.OpMutate || len(op.Directives) != 0 || len(op.Fields) == 0 {
		return Query{}, core.ErrMutationPreviewUnavailable
	}
	root := op.Fields[0]
	for _, f := range op.Fields[1:] {
		if f.ParentID == -1 {
			return Query{}, core.ErrMutationPreviewUnavailable
		}
	}
	q := From(root.Name)
	for _, d := range root.Directives {
		if (d.Name != "database" && d.Name != "schema") || len(d.Args) != 1 || d.Args[0].Name != "name" || d.Args[0].Val.Type != graph.NodeStr {
			return Query{}, core.ErrMutationPreviewUnavailable
		}
		q = q.Directive(d.Name, Arg("name", d.Args[0].Val.Val))
	}
	for _, v := range op.VarDef {
		q = q.Default(Param(v.Name), parsedLiteral{v.Val})
	}
	var where *graph.Node
	write := false
	for _, a := range root.Args {
		switch a.Name {
		case "update", "delete":
			if write {
				return Query{}, core.ErrMutationPreviewUnavailable
			}
			write = true
		case "where":
			if where != nil {
				return Query{}, core.ErrMutationPreviewUnavailable
			}
			where = a.Val
		default:
			return Query{}, core.ErrMutationPreviewUnavailable
		}
	}
	if !write || where == nil || where.Type != graph.NodeObj || len(where.Children) == 0 {
		return Query{}, core.ErrMutationPreviewUnavailable
	}
	return q.Arg("where", parsedLiteral{where}), nil
}

package queryshape

import (
	"encoding/json"
	"errors"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

type FilterVariable struct {
	Type    string
	Default any
}

// FilterVariables describes actual references in root where clauses.
// Reject defaults other than scalar literals and variables in other positions.
func FilterVariables(query string) (map[string]FilterVariable, error) {
	invalid := errors.New("expected scalar variables used only in a root where filter")
	op, err := graph.Parse([]byte(query))
	if err != nil || op.Type != graph.OpQuery || len(op.Directives)+len(op.Frags) != 0 {
		return nil, invalid
	}
	declared, err := graph.ScalarDeclarations([]byte(query))
	if err != nil {
		return nil, err
	}
	used := map[string]FilterVariable{}
	var visit func(*graph.Node, bool) error
	visit = func(n *graph.Node, where bool) error {
		if n == nil {
			return nil
		}
		if n.Type == graph.NodeVar {
			if !where {
				return invalid
			}
			used[n.Val] = FilterVariable{Type: declared[n.Val]}
		}
		for _, child := range n.Children {
			if err := visit(child, where); err != nil {
				return err
			}
		}
		return nil
	}
	for _, f := range op.Fields {
		if len(f.Directives) != 0 {
			return nil, invalid
		}
		for _, arg := range f.Args {
			if err := visit(arg.Val, f.ParentID == -1 && arg.Name == "where"); err != nil {
				return nil, err
			}
		}
	}
	for name := range declared {
		if _, ok := used[name]; !ok {
			return nil, invalid
		}
	}
	for _, def := range op.VarDef {
		input := used[def.Name]
		switch def.Val.Type {
		case graph.NodeStr:
			input.Default = def.Val.Val
		case graph.NodeNum, graph.NodeBool:
			if json.Unmarshal([]byte(def.Val.Val), &input.Default) != nil {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		used[def.Name] = input
	}
	return used, nil
}

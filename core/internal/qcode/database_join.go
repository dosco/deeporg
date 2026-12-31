package qcode

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// DatabaseJoinBinding is internal and cannot be named by a GraphQL variable.
const DatabaseJoinBinding = "@database_join_key"

type DatabaseJoin struct {
	Marker    string
	Operation *graph.Operation
}

func (co *Compiler) compileDatabaseJoin(qc *QCode, op *graph.Operation, sel *Select, field graph.Field) error {
	rel := sel.Rel
	if len(sel.Joins) != 0 || len(rel.ExtraPairs) != 0 ||
		rel.Left.Col.Array || rel.Right.Col.Array || rel.Left.Col.Name == "" || rel.Right.Col.Name == "" {
		return fmt.Errorf("cross-source relationship %q requires a direct scalar foreign key", sel.FieldName)
	}
	for _, arg := range field.Args {
		switch arg.Name {
		case "first", "last", "before", "after":
			return fmt.Errorf("cross-source relationship %q supports limit and offset pagination", sel.FieldName)
		}
	}

	parent := &qc.Selects[sel.ParentID]
	marker := "__gj_db_join_" + strconv.Itoa(int(sel.ID))
	for slices.ContainsFunc(parent.Fields, func(f Field) bool { return f.FieldName == marker }) ||
		slices.ContainsFunc(op.Fields[field.ParentID].Children, func(id int32) bool {
			f := op.Fields[id]
			return f.Alias == marker || (f.Alias == "" && f.Name == marker)
		}) {
		marker += "_"
	}
	parent.addField(Field{Type: FieldTypeCol, Col: rel.Right.Col, FieldName: marker})
	sel.SkipRender = SkipTypeDatabaseJoin
	sel.Database = sel.Ti.Database

	// Re-root the expanded selection for the target compiler. Keep literal
	// and variable arguments, directives and column aliases in the AST.
	target := &graph.Operation{Type: graph.OpQuery, VarDef: op.VarDef}
	appendDatabaseJoinField(target, op, field.ID, -1)
	root := &target.Fields[0]
	root.Name, root.Alias = sel.Table, sel.FieldName
	root.Directives = slices.DeleteFunc(slices.Clone(root.Directives), func(d graph.Directive) bool {
		return d.Name == "through" || d.Name == "database" || d.Name == "schema"
	})
	if sel.Ti.Schema != "" {
		root.Directives = append(root.Directives, graph.Directive{Name: "schema", Args: []graph.Arg{
			{Name: "name", Val: &graph.Node{Type: graph.NodeStr, Val: sel.Ti.Schema}},
		}})
	}
	root.Args = append(slices.Clone(root.Args), graph.Arg{Name: "where", Val: &graph.Node{
		Type: graph.NodeObj, Children: []*graph.Node{
			{Type: graph.NodeObj, Name: rel.Left.Col.Name, Children: []*graph.Node{
				{Type: graph.NodeVar, Name: "eq", Val: DatabaseJoinBinding},
			}},
		},
	}})
	sel.DatabaseJoin = &DatabaseJoin{Marker: marker, Operation: target}
	return nil
}

func appendDatabaseJoinField(target, op *graph.Operation, id, parent int32) int32 {
	field := op.Fields[id]
	children := field.Children
	field.ID, field.ParentID, field.Children = int32(len(target.Fields)), parent, nil
	target.Fields = append(target.Fields, field)
	for _, child := range children {
		childID := appendDatabaseJoinField(target, op, child, field.ID)
		target.Fields[field.ID].Children = append(target.Fields[field.ID].Children, childID)
	}
	return field.ID
}

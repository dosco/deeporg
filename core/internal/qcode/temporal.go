package qcode

import (
	"errors"
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// TemporalPolicy identifies two physical columns that delimit a validity range.
type TemporalPolicy struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (co *Compiler) TemporalPolicy(schema, table string) (TemporalPolicy, bool) {
	p, ok := co.c.Temporal[[2]string{schema, table}]
	return p, ok
}

func (co *Compiler) compileAsOf(qc *QCode, sel *Select, arg graph.Arg, role string) error {
	p, ok := co.TemporalPolicy(sel.Ti.Schema, sel.Ti.Name)
	if !ok || qc.Type != QTQuery {
		return errors.New("as_of requires a read of a configured temporal table")
	}
	if co.s.DBType() == "cassandra" {
		return fmt.Errorf("as_of validity intervals require an OR filter, unavailable on Cassandra")
	}
	if err := validateArg(arg, graph.NodeVar, graph.NodeStr, graph.NodeNum); err != nil {
		return err
	}
	comparison := func(col, operator string, value *graph.Node) *graph.Node {
		n := *value
		n.Name = operator
		return &graph.Node{Type: graph.NodeObj, Name: col, Children: []*graph.Node{&n}}
	}
	filter := &graph.Node{Type: graph.NodeObj, Children: []*graph.Node{
		comparison(p.From, "lte", arg.Val),
		{Type: graph.NodeList, Name: "or", Children: []*graph.Node{
			{Type: graph.NodeObj, Children: []*graph.Node{comparison(p.To, "gt", arg.Val)}},
			{Type: graph.NodeObj, Children: []*graph.Node{comparison(p.To, "is_null", &graph.Node{Type: graph.NodeBool, Val: "true"})}},
		}},
	}}
	return co.compileArgWhere(qc, sel, graph.Arg{Name: "where", Val: filter}, role)
}

package core

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// reportView prepares a fresh, bounded operation from an authorized report
// definition. A subscription observes the first page only. Passing its cursor
// to a polling subscription would advance the feed without a scroll request.
func reportView(query string, size int, subscribe bool) (Document, error) {
	doc, err := ParseDocument(query)
	if err != nil || !doc.IsQuery() || size < 0 || size > 100 {
		return Document{}, errReportRead
	}
	op := graph.Unwrap(doc)
	if len(op.Fields) == 0 || len(op.Directives) != 0 {
		return Document{}, errReportRead
	}
	for _, f := range op.Fields[1:] {
		if f.ParentID == -1 {
			return Document{}, errReportRead
		}
	}
	root := &op.Fields[0]
	ordered, limited := false, false
	for _, arg := range root.Args {
		switch arg.Name {
		case "order_by":
			ordered = true
		case "limit", "first", "last":
			limited = true
		case "after", "before", "offset":
			if size > 0 {
				return Document{}, errReportRead
			}
		}
	}
	if size > 0 && (!ordered || limited) {
		return Document{}, errReportRead
	}
	if size > 0 && !subscribe {
		root.Args = append(root.Args, graph.Arg{Name: "first", Val: &graph.Node{Type: graph.NodeNum, Val: strconv.Itoa(size)}}, graph.Arg{Name: "after", Val: &graph.Node{Type: graph.NodeVar, Val: "cursor"}})
	} else if ordered && !limited {
		if size == 0 {
			size = 500
		}
		root.Args = append(root.Args, graph.Arg{Name: "limit", Val: &graph.Node{Type: graph.NodeNum, Val: strconv.Itoa(size)}})
	}
	if subscribe {
		op.Type = graph.OpSub
		// The poller key includes the original query text, which by itself
		// does not distinguish two different bounds added to its syntax tree.
		op.Query = append(op.Query, "\n# report subscription bound "+strconv.Itoa(size)...)
	}
	return doc, nil
}

// ExecuteReportPage uses the same report guard and caller as ExecuteReport.
func (g *GraphJin) ExecuteReportPage(ctx context.Context, source, query string, size int, vars json.RawMessage, rc *RequestConfig) (*Result, error) {
	doc, err := reportView(query, size, false)
	if err != nil {
		return nil, err
	}
	return g.Execute(WithReportRead(ctx, source), doc, vars, rc)
}

// SubscribeReport watches a previously authorized report definition. It
// uses the normal subscription checks and never advances a scrolling cursor.
func (g *GraphJin) SubscribeReport(ctx context.Context, query string, size int, vars json.RawMessage, rc *RequestConfig) (*Member, error) {
	doc, err := reportView(query, size, true)
	if err != nil {
		return nil, err
	}
	return g.SubscribeDocument(ctx, doc, vars, rc)
}

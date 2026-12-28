package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// Document is a reusable GraphQL operation, independent of an engine or caller.
type Document = graph.Document

// ParseDocument parses an operation once for repeated execution.
func ParseDocument(query string) (Document, error) {
	op, err := qcode.ParseOperation([]byte(query))
	if err != nil {
		return Document{}, err
	}
	// Preserve the complete text, including named fragment definitions.
	op.Query = []byte(query)
	return graph.NewDocument(op), nil
}

func (gj *graphjinEngine) documentRequest(doc Document, vars json.RawMessage, rc *RequestConfig) (GraphqlReq, error) {
	op := graph.Unwrap(doc)
	if op == nil {
		return GraphqlReq{}, errors.New("empty GraphQL document")
	}
	r := gj.newGraphqlReq(rc, qcode.GetQType(op.Type), op.Name, op.Query, vars)
	r.document = op
	return r, nil
}

// SubscribeDocument subscribes to a parsed or built subscription using the
// same controller and request checks as Subscribe.
func (g *GraphJin) SubscribeDocument(ctx context.Context, doc Document, vars json.RawMessage, rc *RequestConfig) (*Member, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	r, err := gj.documentRequest(doc, vars, rc)
	if err != nil {
		return nil, err
	}
	return gj.subscribe(ctx, r)
}

// Execute runs a parsed or built document through normal authorization, routing
// and execution. Pass RequestConfig.Tx to participate in a transaction.
func (g *GraphJin) Execute(ctx context.Context, doc Document, vars json.RawMessage, rc *RequestConfig) (*Result, error) {
	return g.executeDocument(ctx, doc, vars, rc, nil)
}
func (g *GraphJin) executeDocument(ctx context.Context, doc Document, vars json.RawMessage, rc *RequestConfig, prepared *PreparedQuery) (*Result, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	r, err := gj.documentRequest(doc, vars, rc)
	if err != nil {
		return nil, err
	}
	r.prepared = prepared
	ctx, span := gj.spanStart(ctx, "GraphJin Query")
	defer span.End()
	return gj.queryWithResult(ctx, r)
}

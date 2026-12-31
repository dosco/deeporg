package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// OperationPlan is a caller-authorized preflight. Dynamic lookups and data
// conditions are evaluated when the operation runs.
type OperationPlan struct {
	Operation      string     `json:"operation"`
	Sources        []string   `json:"sources"`
	Roots          []PlanRoot `json:"roots"`
	CacheCandidate bool       `json:"cache_candidate"`
	CrossSource    bool       `json:"cross_source"`
	Remote         bool       `json:"remote"`
}

// PlanRoot records compiler facts without exposing bound values or SQL.
type PlanRoot struct {
	Alias    string `json:"alias"`
	Table    string `json:"table"`
	Source   string `json:"source"`
	Revision bool   `json:"revision"`
	MatchOne bool   `json:"match_one"`
}

// ExplainDocument applies @explain to a parsed or built operation using the
// caller's context. It never executes the document's roots.
func (g *GraphJin) ExplainDocument(ctx context.Context, doc Document, vars json.RawMessage, rc *RequestConfig) (OperationPlan, error) {
	op := graph.Unwrap(doc)
	if op == nil {
		return OperationPlan{}, errors.New("empty GraphQL document")
	}
	if !slices.ContainsFunc(op.Directives, func(d graph.Directive) bool { return d.Name == "explain" }) {
		copyOp := *op
		copyOp.Directives = append(slices.Clone(op.Directives), graph.Directive{Name: "explain"})
		doc = graph.NewDocument(&copyOp)
	}
	result, err := g.Execute(ctx, doc, vars, rc)
	if err != nil {
		return OperationPlan{}, err
	}
	if result == nil || result.Extensions == nil || result.Extensions.Plan == nil {
		return OperationPlan{}, errors.New("operation did not return a plan")
	}
	return *result.Extensions.Plan, nil
}

func (s *gstate) explainOperation(ctx context.Context, fresh bool) (OperationPlan, error) {
	var plan OperationPlan
	if ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil ||
		s.r.requestconfig != nil && (s.tx() != nil || len(s.r.requestconfig.Vars) != 0) {
		return plan, errors.New("@explain needs an ordinary request")
	}
	if err := s.routeOperation(); err != nil {
		return plan, err
	}
	plan.Operation = s.r.operation.String()
	plan.CrossSource = s.multiDB
	plan.CacheCandidate = s.r.operation == qcode.QTQuery && !fresh && !DataCacheBypassed(ctx) &&
		s.fragmentCacheEnabled(nil)
	add := func(source string, qc *qcode.QCode) {
		plan.Sources = append(plan.Sources, source)
		plan.CrossSource = plan.CrossSource || countDatabaseJoins(qc) > 0
		plan.Remote = plan.Remote || qc.Remotes > 0 || qc.SType == qcode.QTOpenAPICall
		for _, id := range qc.Roots {
			root := qc.Selects[id]
			plan.Roots = append(plan.Roots, PlanRoot{Alias: root.FieldName, Table: root.Ti.Name,
				Source: source, Revision: qc.Revision != nil, MatchOne: qc.RequireOne})
			if root.Paging.Offset > 0 || root.Paging.OffsetVar != "" {
				plan.CacheCandidate = false
			}
		}
	}
	if s.multiDB {
		if err := s.authorizeDataRole(ctx); err != nil {
			return plan, err
		}
		var sources []string
		for source := range s.dbGroups {
			sources = append(sources, source)
		}
		slices.Sort(sources)
		for _, source := range sources {
			part, err := s.planDatabaseRoots(ctx, source, s.dbGroups[source])
			if err != nil {
				return plan, err
			}
			if err := s.bindDatabaseRoots(ctx, part); err != nil {
				return plan, err
			}
			add(source, part.qc)
			plan.addJoinSources(s.databaseJoins)
		}
	} else {
		if err := s.compileAndAuthorize(ctx); err != nil {
			return plan, err
		}
		if err := s.readOnlyDatabaseMutationError(true); err != nil {
			return plan, err
		}
		if table, ok := s.readOnlyMutationRoot(); ok && s.r.operation == qcode.QTMutation {
			return plan, errors.New("table " + table + " is read-only")
		}
		s.setDefaultVars()
		if err := s.validateDatabaseInputs(s.qcode()); err != nil {
			return plan, err
		}
		joins, err := s.planDatabaseJoins(ctx, s.qcode())
		if err != nil {
			return plan, err
		}
		add(s.getTargetDBCtx().name, s.qcode())
		plan.addJoinSources(joins)
	}
	slices.Sort(plan.Sources)
	plan.Sources = slices.Compact(plan.Sources)
	return plan, nil
}

func (p *OperationPlan) addJoinSources(tree *databaseJoinTree) {
	if tree == nil {
		return
	}
	for _, marker := range tree.markers {
		p.Sources = append(p.Sources, marker.db.name)
		p.addJoinSources(marker.children)
	}
	for _, child := range tree.paths {
		p.addJoinSources(child)
	}
}

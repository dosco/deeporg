package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// QueryDependency describes a logical table and the columns used by a query.
// Source, Schema and Table are resolved names, independent of response aliases.
type QueryDependency struct {
	Source  string   `json:"source"`
	Schema  string   `json:"schema,omitempty"`
	Table   string   `json:"table"`
	Columns []string `json:"columns,omitempty"`
}

// QueryDependencyPlan lists possible dependencies before a query reads data.
// Incomplete marks plans with opaque work such as remote or managed reads.
type QueryDependencyPlan struct {
	Tables     []QueryDependency `json:"tables"`
	Incomplete bool              `json:"incomplete,omitempty"`
}

// PlanQueryDependencies compiles a read query under the caller's data policy.
// It does not execute the supplied query or fill the cache. A configured
// database role lookup can still run to resolve the caller's role.
//
// These are logical dependencies, including joined tables that may see no rows.
// The plan cannot describe physical reads inside views, functions or external
// systems. The report can include private schema metadata and policy columns.
// Keep it within the trusted service that supplied the caller context.
func (g *GraphJin) PlanQueryDependencies(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig) (QueryDependencyPlan, error) {
	if err := ctx.Err(); err != nil {
		return QueryDependencyPlan{}, err
	}
	gj, err := g.getEngine()
	if err != nil {
		return QueryDependencyPlan{}, err
	}
	queryBytes := []byte(query)
	header, err := graph.FastParseBytes(queryBytes)
	if err != nil {
		return QueryDependencyPlan{}, err
	}
	if qcode.GetQTypeByName(header.Operation) != qcode.QTQuery {
		return QueryDependencyPlan{}, fmt.Errorf("dependency planning requires a query")
	}
	req := gj.newGraphqlReq(rc, qcode.QTQuery, header.Name, queryBytes, vars)
	state, err := newGState(ctx, gj, req)
	if err != nil {
		return QueryDependencyPlan{}, err
	}
	if state.management || state.trustedReservedRole {
		return QueryDependencyPlan{}, fmt.Errorf("dependency planning requires a data role")
	}

	collector := dependencyCollector{tables: make(map[dependencyTable]map[string]struct{})}
	state.routeOperation()
	reportSource, report := ctx.Value(reportSourceKey{}).(string)
	if state.multiDB {
		if report {
			return QueryDependencyPlan{}, errReportRead
		}
		if err := state.authorizeParallelRoots(ctx); err != nil {
			return QueryDependencyPlan{}, err
		}
		for _, source := range slices.Sorted(maps.Keys(state.dbGroups)) {
			root := state.cloneForDatabaseRoot(source)
			plan, err := root.planDatabaseRoots(ctx, source, state.dbGroups[source])
			if err != nil {
				return QueryDependencyPlan{}, err
			}
			if err := collector.add(ctx, &root, source, plan.qc); err != nil {
				return QueryDependencyPlan{}, err
			}
		}
	} else {
		if err := state.compileAndAuthorize(ctx); err != nil {
			return QueryDependencyPlan{}, err
		}
		if report && !state.reportRead(ctx, reportSource) {
			return QueryDependencyPlan{}, errReportRead
		}
		source := state.database
		if source == "" {
			source = gj.defaultDB
		}
		if err := collector.add(ctx, &state, source, state.qcode()); err != nil {
			return QueryDependencyPlan{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return QueryDependencyPlan{}, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return QueryDependencyPlan{}, fmt.Errorf("account source access changed; retry with current access")
	}
	return collector.report(), nil
}

type dependencyTable struct {
	source, schema, name string
}

type dependencyCollector struct {
	tables     map[dependencyTable]map[string]struct{}
	incomplete bool
}

func (c *dependencyCollector) report() QueryDependencyPlan {
	plan := QueryDependencyPlan{
		Tables:     make([]QueryDependency, 0, len(c.tables)),
		Incomplete: c.incomplete,
	}
	for table, columns := range c.tables {
		plan.Tables = append(plan.Tables, QueryDependency{
			Source: table.source, Schema: table.schema, Table: table.name,
			Columns: slices.Sorted(maps.Keys(columns)),
		})
	}
	slices.SortFunc(plan.Tables, func(a, b QueryDependency) int {
		keysA := [3]string{a.Source, a.Schema, a.Table}
		keysB := [3]string{b.Source, b.Schema, b.Table}
		return slices.Compare(keysA[:], keysB[:])
	})
	return plan
}

func (c *dependencyCollector) add(ctx context.Context, state *gstate, source string, qc *qcode.QCode) error {
	if qc == nil {
		c.incomplete = true
		return nil
	}
	// Leave the compiled statement untouched. A blocked parent can't
	// dispatch child selectors, even when their own role rules allow reads.
	local := *qc
	local.Selects = slices.Clone(qc.Selects)
	for i := range local.Selects {
		sel := &local.Selects[i]
		if sel.ParentID >= 0 && local.Selects[sel.ParentID].SkipRender != qcode.SkipTypeNone {
			sel.SkipRender = qcode.SkipTypeDrop
			continue
		}
		switch {
		case sel.SkipRender == qcode.SkipTypeNone && sel.Ti.Type == "managed":
			c.incomplete = true
			sel.SkipRender = qcode.SkipTypeDrop
		case sel.SkipRender == qcode.SkipTypeRemote:
			c.incomplete = true
		case sel.SkipRender == qcode.SkipTypeDatabaseJoin:
			if err := c.addJoined(ctx, state, &qc.Selects[i], qc.Selects); err != nil {
				return err
			}
		}
	}
	fragment, partial := describePlan(source, "database", &local, nil)
	c.incomplete = c.incomplete || partial || fragment.Opaque
	for _, use := range fragment.Uses {
		key := dependencyTable{source: source, schema: use.Schema, name: use.Table}
		columns := c.tables[key]
		if columns == nil {
			columns = make(map[string]struct{})
			c.tables[key] = columns
		}
		for _, col := range use.Columns {
			columns[col.Name] = struct{}{}
		}
	}
	return nil
}

func (c *dependencyCollector) addJoined(ctx context.Context, state *gstate, sel *qcode.Select, selects []qcode.Select) error {
	source := sel.Database
	if source == "" {
		source = sel.Ti.Database
	}
	if !SourceAccessAllowed(ctx, source, false) {
		return errUnavailableSourceTable
	}
	db, ok := state.gj.databases[source]
	if !ok || db.qcodeCompiler == nil {
		return fmt.Errorf("joined source has no initialized schema")
	}
	query := buildDatabaseJoinQuery(sel, selects, sel.Rel.Left.Col, nil, true)
	child, err := db.qcodeCompiler.Compile(query, nil, state.role, state.r.namespace)
	if err != nil {
		return state.sourceModeAuthorizeCompileError(err)
	}
	if err := state.gj.checkRequestSources(ctx, source, child); err != nil {
		return err
	}
	return c.add(ctx, state, source, child)
}

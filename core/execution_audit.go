package core

import (
	"context"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// ExecutionAudit describes the logical dependencies of one foreground GraphQL
// execution. Physical reads inside functions, views and triggers are opaque.
// Failed describes execution, not delivery or transaction commit.
type ExecutionAudit struct {
	Operation string          `json:"op"`
	Failed    bool            `json:"failed,omitempty"`
	Partial   bool            `json:"partial,omitempty"`
	Fragments []AuditFragment `json:"fragments,omitempty"`
}

// AuditFragment counts foreground calls for one dispatched plan or selector.
// Failed is a subset of Direct. A cache hit still depends on the source.
type AuditFragment struct {
	Kind      string       `json:"kind"`
	Source    string       `json:"source"`
	SchemaKey string       `json:"schema_key,omitempty"`
	Opaque    bool         `json:"opaque,omitempty"`
	Mount     string       `json:"mount,omitempty"` // Database hosting a remote selector.
	Direct    int          `json:"direct,omitempty"`
	Cached    int          `json:"cached,omitempty"`
	Failed    int          `json:"failed,omitempty"`
	Uses      []AuditTable `json:"uses,omitempty"`
}

// AuditTable keeps resolved identifiers separate from response aliases.
// A filter-only dependency has no response path.
type AuditTable struct {
	Schema    string        `json:"schema,omitempty"`
	Table     string        `json:"table"`
	Functions bool          `json:"functions,omitempty"`
	Scope     string        `json:"scope,omitempty"`
	Mode      string        `json:"mode"`
	Path      []string      `json:"path,omitempty"`
	Columns   []AuditColumn `json:"columns,omitempty"`
}

// AuditColumn describes the purpose and response name of a source column.
type AuditColumn struct {
	Name      string `json:"name"`
	Via       string `json:"via,omitempty"`
	As        string `json:"as,omitempty"`
	Aggregate string `json:"aggregate,omitempty"`
}

type executionAuditKey struct{}

// WithExecutionAudit installs an observer for foreground GraphQL executions.
// The observer runs synchronously once per call reaching the execution pipeline
// and may retain the record. Concurrent callers may invoke it concurrently.
// Records contain private schema metadata. Filter before showing to a user.
func WithExecutionAudit(ctx context.Context, record func(context.Context, ExecutionAudit)) context.Context {
	return context.WithValue(ctx, executionAuditKey{}, record)
}

func (s *gstate) startAudit(ctx context.Context) func(context.Context, ExecutionAudit) {
	if ctx == nil || s.management {
		return nil
	}
	record, _ := ctx.Value(executionAuditKey{}).(func(context.Context, ExecutionAudit))
	if s.trustedReservedRole {
		// A private live list needs table dependencies, but its schema
		// must never reach the foreground request's audit observer.
		record, _ = ctx.Value(liveAuditKey{}).(func(context.Context, ExecutionAudit))
	}
	if record == nil && !s.trustedReservedRole && sourceUsageObserver(ctx) != nil {
		// The usage observer consumes the same dispatched plan after result
		// validation and commit. No detailed audit escapes this execution.
		record = func(context.Context, ExecutionAudit) {}
	}
	if record != nil {
		op := "query"
		if s.r.operation == qcode.QTMutation {
			op = "mutation"
		}
		s.audit = &ExecutionAudit{Operation: op}
	}
	return record
}

// The observer sees only dispatched plans, never a preflight plan. Keep
// records independent of the (possibly shared) compiled statement.
func (a *ExecutionAudit) plan(source, kind string, qc *qcode.QCode, cached bool, err error) {
	if a == nil {
		return
	}
	f, partial := describePlan(source, kind, qc, nil)
	if cached {
		f.Cached = 1
	} else {
		f.Direct = 1
		if err != nil {
			f.Failed = 1
		}
	}
	a.Partial = a.Partial || partial
	a.Fragments = append(a.Fragments, f)
}

type auditPlan struct {
	AuditFragment
	partial bool
}

func describePlan(source, kind string, qc *qcode.QCode, parentPath []string) (AuditFragment, bool) {
	p := auditPlan{AuditFragment: AuditFragment{Source: source, Kind: kind}}
	if qc == nil || source == "" {
		return p.AuditFragment, true
	}
	p.Uses = make([]AuditTable, 0, len(qc.Selects))
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.SkipRender != qcode.SkipTypeNone {
			// The parent reads the lookup key even when a null value
			// prevents dispatching the remote or cross-database child.
			if sel.ParentID >= 0 && (sel.SkipRender == qcode.SkipTypeDatabaseJoin || sel.SkipRender == qcode.SkipTypeRemote) {
				parent := &qc.Selects[sel.ParentID]
				if parent.SkipRender == qcode.SkipTypeNone && sel.Rel.Right.Col.Name != "" {
					p.column(p.table(parent.Ti.Schema, parent.Ti.Name, nil), &sel.Rel.Right.Col, "join", "", "")
				}
			}
			continue
		}
		path := auditPath(qc, sel, parentPath)
		idx := p.table(sel.Ti.Schema, sel.Ti.Name, path)
		if idx < 0 {
			continue
		}
		if sel.Ti.Database != "" && sel.Ti.Database != source {
			p.partial = true
		}
		// A filter on another root may already have contributed columns.
		if p.Uses[idx].Columns == nil {
			p.Uses[idx].Columns = make([]AuditColumn, 0, min(len(sel.Fields)+1, 128))
		}
		if sel.Rel.Type != sdata.RelNone && sel.Rel.Type != sdata.RelSkip {
			p.relation(&sel.Rel)
		}
		for j := range sel.Joins {
			join := &sel.Joins[j]
			p.relation(&join.Rel)
			p.expression(idx, join.Filter)
		}
		p.expression(idx, sel.Where.Exp)
		for j := range sel.Fields {
			f := &sel.Fields[j]
			if f.SkipRender != qcode.SkipTypeNone {
				continue
			}
			p.field(idx, f)
		}
		for j := range sel.OrderBy {
			p.column(idx, &sel.OrderBy[j].Col, "order", "", "")
		}
		for j := range sel.DistinctOn {
			p.column(idx, &sel.DistinctOn[j], "distinct", "", "")
		}
	}
	for i := range qc.Mutates {
		m := &qc.Mutates[i]
		var path []string
		if m.ParentID < 0 && m.SelID >= 0 && int(m.SelID) < len(qc.Selects) {
			path = auditPath(qc, &qc.Selects[m.SelID], parentPath)
		}
		idx := p.table(m.Ti.Schema, m.Ti.Name, path)
		if idx < 0 {
			continue
		}
		via := "filter"
		if m.WritesTable {
			p.Uses[idx].Mode = "write"
			via = "write"
		}
		for j := range m.Cols {
			p.column(idx, &m.Cols[j].Col, via, "", "")
		}
		for j := range m.RCols {
			p.column(idx, &m.RCols[j].Col, via, "", "")
			p.column(idx, &m.RCols[j].VCol, "join", "", "")
		}
		for j := range m.ConflictCols {
			p.column(idx, &m.ConflictCols[j].Col, "conflict", "", "")
		}
		p.expression(idx, m.Where.Exp)
	}
	return p.AuditFragment, p.partial || len(p.Uses) == 0
}

// A generated cross-database child query has a new root spelling. Restore
// the original path, including the alias on its parent selector.
func auditPath(qc *qcode.QCode, sel *qcode.Select, parentPath []string) []string {
	n := 1
	for id := sel.ParentID; id >= 0; id = qc.Selects[id].ParentID {
		n++
	}
	if parentPath != nil {
		n += len(parentPath) - 1
	}
	path := make([]string, n)
	for {
		if sel.ParentID < 0 && parentPath != nil {
			copy(path, parentPath)
			break
		}
		n--
		path[n] = strings.Clone(sel.FieldName)
		if sel.ParentID < 0 {
			break
		}
		sel = &qc.Selects[sel.ParentID]
	}
	return path
}

func (p *auditPlan) table(schema, name string, path []string) int {
	if name == "" {
		p.partial = true
		return -1
	}
	for i := range p.Uses {
		t := &p.Uses[i]
		if name != t.Table || schema != t.Schema {
			continue
		}
		if path == nil {
			return i
		}
		if t.Path == nil {
			t.Path = path
			return i
		}
		if slices.Equal(t.Path, path) {
			return i
		}
	}
	p.Uses = append(p.Uses, AuditTable{Schema: schema, Table: name, Path: path, Mode: "read"})
	return len(p.Uses) - 1
}

func (p *auditPlan) column(idx int, col *sdata.DBColumn, via, alias, agg string) {
	if col.Name == "" || col.Name == "__gj_id" {
		return
	}
	if col.Database != "" && col.Database != p.Source {
		p.partial = true
		return
	}
	if col.Table != "" && (idx < 0 || p.Uses[idx].Table != col.Table || (col.Schema != "" && p.Uses[idx].Schema != col.Schema)) {
		idx = p.table(col.Schema, col.Table, nil)
	}
	if idx < 0 {
		p.partial = true
		return
	}
	p.columnName(idx, col.Name, via, alias, agg)
}

func (p *auditPlan) columnName(idx int, name, via, alias, agg string) {
	if name == "" {
		p.partial = true
		return
	}
	if alias == name {
		alias = ""
	}
	c := AuditColumn{Name: name, Via: via, As: alias, Aggregate: agg}
	t := &p.Uses[idx]
	// Bound duplicate checks for very wide selections. Keep the table
	// even when the audit cannot describe all its columns.
	if len(t.Columns) >= 512 {
		p.partial = true
		return
	}
	if !slices.Contains(t.Columns, c) {
		c.As = strings.Clone(alias)
		t.Columns = append(t.Columns, c)
	}
}

func (p *auditPlan) relation(rel *sdata.DBRel) error {
	if rel.IsCrossDatabase() || rel.Type == sdata.RelRemote {
		return nil
	}
	l := p.table(rel.Left.Ti.Schema, rel.Left.Ti.Name, nil)
	r := p.table(rel.Right.Ti.Schema, rel.Right.Ti.Name, nil)
	p.column(l, &rel.Left.Col, "join", "", "")
	p.column(r, &rel.Right.Col, "join", "", "")
	for i := range rel.ExtraPairs {
		p.column(l, &rel.ExtraPairs[i].L, "join", "", "")
		p.column(r, &rel.ExtraPairs[i].R, "join", "", "")
	}
	return nil
}

func (p *auditPlan) expression(idx int, exp *qcode.Exp) {
	p.expressionColumns(idx, exp, "", "")
}

func (p *auditPlan) expressionColumns(idx int, exp *qcode.Exp, alias, aggregate string) {
	if exp == nil {
		return
	}
	_ = walkSourceExpression(exp, p.relation, func(e *qcode.Exp) {
		if alias != "" {
			p.column(idx, &e.Left.Col, "expression", alias, aggregate)
			p.column(idx, &e.Right.Col, "expression", alias, aggregate)
			return
		}
		via := "filter"
		if e.Left.Col.Table != "" && e.Right.Col.Table != "" && e.Left.Col.Table != e.Right.Col.Table {
			via = "join"
		}
		p.column(idx, &e.Left.Col, via, "", "")
		p.column(idx, &e.Right.Col, via, "", "")
	})
}

func (p *auditPlan) field(idx int, f *qcode.Field) {
	if f.Func.Name != "" && !isAggregateName(f.Func.Name) || f.Window != nil {
		p.Opaque = true
	}
	if f.Func.Name != "" {
		p.Uses[idx].Functions = true
	}
	agg := ""
	if f.Func.Agg || isAggregateName(f.Func.Name) {
		agg = f.Func.Name
	}
	p.column(idx, &f.Col, "", f.FieldName, agg)
	for i := range f.Args {
		arg := &f.Args[i]
		p.column(idx, &arg.Col, "", f.FieldName, agg)
		p.expressionColumns(idx, arg.Expr, f.FieldName, agg)
	}
	p.expression(idx, f.FieldFilter.Exp)
	if w := f.Window; w != nil {
		for _, name := range w.Partition {
			p.column(idx, &sdata.DBColumn{Name: name}, "partition", "", "")
		}
		for _, o := range w.OrderBy {
			p.column(idx, &sdata.DBColumn{Name: o.Col}, "order", "", "")
		}
	}
}

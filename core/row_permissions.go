package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// RowPermissions describes the currently visible row's write permissions.
// Mutations authorize again at execution time and may require other
// preconditions, such as a current revision or a database constraint.
type RowPermissions struct {
	Visible        bool     `json:"visible"`
	Update         bool     `json:"update"`
	Delete         bool     `json:"delete"`
	EditableFields []string `json:"editable_fields,omitempty"`
}

// InspectRowPermissions evaluates a single ordinary query root selected by
// id against the current read and write policies. The caller controls the
// ordinary selection, but the method returns only row permissions.
func (g *GraphJin) InspectRowPermissions(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig) (RowPermissions, error) {
	engine, err := g.getEngine()
	if err != nil {
		return RowPermissions{}, err
	}
	header, err := graph.FastParseBytes([]byte(query))
	if err != nil {
		return RowPermissions{}, err
	}
	if qcode.GetQTypeByName(header.Operation) != qcode.QTQuery {
		return RowPermissions{}, errors.New("row permissions need a query by id")
	}
	req := engine.newGraphqlReq(rc, qcode.QTQuery, header.Name, []byte(query), vars)
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return RowPermissions{}, err
	}
	return s.inspectRowPermissions(ctx)
}

func (s *gstate) inspectRowPermissions(ctx context.Context) (RowPermissions, error) {
	return s.rowPermissions(ctx, false)
}

// Only the goal planner can consider the protected column, and only after
// compiling the registered transition through checkStateWrites.
func (s *gstate) rowPermissions(ctx context.Context, transition bool) (RowPermissions, error) {
	engine := s.gj
	op, err := s.parsedOperation()
	if err != nil {
		return RowPermissions{}, err
	}
	var roots []graph.Field
	for _, f := range op.Fields {
		if f.ParentID == -1 {
			roots = append(roots, f)
		}
	}
	if len(roots) != 1 || len(roots[0].Args) != 1 || roots[0].Args[0].Name != "id" {
		return RowPermissions{}, errors.New("row permissions need one table selected by id")
	}
	ctx = WithoutDataCache(ctx)
	if err := s.compileAndAuthorize(ctx); err != nil {
		return RowPermissions{}, err
	}
	db, qc := s.getTargetDBCtx(), s.qcode()
	if db == nil || qc == nil || qc.Remotes != 0 || countDatabaseJoins(qc) != 0 || len(qc.Selects) != 1 ||
		qc.Selects[0].Ti.Type != "" || db.db == nil || db.nano != nil {
		return RowPermissions{}, errors.New("row permissions need a flat database table selection")
	}
	root := qc.Selects[qc.Roots[0]]
	if !root.Singular || root.GlobalAgg || root.GroupCols {
		return RowPermissions{}, errors.New("row permissions need scalar fields from one row")
	}
	s.setDefaultVars()
	read := func() (bool, error) {
		if err := s.execute(ctx); err != nil {
			return false, err
		}
		if len(s.data) == 0 {
			return false, nil
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(s.data, &fields); err != nil {
			return false, err
		}
		data := bytes.TrimSpace(fields[root.FieldName])
		if len(data) == 0 || bytes.Equal(data, []byte("null")) || bytes.Equal(data, []byte("[]")) {
			return false, nil
		}
		return true, nil
	}
	visible, err := read()
	if !visible || err != nil {
		return RowPermissions{}, err
	}
	p := RowPermissions{Visible: true}
	if engine.conf.Resolved.Databases[db.name].ReadOnly || !SourceAccessAllowed(ctx, db.name, true) ||
		engine.tableReadOnly(db.name, root.Ti.Schema, root.Ti.Name) {
		if !SourceAccessStillCurrent(ctx) {
			return RowPermissions{}, errUnavailableSourceTable
		}
		return p, nil
	}
	probe := func(permission qcode.RowWritePermission) (bool, error) {
		if !permission.Allowed {
			return false, nil
		}
		if permission.Filter == nil || permission.Filter.Op == qcode.OpNop {
			return true, nil
		}
		next := *qc
		next.Selects = slices.Clone(qc.Selects)
		qcode.AddRowWriteFilter(&next.Selects[next.Roots[0]], permission.Filter)
		if err := engine.checkRequestSources(ctx, db.name, &next); err != nil {
			return false, err
		}
		md, sql, err := db.psqlCompiler.CompileEx(&next)
		if err != nil {
			return false, err
		}
		s.cs.st.sql, s.cs.st.md, s.cs.st.qc = string(sql), md, &next
		return read()
	}
	update := db.qcodeCompiler.RowWritePermission(root, s.role, qcode.QTUpdate)
	if policy, ok := engine.stateMachines[stateTarget{db.name, root.Ti.Schema, root.Ti.Name}]; ok && !transition {
		update.Columns = slices.DeleteFunc(update.Columns, func(name string) bool { return name == policy.column })
		update.Allowed = update.Allowed && len(update.Columns) != 0
	}
	p.Update, err = probe(update)
	if err != nil {
		return RowPermissions{}, err
	}
	if p.Update {
		p.EditableFields = update.Columns
	}
	p.Delete, err = probe(db.qcodeCompiler.RowWritePermission(root, s.role, qcode.QTDelete))
	if err != nil {
		return RowPermissions{}, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return RowPermissions{}, errUnavailableSourceTable
	}
	return p, nil
}

package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// ValidateGoalDocument checks the shape and known bindings of a goal without
// a database. Unbound variables are checked when the document runs. Passing
// validation grants no access and says nothing about the existence of a route.
func ValidateGoalDocument(doc Document, bound map[string]json.RawMessage) error {
	op := graph.Unwrap(doc)
	if !doc.IsQuery() {
		return errors.New("expected a query with @goal")
	}
	s := gstate{r: GraphqlReq{document: op, name: op.Name, operation: qcode.QTQuery}, vmap: bound}
	d, err := s.dataDirectives()
	if err != nil {
		return err
	}
	if !d.goal {
		return errors.New("expected a query with @goal")
	}
	_, err = s.goalRows(nil, true)
	return err
}

// ResolveGoalTargets returns the caller-visible source, schema and table of
// each root in document order, including implicit routes. It reads no target
// rows. Callers must still plan with current access and all variable values.
func (g *GraphJin) ResolveGoalTargets(ctx context.Context, doc Document) ([]ActionTarget, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	req, err := gj.documentRequest(doc, nil, nil)
	if err != nil {
		return nil, err
	}
	s, err := newGState(ctx, gj, req)
	if err != nil {
		return nil, err
	}
	d, err := s.dataDirectives()
	if err != nil {
		return nil, err
	}
	if !d.goal {
		return nil, errors.New("expected a query with @goal")
	}
	return s.prepareGoal(ctx, d)
}

func (s *gstate) prepareGoal(ctx context.Context, d dataDirectives) ([]ActionTarget, error) {
	ctx, cancel, err := d.goalContext(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	if ctx.Value(reportSourceKey{}) != nil || s.management || s.trustedReservedRole {
		return nil, errors.New("goals require a data request")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.authorizeDataRole(ctx); err != nil {
		return nil, err
	}
	rows, err := s.goalRows(&metadataVisibility{s.gj, ctx, s.role, true}, true)
	if err != nil {
		return nil, err
	}
	out := make([]ActionTarget, len(rows))
	for i, r := range rows {
		out[i] = ActionTarget{Source: r.db.name, Schema: r.table.Schema, Table: r.table.Name}
	}
	if !SourceAccessStillCurrent(ctx) {
		return nil, errGoalRow
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// The builder can check syntax without schema information. Preparation
// also checks visible columns. Execution resolves every value afresh.
func (s *gstate) goalRows(vis *metadataVisibility, partial bool) ([]*goalRow, error) {
	var rows []*goalRow
	fields := s.r.document.Fields
	if len(fields) == 0 || len(fields) > maxGoalRows {
		return nil, errGoalSize
	}
	byName := map[string]*goalRow{}
	for _, f := range fields {
		row, err := s.goalTarget(f, vis, partial)
		if err != nil {
			return nil, err
		}
		if byName[row.name] != nil {
			return nil, errors.New("use unique goal aliases")
		}
		byName[row.name] = row
		rows = append(rows, row)
	}
	for _, r := range rows {
		seen := map[string]bool{}
		for p := r; p.after != ""; p = byName[p.after] {
			if seen[p.name] || byName[p.after] == nil {
				return nil, errors.New("goal after requires an acyclic reference to another target")
			}
			seen[p.name] = true
		}
	}
	return rows, nil
}

func (s *gstate) resolveGoalTable(f graph.Field, r *goalRow, vis metadataVisibility, source, schema string) error {
	db, ok := s.gj.GetDatabase(source)
	if !ok || !db.supportsGoals() || !SourceAccessAllowed(vis.ctx, source, false) {
		return errGoalRow
	}
	table, err := db.schema.Find(schema, f.Name)
	if err != nil || table.Name != f.Name || schema != "" && table.Schema != schema || table.Type != "" || len(table.PrimaryCols) != 1 || !vis.table(source, table) ||
		!vis.column(source, table, table.PrimaryCols[0]) || strings.HasPrefix(strings.ToLower(f.Name), "gj_") {
		return errGoalRow
	}
	if h := s.gj.managedMutationHandlers[source]; h != nil && slices.ContainsFunc(h.ManagedMutationTables(), func(t string) bool { return strings.EqualFold(t, f.Name) }) {
		return errGoalRow
	}
	r.db, r.table = db, table
	if !r.readable(vis, table.PrimaryCols[0].Name) {
		return errGoalRow
	}
	return nil
}

func (s *gstate) goalTarget(f graph.Field, vis *metadataVisibility, partial bool) (*goalRow, error) {
	if f.ParentID != -1 || len(f.Children) != 0 || f.Type != 0 || !graph.ValidName(f.Name) {
		return nil, errors.New("goals require flat table roots with id and want, without a selection")
	}
	r := &goalRow{name: f.Alias}
	if r.name == "" {
		r.name = f.Name
	}
	source, schema, ok := s.goalLocation(f)
	if !ok {
		return nil, errGoalRow
	}
	if vis != nil {
		if err := s.resolveGoalTable(f, r, *vis, source, schema); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	for _, arg := range f.Args {
		if seen[arg.Name] {
			return nil, errors.New("duplicate goal argument")
		}
		seen[arg.Name] = true
		switch arg.Name {
		case "want":
			want, err := s.goalWant(arg.Val, partial)
			if err != nil {
				return nil, err
			}
			for field := range want {
				if !graph.ValidName(field) || vis != nil && (!r.readable(*vis, field) || field == r.table.PrimaryCols[0].Name) {
					return nil, errGoalRow
				}
			}
			r.want = want
		case "id", "after":
			value, err := s.goalValue(arg.Val, partial)
			if err != nil {
				return nil, err
			}
			if value == nil {
				continue
			}
			if arg.Name == "id" {
				r.id = goalScalar(value)
				if len(r.id) == 0 || string(r.id) == "true" || string(r.id) == "false" {
					return nil, errGoalRow
				}
			} else if json.Unmarshal(value, &r.after) != nil || !graph.ValidName(r.after) {
				return nil, errors.New("after requires one target alias")
			}
		default:
			return nil, errors.New("goal accepts only id, want and after")
		}
	}
	if !seen["id"] || !seen["want"] {
		return nil, errors.New("goal requires id and want")
	}
	return r, nil
}

// Only an unresolved variable may be absent at preparation. An explicit
// null is always a value and fails the scalar check.
func (s *gstate) goalValue(n *graph.Node, partial bool) (json.RawMessage, error) {
	if partial && n.Type == graph.NodeVar {
		if _, ok := s.vmap[n.Val]; !ok && !slices.ContainsFunc(s.r.document.VarDef, func(v graph.VarDef) bool { return v.Name == n.Val && v.Val != nil }) {
			return nil, nil
		}
	}
	return s.actionValue(n, false)
}

func (s *gstate) goalWant(n *graph.Node, partial bool) (goalValues, error) {
	var want goalValues
	if n.Type == graph.NodeObj {
		want = make(goalValues, len(n.Children))
		for _, child := range n.Children {
			if _, dup := want[child.Name]; dup {
				return nil, errors.New("duplicate goal field")
			}
			v, err := s.goalValue(child, partial)
			if err != nil {
				return nil, err
			}
			want[child.Name] = v
		}
	} else {
		raw, err := s.goalValue(n, partial)
		if err != nil || raw == nil {
			return nil, err
		}
		if json.Unmarshal(raw, &want) != nil {
			return nil, errors.New("want requires a nonempty scalar object")
		}
	}
	if len(want) == 0 || len(want) > maxGoalFields {
		return nil, errors.New("want requires a nonempty scalar object")
	}
	for field, v := range want {
		if v == nil && partial {
			continue
		}
		if want[field] = goalScalar(v); want[field] == nil {
			return nil, errors.New("want requires non-null scalar values")
		}
	}
	return want, nil
}

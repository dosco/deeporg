package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// Only complete, caller-visible, single-row assignments are modeled. In
// particular, never infer an effect from an action name or a description.
func (s *gstate) discoverGoalActions(ctx context.Context, r *goalRow, vis metadataVisibility, visible []ActionInfo) error {
	fields := maps.Clone(r.want)
	fields[r.table.PrimaryCols[0].Name] = nil
	policy := goalPolicyFrom(ctx)
	for _, info := range visible {
		if !policy.permits(info.Name) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		a := s.inferGoalAction(ctx, r, vis, s.gj.actions[info.Name])
		if a == nil {
			continue
		}
		r.candidates = append(r.candidates, a)
		if len(r.candidates) > maxGoalActions {
			return errGoalSize
		}
	}
	r.relevantActions()
	for _, a := range r.candidates {
		maps.Copy(fields, a.guards)
		maps.Copy(fields, a.effects)
		if len(fields) > maxGoalFields {
			return errGoalSize
		}
	}
	if err := r.buildGoalRead(fields); err != nil {
		return err
	}
	var err error
	r.current, err = s.readGoalRow(ctx, r, nil)
	if err != nil {
		return err
	}
	for col := range fields {
		if r.current[col] == nil {
			return errGoalRow
		}
	}
	if len(r.candidates) == 0 {
		return nil
	}
	return s.filterGoalPermissions(ctx, r)
}

func (s *gstate) filterGoalPermissions(ctx context.Context, r *goalRow) error {
	req, err := s.gj.documentRequest(r.read, r.vars, s.r.requestconfig)
	if err != nil {
		return err
	}
	probe, err := newGState(ctx, s.gj, req)
	if err != nil {
		return err
	}
	permission, err := probe.rowPermissions(ctx, true)
	if err != nil {
		return err
	}
	r.candidates = slices.DeleteFunc(r.candidates, func(a *goalAction) bool {
		if !permission.Update || r.violatesFact(a) {
			return true
		}
		for field := range a.effects {
			if !slices.Contains(permission.EditableFields, field) {
				return true
			}
		}
		return false
	})
	return nil
}

func (r *goalRow) buildGoalRead(fields goalValues) error {
	// Construct a fresh flat projection using only validated physical names.
	// No user selection, expression, relationship or arbitrary predicate is
	// forwarded into a planning read. The ID always remains a variable.
	dirs := dataTableLocation(r.db.name, r.table.Schema)
	doc, err := ParseDocument("query { target: " + r.table.Name + "(id:$goal_id)" + dirs + " { " + strings.Join(slices.Sorted(maps.Keys(fields)), " ") + " } }")
	if err != nil {
		return errGoalRow
	}
	r.read = doc
	r.vars, _ = json.Marshal(goalValues{"goal_id": r.id})
	return nil
}

// Work backwards from desired assignments through the equality guards of
// every possible producer. An unrelated edit should neither enlarge the
// search nor invalidate a pending review. Keep all alternatives for cost
// comparison, including zero-cost cycles.
func (r *goalRow) relevantActions() {
	type fact struct{ field, value string }
	producers := map[fact][]*goalAction{}
	for _, a := range r.candidates {
		for k, v := range a.effects {
			f := fact{k, string(v)}
			producers[f] = append(producers[f], a)
		}
	}
	keep := map[*goalAction]bool{}
	var need func(goalValues)
	need = func(values goalValues) {
		for k, v := range values {
			for _, producer := range producers[fact{k, string(v)}] {
				if !keep[producer] {
					keep[producer] = true
					need(producer.guards)
				}
			}
		}
	}
	need(r.want)
	r.candidates = slices.DeleteFunc(r.candidates, func(a *goalAction) bool { return !keep[a] })
}

func (s *gstate) readGoalRow(ctx context.Context, r *goalRow, tx *sql.Tx) (goalValues, error) {
	req, err := s.gj.documentRequest(r.read, r.vars, &RequestConfig{Tx: tx, ns: &s.r.namespace})
	if err != nil {
		return nil, err
	}
	res, err := s.gj.queryWithResult(WithoutDataCache(ctx), req)
	if err != nil {
		return nil, err
	}
	var result struct {
		Target goalValues `json:"target"`
	}
	if res.role != s.role || len(res.Errors) != 0 || json.Unmarshal(res.Data, &result) != nil || result.Target == nil {
		return nil, errGoalRow
	}
	for field, raw := range result.Target {
		if string(raw) == "null" {
			continue
		}
		v := goalScalar(raw)
		if v == nil {
			return nil, errGoalRow
		}
		result.Target[field] = v
	}
	return result.Target, nil
}

func (s *gstate) inferGoalAction(ctx context.Context, r *goalRow, vis metadataVisibility, reg registeredAction) *goalAction {
	op := graph.Unwrap(reg.spec.Document)
	if reg.roots != 1 || len(op.Directives) != 0 || len(reg.spec.Checks) != 0 || len(reg.spec.Compensations) != 0 || len(op.Fields) == 0 {
		return nil
	}
	f := op.Fields[0]
	source, schema, ok := s.goalLocation(f)
	if !ok || source != r.db.name || f.Name != r.table.Name || f.ParentID != -1 {
		return nil
	}
	t, err := r.db.schema.Find(schema, f.Name)
	if err != nil || t.Schema != r.table.Schema || t.Name != r.table.Name {
		return nil
	}
	for _, col := range op.Fields[1:] {
		if col.ParentID != f.ID || len(col.Directives) != 0 || len(col.Args) != 0 || !r.readable(vis, col.Name) {
			return nil
		}
	}
	args := map[string]*graph.Node{}
	for _, arg := range f.Args {
		switch arg.Name {
		case "id", "where", "require", "require_one", "update":
		default:
			return nil
		}
		if args[arg.Name] != nil {
			return nil
		}
		args[arg.Name] = arg.Val
	}
	id, patch := args["id"], args["update"]
	if where := args["where"]; where != nil {
		if id != nil {
			return nil
		}
		id = goalWhereKey(where, r.table.PrimaryCols[0].Name)
	}
	if id == nil || patch == nil {
		return nil
	}
	bindings := make(goalValues, len(reg.fixed)+len(reg.params))
	maps.Copy(bindings, reg.fixed)
	if id.Type == graph.NodeVar && reg.params[id.Val] {
		bindings[id.Val] = r.id
	}
	// Resolve public inputs only from the ID and named desired assignments.
	// A public patch object or a parameter in a guard is never guessed.
	if patch.Type == graph.NodeObj {
		for _, v := range patch.Children {
			if v.Type == graph.NodeVar && reg.params[v.Val] {
				value := r.want[v.Name]
				if value == nil || bindings[v.Val] != nil && string(bindings[v.Val]) != string(value) {
					return nil
				}
				bindings[v.Val] = value
			}
		}
	}
	for _, param := range reg.spec.Arguments {
		if bindings[param] == nil {
			return nil
		}
	}
	bound := gstate{vmap: bindings, r: GraphqlReq{document: op}}
	key, err := bound.actionValue(id, false)
	if err != nil || string(goalScalar(key)) != string(r.id) {
		return nil
	}
	if patch.Type != graph.NodeObj && (patch.Type != graph.NodeVar || reg.fixed[patch.Val] == nil) {
		return nil
	}
	raw, err := bound.actionValue(patch, false)
	a := &goalAction{row: r, action: reg, guards: make(goalValues)}
	if err != nil || json.Unmarshal(raw, &a.effects) != nil || len(a.effects) == 0 {
		return nil
	}
	for col, v := range a.effects {
		if !r.readable(vis, col) || col == r.table.PrimaryCols[0].Name {
			return nil
		}
		if a.effects[col] = goalScalar(v); a.effects[col] == nil {
			return nil
		}
	}
	if req := args["require"]; req != nil {
		guard, err := bound.actionValue(req, false)
		if err != nil || !goalEqualities(guard, a.guards) {
			return nil
		}
		for col := range a.guards {
			if !r.readable(vis, col) {
				return nil
			}
		}
	}
	a.variables, err = json.Marshal(bindings)
	if err != nil {
		return nil
	}
	// Validate the real compiler output as well as the AST. A policy preset,
	// extra write or remote selection would invalidate the inferred effect.
	req, err := s.gj.documentRequest(reg.spec.Document, a.variables, s.r.requestconfig)
	if err != nil {
		return nil
	}
	probe, err := newGState(ctx, s.gj, req)
	if err != nil || probe.routeOperation() != nil || probe.multiDB || probe.getTargetDBCtx() != r.db {
		return nil
	}
	if reg.transition != nil {
		ctx = context.WithValue(ctx, stateTransitionKey{}, reg.transition)
	}
	if probe.compileAndAuthorize(ctx) != nil || probe.role != s.role || probe.readOnlyDatabaseMutationError(true) != nil {
		return nil
	}
	if _, blocked := probe.readOnlyMutationRoot(); blocked {
		return nil
	}
	qc := probe.qcode()
	if qc == nil || len(qc.Mutates) != 1 || qc.Revision != nil || qc.Remotes != 0 || countDatabaseJoins(qc) != 0 || len(qc.Selects) != 1 {
		return nil
	}
	m := qc.Mutates[0]
	if m.Type != qcode.MTUpdate || m.Ti.Name != r.table.Name || m.Ti.Schema != r.table.Schema || len(m.RCols) != 0 {
		return nil
	}
	if args["where"] != nil && !probe.goalKeyMatches(ctx, qc.Selects[0].Where.Exp, r) {
		return nil
	}
	writes := 0
	for _, col := range m.Cols {
		name := col.Col.Name
		if col.Set {
			// Account/owner policies reassert the caller's identity. Treat
			// them as guards only if the row already has that exact value.
			if !r.readable(vis, name) || a.effects[name] != nil {
				return nil
			}
			var identity any
			switch col.Value {
			case "$account_id":
				identity, _ = identityContextVar(ctx, "account_id")
			case "$user_id":
				identity = ctx.Value(UserIDKey)
			default:
				return nil
			}
			value, _ := json.Marshal(identity)
			v := goalScalar(value)
			if v == nil || a.guards[name] != nil && !sameGoalValue(a.guards[name], v) {
				return nil
			}
			a.guards[name] = v
			continue
		}
		if a.effects[name] == nil {
			return nil
		}
		writes++
	}
	if writes != len(a.effects) {
		return nil
	}
	return a
}

// A where clause can supply the action's key only when it consists entirely
// of {primaryKey: {eq: value}}. Keep any business guards in require. Inspect
// the children, including duplicates, before binding public action arguments.
func goalWhereKey(where *graph.Node, pk string) *graph.Node {
	if where.Type != graph.NodeObj || len(where.Children) != 1 {
		return nil
	}
	col := where.Children[0]
	if col.Name != pk || col.Type != graph.NodeObj || len(col.Children) != 1 {
		return nil
	}
	eq := col.Children[0]
	if eq.Name != "eq" {
		return nil
	}
	switch eq.Type {
	case graph.NodeVar, graph.NodeStr, graph.NodeNum:
		return eq
	}
	return nil
}

// The compiled predicate must still constrain the same key. Policies can
// add conjuncts. An equality inside an OR, join or expression proves nothing
// about the set of rows written by the entire update.
func (s *gstate) goalKeyMatches(ctx context.Context, ex *qcode.Exp, r *goalRow) bool {
	if ex == nil || len(ex.Joins) != 0 {
		return false
	}
	if ex.Op == qcode.OpAnd {
		return slices.ContainsFunc(ex.Children, func(c *qcode.Exp) bool { return s.goalKeyMatches(ctx, c, r) })
	}
	if ex.LeftExpr != nil || ex.Left.Col.Name != r.table.PrimaryCols[0].Name {
		return false
	}
	match := make(map[string]string, 1)
	return s.rowEqualityFilter(ctx, ex, r.table.Name, match) == nil && match[ex.Left.Col.Name] == string(r.id)
}

// Only positive conjunctions of exact guards can be evaluated on projected
// scalar values. Reject the entire candidate on any unmodeled predicate.
func goalEqualities(raw json.RawMessage, out goalValues) bool {
	var terms goalValues
	if json.Unmarshal(raw, &terms) != nil || len(terms) == 0 {
		return false
	}
	for name, term := range terms {
		if name == "and" {
			var group []json.RawMessage
			if json.Unmarshal(term, &group) != nil || len(group) == 0 {
				return false
			}
			for _, nested := range group {
				if !goalEqualities(nested, out) {
					return false
				}
			}
			continue
		}
		var op goalValues
		if json.Unmarshal(term, &op) != nil || len(op) != 1 || out[name] != nil {
			return false
		}
		out[name] = goalScalar(op["eq"])
		if out[name] == nil {
			return false
		}
	}
	return true
}

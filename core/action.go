package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// Action registers a named mutation and its public argument names. The
// document determines the output and runs with the current caller's access.
type Action struct {
	Name        string
	Description string
	Arguments   []string
	Document    Document
	Variables   json.RawMessage
	Checks      []MutationCheck
	// ReservedRole restricts an internal action to a role verified by the
	// host's reserved role authorizer and excludes it from discovery.
	ReservedRole string
	// Compensations maps each root alias of a recoverable action to a guarded
	// mutation on that root's source. The mutations use the action inputs.
	Compensations map[string]CompensatingMutation
}

type registeredAction struct {
	spec       Action
	roots      int
	params     map[string]bool
	fixed      map[string]json.RawMessage
	transition *authorizedStateTransition
	goalCost   int
	generation string
}

// OptionSetAction accepts the result of an action builder. Construction
// errors fail initialization, including when rebuilding a staged engine.
func OptionSetAction(action Action, err error) Option {
	if err != nil {
		return func(*graphjinEngine) error { return err }
	}
	return OptionSetActions(action)
}

// OptionSetActions registers immutable, application-owned mutation documents.
func OptionSetActions(actions ...Action) Option {
	snapshot := slices.Clone(actions)
	for i := range snapshot {
		snapshot[i].Arguments = slices.Clone(snapshot[i].Arguments)
		snapshot[i].Checks = slices.Clone(snapshot[i].Checks)
		snapshot[i].Variables = slices.Clone(snapshot[i].Variables)
		snapshot[i].Compensations = maps.Clone(snapshot[i].Compensations)
		for name, undo := range snapshot[i].Compensations {
			undo.Variables = slices.Clone(undo.Variables)
			snapshot[i].Compensations[name] = undo
		}
	}
	return func(e *graphjinEngine) error {
		if e.actions == nil {
			e.actions = make(map[string]registeredAction, len(snapshot))
		}
		for _, spec := range snapshot {
			op := graph.Unwrap(spec.Document)
			if !graph.ValidName(spec.Name) || strings.HasPrefix(spec.Name, "__") ||
				op == nil || op.Type != graph.OpMutate || op.Name == "IntrospectionQuery" {
				return fmt.Errorf("action %q needs a public name and mutation document", spec.Name)
			}
			if spec.ReservedRole != "" && !isReservedRoleName(spec.ReservedRole) {
				return fmt.Errorf("action %q requires a reserved role", spec.Name)
			}
			if _, exists := e.actions[spec.Name]; exists {
				return fmt.Errorf("duplicate action %q", spec.Name)
			}
			fixed := make(map[string]json.RawMessage)
			if len(spec.Variables) != 0 {
				if err := json.Unmarshal(spec.Variables, &fixed); err != nil {
					return fmt.Errorf("action %q variables: %w", spec.Name, err)
				}
			}
			isAtomic, recoverable := false, false
			for _, dir := range op.Directives {
				switch dir.Name {
				case "atomic":
					isAtomic = true
				case "recover":
					recoverable = true
				case "action":
					return fmt.Errorf("action %q cannot invoke another action", spec.Name)
				}
			}
			roots := 0
			for _, f := range op.Fields {
				if f.ParentID == -1 {
					roots++
				}
			}
			if roots == 0 || roots > 1 && !isAtomic && !recoverable {
				return fmt.Errorf("action %q requires @atomic or @recover for multiple roots", spec.Name)
			}
			if err := validateCompensations(spec, op, recoverable, roots); err != nil {
				return err
			}
			if err := validateActionChecks(spec, isAtomic); err != nil {
				return fmt.Errorf("action %q: %w", spec.Name, err)
			}
			params := make(map[string]bool, len(spec.Arguments))
			for _, name := range spec.Arguments {
				if _, exists := fixed[name]; !graph.ValidName(name) || params[name] || exists {
					return fmt.Errorf("invalid, repeated or fixed argument %q on action %q", name, spec.Name)
				}
				params[name] = true
			}
			e.actions[spec.Name] = registeredAction{spec: spec, roots: roots, params: params, fixed: fixed, goalCost: 1, generation: rand.Text()}
		}
		return nil
	}
}

// RunAction invokes a registered action with JSON arguments, using the
// same validation and result shape as a GraphQL mutation with @action.
func (g *GraphJin) RunAction(ctx context.Context, name string, args map[string]json.RawMessage, rc *RequestConfig) (*Result, error) {
	if !graph.ValidName(name) {
		return nil, errors.New("invalid action name")
	}
	names := slices.Sorted(maps.Keys(args))
	var query strings.Builder
	query.WriteString("mutation @action { " + name)
	if len(names) != 0 {
		query.WriteByte('(')
		for i, arg := range names {
			if !graph.ValidName(arg) {
				return nil, errors.New("invalid action argument name")
			}
			if i > 0 {
				query.WriteString(", ")
			}
			query.WriteString(arg + ": $" + arg)
		}
		query.WriteByte(')')
	}
	query.WriteString(" }")
	vars, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return g.GraphQL(ctx, query.String(), vars, rc)
}

func (s *gstate) runAction(ctx context.Context, maxRoots int) error {
	op := s.r.document
	if len(op.Fields) != 1 || len(op.Directives) != 0 || op.Fields[0].ParentID != -1 || len(op.Fields[0].Directives) != 0 {
		return errors.New("@action needs a single named mutation field and its arguments")
	}
	if s.tx() != nil || s.r.requestconfig != nil && len(s.r.requestconfig.Vars) != 0 ||
		ctx.Value(reportSourceKey{}) != nil || ctx.Value(operationJournalKey{}) != nil {
		return errors.New("@action requires its own bound request")
	}
	f := op.Fields[0]
	action, ok := s.gj.actions[f.Name]
	if !ok || action.spec.ReservedRole != "" && (!s.trustedReservedRole || s.role != action.spec.ReservedRole) {
		return fmt.Errorf("unknown action %q", f.Name)
	}
	if maxRoots > 0 && action.roots > maxRoots {
		return fmt.Errorf("action %q has %d roots and exceeds @budget max_roots: %d", f.Name, action.roots, maxRoots)
	}
	vars := make(map[string]json.RawMessage, len(action.fixed)+len(action.params))
	maps.Copy(vars, action.fixed)
	for _, arg := range f.Args {
		if !action.params[arg.Name] || vars[arg.Name] != nil {
			return fmt.Errorf("unexpected or duplicate argument %q on action %q", arg.Name, f.Name)
		}
		raw, err := s.actionValue(arg.Val, false)
		if err != nil {
			return fmt.Errorf("action argument %s: %w", arg.Name, err)
		}
		if action.transition != nil && arg.Name != "id" && len(raw) > 0 && (raw[0] == '{' || raw[0] == '[') {
			return fmt.Errorf("transition argument %q requires a scalar", arg.Name)
		}
		vars[arg.Name] = raw
	}
	for _, name := range action.spec.Arguments {
		if vars[name] == nil || string(vars[name]) == "null" {
			return fmt.Errorf("missing argument %q on action %q", name, f.Name)
		}
	}
	raw, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	req, err := s.gj.documentRequest(action.spec.Document, raw, s.r.requestconfig)
	if err != nil {
		return err
	}
	if len(action.spec.Checks) != 0 {
		ctx = context.WithValue(ctx, actionChecksKey{}, action.spec.Checks)
	}
	if action.transition != nil {
		ctx = context.WithValue(ctx, stateTransitionKey{}, action.transition)
	}
	if len(action.spec.Compensations) != 0 {
		ctx = context.WithValue(ctx, actionCompensationsKey{}, action.spec.Compensations)
	}
	res, err := s.gj.queryWithResult(ctx, req)
	s.dataExtensions = res.Extensions
	s.role = res.role
	if res.Extensions != nil {
		s.sourceWrites = res.Extensions.SourceWrites
	}
	if err != nil || len(res.Data) == 0 {
		return err
	}
	name := f.Alias
	if name == "" {
		name = f.Name
	}
	s.data, err = json.Marshal(map[string]json.RawMessage{name: res.Data})
	s.dhash = sha256.Sum256(s.data)
	return err
}

func (s *gstate) actionValue(n *graph.Node, constant bool) (json.RawMessage, error) {
	switch n.Type {
	case graph.NodeVar:
		if constant {
			return nil, errors.New("action argument defaults must be constant")
		}
		if raw, ok := s.vmap[n.Val]; ok {
			return raw, nil
		}
		for _, def := range s.r.document.VarDef {
			if def.Name == n.Val && def.Val != nil && def.Val.Type != graph.NodeVar {
				return s.actionValue(def.Val, true)
			}
		}
		return nil, fmt.Errorf("missing variable $%s", n.Val)
	case graph.NodeObj:
		out := make(map[string]json.RawMessage, len(n.Children))
		for _, child := range n.Children {
			if out[child.Name] != nil {
				return nil, fmt.Errorf("duplicate input field %q", child.Name)
			}
			raw, err := s.actionValue(child, constant)
			if err != nil {
				return nil, err
			}
			out[child.Name] = raw
		}
		return json.Marshal(out)
	case graph.NodeList:
		out := make([]json.RawMessage, 0, len(n.Children))
		for _, child := range n.Children {
			raw, err := s.actionValue(child, constant)
			if err != nil {
				return nil, err
			}
			out = append(out, raw)
		}
		return json.Marshal(out)
	case graph.NodeNum, graph.NodeBool:
		return json.RawMessage(n.Val), nil
	case graph.NodeLabel:
		if n.Val == "null" {
			return json.RawMessage("null"), nil
		}
		fallthrough
	case graph.NodeStr:
		return json.Marshal(n.Val)
	default:
		return nil, errors.New("invalid action input")
	}
}

// ActionInfo is the public signature of a registered mutation. The action
// performs its own authorization and checks at execution time.
type ActionInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Arguments   []string       `json:"arguments,omitempty"`
	Targets     []ActionTarget `json:"targets,omitempty"`
}

// ActionTarget identifies a visible root of a registered action.
type ActionTarget struct {
	Source string `json:"source"`
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table"`
}

// Actions returns signatures whose target roots are visible to the caller.
func (g *GraphJin) Actions(ctx context.Context) ([]ActionInfo, error) {
	engine, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	return engine.visibleActions(ctx, engine.metadataVisibility(ctx)), nil
}

func (e *graphjinEngine) visibleActions(ctx context.Context, vis metadataVisibility) []ActionInfo {
	if !vis.allowed || !SourceAccessStillCurrent(ctx) {
		return nil
	}
	var out []ActionInfo
	for _, name := range slices.Sorted(maps.Keys(e.actions)) {
		a := e.actions[name].spec
		if a.ReservedRole != "" {
			continue
		}
		req, err := e.documentRequest(a.Document, nil, nil)
		if err != nil {
			continue
		}
		s, err := newGState(ctx, e, req)
		if err != nil || s.routeOperation() != nil || s.multiDB {
			continue
		}
		db := s.getTargetDBCtx()
		if db == nil || db.schema == nil || !SourceAccessAllowed(ctx, db.name, true) {
			continue
		}
		visible := true
		var targets []ActionTarget
		for _, root := range req.document.Fields {
			if root.ParentID != -1 {
				continue
			}
			schema := ""
			for _, dir := range root.Directives {
				if dir.Name == "schema" && len(dir.Args) == 1 && dir.Args[0].Val.Type == graph.NodeStr {
					schema = dir.Args[0].Val.Val
				}
			}
			t, err := db.schema.Find(schema, root.Name)
			if err != nil || !vis.table(db.name, t) {
				visible = false
				break
			}
			targets = append(targets, ActionTarget{Source: db.name, Schema: t.Schema, Table: t.Name})
		}
		if visible {
			out = append(out, ActionInfo{Name: name, Description: a.Description, Arguments: slices.Clone(a.Arguments), Targets: targets})
		}
	}
	return out
}

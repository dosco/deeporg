package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/planner"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// GoalPlan is a read-only proposal. Its fingerprint identifies reviewed inputs,
// never a credential. Only a trusted host can decide to apply a reviewed plan.
type GoalPlan struct {
	Status      string     `json:"status"`
	Cost        int        `json:"cost"`
	States      int        `json:"states"`
	Steps       []GoalStep `json:"steps"`
	Fingerprint string     `json:"fingerprint,omitempty"`
}

// GoalStep describes a single registered action on a visible primary key.
type GoalStep struct {
	Target string                     `json:"target"`
	Source string                     `json:"source"`
	Schema string                     `json:"schema,omitempty"`
	Table  string                     `json:"table"`
	ID     json.RawMessage            `json:"id"`
	Action string                     `json:"action"`
	Before map[string]json.RawMessage `json:"before"`
	After  map[string]json.RawMessage `json:"after"`
	Cost   int                        `json:"cost"`
}

// OptionSetGoalCosts assigns trusted nonnegative step costs after registering
// the named actions. Omitted actions cost one. Costs never confer access.
func OptionSetGoalCosts(costs map[string]int) Option {
	costs = maps.Clone(costs)
	return func(e *graphjinEngine) error {
		for _, name := range slices.Sorted(maps.Keys(costs)) {
			a, ok := e.actions[name]
			if !ok || costs[name] < 0 {
				return fmt.Errorf("goal cost needs a registered action and nonnegative cost for %q", name)
			}
			a.goalCost = costs[name]
			e.actions[name] = a
		}
		return nil
	}
}

const (
	maxGoalRows    = 16
	maxGoalFields  = 128
	maxGoalActions = 128
	maxGoalSteps   = 32
	maxGoalStates  = 4096
)

var errGoalRow = errors.New("goal requires a visible SQL row with readable scalar fields")
var errGoalSize = errors.New("goal exceeds the row, field or action limit")

// GoalTargets lists requested root tables for client-side discovery checks.
// It performs no authorization. PlanGoal validates the document and inputs.
func GoalTargets(query string) ([]string, error) {
	doc, err := ParseDocument(query)
	if err != nil {
		return nil, err
	}
	op := graph.Unwrap(doc)
	if !doc.IsQuery() || !slices.ContainsFunc(op.Directives, func(d graph.Directive) bool { return d.Name == "goal" }) {
		return nil, errors.New("expected a query with @goal")
	}
	var names []string
	for _, f := range op.Fields {
		if f.ParentID == -1 {
			names = append(names, f.Name)
		}
	}
	return names, nil
}

type goalValues = map[string]json.RawMessage
type goalRow struct {
	name, after   string
	id            json.RawMessage
	db            *dbContext
	table         sdata.DBTable
	want, current goalValues
	read          Document
	vars          json.RawMessage
	candidates    []*goalAction
}

type goalAction struct {
	row             *goalRow
	action          registeredAction
	variables       json.RawMessage
	guards, effects goalValues
}

type goalModel struct {
	rows     []*goalRow
	choices  []*goalAction
	plan     GoalPlan
	excluded []string
}

// PlanGoal accepts only a query with @goal. In particular, passing a mutation
// to a read-only preview cannot execute it.
func (g *GraphJin) PlanGoal(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig) (GoalPlan, error) {
	s, ctx, cancel, err := g.goalRequest(ctx, query, vars, rc)
	if err != nil {
		return GoalPlan{}, err
	}
	defer cancel()
	m, err := s.goalModel(ctx)
	return m.plan, err
}

func (g *GraphJin) goalRequest(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig) (*gstate, context.Context, context.CancelFunc, error) {
	engine, err := g.getEngine()
	if err != nil {
		return nil, ctx, nil, err
	}
	doc, err := ParseDocument(query)
	if err != nil {
		return nil, ctx, nil, err
	}
	req, err := engine.documentRequest(doc, vars, rc)
	if err != nil {
		return nil, ctx, nil, err
	}
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return nil, ctx, nil, err
	}
	d, err := s.dataDirectives()
	if err != nil {
		return nil, ctx, nil, err
	}
	if !d.goal || req.operation != qcode.QTQuery || req.name == "IntrospectionQuery" {
		return nil, ctx, nil, errors.New("expected a query with @goal")
	}
	if d.maxRoots > 0 && len(req.document.Fields) > d.maxRoots {
		return nil, ctx, nil, errors.New("goal exceeds @budget max_roots")
	}
	if d.maxDatabaseCalls > 0 {
		ctx, err = WithDatabaseCallBudget(ctx, d.maxDatabaseCalls)
		if err != nil {
			return nil, ctx, nil, err
		}
	}
	cancel := context.CancelFunc(func() {})
	if d.timeoutMS > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(d.timeoutMS)*time.Millisecond)
	}
	return &s, ctx, cancel, nil
}

func (s *gstate) runGoal(ctx context.Context) error {
	s.freshRead = true
	m, err := s.goalModel(ctx)
	if err != nil {
		return err
	}
	s.data, err = json.Marshal(map[string]GoalPlan{"goal": m.plan})
	s.dhash = sha256.Sum256(s.data)
	return err
}

// The model is request-local. Only a host-registered document may contribute
// an effect. A goal supplies desired values, never an action body or a cost.
func (s *gstate) goalModel(ctx context.Context) (goalModel, error) {
	return s.goalModelFor(ctx, nil)
}

func (s *gstate) goalModelFor(ctx context.Context, excluded []string) (goalModel, error) {
	m := goalModel{excluded: excluded}
	if ctx.Value(reportSourceKey{}) != nil || s.management || s.trustedReservedRole {
		return m, errors.New("goals require a data request")
	}
	scope, err := mutationReviewScope(ctx, s.r.requestconfig)
	if err != nil {
		return m, err
	}
	ctx = WithoutDataCache(ctx)
	if err = s.authorizeDataRole(ctx); err != nil {
		return m, err
	}
	vis := metadataVisibility{s.gj, ctx, s.role, true}
	fields := s.r.document.Fields
	if len(fields) == 0 || len(fields) > maxGoalRows {
		return m, errGoalSize
	}
	byName := map[string]*goalRow{}
	for _, f := range fields {
		row, err := s.goalTarget(f, vis)
		if err != nil {
			return m, err
		}
		if byName[row.name] != nil {
			return m, errors.New("use unique goal aliases")
		}
		byName[row.name] = row
		m.rows = append(m.rows, row)
	}
	for _, r := range m.rows {
		seen := map[string]bool{}
		for p := r; p.after != ""; p = byName[p.after] {
			if seen[p.name] || byName[p.after] == nil {
				return m, errors.New("goal after requires an acyclic reference to another target")
			}
			seen[p.name] = true
		}
	}
	visible := s.gj.visibleActions(ctx, vis)
	var count, columns int
	var evidence []any
	identities := map[string]bool{}
	for _, r := range m.rows {
		if err := ctx.Err(); err != nil {
			return m, err
		}
		if err := s.discoverGoalActions(ctx, r, vis, visible); err != nil {
			return m, err
		}
		count += len(r.candidates)
		columns += len(r.current)
		if count > maxGoalActions || columns > maxGoalFields {
			return m, errGoalSize
		}
		pk := r.table.PrimaryCols[0].Name
		key, _ := json.Marshal([]any{r.db.name, r.table.Schema, r.table.Name, r.current[pk]})
		identity := string(key)
		if identities[identity] {
			return m, errors.New("a row may appear only once in a goal")
		}
		identities[identity] = true
		evidence = append(evidence, []any{r.name, identity, r.want, r.after, r.current})
	}
	if databaseCallDenied(ctx) {
		return m, ErrDatabaseCallBudgetExceeded
	}
	if !SourceAccessStillCurrent(ctx) {
		return m, errGoalRow
	}
	if err := m.solve(ctx); err != nil {
		return goalModel{}, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return goalModel{}, errGoalRow
	}
	if m.plan.Status == planner.Found {
		for _, a := range m.choices {
			// A reload can redirect an unchanged name to another source.
			evidence = append(evidence, []any{a.action.generation, a.variables})
		}
		proof, err := json.Marshal([]any{"goal-v1", scope, s.role, s.r.namespace, s.r.query, s.r.vars, evidence, m.plan.Steps})
		if err != nil {
			return goalModel{}, err
		}
		m.plan.Fingerprint = receiptHash(proof)
	}
	return m, nil
}

func (db *dbContext) supportsGoals() bool {
	if db == nil || db.db == nil || db.nano != nil || db.schema == nil {
		return false
	}
	switch db.dbtype {
	case "sqlite", "postgres", "mysql", "mariadb", "mssql":
		return true
	}
	return false
}

func (s *gstate) goalTarget(f graph.Field, vis metadataVisibility) (*goalRow, error) {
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
	db, ok := s.gj.GetDatabase(source)
	if !ok || !db.supportsGoals() || !SourceAccessAllowed(vis.ctx, source, false) {
		return nil, errGoalRow
	}
	table, err := db.schema.Find(schema, f.Name)
	if err != nil || table.Name != f.Name || schema != "" && table.Schema != schema || table.Type != "" || len(table.PrimaryCols) != 1 || !vis.table(source, table) ||
		!vis.column(source, table, table.PrimaryCols[0]) || strings.HasPrefix(strings.ToLower(f.Name), "gj_") {
		return nil, errGoalRow
	}
	if h := s.gj.managedMutationHandlers[source]; h != nil && slices.ContainsFunc(h.ManagedMutationTables(), func(t string) bool { return strings.EqualFold(t, f.Name) }) {
		return nil, errGoalRow
	}
	r.db, r.table = db, table
	if !r.readable(vis, table.PrimaryCols[0].Name) {
		return nil, errGoalRow
	}
	seen := map[string]bool{}
	for _, arg := range f.Args {
		if seen[arg.Name] {
			return nil, errors.New("duplicate goal argument")
		}
		seen[arg.Name] = true
		value, err := s.actionValue(arg.Val, false)
		if err != nil {
			return nil, err
		}
		switch arg.Name {
		case "id":
			r.id = goalScalar(value)
			if len(r.id) == 0 || string(r.id) == "true" || string(r.id) == "false" {
				return nil, errGoalRow
			}
		case "want":
			if json.Unmarshal(value, &r.want) != nil || len(r.want) == 0 || len(r.want) > maxGoalFields {
				return nil, errors.New("want requires a nonempty scalar object")
			}
			for field, v := range r.want {
				if !r.readable(vis, field) || field == table.PrimaryCols[0].Name {
					return nil, errGoalRow
				}
				if r.want[field] = goalScalar(v); r.want[field] == nil {
					return nil, errors.New("want requires non-null scalar values")
				}
			}
		case "after":
			if json.Unmarshal(value, &r.after) != nil || !graph.ValidName(r.after) {
				return nil, errors.New("after requires one target alias")
			}
		default:
			return nil, errors.New("goal accepts only id, want and after")
		}
	}
	if r.id == nil || len(r.want) == 0 {
		return nil, errors.New("goal requires id and want")
	}
	return r, nil
}

func (s *gstate) goalLocation(f graph.Field) (string, string, bool) {
	var source, schema string
	for _, d := range f.Directives {
		if len(d.Args) != 1 || d.Args[0].Name != "name" || d.Args[0].Val.Type != graph.NodeStr || d.Args[0].Val.Val == "" {
			return "", "", false
		}
		switch {
		case d.Name == "database" && source == "":
			source = d.Args[0].Val.Val
		case d.Name == "schema" && schema == "":
			schema = d.Args[0].Val.Val
		default:
			return "", "", false
		}
	}
	if source == "" {
		source = s.rootDatabase(f.Name)
	}
	return source, schema, true
}

func (r *goalRow) readable(vis metadataVisibility, name string) bool {
	c, err := r.table.GetColumn(name)
	return err == nil && graph.ValidName(name) && c.Name == name && !c.Array && c.CodeSQLVirtual == "" && vis.column(r.db.name, r.table, c)
}

// Canonical JSON keeps string "1" distinct from numeric 1 and preserves big IDs.
func goalScalar(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || len(raw) > 4096 {
		return nil
	}
	var v any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil
	}
	switch v.(type) {
	case string, bool, json.Number:
		out, _ := json.Marshal(v)
		return out
	}
	return nil
}

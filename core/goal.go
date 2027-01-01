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
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// GoalPlan is a read-only proposal. Its fingerprint identifies reviewed inputs,
// never a credential. Only a trusted host can decide to apply a reviewed plan.
type GoalPlan struct {
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"` // broad cause for impossible or limited plans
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

// GoalTargets lists bare table names for existing clients. It performs
// no authorization. Use ResolveGoalTargets for source-aware discovery.
func GoalTargets(query string) ([]string, error) {
	doc, err := ParseDocument(query)
	if err != nil {
		return nil, err
	}
	if err := ValidateGoalDocument(doc, nil); err != nil {
		return nil, err
	}
	fields := graph.Unwrap(doc).Fields
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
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
	facts         []*goalRow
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
	if !d.goal {
		return nil, ctx, nil, errors.New("expected a query with @goal")
	}
	ctx, cancel, err := d.goalContext(ctx)
	return &s, ctx, cancel, err
}

func (d dataDirectives) goalContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	var err error
	if d.maxDatabaseCalls > 0 {
		ctx, err = WithDatabaseCallBudget(ctx, d.maxDatabaseCalls)
		if err != nil {
			return ctx, nil, err
		}
	}
	cancel := context.CancelFunc(func() {})
	if d.timeoutMS > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(d.timeoutMS)*time.Millisecond)
	}
	return ctx, cancel, nil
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
	m.rows, err = s.goalRows(&vis, false)
	if err != nil {
		return m, err
	}
	if err := s.bindGoalFacts(vis, m.rows); err != nil {
		return m, err
	}
	visible := s.gj.visibleActions(ctx, vis)
	var count, columns int
	var evidence []any
	if p := goalPolicyFrom(ctx); p != nil {
		evidence = append(evidence, p.digest)
	}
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
	if source == "" && s.gj != nil {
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

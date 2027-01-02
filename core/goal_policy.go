package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// GoalPolicy narrows the caller's authority for a specific task. A nil
// AllowedActions leaves the registered set unchanged. An empty non-nil
// slice permits no actions. Require must hold before and after every step.
type GoalPolicy struct {
	// ReviewKey binds additional host evidence to the plan and durable run.
	// Hosts must still revalidate that evidence using WithGoalStepCheck.
	ReviewKey      string
	AllowedActions []string
	Require        []GoalFact
}

// GoalFact pins visible scalar values on one existing row. Include the link
// on the target as well as the evidence row if both must remain unchanged.
type GoalFact struct {
	Source, Schema, Table string
	ID                    any
	Values                map[string]any
}

type goalPolicyKey struct{}
type goalPolicy struct {
	allowed []string
	facts   []goalFact
	digest  string
}
type goalFact struct {
	Source, Schema, Table string
	ID                    json.RawMessage
	Values                goalValues
}

var errGoalPolicy = errors.New("goal policy requires a valid action set and visible scalar evidence on the goal source")

// WithGoalPolicy snapshots a trusted host's task constraints. Reconstruct
// them from trusted data for review, recovery and repair. A policy never
// grants access. Reject nesting to prevent accidentally replacing a policy.
func WithGoalPolicy(ctx context.Context, policy GoalPolicy) (context.Context, error) {
	if ctx.Value(goalPolicyKey{}) != nil || len(policy.AllowedActions) > maxGoalActions || len(policy.Require) > maxGoalRows {
		return nil, errGoalPolicy
	}
	p := &goalPolicy{allowed: slices.Clone(policy.AllowedActions)}
	slices.Sort(p.allowed)
	p.allowed = slices.Compact(p.allowed)
	for _, name := range p.allowed {
		if !graph.ValidName(name) {
			return nil, errGoalPolicy
		}
	}
	fields := 0
	for _, f := range policy.Require {
		fields += len(f.Values)
		id, err := json.Marshal(f.ID)
		if err != nil || goalScalar(id) == nil || string(id) == "true" || string(id) == "false" || f.Source == "" || !graph.ValidName(f.Table) || len(f.Values) == 0 || fields > maxGoalFields {
			return nil, errGoalPolicy
		}
		fact := goalFact{f.Source, f.Schema, f.Table, goalScalar(id), make(goalValues, len(f.Values))}
		for col, v := range f.Values {
			raw, err := json.Marshal(v)
			if err != nil || !graph.ValidName(col) || goalScalar(raw) == nil {
				return nil, errGoalPolicy
			}
			fact.Values[col] = goalScalar(raw)
		}
		p.facts = append(p.facts, fact)
	}
	p.digest = goalDigest("goal-policy-v1", p.allowed, p.facts)
	if policy.ReviewKey != "" {
		p.digest = goalDigest("goal-policy-review-v1", p.digest, policy.ReviewKey)
	}
	if p.digest == "" {
		return nil, errGoalPolicy
	}
	return context.WithValue(ctx, goalPolicyKey{}, p), nil
}

func goalPolicyFrom(ctx context.Context) *goalPolicy {
	p, _ := ctx.Value(goalPolicyKey{}).(*goalPolicy)
	return p
}

func (p *goalPolicy) permits(name string) bool {
	if p == nil || p.allowed == nil {
		return true
	}
	_, ok := slices.BinarySearch(p.allowed, name)
	return ok
}

// Bind once per request. Evidence is deliberately excluded from the search
// graph. A prerequisite cannot become a new target or an invitation to edit it.
func (s *gstate) bindGoalFacts(vis metadataVisibility, rows []*goalRow) error {
	p := goalPolicyFrom(vis.ctx)
	if p == nil || len(p.facts) == 0 {
		return nil
	}
	facts := make([]*goalRow, 0, len(p.facts))
	for _, fact := range p.facts {
		r := &goalRow{id: fact.ID, want: fact.Values}
		if s.resolveGoalTable(graph.Field{Name: fact.Table}, r, vis, fact.Source, fact.Schema) != nil {
			return errGoalPolicy
		}
		for _, row := range rows {
			if row.db != r.db {
				return errGoalPolicy
			}
		}
		fields := maps.Clone(r.want)
		for col := range fields {
			if !r.readable(vis, col) {
				return errGoalPolicy
			}
		}
		fields[r.table.PrimaryCols[0].Name] = nil
		if err := r.buildGoalRead(fields); err != nil {
			return err
		}
		var err error
		r.current, err = s.readGoalRow(vis.ctx, r, nil)
		if err != nil {
			return err
		}
		if !r.satisfied() || !sameGoalValue(r.current[r.table.PrimaryCols[0].Name], fact.ID) {
			return ErrReviewedDataChanged
		}
		facts = append(facts, r)
	}
	for _, r := range rows {
		r.facts = facts
	}
	return nil
}

// Compare actual stored keys, including when the input uses another scalar
// representation. Discard even temporary violations before choosing a route.
func (r *goalRow) violatesFact(a *goalAction) bool {
	for _, f := range r.facts {
		if f.table.Schema != r.table.Schema || f.table.Name != r.table.Name {
			continue
		}
		pk := r.table.PrimaryCols[0].Name
		if !sameGoalValue(r.current[pk], f.current[pk]) {
			continue
		}
		for col, expected := range f.want {
			if value, ok := a.effects[col]; ok && !sameGoalValue(value, expected) {
				return true
			}
		}
	}
	return false
}

func (s *gstate) checkGoalFacts(ctx context.Context, r *goalRow, tx *sql.Tx) error {
	for _, f := range r.facts {
		if tx != nil && (r.db.dbtype == "mysql" || r.db.dbtype == "mariadb") {
			if err := requireInnoDB(ctx, tx, f.table); err != nil {
				return err
			}
		}
		now, err := s.readGoalRow(ctx, f, tx)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(now, f.current, sameGoalValue) {
			return ErrReviewedDataChanged
		}
	}
	return nil
}

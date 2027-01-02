package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only the monitor can construct this binding. The permission supplies every
// transition. The typed key comes from the authorized discovery query.
type policyGoal struct {
	Source, Schema, Table, Key string
	Changes                    []policyChange
}

func (g policyGoal) proposal() (map[string]any, error) {
	want := gql.Values{}
	for _, change := range g.Changes {
		want[change.Field] = change.To
	}
	q := gql.From(g.Table).Database(g.Source).Schema(g.Schema).ByID(gql.Bind(json.RawMessage(g.Key))).Want(want)
	doc, vars, err := gql.Goal(q).Build()
	if err != nil {
		return nil, err
	}
	return map[string]any{"query": doc.String(), "variables": json.RawMessage(vars), "propose_goal": true}, nil
}

func (g policyGoal) matches(p permission) bool {
	if p.ActionPolicy == nil || p.ActionPolicy.Automatic || len(p.ActionPolicy.Then) == 0 ||
		g.Source != p.Scope.Source || g.Table != p.Scope.Table || !slices.Equal(g.Changes, p.changes()) {
		return false
	}
	var key string
	if json.Unmarshal([]byte(g.Key), &key) != nil {
		var n json.Number
		if json.Unmarshal([]byte(g.Key), &n) != nil {
			return false
		}
		key = n.String()
	}
	return key != "" && key == p.Scope.Record
}

// The planner may find a cheaper route. A shortcut, extra field or other
// target is outside this grant even if it achieves the same final state.
func (g policyGoal) index(step core.GoalStep) int {
	if step.Source != g.Source || step.Schema != g.Schema || step.Table != g.Table || string(step.ID) != g.Key || len(step.After) != 1 {
		return -1
	}
	for i, c := range g.Changes {
		var from, to string
		if json.Unmarshal(step.Before[c.Field], &from) == nil && from == c.From && json.Unmarshal(step.After[c.Field], &to) == nil && to == c.To {
			return i
		}
	}
	return -1
}

func (l *approvalWatchLease) policyGoal() bool {
	return l != nil && l.Blueprint == nil && l.Count != nil && l.Count.Goal != nil && l.Count.AutoRule == "" && l.Permission != "" && strings.HasPrefix(l.EventID, goalApprovalPrefix)
}

func (l *approvalWatchLease) allowsGoal(steps []core.GoalStep, initial bool) bool {
	if l.Blueprint != nil {
		return l.Count == nil && l.Blueprint.allowsRoute(steps, initial)
	}
	if !l.policyGoal() || !initial || len(steps) < 2 || len(steps) != len(l.Count.Goal.Changes) {
		return false
	}
	for i, step := range steps {
		if l.Count.Goal.index(step) != i {
			return false
		}
	}
	return true
}

func (s *graphjinService) checkPolicyGoalStep(ctx context.Context, db *sql.DB, tx *sql.Tx, row map[string]any, l *approvalWatchLease, step core.GoalStep) error {
	i := l.Count.Goal.index(step)
	if i < 0 || db != s.dbs()[step.Source] {
		return errBlueprintRoute
	}
	ctx = s.blueprintTxContext(ctx, db, tx)
	p, err := s.approvalGrant(ctx, row, l)
	if err != nil {
		return err
	}
	_, err = s.checkCountApproval(ctx, p, *l.Count, i)
	return err
}

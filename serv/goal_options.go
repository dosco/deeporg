package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type goalOption struct {
	Want  gql.Values      `json:"want"`
	Steps []core.GoalStep `json:"steps"`
	Cost  int             `json:"cost"`
}

type goalOptionsResult struct {
	Options []goalOption `json:"options"`
	Limited bool         `json:"limited,omitempty"`
}

// Check configured outcomes through Core. Action signatures only identify
// candidates. The planner checks the actual row, fields and current permissions.
func (r *serviceAgentRuntime) goalOptions(ctx context.Context, card core.CatalogCard, actions []core.ActionInfo, id any, namespace string) (*goalOptionsResult, error) {
	switch id.(type) {
	case string, float64, int, int64, json.Number:
	default:
		return nil, fmt.Errorf("goal_row_id must be a string or number")
	}
	const maxOptions = 8
	result := &goalOptionsResult{Options: []goalOption{}}
	visible := make(map[string]bool, len(actions))
	for _, action := range actions {
		visible[action.Name] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx, err := core.WithDatabaseCallBudget(ctx, 80)
	if err != nil {
		return nil, err
	}
	planning := r.service.conf().GoalPlanning
	target := gql.From(card.TableName).Schema(card.SchemaName).Database(card.DatabaseName).ByID(gql.Bind(id))
	seen := map[string]bool{}
	check := func(name string, want gql.Values) {
		if !visible[name] {
			return
		}
		key, _ := json.Marshal(want)
		if seen[string(key)] {
			return
		}
		if len(seen) >= maxOptions || ctx.Err() != nil {
			result.Limited = true
			return
		}
		seen[string(key)] = true
		doc, vars, err := gql.Goal(target.Want(want)).Build()
		if err != nil {
			result.Limited = true
			return
		}
		plan, err := r.service.gj().PlanGoal(ctx, doc.String(), vars, goalRequestConfig(namespace))
		if err != nil || plan.Status == "limited" {
			result.Limited = true
			return
		}
		if plan.Status == "found" && len(plan.Steps) != 0 {
			result.Options = append(result.Options, goalOption{Want: want, Steps: plan.Steps, Cost: plan.Cost})
		}
	}
	for _, action := range planning.Actions {
		check(action.Name, gql.Values(action.Set))
	}
	for _, machine := range planning.StateMachines {
		for _, transition := range machine.Transitions {
			check(transition.Name, gql.Values{machine.Column: transition.To})
		}
	}
	if err := ctx.Err(); errors.Is(err, context.Canceled) || !core.SourceAccessStillCurrent(ctx) {
		return nil, fmt.Errorf("could not verify current access to goal outcomes")
	}
	return result, nil
}

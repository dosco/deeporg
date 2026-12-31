package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// StateRoute proposes a path for a single row. Pass the same trusted, immutable
// machine used at registration. The costs map is an explicit allowlist. Only
// caller-visible actions taking just an ID are candidates. Discovery is not
// authorization. Recheck guards and permissions on every actual mutation.
func StateRoute(ctx context.Context, engine *core.GraphJin, machine core.StateMachine, id any, goal string, costs map[string]int) (Result, error) {
	if engine == nil || machine.Source == "" || machine.Table == "" || machine.Column == "" || goal == "" || id == nil {
		return Result{}, errors.New("a state route needs an engine, source, table, state column, row ID and goal")
	}
	q := gql.From(machine.Table).Database(machine.Source).As("target").ByID(gql.Param("key")).
		Select(gql.Field(machine.Column).As("currentState"))
	if machine.Schema != "" {
		q = q.Schema(machine.Schema)
	}
	read, err := q.Run(core.WithoutDataCache(ctx), engine, gql.Vars{"key": id})
	if err != nil {
		return Result{}, fmt.Errorf("read current state: %w", err)
	}
	var data struct {
		Target struct {
			Current string `json:"currentState"`
		} `json:"target"`
	}
	if read == nil || len(read.Errors) != 0 || json.Unmarshal(read.Data, &data) != nil || data.Target.Current == "" {
		return Result{}, errors.New("no visible row with a readable state")
	}
	actions, err := engine.Actions(ctx)
	if err != nil {
		return Result{}, err
	}
	visible := make(map[string]bool)
	for _, a := range actions {
		if len(a.Arguments) == 1 && a.Arguments[0] == "id" {
			visible[a.Name] = true
		}
	}
	current := data.Target.Current
	p := Problem{Capacity: Facts{current: 1}, Initial: Facts{current: 1}, Goal: Facts{goal: 1}}
	p.Capacity[goal] = 1
	for _, t := range machine.Transitions {
		cost, ok := costs[t.Name]
		if !ok || !visible[t.Name] {
			continue
		}
		p.Capacity[t.From], p.Capacity[t.To] = 1, 1
		p.Actions = append(p.Actions, Action{Name: t.Name, Consume: Facts{t.From: 1}, Produce: Facts{t.To: 1}, Cost: cost})
	}
	result, err := Solve(ctx, p)
	if !core.SourceAccessStillCurrent(ctx) {
		return Result{}, errors.New("source access changed during planning")
	}
	return result, err
}

package serv

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

type GoalPlanningConfig struct {
	Actions       []GoalActionConfig       `mapstructure:"actions" json:"actions,omitempty"`
	StateMachines []GoalStateMachineConfig `mapstructure:"state_machines" json:"state_machines,omitempty"`
}

type GoalTableConfig struct {
	Source string `mapstructure:"source" json:"source"`
	Schema string `mapstructure:"schema" json:"schema,omitempty"`
	Table  string `mapstructure:"table" json:"table"`
}

type GoalActionConfig struct {
	GoalTableConfig `mapstructure:",squash"`
	Name            string         `mapstructure:"name" json:"name"`
	Description     string         `mapstructure:"description" json:"description,omitempty"`
	Require         map[string]any `mapstructure:"require" json:"require"`
	Set             map[string]any `mapstructure:"set" json:"set"`
	Cost            *int           `mapstructure:"cost" json:"cost,omitempty"`
}

type GoalStateMachineConfig struct {
	GoalTableConfig `mapstructure:",squash"`
	Column          string                 `mapstructure:"column" json:"column"`
	Initial         string                 `mapstructure:"initial" json:"initial"`
	Transitions     []GoalTransitionConfig `mapstructure:"transitions" json:"transitions"`
}

type GoalTransitionConfig struct {
	Name string `mapstructure:"name" json:"name"`
	From string `mapstructure:"from" json:"from"`
	To   string `mapstructure:"to" json:"to"`
	Cost *int   `mapstructure:"cost" json:"cost,omitempty"`
}

var goalIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

func validGoalIdentifier(name string) bool {
	return goalIdentifier.MatchString(name) && !strings.HasPrefix(name, "__")
}

func (c *Config) checkGoalTable(t GoalTableConfig) error {
	src, ok := c.Core.SourceByName(t.Source)
	if !ok || src.CanonicalKind() != sourcecap.KindDatabase || src.ReadOnly {
		return fmt.Errorf("source %q must be a writable SQL database", t.Source)
	}
	dbType := strings.ToLower(strings.TrimSpace(src.Type))
	switch dbType {
	case "", "postgres", "postgresql", "sqlite", "sqlite3", "mysql", "mariadb", "mssql", "sqlserver":
	default:
		return fmt.Errorf("source %q does not support goal execution", t.Source)
	}
	if !validGoalIdentifier(t.Table) || strings.HasPrefix(strings.ToLower(t.Table), "gj_") ||
		t.Schema != "" && !validGoalIdentifier(t.Schema) {
		return fmt.Errorf("expected a business table and optional schema on %q", t.Source)
	}
	store := c.Core.EffectiveArtifactsConfig()
	if c.Core.Artifacts.Enabled && t.Source == store.Source {
		switch dbType {
		case "", "postgres", "postgresql":
			if strings.EqualFold(t.Schema, store.Schema) {
				return fmt.Errorf("goal planning cannot target the installation store on %q", t.Source)
			}
		default:
			if strings.HasPrefix(strings.ToLower(t.Table), strings.ToLower(store.Schema)+"_") {
				return fmt.Errorf("goal planning cannot target the installation store on %q", t.Source)
			}
		}
	}
	return nil
}

func checkGoalScalars(fields map[string]any) error {
	if len(fields) == 0 {
		return fmt.Errorf("provide at least one column")
	}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		raw, err := json.Marshal(fields[key])
		if !validGoalIdentifier(key) || err != nil || len(raw) == 0 || len(raw) > 4096 || raw[0] == '[' || raw[0] == '{' || string(raw) == "null" {
			return fmt.Errorf("column %q needs a non-null scalar value", key)
		}
	}
	return nil
}

func (c *Config) goalPlanningOptions() ([]core.Option, error) {
	var actions []core.Action
	var machines []core.StateMachine
	names := map[string]bool{}
	protected := map[GoalTableConfig]bool{}
	costs := map[string]int{}
	register := func(name string, cost *int) error {
		if !validGoalIdentifier(name) || names[name] || cost != nil && *cost < 0 {
			return fmt.Errorf("goal_planning needs a unique action name and nonnegative cost for %q", name)
		}
		names[name] = true
		if cost != nil {
			costs[name] = *cost
		}
		return nil
	}
	for _, def := range c.GoalPlanning.Actions {
		if err := register(def.Name, def.Cost); err != nil {
			return nil, err
		}
		if err := c.checkGoalTable(def.GoalTableConfig); err != nil {
			return nil, fmt.Errorf("goal_planning action %q: %w", def.Name, err)
		}
		if err := checkGoalScalars(def.Require); err != nil {
			return nil, fmt.Errorf("goal_planning action %q require: %w", def.Name, err)
		}
		if err := checkGoalScalars(def.Set); err != nil {
			return nil, fmt.Errorf("goal_planning action %q set: %w", def.Name, err)
		}
		filters := make([]gql.Predicate, 0, len(def.Require))
		for _, field := range slices.Sorted(maps.Keys(def.Require)) {
			filters = append(filters, gql.Eq(field, def.Require[field]))
		}
		fields := slices.Sorted(maps.Keys(def.Set))
		q := gql.From(def.Table).Database(def.Source).Schema(def.Schema).ByID(gql.Param("id")).
			Require(filters...).RequireOne().Update(gql.Values(def.Set)).Returning(fields[0])
		action, err := gql.Action(def.Name, q, "id")
		if err != nil {
			return nil, fmt.Errorf("goal_planning action %q: %w", def.Name, err)
		}
		action.Description = def.Description
		actions = append(actions, action)
	}
	for _, def := range c.GoalPlanning.StateMachines {
		if err := c.checkGoalTable(def.GoalTableConfig); err != nil {
			return nil, fmt.Errorf("goal_planning state machine %q: %w", def.Table, err)
		}
		if !validGoalIdentifier(def.Column) || def.Initial == "" || len(def.Transitions) == 0 {
			return nil, fmt.Errorf("goal_planning state machine %q needs a column, initial state and transitions", def.Table)
		}
		if protected[def.GoalTableConfig] {
			return nil, fmt.Errorf("goal_planning has multiple state machines for %s.%s", def.Source, def.Table)
		}
		protected[def.GoalTableConfig] = true
		machine := core.StateMachine{Source: def.Source, Schema: def.Schema, Table: def.Table, Column: def.Column, Initial: def.Initial}
		for _, t := range def.Transitions {
			if err := register(t.Name, t.Cost); err != nil {
				return nil, err
			}
			if t.From == "" || t.To == "" || t.From == t.To {
				return nil, fmt.Errorf("goal_planning transition %q needs distinct from and to states", t.Name)
			}
			machine.Transitions = append(machine.Transitions, core.StateTransition{Name: t.Name, From: t.From, To: t.To})
		}
		machines = append(machines, machine)
	}
	if len(names) == 0 {
		return nil, nil
	}
	return []core.Option{core.OptionSetActions(actions...), core.OptionSetStateMachines(machines...), core.OptionSetGoalCosts(costs)}, nil
}

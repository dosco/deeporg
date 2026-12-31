package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// StateTransition declares an action that changes a state column by primary key.
type StateTransition struct {
	Name, From, To string
	// Fields are additional required scalar inputs written in the same
	// guarded update. They cannot replace the primary key or state column.
	Fields []string
}

// StateMachine protects an application-owned scalar state column. Inserts
// must set Initial. Transitions use guarded mutations with the caller's access.
type StateMachine struct {
	Source, Schema, Table, Column, Initial string
	Transitions                            []StateTransition
	ReservedRole                           string
}

type stateTarget struct{ source, schema, table string }
type stateTransitionKey struct{}
type authorizedStateTransition struct{ target stateTarget }

type registeredStateMachine struct {
	column, initial string
}

// OptionSetStateMachines registers transition actions and protects their
// state columns on GraphJin writes. Use database constraints or triggers for
// constraints that must also hold for external writers.
func OptionSetStateMachines(machines ...StateMachine) Option {
	configured := slices.Clone(machines)
	for i := range configured {
		configured[i].Transitions = slices.Clone(configured[i].Transitions)
		for j := range configured[i].Transitions {
			t := &configured[i].Transitions[j]
			t.Fields = slices.Clone(t.Fields)
		}
	}
	return func(e *graphjinEngine) error {
		if e.stateMachines == nil {
			e.stateMachines = make(map[stateTarget]registeredStateMachine)
		}
		for _, machine := range configured {
			key := stateTarget{machine.Source, machine.Schema, machine.Table}
			if key.source == "" || !graph.ValidName(key.table) || !graph.ValidName(machine.Column) ||
				machine.Initial == "" || len(machine.Transitions) == 0 {
				return errors.New("state machine needs a source, table, state column, initial state and transitions")
			}
			if _, ok := e.stateMachines[key]; ok {
				return fmt.Errorf("duplicate state machine for %s.%s", key.source, key.table)
			}
			e.stateMachines[key] = registeredStateMachine{machine.Column, machine.Initial}
			for _, t := range machine.Transitions {
				if t.From == "" || t.To == "" {
					return fmt.Errorf("transition %q requires source and destination states", t.Name)
				}
				update := machine.Column + ":$state_after"
				for _, field := range t.Fields {
					if !graph.ValidName(field) || field == machine.Column {
						return fmt.Errorf("invalid field %q on transition %q", field, t.Name)
					}
					update += ", " + field + ":$" + field
				}
				query := fmt.Sprintf(`mutation { %s(id:$id, require:{%s:{eq:$state_before}}, update:{%s}) @database(name:%s)`,
					key.table, machine.Column, update, jsonLiteral(key.source))
				if key.schema != "" {
					query += " @schema(name:" + jsonLiteral(key.schema) + ")"
				}
				query += " { " + machine.Column + " } }"
				doc, err := ParseDocument(query)
				if err != nil {
					return err
				}
				fixed, err := json.Marshal(map[string]any{
					"state_before": t.From,
					"state_after":  t.To,
				})
				if err != nil {
					return err
				}
				if err := OptionSetActions(Action{
					Name: t.Name, Document: doc, Variables: fixed,
					Arguments: append([]string{"id"}, t.Fields...), ReservedRole: machine.ReservedRole,
				})(e); err != nil {
					return err
				}
				action := e.actions[t.Name]
				action.transition = &authorizedStateTransition{target: key}
				e.actions[t.Name] = action
			}
		}
		return nil
	}
}

func jsonLiteral(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func (e *graphjinEngine) checkStateWrites(ctx context.Context, source string, qc *qcode.QCode, vars map[string]json.RawMessage) error {
	if len(e.stateMachines) == 0 || qc == nil || qc.Type != qcode.QTMutation {
		return nil
	}
	transition, _ := ctx.Value(stateTransitionKey{}).(*authorizedStateTransition)
	for _, m := range qc.Mutates {
		if !m.WritesTable {
			continue
		}
		key := stateTarget{source, m.Ti.Schema, m.Ti.Name}
		machine, ok := e.stateMachines[key]
		if !ok {
			continue
		}
		if transition != nil && transition.target == key && qc.RequireOne && len(qc.Mutates) == 1 {
			for _, col := range m.Cols {
				if col.Col.Name == machine.column && col.Set {
					return errors.New("a write preset cannot replace the transition state")
				}
			}
			continue
		}
		if m.Type == qcode.MTUpsert || (qc.Revision != nil && qc.Revision.Undo) {
			return fmt.Errorf("%s requires an explicit state transition", key.table)
		}
		if m.Type == qcode.MTInsert {
			if m.Array || m.Data == nil {
				return fmt.Errorf("%s inserts must declare the initial state", key.table)
			}
			var state *graph.Node
			for _, col := range m.Cols {
				if col.Col.Name == machine.column && !col.Set {
					state = m.Data.CMap[col.FieldName]
				}
			}
			initial := ""
			if m.IsJSON && state != nil {
				// Saved mutations compile against example variables. Validate
				// the submitted value even when the example had the initial state.
				raw := vars[qc.ActionVar]
				for _, field := range m.Path {
					var values map[string]json.RawMessage
					if json.Unmarshal(raw, &values) != nil {
						return fmt.Errorf("%s inserts must declare the initial state", key.table)
					}
					raw = values[field]
				}
				var values map[string]json.RawMessage
				if json.Unmarshal(raw, &values) == nil {
					_ = json.Unmarshal(values[state.Name], &initial)
				}
			} else if state != nil && state.Type == graph.NodeStr {
				initial = state.Val
			}
			if initial != machine.initial {
				return fmt.Errorf("%s inserts must declare the initial state", key.table)
			}
			continue
		}
		for _, col := range m.Cols {
			if col.Col.Name == machine.column {
				return fmt.Errorf("%s.%s can only be set by a registered state transition", key.table, machine.column)
			}
		}
		for _, col := range m.RCols {
			if col.Col.Name == machine.column {
				return fmt.Errorf("%s.%s is a state column", key.table, machine.column)
			}
		}
	}
	return nil
}

func (e *graphjinEngine) validateStateMachines() error {
	if len(e.stateMachines) == 0 {
		return nil
	}
	normalized := make(map[stateTarget]registeredStateMachine, len(e.stateMachines))
	for target, policy := range e.stateMachines {
		db, ok := e.GetDatabase(target.source)
		if !ok || db.schema == nil || db.nano != nil || db.db == nil {
			return fmt.Errorf("state machine source %q needs an initialized database", target.source)
		}
		table, err := db.schema.Find(target.schema, target.table)
		if err != nil || table.Type != "" {
			return fmt.Errorf("state machine needs a base table on %s.%s", target.source, target.table)
		}
		column, err := table.GetColumn(policy.column)
		if err != nil || column.Array || column.Blocked || column.PrimaryKey {
			return fmt.Errorf("state machine needs a writable non-key column on %s.%s", target.source, target.table)
		}
		actual := stateTarget{target.source, table.Schema, table.Name}
		if _, exists := normalized[actual]; exists {
			return fmt.Errorf("duplicate state machine for %s.%s", target.source, table.Name)
		}
		normalized[actual] = policy
		for name, action := range e.actions {
			if action.transition != nil && action.transition.target == target {
				for _, field := range action.spec.Arguments[1:] {
					col, err := table.GetColumn(field)
					if err != nil || col.Name == column.Name || col.PrimaryKey || col.Array || col.Blocked {
						return fmt.Errorf("transition %q needs a writable non-key field %q", name, field)
					}
				}
				action.transition = &authorizedStateTransition{target: actual}
				e.actions[name] = action
			}
		}
	}
	e.stateMachines = normalized
	return nil
}

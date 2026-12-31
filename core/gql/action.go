package gql

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/dosco/graphjin/core/v4"
)

// Action binds a reusable mutation to a name and declares its public inputs.
// Pass the returned action to core.OptionSetActions.
func Action(name string, mutation Query, arguments ...string) (core.Action, error) {
	doc, vars, err := mutation.Build()
	if err != nil {
		return core.Action{}, err
	}
	return core.Action{Name: name, Document: doc, Variables: vars, Arguments: arguments}, nil
}

// CompensatingAction registers a recoverable mutation and a guarded inverse
// for each forward root alias. Both sets of mutations accept the action inputs.
func CompensatingAction(name string, mutation Query, compensations map[string]Query, arguments ...string) (core.Action, error) {
	action, err := Action(name, mutation, arguments...)
	if err != nil {
		return core.Action{}, err
	}
	if len(compensations) == 0 {
		return core.Action{}, fmt.Errorf("action %q needs compensation mutations", name)
	}
	action.Compensations = make(map[string]core.CompensatingMutation, len(compensations))
	for alias, undo := range compensations {
		doc, vars, err := undo.Build()
		if err != nil {
			return core.Action{}, fmt.Errorf("compensation %q: %w", alias, err)
		}
		action.Compensations[alias] = core.CompensatingMutation{Document: doc, Variables: vars}
	}
	return action, nil
}

// Call invokes a registered action with its declared arguments.
func Call(ctx context.Context, engine *core.GraphJin, name string, args Vars) (*core.Result, error) {
	var raw map[string]json.RawMessage
	if len(args) != 0 {
		buf, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(buf, &raw); err != nil {
			return nil, fmt.Errorf("action arguments: %w", err)
		}
	}
	return engine.RunAction(ctx, name, raw, nil)
}

// ActionCheck builds a list query against which the action checks for
// presence or absence. Use named parameters from the action's inputs.
func ActionCheck(query Query, root string, after, empty bool) (core.MutationCheck, error) {
	doc, vars, err := query.Build()
	if err != nil {
		return core.MutationCheck{}, err
	}
	if len(vars) != 0 {
		return core.MutationCheck{}, fmt.Errorf("action checks require named parameters or structural literals")
	}
	return core.MutationCheck{Query: doc, Root: root, After: after, Empty: empty}, nil
}

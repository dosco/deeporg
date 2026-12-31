package gql

import (
	"context"
	"encoding/json"

	"github.com/dosco/graphjin/core/v4"
)

// Prepared holds an immutable read and the values fixed by its builder.
// Use Param for inputs that vary between executions.
type Prepared struct {
	plan  *core.PreparedQuery
	bound map[string]json.RawMessage
}

// Prepare compiles a handwritten read or validates an @goal document.
// Each goal execution plans afresh with the current caller and variables.
func Prepare(ctx context.Context, engine *core.GraphJin, query string) (*Prepared, error) {
	doc, err := core.ParseDocument(query)
	if err != nil {
		return nil, err
	}
	plan, err := engine.Prepare(ctx, doc)
	if err != nil {
		return nil, err
	}
	return &Prepared{plan: plan}, nil
}

// Prepare compiles a built read or validates a goal without reparsing GraphQL.
// Goal execution uses fresh rows and never applies a plan.
func (q Query) Prepare(ctx context.Context, engine *core.GraphJin) (*Prepared, error) {
	doc, bound, err := q.build()
	if err != nil {
		return nil, err
	}
	plan, err := engine.Prepare(ctx, doc)
	if err != nil {
		return nil, err
	}
	return &Prepared{plan: plan, bound: bound}, nil
}

// Run binds parameters for this execution only.
func (p *Prepared) Run(ctx context.Context, vars ...Vars) (*core.Result, error) {
	return p.run(ctx, vars, nil)
}

// RunWith supports transactions and other request-scoped settings.
func (p *Prepared) RunWith(ctx context.Context, vars Vars, rc *core.RequestConfig) (*core.Result, error) {
	return p.run(ctx, []Vars{vars}, rc)
}

func (p *Prepared) run(ctx context.Context, vars []Vars, rc *core.RequestConfig) (*core.Result, error) {
	raw, err := variables(p.bound, vars)
	if err != nil {
		return nil, err
	}
	return p.plan.Run(ctx, raw, rc)
}

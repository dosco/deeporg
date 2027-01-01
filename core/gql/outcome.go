package gql

import (
	"context"
	"errors"
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

// Outcome explains one count or integer sum. Supply two aliased roots to
// compare a baseline with a current selection of the same measure.
func Outcome(first Query, rest ...Query) Query {
	return Roots(append([]Query{first}, rest...)...).OperationDirective("outcome")
}

// PreviewImpact measures a single Outcome selection before and after a
// rolled-back, fully transactional mutation. The host approves it separately.
func (q Query) PreviewImpact(ctx context.Context, engine *core.GraphJin, measure Query, vars Vars, rc *core.RequestConfig) (core.ImpactPreview, error) {
	read, params, err := measure.Build(vars)
	if err != nil {
		return core.ImpactPreview{}, err
	}
	write, args, err := q.Build(vars)
	if err != nil {
		return core.ImpactPreview{}, err
	}
	return engine.PreviewImpact(ctx, core.ReviewQuery{Query: read.String(), Variables: params}, write.String(), args, rc)
}

// AtLeast requires the current total to reach an inclusive minimum.
func (q Query) AtLeast(n any) Query { return q.outcomeBound("at_least", n) }

// AtMost requires the current total to stay below or equal to a maximum.
func (q Query) AtMost(n any) Query { return q.outcomeBound("at_most", n) }

func (q Query) outcomeBound(name string, n any) Query {
	op := q.operation()
	for i, d := range op.dirs {
		if d.name == "outcome" && len(d.args) == 0 {
			op.dirs = slices.Clone(op.dirs)
			op.dirs[i].args = []Argument{Arg(name, Bind(n))}
			q.op = &op
			return q
		}
	}
	q.err = errors.New("set one bound on an Outcome query")
	return q
}

package gql

import (
	"context"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

// FieldBuilder describes a scalar or function selection with its own alias,
// arguments and directives. Use it with Select or Returning.
type FieldBuilder struct {
	name, alias string
	args        []Argument
	dirs        []directive
	spread      *fragment
	err         error
}

// Field accepts a column name or a generated column.
func Field(column any) FieldBuilder {
	switch v := column.(type) {
	case string:
		return FieldBuilder{name: v}
	case interface{ ColumnName() string }:
		return FieldBuilder{name: v.ColumnName()}
	default:
		return FieldBuilder{err: fmt.Errorf("expected a column name, got %T", column)}
	}
}

func (f FieldBuilder) As(alias string) FieldBuilder {
	f.alias = alias
	return f
}

func (f FieldBuilder) Arg(name string, value any) FieldBuilder {
	f.args = append(slices.Clip(f.args), Arg(name, value))
	return f
}

func (f FieldBuilder) Directive(name string, args ...Argument) FieldBuilder {
	f.dirs = addDirective(f.dirs, name, args)
	return f
}

// Arg adds a structured GraphQL argument. Use Param or Bind for request
// values. Mutation actions must use Insert, Update, Upsert, Delete, Restore, Undo or Call.
func (q Query) Arg(name string, value any) Query {
	switch name {
	case "insert", "update", "upsert", "delete", "call", "restore", "undo":
		q.err = fmt.Errorf("use a mutation method for %q", name)
	default:
		q.args = append(slices.Clip(q.args), Arg(name, value))
	}
	return q
}

// Directive attaches a directive to this table or relationship.
func (q Query) Directive(name string, args ...Argument) Query {
	q.dirs = addDirective(q.dirs, name, args)
	return q
}

func (q Query) Database(name string) Query { return q.Directive("database", Arg("name", name)) }
func (q Query) First(n any) Query          { return q.Arg("first", n) }
func (q Query) Last(n any) Query           { return q.Arg("last", n) }

// After names a cursor variable on reads. In a Goal, a string names the
// prerequisite target literally. Param always names a variable.
func (q Query) After(name any) Query {
	switch v := name.(type) {
	case string:
		return q.Arg("after", afterName(v))
	case Param:
		return q.Arg("after", v)
	default:
		q.err = fmt.Errorf("After requires a string or Param")
		return q
	}
}

// A root can be composed into a Goal after After has been called.
type afterName string

func (q Query) Before(cursor Param) Query { return q.Arg("before", cursor) }

// Cursor selects the cursor alongside this selection, using the alias if set.
func (q Query) Cursor() Query {
	q.cursor = true
	return q
}

// Call invokes a declared OpenAPI mutation.
func (q Query) Call(input any) Query { return q.mutate("call", input) }

// FragmentDefinition is a reusable named selection. Its definition is emitted
// once per operation even when several fields spread it.
type FragmentDefinition struct{ def *fragment }
type fragment struct {
	name string
	body Query
}

// Fragment takes the type and selection set from a plain From query.
// Apply filters and table directives at the spread site.
func Fragment(name string, body Query) FragmentDefinition {
	return FragmentDefinition{&fragment{name, body}}
}

func (q Query) Spread(fragments ...FragmentDefinition) Query {
	q.fields = slices.Clip(q.fields)
	for _, f := range fragments {
		if f.def == nil {
			q.err = fmt.Errorf("empty fragment")
			break
		}
		q.fields = append(q.fields, FieldBuilder{spread: f.def})
	}
	return q
}

// On selects inline fragments for a polymorphic relationship. Each member
// takes its type name from From and inherits the relationship's arguments.
func (q Query) On(members ...Query) Query {
	q.members = append(slices.Clip(q.members), members...)
	return q
}

type operation struct {
	name         string
	subscription bool
	roots        []Query
	dirs         []directive
	defaults     []Argument
}

func (q Query) operation() operation {
	if q.op != nil {
		return *q.op
	}
	return operation{}
}

// Roots combines multiple selections into one request. Mutations must all
// use the same action. Set operation options on the resulting query.
func Roots(roots ...Query) Query {
	if len(roots) == 0 {
		return Query{err: fmt.Errorf("empty operation")}
	}
	q := roots[0]
	if q.op != nil {
		q.err = fmt.Errorf("set operation options on Roots")
	}
	q.op = &operation{roots: slices.Clone(roots[1:])}
	return q
}

// Named assigns a name to the operation.
func (q Query) Named(name string) Query {
	op := q.operation()
	op.name = name
	q.op = &op
	return q
}

// OperationDirective applies a directive to the whole operation.
func (q Query) OperationDirective(name string, args ...Argument) Query {
	op := q.operation()
	op.dirs = addDirective(op.dirs, name, args)
	q.op = &op
	return q
}

// Default sets a GraphQL variable default. Defaults are structural literals
// and appear in the document text.
func (q Query) Default(param Param, value any) Query {
	op := q.operation()
	op.defaults = append(slices.Clip(op.defaults), Arg(string(param), value))
	q.op = &op
	return q
}

// Subscription marks an operation for Build. Subscribe also does this automatically.
func (q Query) Subscription() Query {
	op := q.operation()
	op.subscription = true
	q.op = &op
	return q
}

// Subscribe starts a live read. Call Unsubscribe on the returned member.
func (q Query) Subscribe(ctx context.Context, engine *core.GraphJin, vars ...Vars) (*core.Member, error) {
	return q.subscribe(ctx, engine, nil, vars)
}

func (q Query) SubscribeWith(ctx context.Context, engine *core.GraphJin, vars Vars, rc *core.RequestConfig) (*core.Member, error) {
	return q.subscribe(ctx, engine, rc, []Vars{vars})
}

func (q Query) subscribe(ctx context.Context, engine *core.GraphJin, rc *core.RequestConfig, vars []Vars) (*core.Member, error) {
	doc, raw, err := q.Subscription().Build(vars...)
	if err != nil {
		return nil, err
	}
	return engine.SubscribeDocument(ctx, doc, raw, rc)
}

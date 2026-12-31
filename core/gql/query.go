// Package gql builds GraphJin operations directly in Go. Queries are immutable:
// each method returns a new value and ordinary values become bound variables.
package gql

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

// Values is an insert or update object. Top-level fields can use Param.
// Ordinary JSON-encodable structs and slices are also valid inputs.
type Values map[string]any

// Bindings maps mutation columns to individual named variables.
type Bindings map[string]Param

// Vars supplies the named parameters of an operation.
type Vars map[string]any

// Param refers to a variable supplied at execution, without the leading $.
type Param string

// MarshalJSON prevents a parameter nested in ordinary JSON from silently
// writing its name to a column as a literal string.
func (p Param) MarshalJSON() ([]byte, error) {
	return nil, fmt.Errorf("parameter %q requires a direct argument or top-level mutation field", p)
}

type operand struct {
	param Param
	raw   json.RawMessage
	err   error
}

func bind(value any) operand {
	if v, ok := value.(operand); ok {
		return v
	}
	if name, ok := value.(Param); ok {
		if name == "" {
			return operand{err: fmt.Errorf("empty parameter name")}
		}
		return operand{param: name}
	}
	// Snapshot mutable inputs when the query is constructed.
	raw, err := json.Marshal(value)
	return operand{raw: raw, err: err}
}

// Predicate can be composed with And, Or and repeated Where calls.
type Predicate struct {
	column string
	op     string
	value  operand
	group  []Predicate
}

func compare(column, op string, value any) Predicate {
	return Predicate{column: column, op: op, value: bind(value)}
}

// Compare uses a GraphJin comparison operator and a separately bound value.
func Compare(column, operator string, value any) Predicate {
	if operator == "not" || operator == "and" || operator == "or" || operator == "related" {
		return Predicate{value: operand{err: fmt.Errorf("expected a comparison operator, got %q", operator)}}
	}
	return compare(column, operator, value)
}

// Related nests conditions under a relationship in a where expression.
func Related(name string, terms ...Predicate) Predicate {
	return Predicate{column: name, op: "related", group: slices.Clone(terms)}
}

func Not(term Predicate) Predicate { return Predicate{op: "not", group: []Predicate{term}} }

func Eq(column string, value any) Predicate    { return compare(column, "eq", value) }
func Neq(column string, value any) Predicate   { return compare(column, "neq", value) }
func Lt(column string, value any) Predicate    { return compare(column, "lt", value) }
func Lte(column string, value any) Predicate   { return compare(column, "lte", value) }
func Gt(column string, value any) Predicate    { return compare(column, "gt", value) }
func Gte(column string, value any) Predicate   { return compare(column, "gte", value) }
func In(column string, value any) Predicate    { return compare(column, "in", value) }
func NotIn(column string, value any) Predicate { return compare(column, "not_in", value) }
func Like(column string, value any) Predicate  { return compare(column, "like", value) }
func IsNull(column string, yes bool) Predicate { return compare(column, "is_null", yes) }

func And(terms ...Predicate) Predicate { return Predicate{op: "and", group: slices.Clone(terms)} }
func Or(terms ...Predicate) Predicate  { return Predicate{op: "or", group: slices.Clone(terms)} }

// Order is one term in an ordered list of sort keys.
type Order struct{ column, direction string }

func Asc(column string) Order  { return Order{column, "asc"} }
func Desc(column string) Order { return Order{column, "desc"} }

// Query describes a root or nested selection and, optionally, a root mutation.
type Query struct {
	table, schema, alias string
	fields               []FieldBuilder
	args                 []Argument
	dirs                 []directive
	members              []Query
	op                   *operation
	cursor               bool
	children             []Query
	where                []Predicate
	require              []Predicate
	order                []Order
	limit, offset        *operand
	action               string
	input                operand
	bindings             map[string]operand
	err                  error
}

// From accepts a table name or a generated table.
func From(table any) Query {
	switch t := table.(type) {
	case string:
		return Query{table: t}
	case interface {
		TableName() string
		SchemaName() string
	}:
		return Query{table: t.TableName(), schema: t.SchemaName()}
	case interface{ TableName() string }:
		return Query{table: t.TableName()}
	default:
		return Query{err: fmt.Errorf("expected a table name, got %T", table)}
	}
}

func (q Query) TableName() string { return q.table }

func (q Query) Schema(schema string) Query {
	q.schema = schema
	return q
}

func (q Query) As(alias string) Query {
	q.alias = alias
	return q
}

// Select appends column names, slices of names, generated columns or Field selections.
func (q Query) Select(fields ...any) Query {
	q.fields = slices.Clip(q.fields)
	for _, field := range fields {
		switch f := field.(type) {
		case []string:
			for _, name := range f {
				q.fields = append(q.fields, FieldBuilder{name: name})
			}
		case FieldBuilder:
			q.fields = append(q.fields, f)
		default:
			q.fields = append(q.fields, Field(field))
		}
	}
	return q
}

// Include adds related selections. Use Directive for a conditional @include.
func (q Query) Include(children ...Query) Query {
	q.children = append(slices.Clip(q.children), children...)
	return q
}

// Where combines all supplied predicates with AND, including previous calls.
func (q Query) Where(terms ...Predicate) Query {
	q.where = append(slices.Clip(q.where), terms...)
	return q
}

// ByID applies an id selector. A composite key can be passed as Object.
func (q Query) ByID(id any) Query { return q.Arg("id", id) }

// Require adds a stored-row condition to an update or delete. The mutation
// fails unless one authorized row matches the selector and all conditions.
func (q Query) Require(terms ...Predicate) Query {
	if len(terms) == 0 {
		q.err = fmt.Errorf("require needs at least one predicate")
	}
	q.require = append(slices.Clip(q.require), terms...)
	return q
}

// RequireOne fails an update or delete unless exactly one authorized row matches.
func (q Query) RequireOne() Query { return q.Arg("require_one", true) }

// IfRevision guards an update to a revision-enabled table selected by ByID.
func (q Query) IfRevision(expected any) Query { return q.Arg("if_revision", expected) }

func (q Query) OrderBy(order ...Order) Query {
	q.order = append(slices.Clip(q.order), order...)
	return q
}

// Limit and Offset accept a nonnegative integer or a named Param.
func (q Query) Limit(n any) Query {
	v := bind(n)
	q.limit = &v
	return q
}

func (q Query) Offset(n any) Query {
	v := bind(n)
	q.offset = &v
	return q
}

func (q Query) mutate(action string, input any) Query {
	if q.action != "" {
		q.err = fmt.Errorf("cannot combine %s and %s", q.action, action)
	}
	q.action = action
	switch values := input.(type) {
	case Bindings:
		if len(values) == 0 {
			q.err = fmt.Errorf("empty mutation bindings")
		}
		q.bindings = make(map[string]operand, len(values))
		for k, v := range values {
			q.bindings[k] = bind(v)
		}
	case Values:
		q.bindObject(values)
	case map[string]any:
		q.bindObject(values)
	default:
		q.input = bind(input)
	}
	return q
}

// Keep an ordinary object as one JSON argument, preserving nested mutations.
// Individual variables need the compiler's object syntax.
func (q *Query) bindObject(values Values) {
	for _, v := range values {
		if _, ok := v.(Param); ok {
			q.bindings = make(map[string]operand, len(values))
			for k, v := range values {
				q.bindings[k] = bind(v)
			}
			return
		}
	}
	q.input = bind(values)
}

func (q Query) Insert(input any) Query        { return q.mutate("insert", input) }
func (q Query) Update(input any) Query        { return q.mutate("update", input) }
func (q Query) Upsert(input any) Query        { return q.mutate("upsert", input) }
func (q Query) Delete() Query                 { return q.mutate("delete", true) }
func (q Query) Restore() Query                { return q.mutate("restore", true) }
func (q Query) Undo(revision any) Query       { return q.mutate("undo", revision) }
func (q Query) Returning(fields ...any) Query { return q.Select(fields...) }

// Run builds and executes one operation using the current caller's context.
func (q Query) Run(ctx context.Context, engine *core.GraphJin, vars ...Vars) (*core.Result, error) {
	return q.run(ctx, engine, nil, vars)
}

// RunWith executes this query with a transaction or other request settings.
func (q Query) RunWith(ctx context.Context, engine *core.GraphJin, vars Vars, rc *core.RequestConfig) (*core.Result, error) {
	return q.run(ctx, engine, rc, []Vars{vars})
}

// RunWithReceipt executes a retry-safe mutation through the core receipt store.
func (q Query) RunWithReceipt(ctx context.Context, engine *core.GraphJin, key string, vars Vars, rc *core.RequestConfig) (*core.Result, core.MutationReceipt, error) {
	doc, raw, err := q.Build(vars)
	if err != nil {
		return nil, core.MutationReceipt{}, err
	}
	return engine.GraphQLWithReceipt(ctx, key, doc.String(), raw, rc)
}

func (q Query) run(ctx context.Context, engine *core.GraphJin, rc *core.RequestConfig, vars []Vars) (*core.Result, error) {
	doc, raw, err := q.Build(vars...)
	if err != nil {
		return nil, err
	}
	return engine.Execute(ctx, doc, raw, rc)
}

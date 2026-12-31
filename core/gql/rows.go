package gql

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

type invalidRowArgument struct{ err error }

// RowQuery builds a flat, trusted statement for core.StoreCompiler. It has
// no Run method. The caller supplies the connection, authorization and all
// row data, using positional Param("v1"), Param("v2"), ... placeholders.
// Strings in expressions are structural literals, never request data.
type RowQuery struct {
	q      Query
	alias  string
	joins  []any
	terms  []Argument
	action string
	all    bool
}

// Rows starts a statement over a logical table in the private store schema.
func Rows(table any) RowQuery { return RowQuery{q: From(table)} }

// Set assigns a row value or expression to a generated column or column name.
func Set(column, value any) Argument {
	return Arg(Field(column).name, value)
}

// Match compares a column with a parameter, structural literal or Ref.
func Match(column any, operator string, value any) Argument {
	return Set(column, Object(Arg(operator, value)))
}

// Ref refers to a column on an aliased row in a join or expression.
func Ref(alias string, column any) objectValue {
	return Object(Arg("col", alias+"."+Field(column).name))
}

// At scopes a group of predicates to an alias.
func At(alias string, terms ...Argument) Argument { return Arg(alias, rowFilter(terms)) }

// Exists tests a correlated source in the current statement.
func Exists(source RowQuery) Argument { return Arg("exists", source.source()) }

// AllOf and AnyOf group predicates without merging repeated column names.
func AllOf(terms ...Argument) Argument { return rowGroup("and", terms) }
func AnyOf(terms ...Argument) Argument { return rowGroup("or", terms) }

func rowGroup(name string, terms []Argument) Argument {
	if len(terms) == 0 {
		return Arg(name, invalidRowArgument{fmt.Errorf("empty %s group", name)})
	}
	items := make([]any, len(terms))
	for i, t := range terms {
		items[i] = Object(t)
	}
	return Arg(name, List(items...))
}

func rowFilter(terms []Argument) objectValue {
	// Column ranges and exact matches can repeat a key. Use an explicit
	// conjunction only when a flat object would lose a condition.
	for i, t := range terms {
		for _, previous := range terms[:i] {
			if t.name == previous.name {
				return Object(AllOf(terms...))
			}
		}
	}
	return Object(terms...)
}

// As sets the SQL row alias used by At and Ref.
func (r RowQuery) As(alias string) RowQuery {
	if !graph.ValidName(alias) {
		r.q.err = fmt.Errorf("invalid row alias %q", alias)
	}
	r.alias = alias
	return r
}

// Join adds a named source. Only cross joins can omit their conditions.
func (r RowQuery) Join(kind string, table any, alias string, on ...Argument) RowQuery {
	target := From(table)
	if target.err != nil || target.schema != "" || !graph.ValidName(target.table) || !graph.ValidName(alias) {
		r.q.err = fmt.Errorf("expected a logical store table and join alias")
		return r
	}
	fields := []Argument{Arg("table", Enum(target.table)), Arg("as", Enum(alias)), Arg("kind", Enum(kind))}
	if kind == "cross" {
		if len(on) != 0 {
			r.q.err = fmt.Errorf("a cross join cannot have conditions")
		}
	} else {
		if (kind != "left" && kind != "inner") || len(on) == 0 {
			r.q.err = fmt.Errorf("expected left or inner join with conditions")
		}
		fields = append(fields, Arg("on", rowFilter(on)))
	}
	r.joins = append(slices.Clip(r.joins), Object(fields...))
	return r
}

func (r RowQuery) Where(terms ...Argument) RowQuery {
	if len(terms) == 0 {
		r.q.err = fmt.Errorf("empty row filter")
	}
	r.terms = append(slices.Clip(r.terms), terms...)
	return r
}

func (r RowQuery) sourceArgs() []Argument {
	var args []Argument
	if r.alias != "" {
		args = append(args, Arg("as", Enum(r.alias)))
	}
	if len(r.joins) > 0 {
		args = append(args, Arg("join", List(r.joins...)))
	}
	if len(r.terms) > 0 {
		args = append(args, Arg("where", rowFilter(r.terms)))
	}
	return args
}

func (r RowQuery) source() any {
	if r.q.err != nil || r.action != "" || len(r.q.fields) != 0 || r.q.hasArguments() || r.q.schema != "" {
		// Invalid sources must fail construction, never drop a filter or limit.
		return invalidRowArgument{fmt.Errorf("expected a row source with only joins and filters")}
	}
	return Object(append([]Argument{Arg("table", Enum(r.q.table))}, r.sourceArgs()...)...)
}

func (r RowQuery) Select(fields ...any) RowQuery {
	r.q = r.q.Select(fields...)
	return r
}

// Distinct returns unique projected rows.
func (r RowQuery) Distinct() RowQuery {
	r.q = r.q.Arg("distinct", true)
	return r
}

func (r RowQuery) OrderBy(order ...Order) RowQuery {
	items := make([]any, len(order))
	for i, o := range order {
		items[i] = Object(Arg("col", o.column), Arg("dir", Enum(o.direction)))
	}
	r.q = r.q.Arg("order_by", List(items...))
	return r
}

func (r RowQuery) GroupBy(columns ...string) RowQuery {
	items := make([]any, len(columns))
	for i, col := range columns {
		items[i] = col
	}
	r.q = r.q.Arg("group_by", List(items...))
	return r
}

func (r RowQuery) Limit(n any) RowQuery    { r.q = r.q.Limit(n); return r }
func (r RowQuery) LockForUpdate() RowQuery { r.q = r.q.Arg("lock", Enum("update")); return r }

func (r RowQuery) write(action string, value any) RowQuery {
	if r.action != "" {
		r.q.err = fmt.Errorf("cannot combine row mutations")
	}
	r.action = action
	r.q.args = append(slices.Clip(r.q.args), Arg(action, value))
	return r
}

// Insert and Update accept ordered Set assignments.
func (r RowQuery) Insert(fields ...Argument) RowQuery {
	if len(fields) == 0 {
		r.q.err = fmt.Errorf("empty insert")
	}
	return r.write("insert", Object(fields...))
}

// InsertFrom maps a filtered or joined row source to the target assignments.
func (r RowQuery) InsertFrom(source RowQuery, fields ...Argument) RowQuery {
	r.q = r.q.Arg("from", source.source())
	return r.Insert(fields...)
}

// InsertBatch binds one positional parameter per column in row-major order.
func (r RowQuery) InsertBatch(count int, columns ...any) RowQuery {
	if count <= 0 || len(columns) == 0 || count > graph.MaxFields*graph.MaxArguments/len(columns) {
		r.q.err = fmt.Errorf("invalid row batch size")
		return r
	}
	rows := make([]any, count)
	fields := make([]Argument, len(columns))
	for i := range rows {
		for j, col := range columns {
			fields[j] = Set(col, Param("v"+strconv.Itoa(i*len(columns)+j+1)))
		}
		rows[i] = Object(fields...)
	}
	return r.write("insert", List(rows...))
}

// UpdateOnConflict copies the selected incoming columns when an insert
// conflicts with the declared key.
func (r RowQuery) UpdateOnConflict(key []string, columns ...string) RowQuery {
	if r.action != "insert" || len(key) == 0 || len(columns) == 0 {
		r.q.err = fmt.Errorf("expected insert, conflict key and update columns")
		return r
	}
	keys := make([]any, len(key))
	for i, name := range key {
		keys[i] = name
	}
	updates := make([]any, len(columns))
	for i, name := range columns {
		updates[i] = name
	}
	r.q = r.q.Arg("on_conflict", Object(
		Arg("columns", List(keys...)), Arg("action", Enum("update")), Arg("set", List(updates...))))
	return r
}

// IgnoreConflict names the declared key for an insert that may already exist.
func (r RowQuery) IgnoreConflict(columns ...any) RowQuery {
	if len(columns) == 0 || r.action != "insert" {
		r.q.err = fmt.Errorf("expected insert and conflict columns")
	}
	keys := make([]any, len(columns))
	for i, c := range columns {
		keys[i] = Enum(Field(c).name)
	}
	r.q = r.q.Arg("on_conflict", Object(Arg("columns", List(keys...)), Arg("action", Enum("ignore"))))
	return r
}

// Returning selects the generated column of a single insert where supported.
func (r RowQuery) Returning(column any) RowQuery {
	if r.action != "insert" || Field(column).name == "" {
		r.q.err = fmt.Errorf("expected insert and return column")
	}
	return r.Select("return_" + Field(column).name)
}

func (r RowQuery) Update(fields ...Argument) RowQuery {
	if len(fields) == 0 {
		r.q.err = fmt.Errorf("empty update")
	}
	return r.write("update", Object(fields...))
}

// UpdateExpr assigns expressions alone or alongside Update.
func (r RowQuery) UpdateExpr(fields ...Argument) RowQuery {
	if len(fields) == 0 {
		r.q.err = fmt.Errorf("empty expression update")
	}
	if r.action == "update" {
		r.q = r.q.Arg("update_expr", Object(fields...))
		return r
	}
	return r.write("update_expr", Object(fields...))
}

func (r RowQuery) Delete() RowQuery { return r.write("delete", true) }

// DeleteAll explicitly clears a private table. It cannot be combined with Where.
func (r RowQuery) DeleteAll() RowQuery {
	r.all = true
	r.q = r.q.Arg("all", true)
	return r.Delete()
}

// Build constructs the operation tree without parsing GraphQL. The private
// compiler verifies the table, columns, expressions and positional parameters.
func (r RowQuery) Build() (core.Document, error) {
	q := r.q
	if q.err != nil {
		return core.Document{}, q.err
	}
	switch {
	case r.action != "" && (r.alias != "" || len(r.joins) > 0):
		return core.Document{}, fmt.Errorf("use InsertFrom for a joined mutation source")
	case q.schema != "":
		return core.Document{}, fmt.Errorf("the store compiler owns the schema")
	case r.action == "insert" && len(r.terms) > 0:
		return core.Document{}, fmt.Errorf("filter the insert source instead")
	case r.all && len(r.terms) > 0:
		return core.Document{}, fmt.Errorf("cannot combine DeleteAll and Where")
	case r.action != "" && r.action != "insert" && !r.all && len(r.terms) == 0:
		return core.Document{}, fmt.Errorf("row mutation requires a filter")
	}
	q.args = append(slices.Clip(q.args), r.sourceArgs()...)
	if r.action != "" && len(q.fields) == 0 {
		q = q.Select("affected_rows")
	}
	doc, bound, err := q.buildOperation(r.action != "")
	if len(bound) > 0 {
		return core.Document{}, fmt.Errorf("row data requires positional parameters")
	}
	return doc, err
}

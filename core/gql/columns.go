package gql

// Table identifies a root in generated bindings. Schema may be empty.
type Table struct {
	Name   string
	Schema string
}

func (t Table) TableName() string  { return t.Name }
func (t Table) SchemaName() string { return t.Schema }

// Column connects a database column to the Go type of its filter values.
// Null checks work independently of the column's value type.
type Column[T any] string

// EqParam compares a column to a named variable supplied at execution.
func (c Column[T]) EqParam(v Param) Predicate { return Eq(string(c), v) }

func (c Column[T]) ColumnName() string        { return string(c) }
func (c Column[T]) Eq(v T) Predicate          { return Eq(string(c), v) }
func (c Column[T]) Neq(v T) Predicate         { return Neq(string(c), v) }
func (c Column[T]) Gt(v T) Predicate          { return Gt(string(c), v) }
func (c Column[T]) Gte(v T) Predicate         { return Gte(string(c), v) }
func (c Column[T]) Lt(v T) Predicate          { return Lt(string(c), v) }
func (c Column[T]) Lte(v T) Predicate         { return Lte(string(c), v) }
func (c Column[T]) In(v []T) Predicate        { return In(string(c), v) }
func (c Column[T]) NotIn(v []T) Predicate     { return NotIn(string(c), v) }
func (c Column[T]) IsNull(yes bool) Predicate { return IsNull(string(c), yes) }
func (c Column[T]) Asc() Order                { return Asc(string(c)) }
func (c Column[T]) Desc() Order               { return Desc(string(c)) }

package ddl

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// TableBuilder and ColumnType are immutable. They build the same syntax tree
// as GraphJin DDL without serializing or parsing a generated document.
type TableBuilder struct {
	definition graph.Type
	err        error
}

type ColumnType struct {
	field graph.TField
	err   error
}

func Table(name string) TableBuilder { return TableBuilder{definition: graph.Type{Name: name}} }

// TableInfo and ColumnInfo describe logical fields before dialect overrides.
type TableInfo = graph.TableInfo
type ColumnInfo = graph.ColumnInfo

// Describe returns a copy of the selectable fields for tooling.
func (b TableBuilder) Describe() (TableInfo, error) {
	if b.err != nil {
		return TableInfo{}, b.err
	}
	if !graph.ValidName(b.definition.Name) || len(b.definition.Fields) == 0 {
		return TableInfo{}, fmt.Errorf("invalid or empty table %q", b.definition.Name)
	}
	for _, f := range b.definition.Fields {
		if !graph.ValidName(f.Name) || f.Type == "" {
			return TableInfo{}, fmt.Errorf("%s: invalid column %q", b.definition.Name, f.Name)
		}
	}
	return b.definition.Selectable(), nil
}

// FromDDL selects one named table from an embedded definition. No sibling
// tables are implicitly added to a migration.
func (b TableBuilder) FromDDL(raw []byte) TableBuilder {
	if b.err != nil {
		return b
	}
	if len(b.definition.Fields) != 0 || len(b.definition.Directives) != 0 {
		b.err = fmt.Errorf("table %q already defined", b.definition.Name)
		return b
	}
	schema, err := graph.ParseSchema(slices.Clone(raw))
	if err != nil {
		b.err = err
		return b
	}
	for _, def := range schema.Types {
		if def.Name == b.definition.Name {
			if len(b.definition.Fields) != 0 || len(b.definition.Directives) != 0 {
				b.err = fmt.Errorf("duplicate table %q", def.Name)
				return b
			}
			b.definition = def
		}
	}
	if len(b.definition.Fields) == 0 {
		b.err = fmt.Errorf("missing table %q", b.definition.Name)
	}
	return b
}

func directive(name string, args ...string) graph.Directive {
	d := graph.Directive{Name: name}
	for i := 0; i < len(args); i += 2 {
		d.Args = append(d.Args, graph.Arg{Name: args[i], Val: &graph.Node{Type: graph.NodeStr, Val: args[i+1]}})
	}
	return d
}
func scalar(name string) ColumnType { return ColumnType{field: graph.TField{Type: name}} }
func Text() ColumnType              { return scalar("Text") }
func Integer() ColumnType           { return scalar("Integer") }
func Bigint() ColumnType            { return scalar("Bigint") }
func Boolean() ColumnType           { return scalar("Boolean") }
func Timestamptz() ColumnType       { return scalar("Timestamptz") }
func JSONB() ColumnType             { return scalar("Jsonb") }
func Real() ColumnType              { return scalar("Real") }
func Varchar(n int) ColumnType {
	c := scalar("Varchar")
	if n < 1 || n > 65535 {
		c.err = fmt.Errorf("invalid varchar size %d", n)
	}
	return c.with(directive("type", "args", strconv.Itoa(n)))
}
func (c ColumnType) with(d graph.Directive) ColumnType {
	for _, old := range c.field.Directives {
		if old.Name == d.Name {
			c.err = fmt.Errorf("duplicate @%s", d.Name)
			return c
		}
	}
	c.field.Directives = append(slices.Clip(c.field.Directives), d)
	return c
}
func (c ColumnType) PrimaryKey() ColumnType { return c.with(directive("id")) }
func (c ColumnType) Generated() ColumnType  { return c.with(directive("generated")) }
func (c ColumnType) Unique() ColumnType     { return c.with(directive("unique")) }
func (c ColumnType) NotNull() ColumnType    { c.field.Required = true; return c }
func (c ColumnType) Now() ColumnType {
	if c.field.Type != "Timestamptz" {
		c.err = fmt.Errorf("Now requires a timestamp")
	}
	return c.with(directive("default", "value", "CURRENT_TIMESTAMP"))
}

// MySQLVarchar preserves the logical Text type while storing a bounded
// string in MySQL and MariaDB, where indexed text needs a length.
func (c ColumnType) MySQLVarchar(n int) ColumnType {
	if c.field.Type != "Text" || n < 1 || n > 65535 {
		c.err = fmt.Errorf("MySQLVarchar requires Text and a valid length")
	}
	return c.with(directive("mysql", "type", fmt.Sprintf("VARCHAR(%d)", n)))
}

// MySQLLongText selects LONGTEXT for large Text columns on MySQL and MariaDB.
func (c ColumnType) MySQLLongText() ColumnType {
	if c.field.Type != "Text" {
		c.err = fmt.Errorf("MySQLLongText requires Text")
	}
	return c.with(directive("mysql", "type", "LONGTEXT"))
}

// SQLiteInteger preserves the INTEGER declaration of legacy boolean columns.
func (c ColumnType) SQLiteInteger() ColumnType {
	if c.field.Type != "Boolean" {
		c.err = fmt.Errorf("SQLiteInteger requires Boolean")
	}
	return c.with(directive("sqlite", "type", "INTEGER"))
}

// Default accepts literals only. Strings are never interpreted as SQL.
func (c ColumnType) Default(value any) ColumnType {
	var literal string
	switch v := value.(type) {
	case bool:
		if c.field.Type == "Boolean" {
			literal = strings.ToUpper(strconv.FormatBool(v))
		}
	case int, int32, int64:
		literal = fmt.Sprint(v)
		switch c.field.Type {
		case "Integer", "Bigint", "Real":
		case "Boolean":
			// Existing SQLite catalogs declare Boolean with numeric 0/1 defaults.
			if literal != "0" && literal != "1" {
				literal = ""
			}
		default:
			literal = ""
		}
	case float64:
		if c.field.Type == "Real" {
			literal = strconv.FormatFloat(v, 'f', -1, 64)
		}
	case string:
		if c.field.Type == "Text" || c.field.Type == "Varchar" || c.field.Type == "Timestamptz" {
			literal = "'" + strings.ReplaceAll(v, "'", "''") + "'"
		}
	}
	if literal == "" {
		c.err = fmt.Errorf("invalid %T default for %s", value, c.field.Type)
	}
	return c.with(directive("default", "value", literal))
}

func (b TableBuilder) Column(name string, c ColumnType) TableBuilder {
	if b.err == nil && c.err != nil {
		b.err = fmt.Errorf("%s.%s: %w", b.definition.Name, name, c.err)
	}
	f := c.field
	f.Name = name
	b.definition.Fields = append(slices.Clip(b.definition.Fields), f)
	return b
}
func (b TableBuilder) with(d graph.Directive) TableBuilder {
	b.definition.Directives = append(slices.Clip(b.definition.Directives), d)
	return b
}
func (b TableBuilder) PrimaryKey(cols ...string) TableBuilder {
	return b.with(directive("primaryKey", "columns", strings.Join(cols, ",")))
}
func (b TableBuilder) Unique(cols ...string) TableBuilder {
	return b.with(directive("unique", "columns", strings.Join(cols, ",")))
}
func (b TableBuilder) Index(name string, cols ...string) TableBuilder {
	return b.with(directive("index", "name", name, "columns", strings.Join(cols, ",")))
}

// IndexWithMySQLPrefix uses the GraphJin DDL 191-character prefix on the
// named column on MySQL and MariaDB. Other dialects index the whole column.
func (b TableBuilder) IndexWithMySQLPrefix(name, prefixColumn string, cols ...string) TableBuilder {
	if !slices.Contains(cols, prefixColumn) {
		b.err = fmt.Errorf("index %q does not include prefix column %q", name, prefixColumn)
	}
	return b.with(directive("index", "name", name, "columns", strings.Join(cols, ","), "mysqlPrefix", prefixColumn))
}
func (b TableBuilder) UniqueIndex(name string, cols ...string) TableBuilder {
	return b.with(directive("index", "name", name, "columns", strings.Join(cols, ","), "unique", "true"))
}
func (b TableBuilder) ForeignKey(cols []string, table string, refs []string, onDelete string) TableBuilder {
	return b.with(directive("foreignKey", "columns", strings.Join(cols, ","), "table", table, "references", strings.Join(refs, ","), "onDelete", onDelete))
}

func (m Migrator) Tables(tables ...TableBuilder) Migrator {
	for _, b := range tables {
		if m.err != nil {
			break
		}
		if b.err != nil {
			m.err = b.err
			break
		}
		m.types = append(slices.Clip(m.types), b.definition)
	}
	return m
}

// Compile renders schema operations without connecting to a database.
func Compile(kind, schema string, tables ...TableBuilder) ([]core.StoreTableDDL, error) {
	return Migrate(nil, kind).Schema(schema).Tables(tables...).compile()
}

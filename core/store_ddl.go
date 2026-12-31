package core

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// StoreTableDDL contains only additive operations on a named private table.
// The service checks the installed columns and indexes before applying them.
// Discovery of the entire source (including application tables) is unnecessary.
type StoreTableDDL struct {
	Name, Qualified, Create string
	Columns                 []SchemaOperation
	Indexes                 []StoreIndexDDL
	Physical                string
	ColumnDefs              []StoreColumnDDL
	PrimaryKey              string
	UniqueKeys              []string
	ForeignKeys             []StoreForeignKeyDDL
	ti                      sdata.DBTable
	keys                    []string
}

// StoreColumnDDL records the physical column after applying dialect overrides.
type StoreColumnDDL struct {
	Name, Type, Default           string
	Required, Generated, Temporal bool
}

// StoreForeignKeyDDL preserves the column order of composite references.
type StoreForeignKeyDDL struct {
	Columns, Table, References, OnDelete string
}

// StoreIndexDDL retains the ordered column list so an existing index can
// be recognized even when the database assigned the name on an older store.
type StoreIndexDDL struct {
	Name, Columns, SQL string
	Unique             bool
}

func storeArg(d graph.Directive, key string) string {
	for _, arg := range d.Args {
		if arg.Name == key {
			return arg.Val.Val
		}
	}
	return ""
}

// StoreSchemaDDL creates the PostgreSQL namespace for the store. Other
// supported stores use a table prefix, without a separate namespace.
func StoreSchemaDDL(schema string) string {
	d := postgresDialect{}
	return "CREATE SCHEMA IF NOT EXISTS " + d.QuoteIdentifier(strings.ReplaceAll(schema, `"`, `""`))
}

// CompileStoreDDL compiles trusted, embedded GraphJin DDL before engine startup.
// Store schemas additionally use type-level keys and named compound indexes.
// Table order is significant: referenced tables precede their dependents.
func CompileStoreDDL(kind, schema string, ddl []byte) ([]StoreTableDDL, error) {
	parsed, err := graph.ParseSchema(ddl)
	if err != nil {
		return nil, err
	}
	return CompileStoreSchema(kind, schema, parsed)
}

var storeType = regexp.MustCompile(`(?i)^(integer|int|bigint|smallint|real|float|double|boolean|text|jsonb|timestamptz|date|longtext|varchar(\([1-9][0-9]{0,4}\))?)$`)
var storeDefault = regexp.MustCompile(`(?i)^(true|false|null|current_timestamp|-?[0-9]+(\.[0-9]+)?|'([^'\\\x00]|'')*')$`)

// CompileStoreSchema is the shared compiler entry for parsed and built definitions.
func CompileStoreSchema(kind, schema string, parsed graph.Schema) ([]StoreTableDDL, error) {
	return compileStoreSchema(kind, schema, parsed, false)
}

func compileMutationStoreDDL(kind string, ddl string) ([]StoreTableDDL, error) {
	parsed, err := graph.ParseSchema([]byte(ddl))
	if err != nil {
		return nil, err
	}
	return compileStoreSchema(kind, "", parsed, true)
}

func compileStoreSchema(kind, schema string, parsed graph.Schema, mutationStore bool) ([]StoreTableDDL, error) {
	d := getDDLDialect(kind)
	if d == nil {
		return nil, fmt.Errorf("unsupported store dialect %q", kind)
	}
	mysql := d.Name() == "mysql" || d.Name() == "mariadb"
	pg := d.Name() == "postgresql"
	extra := mutationStore && (d.Name() == "mssql" || d.Name() == "oracle")
	if !pg && !mysql && d.Name() != "sqlite" && !extra {
		return nil, fmt.Errorf("unsupported store dialect %q", kind)
	}
	delim := d.QuoteIdentifier("")[:1]
	quote := func(s string) string {
		return d.QuoteIdentifier(strings.ReplaceAll(s, delim, delim+delim))
	}
	// A revision journal prefixes the physical table, including any store
	// namespace on databases without schemas. Keep it out of discovery.
	physicalName := func(name string) string {
		if pg || schema == "" {
			return name
		}
		if base, ok := strings.CutPrefix(name, "_gj_revision_"); ok {
			return "_gj_revision_" + schema + "_" + base
		}
		return schema + "_" + name
	}
	table := func(name string) string {
		if schema == "" {
			return quote(name)
		}
		if pg {
			return quote(schema) + "." + quote(name)
		}
		return quote(physicalName(name))
	}
	if len(parsed.Types) == 0 {
		return nil, fmt.Errorf("empty store schema")
	}
	seen := map[string]bool{}
	var result []StoreTableDDL
	for _, t := range parsed.Types {
		if !graph.ValidName(t.Name) || seen[strings.ToLower(t.Name)] || len(t.Fields) == 0 {
			return nil, fmt.Errorf("duplicate or empty table %q", t.Name)
		}
		seen[strings.ToLower(t.Name)] = true
		// Keep store-only annotations out of the application DDL grammar.
		base := append([]graph.TField(nil), t.Fields...)
		for i, field := range t.Fields {
			base[i].Directives = nil
			for _, dir := range field.Directives {
				if dir.Name != "mysql" && dir.Name != "sqlite" && dir.Name != "generated" {
					base[i].Directives = append(base[i].Directives, dir)
				}
			}
		}
		cols, err := qcode.ParseSchemaColumns(schema, t.Name, "", base)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.Name, err)
		}
		plan := StoreTableDDL{Name: t.Name, Qualified: table(t.Name)}
		var body []string
		fields := make(map[string]bool)
		for i, c := range cols {
			if !graph.ValidName(c.Name) || c.Array || fields[c.Name] || pg && len(c.Name) > 63 || mysql && len(c.Name) > 64 {
				return nil, fmt.Errorf("invalid or duplicate column %s.%s", t.Name, c.Name)
			}
			fields[c.Name] = true
			if c.PrimaryKey {
				if plan.PrimaryKey != "" {
					return nil, fmt.Errorf("multiple primary keys for %s", t.Name)
				}
				plan.PrimaryKey = c.Name
			}
			if c.UniqueKey {
				plan.UniqueKeys = append(plan.UniqueKeys, c.Name)
			}
			if c.PrimaryKey || c.UniqueKey {
				plan.keys = append(plan.keys, c.Name)
			}
			auto := false
			typ, def := c.Type, c.Default
			for _, dir := range t.Fields[i].Directives {
				switch dir.Name {
				case "generated":
					auto = true
				case "mysql", "sqlite":
					if dir.Name == "mysql" && mysql || dir.Name == "sqlite" && d.Name() == "sqlite" {
						typ = strings.ToLower(storeArg(dir, "type"))
					}
				case "default", "id", "type", "unique":
				default:
					return nil, fmt.Errorf("%s.%s: unsupported store directive @%s", t.Name, c.Name, dir.Name)
				}
			}
			if !storeType.MatchString(typ) || def != "" && !storeDefault.MatchString(def) {
				return nil, fmt.Errorf("%s.%s: unsupported store type or default", t.Name, c.Name)
			}
			if auto && (!c.PrimaryKey || typ != "bigint" || def != "") {
				return nil, fmt.Errorf("%s.%s: @generated requires Bigint @id", t.Name, c.Name)
			}
			sqlType := d.MapType(typ, false, auto)
			// Store time values are RFC3339 strings on file and MySQL stores.
			// Preserve historical representations for GraphQL discovery on upgrades.
			if mysql {
				switch typ {
				case "timestamptz":
					sqlType = "VARCHAR(64)"
					if def == "CURRENT_TIMESTAMP" {
						def = "''"
					}
				case "jsonb", "longtext":
					sqlType = "LONGTEXT"
				}
				if sqlType == "TEXT" || sqlType == "LONGTEXT" {
					def = ""
				}
			}
			if typ == "boolean" && !extra {
				sqlType = "BOOLEAN"
			}
			if d.Name() == "sqlite" {
				if strings.HasPrefix(typ, "varchar(") {
					sqlType = strings.ToUpper(typ)
				}
				switch def {
				case "TRUE":
					def = "1"
				case "FALSE":
					def = "0"
				}
			}
			physicalType := sqlType
			if auto {
				physicalType = d.MapType(typ, false, false)
			}
			plan.ColumnDefs = append(plan.ColumnDefs, StoreColumnDDL{Name: c.Name, Type: physicalType, Default: d.MapDefault(def), Required: c.NotNull, Generated: auto, Temporal: typ == "timestamptz"})
			if c.PrimaryKey && !auto {
				sqlType += " PRIMARY KEY"
				if c.NotNull && d.Name() == "sqlite" {
					sqlType += " NOT NULL"
				}
			} else if c.NotNull && !auto {
				sqlType += " NOT NULL"
			}
			addType := sqlType
			if c.UniqueKey {
				sqlType += " UNIQUE"
			}
			if def != "" {
				sqlType += " DEFAULT " + d.MapDefault(def)
				addType += " DEFAULT " + d.MapDefault(def)
			}
			field := quote(c.Name) + " " + sqlType
			body = append(body, field)
			plan.Columns = append(plan.Columns, SchemaOperation{Type: "add_column", Table: t.Name, Column: c.Name, SQL: "ALTER TABLE " + plan.Qualified + " ADD COLUMN " + quote(c.Name) + " " + addType})
		}
		for _, dir := range t.Directives {
			arg := func(name string) string { return storeArg(dir, name) }
			names := strings.Split(arg("columns"), ",")
			cols := make([]string, len(names))
			for i, col := range names {
				col = strings.TrimSpace(col)
				if !fields[col] {
					return nil, fmt.Errorf("%s: unknown @%s column %q", t.Name, dir.Name, col)
				}
				names[i] = col
				cols[i] = quote(col)
				if mysql && arg("mysqlPrefix") == col {
					cols[i] += "(191)"
					names[i] += "(191)"
				}
			}
			list := "(" + strings.Join(cols, ", ") + ")"
			if dir.Name == "primaryKey" || dir.Name == "unique" || (dir.Name == "index" && arg("unique") == "true") {
				plan.keys = append(plan.keys, strings.Join(names, ","))
			}
			switch dir.Name {
			case "primaryKey":
				if plan.PrimaryKey != "" {
					return nil, fmt.Errorf("multiple primary keys for %s", t.Name)
				}
				plan.PrimaryKey = strings.Join(names, ",")
				body = append(body, "PRIMARY KEY "+list)
			case "unique":
				plan.UniqueKeys = append(plan.UniqueKeys, strings.Join(names, ","))
				body = append(body, "UNIQUE "+list)
			case "foreignKey":
				refs := strings.Split(arg("references"), ",")
				if len(refs) != len(cols) || !graph.ValidName(arg("table")) || (arg("onDelete") != "" && arg("onDelete") != "restrict" && arg("onDelete") != "cascade") {
					return nil, fmt.Errorf("%s: invalid foreign key", t.Name)
				}
				target := physicalName(arg("table"))
				action := "restrict"
				if arg("onDelete") == "cascade" {
					action = "cascade"
				}
				plan.ForeignKeys = append(plan.ForeignKeys, StoreForeignKeyDDL{Columns: strings.Join(names, ","), Table: target, References: strings.ReplaceAll(arg("references"), " ", ""), OnDelete: action})
				for i, col := range refs {
					if !graph.ValidName(strings.TrimSpace(col)) {
						return nil, fmt.Errorf("%s: invalid reference %q", t.Name, col)
					}
					refs[i] = quote(strings.TrimSpace(col))
				}
				fk := "FOREIGN KEY " + list + " REFERENCES " + table(arg("table")) + " (" + strings.Join(refs, ", ") + ")"
				if arg("onDelete") == "cascade" {
					fk += " ON DELETE CASCADE"
				}
				body = append(body, fk)
			case "index":
				name := arg("name")
				if name == "" {
					return nil, fmt.Errorf("%s: store indexes require a name", t.Name)
				}
				prefix := "CREATE "
				unique := arg("unique") == "true"
				if unique {
					prefix += "UNIQUE "
				}
				prefix += "INDEX "
				if !mysql {
					prefix += "IF NOT EXISTS "
				}
				plan.Indexes = append(plan.Indexes, StoreIndexDDL{
					Name: name, Columns: strings.Join(names, ","), Unique: unique,
					SQL: prefix + quote(name) + " ON " + plan.Qualified + " " + list,
				})
			default:
				return nil, fmt.Errorf("%s: unsupported store directive @%s", t.Name, dir.Name)
			}
		}
		physical := physicalName(t.Name)
		plan.Physical = physical
		plan.ti = sdata.NewDBTable(schema, physical, "table", cols)
		create := "CREATE TABLE IF NOT EXISTS "
		if extra {
			create = "CREATE TABLE "
		}
		plan.Create = create + plan.Qualified + " (\n" + strings.Join(body, ",\n") + "\n)"
		if mysql {
			plan.Create += " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
		}
		result = append(result, plan)
	}
	return result, nil
}

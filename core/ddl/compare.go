package ddl

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// Difference describes a physical difference without authorizing a change.
type Difference struct {
	Kind, Table, Name, Have, Want string
}

// Compare inspects only the tables in the trusted GraphJin DDL. It never writes.
func Compare(ctx context.Context, db *sql.DB, kind, schema string, definition []byte) ([]Difference, error) {
	return Migrate(db, kind).Schema(schema).FromDDL(definition).Compare(ctx)
}

// Compare reports the differences for either input format. No history is
// created and no transformations run during schema comparison.
func (m Migrator) Compare(ctx context.Context) ([]Difference, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.db == nil {
		return nil, fmt.Errorf("missing migration database")
	}
	tables, err := m.compile()
	if err != nil {
		return nil, err
	}
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var out []Difference
	for _, table := range tables {
		installed, err := m.inspect(ctx, conn, table.Physical)
		if err != nil {
			return nil, err
		}
		out = append(out, m.compare(table, installed)...)
	}
	return out, nil
}

func newTarget(kind, schema string) target {
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "postgresql", "pg":
		kind = "postgres"
	case "sqlite3":
		kind = "sqlite"
	}
	return target{kind: kind, schema: schema}
}

var displayWidth = regexp.MustCompile(`^(bigint|int|smallint)\([0-9]+\)$`)
var pgCast = regexp.MustCompile(`::(character varying|text|bigint|integer|smallint|numeric|timestamp with time zone|jsonb?|double precision|real)$`)

func (t target) normalize(v column) column {
	typ := strings.ToLower(strings.TrimSpace(v.Type))
	def := strings.TrimSpace(v.Default)
	if t.mysql() {
		typ = displayWidth.ReplaceAllString(typ, "$1")
		if typ == "boolean" {
			typ = "tinyint(1)"
		}
	}
	if t.kind == "postgres" {
		typ = strings.ReplaceAll(typ, "character varying", "varchar")
		switch typ {
		case "timestamp with time zone":
			typ = "timestamptz"
		case "time with time zone":
			typ = "timetz"
		}
		def = pgCast.ReplaceAllString(def, "")
	}
	if strings.HasPrefix(def, "(") && strings.HasSuffix(def, ")") {
		def = def[1 : len(def)-1]
	}
	if !strings.Contains(typ, "char") && !strings.Contains(typ, "text") {
		if (t.mysql() || t.kind == "postgres") && (strings.Contains(typ, "int") || typ == "boolean") {
			def = strings.Trim(def, "'")
		}
		switch strings.ToLower(def) {
		case "true":
			def = "1"
		case "false":
			def = "0"
		case "now()", "current_timestamp()", "current_timestamp":
			def = "CURRENT_TIMESTAMP"
		}
	}
	if strings.EqualFold(def, "null") {
		def = ""
	}
	v.Type = typ
	v.Default = def
	return v
}

func (t target) compare(want core.StoreTableDDL, have catalog) []Difference {
	var changes []Difference
	diff := func(kind, name, old, new string) {
		changes = append(changes, Difference{kind, want.Name, name, old, new})
	}
	if !have.exists {
		diff("missing_table", want.Name, "", want.Physical)
		return changes
	}
	keys := strings.Split(want.PrimaryKey, ",")
	expected := map[string]bool{}
	for _, raw := range want.ColumnDefs {
		v := t.normalize(raw)
		expected[v.Name] = true
		got, ok := have.columns[v.Name]
		if !ok {
			diff("missing_column", v.Name, "", v.Type)
			continue
		}
		got = t.normalize(got)
		// SQLite stores use both TIMESTAMP and TEXT for Timestamptz.
		// Only this declared logical type accepts the legacy representation.
		if v.Type != got.Type && !(t.kind == "sqlite" && v.Temporal && got.Type == "timestamp") {
			diff("type", v.Name, got.Type, v.Type)
		}
		if v.Default != got.Default {
			diff("default", v.Name, got.Default, v.Default)
		}
		if v.Generated != got.Generated {
			diff("generated", v.Name, fmt.Sprint(got.Generated), fmt.Sprint(v.Generated))
		}
		if slices.Contains(keys, v.Name) && (t.kind != "sqlite" || len(keys) == 1 && v.Type == "integer") {
			v.Required = true
			got.Required = true
		}
		if v.Required != got.Required {
			diff("required", v.Name, fmt.Sprint(got.Required), fmt.Sprint(v.Required))
		}
	}
	for _, name := range have.names() {
		if !expected[name] {
			diff("extra_column", name, have.columns[name].Type, "")
		}
	}
	if want.PrimaryKey != have.primary {
		diff("primary_key", want.Name, have.primary, want.PrimaryKey)
	}
	for _, cols := range want.UniqueKeys {
		if !slices.ContainsFunc(have.indexes, func(i index) bool { return i.unique && !i.unsupported && i.columns == cols }) {
			diff("missing_unique", cols, "", cols)
		}
	}
	for _, fk := range want.ForeignKeys {
		if !slices.Contains(have.refs, fk) {
			diff("foreign_key", fk.Columns, "", fmt.Sprint(fk))
		}
	}
	for _, fk := range have.refs {
		if !slices.Contains(want.ForeignKeys, fk) {
			diff("extra_foreign_key", fk.Columns, fmt.Sprint(fk), "")
		}
	}
	for _, idx := range want.Indexes {
		found := false
		for _, i := range have.indexes {
			same := !i.unsupported && i.unique == idx.Unique && i.columns == idx.Columns
			if i.name == idx.Name {
				found = true
				if !same {
					diff("index", idx.Name, fmt.Sprintf("%s unique=%t unsupported=%t", i.columns, i.unique, i.unsupported), fmt.Sprintf("%s unique=%t", idx.Columns, idx.Unique))
				}
				break
			}
			if same {
				found = true
			}
		}
		if !found {
			diff("missing_index", idx.Name, "", idx.Columns)
		}
	}
	for _, i := range have.indexes {
		if i.primary || slices.Contains(want.UniqueKeys, i.columns) && i.unique {
			continue
		}
		if slices.ContainsFunc(want.Indexes, func(idx core.StoreIndexDDL) bool {
			return idx.Name == i.name || i.unique == idx.Unique && !i.unsupported && i.columns == idx.Columns
		}) {
			continue
		}
		kind := "extra_index"
		if i.unique {
			kind = "extra_unique"
		}
		diff(kind, i.name, i.columns, "")
	}
	return changes
}

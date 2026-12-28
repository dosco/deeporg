package ddl

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// MigrationBuilder describes a versioned transformation of one declared table.
// The desired types and constraints always come from the schema.
type MigrationBuilder struct{ spec migration }
type migration struct {
	ID, Table  string
	Steps      []step
	Repeatable bool
}
type step struct {
	Kind, Column, From string
	Sources            []string
	Value              any
}
type Expression struct {
	sources []string
	value   any
}

func Coalesce(columns ...string) Expression { return Expression{sources: slices.Clone(columns)} }
func Value(v any) Expression                { return Expression{value: v} }

func Migration(id string) MigrationBuilder                    { return MigrationBuilder{migration{ID: id}} }
func (b MigrationBuilder) Table(name string) MigrationBuilder { b.spec.Table = name; return b }
func (b MigrationBuilder) append(s step) MigrationBuilder {
	b.spec.Steps = append(slices.Clip(b.spec.Steps), s)
	return b
}
func (b MigrationBuilder) AddColumn(name string) MigrationBuilder {
	return b.append(step{Kind: "add", Column: name})
}
func (b MigrationBuilder) Backfill(name string, e Expression) MigrationBuilder {
	return b.append(step{Kind: "backfill", Column: name, Sources: e.sources, Value: e.value})
}
func (b MigrationBuilder) RenameColumn(from, to string) MigrationBuilder {
	return b.append(step{Kind: "rename", Column: to, From: from})
}

// ValidateNotNull checks the data without changing the physical constraint.
func (b MigrationBuilder) ValidateNotNull(name string) MigrationBuilder {
	return b.append(step{Kind: "validate", Column: name})
}

// RequireNotNull explicitly authorizes tightening a column declared required.
func (b MigrationBuilder) RequireNotNull(name string) MigrationBuilder {
	return b.append(step{Kind: "require", Column: name})
}

// Repeatable revisits NULL rows written by older binaries after the first run.
func (b MigrationBuilder) Repeatable() MigrationBuilder { b.spec.Repeatable = true; return b }
func (m Migrator) With(steps ...MigrationBuilder) Migrator {
	for _, v := range steps {
		m.versions = append(slices.Clip(m.versions), v.spec)
	}
	return m
}

// AllowRenames is for coordinated upgrades after old writers have stopped.
func (m Migrator) AllowRenames() Migrator { m.additive = false; return m }

type version struct {
	migration
	checksum string
}

func findColumn(table core.StoreTableDDL, name string) (column, bool) {
	for _, c := range table.ColumnDefs {
		if c.Name == name {
			return c, true
		}
	}
	return column{}, false
}

func (src *prepared) compileVersions() error {
	ids := map[string]bool{}
	seen := map[[3]string]bool{}
	for _, v := range src.versions {
		i := slices.IndexFunc(src.tables, func(t core.StoreTableDDL) bool { return t.Name == v.Table })
		if !graph.ValidName(v.ID) || len(v.ID) > 191 || ids[v.ID] || len(v.Steps) == 0 || i < 0 || v.Table == HistoryTable {
			return fmt.Errorf("invalid or duplicate migration %q on %q", v.ID, v.Table)
		}
		ids[v.ID] = true
		table := src.tables[i]
		for _, s := range v.Steps {
			c, ok := findColumn(table, s.Column)
			key := [3]string{v.Table, s.Column, s.Kind}
			if !ok || seen[key] {
				return fmt.Errorf("%s: unknown or duplicate %s on %s.%s", v.ID, s.Kind, v.Table, s.Column)
			}
			seen[key] = true
			switch s.Kind {
			case "rename":
				_, oldDeclared := findColumn(table, s.From)
				if oldDeclared || !graph.ValidName(s.From) || v.Repeatable || len(v.Steps) != 1 {
					return fmt.Errorf("%s: use a separate one-time migration for each rename and omit its old name", v.ID)
				}
			case "require":
				if !c.Required {
					return fmt.Errorf("%s: declare %s as required", v.ID, c.Name)
				}
			case "backfill":
				if err := src.validateFill(table, c, s); err != nil {
					return fmt.Errorf("%s: %w", v.ID, err)
				}
			}
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		src.compiled = append(src.compiled, version{migration: v, checksum: fmt.Sprintf("%x", sha256.Sum256(data))})
	}
	return nil
}

func (src *prepared) validateFill(table core.StoreTableDDL, c column, s step) error {
	if table.PrimaryKey == "" || slices.Contains(strings.Split(table.PrimaryKey, ","), c.Name) || c.Generated {
		return fmt.Errorf("backfill requires a stable primary key and a non-key target")
	}
	if s.Value != nil {
		typ := src.normalize(c).Type
		valid := false
		switch value := s.Value.(type) {
		case int, int32, int64:
			valid = typ == "int" || typ == "integer" || typ == "bigint"
		case bool:
			valid = typ == "boolean" || typ == "tinyint(1)"
		case string:
			valid = strings.Contains(typ, "text") || strings.HasPrefix(typ, "varchar")
			if size, ok := strings.CutPrefix(typ, "varchar("); ok {
				maxLen, err := strconv.Atoi(strings.TrimSuffix(size, ")"))
				valid = err == nil && utf8.RuneCountInString(value) <= maxLen
			}
		}
		if !valid {
			return fmt.Errorf("incompatible value for %s", c.Name)
		}
		return nil
	}
	if len(s.Sources) < 2 {
		return fmt.Errorf("coalesce requires at least two sources")
	}
	for _, name := range s.Sources {
		col, ok := findColumn(table, name)
		if !ok || name == c.Name || src.normalize(col).Type != src.normalize(c).Type {
			return fmt.Errorf("invalid backfill source %q for %s", name, c.Name)
		}
	}
	return nil
}

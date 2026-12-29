// Package storeschema owns the private installation schema. The migration
// planner, private row compiler and column generator share these definitions.
package storeschema

import (
	"fmt"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4/ddl"
)

// Preserve the historical representation on each backend.
var (
	textID        = ddl.Text().PrimaryKey().MySQLVarchar(191)
	emptyText     = ddl.Text().NotNull().Default("")
	emptyText191  = emptyText.MySQLVarchar(191)
	emptyLongText = emptyText.MySQLLongText()
	timestampNow  = ddl.Timestamptz().NotNull().Now()
)

// Within each group, referenced tables precede their dependents.
var groups = map[string][]ddl.TableBuilder{
	"admin":         admin,
	"anchor":        anchor,
	"approvals":     approvals,
	"artifacts":     artifacts,
	"auth":          auth,
	"config":        config,
	"metadata":      metadata,
	"migrations":    {ddl.MigrationHistory()},
	"notifications": notifications,
	"receipt":       receipt,
	"tasks":         tasks,
	"documents":     documents,
	"threads":       threads,
	"usage":         usage,
	"watches":       watches,
	"workspace":     workspace,
}

func Names() []string { return slices.Sorted(maps.Keys(groups)) }

func Group(name string) ([]ddl.TableBuilder, error) {
	tables, ok := groups[name]
	if !ok {
		return nil, fmt.Errorf("unknown store group %q", name)
	}
	return slices.Clone(tables), nil
}

// All includes optional and private tables for offline code generation.
func All() []ddl.TableBuilder {
	var tables []ddl.TableBuilder
	for _, name := range Names() {
		tables = append(tables, groups[name]...)
	}
	return tables
}

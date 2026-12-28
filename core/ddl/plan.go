package ddl

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// Migrator is a value builder. It never discovers or drops undeclared tables.
type Migrator struct {
	target
	db       *sql.DB
	types    []graph.Type
	err      error
	additive bool
	versions []migration
	checks   []func(context.Context, Inspector) error
}

func Migrate(db *sql.DB, kind string) Migrator {
	return Migrator{db: db, target: newTarget(kind, ""), additive: true}
}

// Schema selects a PostgreSQL namespace (created if missing) or a table prefix.
func (m Migrator) Schema(name string) Migrator { m.schema = name; return m }

// Preflight adds a read-only application compatibility check. Use only the
// supplied connection for database reads. Apply repeats checks under the lock.
func (m Migrator) Preflight(check func(context.Context, Inspector) error) Migrator {
	m.checks = append(slices.Clip(m.checks), check)
	return m
}

// FromDDL accepts trusted application definitions in dependency order.
func (m Migrator) FromDDL(definitions ...[]byte) Migrator {
	for _, raw := range definitions {
		if m.err != nil {
			break
		}
		s, err := graph.ParseSchema(slices.Clone(raw))
		if err != nil {
			m.err = err
			break
		}
		m.types = append(slices.Clip(m.types), s.Types...)
	}
	return m
}

// AdditiveOnly is the default. No implicit change ever removes or rewrites data.
func (m Migrator) AdditiveOnly() Migrator { m.additive = true; return m }

type prepared struct {
	Migrator
	tables   []core.StoreTableDDL
	compiled []version
	compiler *core.StoreCompiler
	history  history
}

func (m Migrator) compile() ([]core.StoreTableDDL, error) {
	if m.err != nil {
		return nil, m.err
	}
	return core.CompileStoreSchema(m.kind, m.schema, graph.Schema{Types: m.types})
}

func (m Migrator) prepare() (*prepared, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.db == nil {
		return nil, errors.New("missing migration database")
	}
	tables, err := m.compile()
	if err != nil {
		return nil, err
	}
	p := &prepared{Migrator: m, tables: tables}
	if err := p.validateDefinitions(); err != nil {
		return nil, err
	}
	return p, p.prepareHistory()
}

var ErrUnsafeMigration = errors.New("unsafe migration")
var ErrPlanChanged = errors.New("migration plan changed since review")

// Change describes a planned operation or a reason the entire plan is blocked.
type Change struct {
	Kind, Table, Name, SQL, BlockedReason string
}

type Plan struct {
	source  *prepared
	changes []Change
	done    map[string]bool
	pending []version
	fills   []fill
}

func (p *Plan) Changes() []Change {
	out := slices.Clone(p.changes)
	for _, v := range p.pending {
		out = append(out, Change{Kind: "finish_migration", Table: v.Table, Name: v.ID})
	}
	return out
}

func (p *Plan) Validate() error {
	var reasons []error
	for _, c := range p.changes {
		if c.BlockedReason != "" {
			reasons = append(reasons, fmt.Errorf("%w: %s.%s: %s", ErrUnsafeMigration, c.Table, c.Name, c.BlockedReason))
		}
	}
	return errors.Join(reasons...)
}

// Plan only inspects. A blocked plan is returned with ErrUnsafeMigration so the
// caller can display every issue. The snapshot is never executed as raw SQL.
func (m Migrator) Plan(ctx context.Context) (*Plan, error) {
	src, err := m.prepare()
	if err != nil {
		return nil, err
	}
	db, err := m.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return src.preflight(ctx, db)
}

func (src *prepared) preflight(ctx context.Context, db Inspector) (*Plan, error) {
	for _, check := range src.checks {
		if err := check(ctx, db); err != nil {
			return nil, err
		}
	}
	return src.plan(ctx, db)
}

func (src *prepared) plan(ctx context.Context, db Inspector) (*Plan, error) {
	p := &Plan{source: src}
	if src.kind == "postgres" && src.schema != "" {
		// Avoid requiring database CREATE rights on existing installations.
		var found bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname=$1)", src.schema).Scan(&found); err != nil {
			return nil, err
		}
		if !found {
			p.add("create_schema", src.schema, src.schema, core.StoreSchemaDDL(src.schema))
		}
	}
	if err := p.readHistory(ctx, db); err != nil {
		return nil, err
	}
	for _, table := range src.tables {
		have, err := src.inspect(ctx, db, table.Physical)
		if err != nil {
			return nil, err
		}
		if err = p.planTable(ctx, db, table, have); err != nil {
			return nil, fmt.Errorf("plan %s: %w", table.Name, err)
		}
	}
	return p, p.Validate()
}

func (p *Plan) add(kind, table, name, sql string) {
	p.changes = append(p.changes, Change{Kind: kind, Table: table, Name: name, SQL: sql})
}
func (p *Plan) block(table, name, reason string) {
	p.changes = append(p.changes, Change{Kind: "blocked", Table: table, Name: name, BlockedReason: reason})
}

func (p *Plan) table(ctx context.Context, db Inspector, table core.StoreTableDDL, have catalog) error {
	src := p.source
	for _, d := range src.compare(table, have) {
		switch d.Kind {
		case "missing_table":
			p.add("create_table", table.Name, table.Name, table.Create)
			for _, idx := range table.Indexes {
				if err := p.index(ctx, db, table, have, idx); err != nil {
					return err
				}
			}
		case "missing_column":
			i := slices.IndexFunc(table.ColumnDefs, func(c column) bool { return c.Name == d.Name })
			c := table.ColumnDefs[i]
			if c.Generated || slices.Contains(strings.Split(table.PrimaryKey, ","), c.Name) {
				p.block(table.Name, c.Name, "adding a generated column or primary key requires a separate migration")
				continue
			}
			if c.Required && src.normalize(c).Default == "" || src.kind == "sqlite" && strings.EqualFold(c.Default, "CURRENT_TIMESTAMP") {
				rows, err := exists(ctx, db, table.Qualified, "")
				if err != nil {
					return err
				}
				if rows {
					p.block(table.Name, c.Name, "populated table needs a usable constant default or explicit backfill")
					continue
				}
			}
			// Inline uniqueness is installed as a separately verified index on upgrade.
			p.add("add_column", table.Name, c.Name, table.Columns[i].SQL)
		case "missing_index":
			for _, idx := range table.Indexes {
				if idx.Name == d.Name {
					if err := p.index(ctx, db, table, have, idx); err != nil {
						return err
					}
				}
			}
		case "missing_unique":
			if err := p.index(ctx, db, table, have, src.uniqueIndex(table, d.Name)); err != nil {
				return err
			}
		case "extra_column", "extra_index", "extra_unique", "extra_foreign_key":
			// An older binary can share a store with a newer one.
		default:
			p.block(table.Name, d.Name, fmt.Sprintf("%s mismatch (installed %q, expected %q)", d.Kind, d.Have, d.Want))
		}
	}
	return nil
}

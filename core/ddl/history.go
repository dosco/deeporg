package ddl

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// HistoryTable is reserved only when With is used. A NULL applied_at marks a
// durable intent so even an interrupted MySQL migration pins its checksum.
const HistoryTable = "schema_migrations"

// MigrationHistory returns the definition the planner uses for its receipts.
// Applications can share it with private queries and column generators.
func MigrationHistory() TableBuilder {
	return Table(HistoryTable).
		Column("id", Varchar(191).PrimaryKey()).
		Column("checksum", Varchar(64).NotNull()).
		Column("applied_at", Varchar(64))
}

type history struct {
	table               core.StoreTableDDL
	read, begin, finish core.StoreStatement
}

func (src *prepared) statement(q gql.Query) (core.StoreStatement, error) {
	doc, _, err := q.Build()
	if err != nil {
		return core.StoreStatement{}, err
	}
	s := src.compiler.PrepareDocument(doc)
	return s, s.Err()
}

func (src *prepared) prepareHistory() error {
	if len(src.versions) == 0 {
		return nil
	}
	if err := src.compileVersions(); err != nil {
		return err
	}
	schema := MigrationHistory()
	plans, err := Compile(src.kind, src.schema, schema)
	if err != nil {
		return err
	}
	h := &src.history
	h.table = plans[0]
	// A service can include the history definition in its own schema.
	i := slices.IndexFunc(src.tables, func(t core.StoreTableDDL) bool { return t.Name == HistoryTable })
	if i >= 0 {
		actual := src.tables[i]
		if actual.Create != h.table.Create || len(actual.Indexes) != 0 {
			return fmt.Errorf("incompatible %s definition", HistoryTable)
		}
		h.table = actual
		src.tables = slices.Delete(src.tables, i, i+1)
	}
	src.compiler = core.NewStoreCompiler(src.kind, append(slices.Clip(src.tables), h.table))
	q := gql.From(HistoryTable)
	id := gql.Eq("id", gql.Param("v1"))
	h.read, err = src.statement(q.Where(id).Select("checksum", "applied_at"))
	if err != nil {
		return err
	}
	h.begin, err = src.statement(q.Insert(gql.Bindings{"id": "v1", "checksum": "v2"}).Returning("affected_rows"))
	if err != nil {
		return err
	}
	h.finish, err = src.statement(q.Where(id, gql.Eq("checksum", gql.Param("v2")), gql.IsNull("applied_at", true)).Update(gql.Bindings{"applied_at": "v3"}).Returning("affected_rows"))
	return err
}

func (p *Plan) readHistory(ctx context.Context, db Inspector) error {
	src := p.source
	if len(src.compiled) == 0 {
		return nil
	}
	h := src.history
	have, err := src.inspect(ctx, db, h.table.Physical)
	if err != nil {
		return err
	}
	if !have.exists {
		p.add("create_table", HistoryTable, HistoryTable, h.table.Create)
	} else if differences := src.compare(h.table, have); len(differences) != 0 {
		return fmt.Errorf("%w: incompatible migration history: %+v", ErrUnsafeMigration, differences[0])
	}
	p.done = map[string]bool{}
	for _, v := range src.compiled {
		var checksum string
		var applied sql.NullString
		if have.exists {
			err = h.read.Row(ctx, db, v.ID).Scan(&checksum, &applied)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if err == nil && checksum != v.checksum {
				p.block(v.Table, v.ID, "migration checksum changed")
				continue
			}
		}
		if applied.Valid {
			p.done[v.ID] = true
			continue
		}
		if checksum == "" {
			p.add("begin_migration", v.Table, v.ID, "")
		}
		p.pending = append(p.pending, v)
	}
	return nil
}

func (src *prepared) record(ctx context.Context, db runner, v version, finish bool) error {
	stmt := src.history.begin
	args := []any{v.ID, v.checksum}
	if finish {
		stmt = src.history.finish
		args = append(args, time.Now().UTC().Format(time.RFC3339Nano))
	}
	result, err := stmt.Exec(ctx, db, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("expected one migration record for %s, got %d", v.ID, n)
	}
	return nil
}

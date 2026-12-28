package ddl

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type fill struct {
	table string
	step
	keys       []string
	batch      int
	read, full core.StoreStatement
	compiler   *core.StoreCompiler
}

func (src *prepared) compileFill(table core.StoreTableDDL, s step) (fill, error) {
	keys := strings.Split(table.PrimaryKey, ",")
	f := fill{table: table.Name, step: s, keys: keys, compiler: src.compiler, batch: 128 / len(keys)}
	if f.batch == 0 {
		return f, fmt.Errorf("primary key too wide for batched migration")
	}
	q := gql.From(table.Name).Where(gql.IsNull(s.Column, true)).Select(keys).Limit(f.batch)
	for _, key := range keys {
		q = q.OrderBy(gql.Asc(key))
	}
	var err error
	f.read, err = src.statement(q)
	if err != nil {
		return f, err
	}
	// Reuse the full-width write for every complete batch.
	f.full, err = f.write(f.batch)
	return f, err
}

func (f fill) write(n int) (core.StoreStatement, error) {
	groups := make([]gql.Argument, n)
	terms := make([]gql.Argument, len(f.keys))
	param := 0
	for i := range groups {
		for j, key := range f.keys {
			param++
			terms[j] = gql.Match(key, "eq", gql.Param(fmt.Sprintf("v%d", param)))
		}
		groups[i] = gql.AllOf(terms...)
	}
	var expr any = gql.Param(fmt.Sprintf("v%d", param+1))
	if len(f.Sources) != 0 {
		columns := make([]any, len(f.Sources))
		for i, src := range f.Sources {
			columns[i] = gql.Enum(src)
		}
		expr = gql.Object(gql.Arg("coalesce", gql.List(columns...)))
	}
	doc, err := gql.Rows(f.table).
		Where(gql.Match(f.Column, "is_null", true), gql.AnyOf(groups...)).
		UpdateExpr(gql.Set(f.Column, expr)).Build()
	if err != nil {
		return core.StoreStatement{}, err
	}
	stmt := f.compiler.PrepareDocument(doc)
	return stmt, stmt.Err()
}

func (f fill) readKeys(rows *sql.Rows) ([]any, error) {
	defer rows.Close()
	args := make([]any, 0, f.batch*len(f.keys))
	dest := make([]any, len(f.keys))
	for rows.Next() {
		for i := range dest {
			args = append(args, nil)
			dest[i] = &args[len(args)-1]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for _, v := range args[len(args)-len(dest):] {
			if v == nil {
				return nil, fmt.Errorf("NULL primary key")
			}
		}
	}
	return args, rows.Err()
}

func (f fill) run(ctx context.Context, db runner, after func() error) error {
	for {
		rows, err := f.read.Query(ctx, db)
		if err != nil {
			return err
		}
		args, err := f.readKeys(rows)
		if err != nil || len(args) == 0 {
			return err
		}
		stmt := f.full
		if count := len(args) / len(f.keys); count != f.batch {
			stmt, err = f.write(count)
			if err != nil {
				return err
			}
		}
		if f.Value != nil {
			args = append(args, f.Value)
		}
		res, err := stmt.Exec(ctx, db, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("backfill made no progress")
		}
		if err := after(); err != nil {
			return err
		}
	}
}

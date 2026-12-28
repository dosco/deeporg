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
	keys     []string
	batch    int
	read     core.StoreStatement
	compiler *core.StoreCompiler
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
	return f, f.write(f.batch).Err()
}

// The private compiler owns update_expr. All identifiers came from the
// validated schema. Keys and literal values are bound separately.
func (f fill) write(n int) core.StoreStatement {
	var groups []string
	param := 0
	for range n {
		var terms []string
		for _, key := range f.keys {
			param++
			terms = append(terms, fmt.Sprintf("%s:{eq:$v%d}", key, param))
		}
		groups = append(groups, "{"+strings.Join(terms, ",")+"}")
	}
	expr := fmt.Sprintf("$v%d", param+1)
	if len(f.Sources) != 0 {
		expr = "{coalesce:[" + strings.Join(f.Sources, ",") + "]}"
	}
	return f.compiler.Prepare(fmt.Sprintf("mutation { %s(where:{%s:{is_null:true},or:[%s]},update_expr:{%s:%s}) { affected_rows } }", f.table, f.Column, strings.Join(groups, ","), f.Column, expr))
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
		stmt := f.write(len(args) / len(f.keys))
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

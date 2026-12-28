package ddl

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

func (t target) quote(name string) string {
	q := "\""
	if t.mysql() {
		q = "`"
	}
	return q + strings.ReplaceAll(name, q, q+q) + q
}

func (p *prepared) validateDefinitions() error {
	names := map[string]bool{}
	parents := map[string]core.StoreTableDDL{}
	for _, table := range p.tables {
		if p.kind == "postgres" && (len(table.Physical) > 63 || len(p.schema) > 63) || p.mysql() && len(table.Physical) > 64 {
			return fmt.Errorf("table or namespace too long: %s", table.Physical)
		}
		parents[table.Physical] = table
		for _, fk := range table.ForeignKeys {
			parent, ok := parents[fk.Table]
			if !ok || parent.PrimaryKey != fk.References && !slices.Contains(parent.UniqueKeys, fk.References) && !slices.ContainsFunc(parent.Indexes, func(i core.StoreIndexDDL) bool { return i.Unique && i.Columns == fk.References }) {
				return fmt.Errorf("%s: declare referenced key %s(%s) first", table.Name, fk.Table, fk.References)
			}
		}
		for _, idx := range table.Indexes {
			key := strings.ToLower(idx.Name)
			if p.mysql() {
				key = table.Physical + "." + key
			}
			if !graph.ValidName(idx.Name) || names[key] || p.kind == "postgres" && len(idx.Name) > 63 || p.mysql() && len(idx.Name) > 64 {
				return fmt.Errorf("%s: duplicate or invalid index %q", table.Name, idx.Name)
			}
			names[key] = true
		}
	}
	return nil
}

func exists(ctx context.Context, db Inspector, table, condition string) (bool, error) {
	var yes bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" "+condition+")").Scan(&yes)
	return yes, err
}

func (t target) uniqueIndex(table core.StoreTableDDL, cols string) core.StoreIndexDDL {
	name := fmt.Sprintf("uq_%x", sha256.Sum256([]byte(table.Physical+"."+cols)))[:27]
	list := strings.Split(cols, ",")
	for i, col := range list {
		base, prefix := strings.CutSuffix(col, "(191)")
		list[i] = t.quote(base)
		if prefix {
			list[i] += "(191)"
		}
	}
	return core.StoreIndexDDL{Name: name, Columns: cols, Unique: true, SQL: "CREATE UNIQUE INDEX " + t.quote(name) + " ON " + table.Qualified + " (" + strings.Join(list, ", ") + ")"}
}

func (p *Plan) index(ctx context.Context, db Inspector, table core.StoreTableDDL, have catalog, idx core.StoreIndexDDL) error {
	var taken bool
	var err error
	switch p.source.kind {
	case "sqlite":
		err = db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM main.sqlite_schema WHERE name=? COLLATE NOCASE AND type IN ('index','table','view'))", idx.Name).Scan(&taken)
	case "postgres":
		err = db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=coalesce(nullif($1,''),current_schema()) AND c.relname=$2)", p.source.schema, idx.Name).Scan(&taken)
	default:
		taken = slices.ContainsFunc(have.indexes, func(i index) bool { return strings.EqualFold(i.name, idx.Name) })
	}
	if err != nil {
		return err
	}
	if taken {
		p.block(table.Name, idx.Name, "index name already in use")
		return nil
	}
	if idx.Unique && have.exists {
		duplicates, err := p.source.duplicates(ctx, db, table, have, idx.Columns)
		if err != nil {
			return err
		}
		if duplicates {
			p.block(table.Name, idx.Name, "duplicate values prevent unique index")
			return nil
		}
	}
	p.add("create_index", table.Name, idx.Name, idx.SQL)
	return nil
}

// Group using the same prefix and NULL semantics as the target index. A
// missing column will initially contain its constant default on every row.
func (t target) duplicates(ctx context.Context, db Inspector, table core.StoreTableDDL, have catalog, cols string) (bool, error) {
	var group, filter []string
	for _, col := range strings.Split(cols, ",") {
		name, prefix := strings.CutSuffix(col, "(191)")
		if _, ok := have.columns[name]; !ok {
			for _, c := range table.ColumnDefs {
				if c.Name == name && t.normalize(c).Default == "" {
					return false, nil
				}
			}
			continue
		}
		q := t.quote(name)
		filter = append(filter, q+" IS NOT NULL")
		if prefix {
			q = "LEFT(" + q + ",191)"
		}
		group = append(group, q)
	}
	if len(group) == 0 {
		return exists(ctx, db, table.Qualified, "LIMIT 1 OFFSET 1")
	}
	return exists(ctx, db, table.Qualified, "WHERE "+strings.Join(filter, " AND ")+" GROUP BY "+strings.Join(group, ",")+" HAVING COUNT(*)>1")
}

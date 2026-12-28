package ddl

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// Project explicit renames before comparing. A restart may observe either
// side, but never guess intent if both (or neither) are present.
func (p *Plan) rename(table core.StoreTableDDL, have *catalog, s step, done bool) {
	old, src := have.columns[s.From]
	_, dst := have.columns[s.Column]
	if !src && dst {
		return
	}
	if done || !src || dst || p.source.additive {
		p.block(table.Name, s.Column, "ambiguous or unauthorized rename from "+s.From)
		return
	}
	q := p.source.quote
	p.add("rename_column", table.Name, s.Column, "ALTER TABLE "+table.Qualified+" RENAME COLUMN "+q(s.From)+" TO "+q(s.Column))
	delete(have.columns, s.From)
	old.Name = s.Column
	have.columns[s.Column] = old
	replace := func(names string) string {
		cols := strings.Split(names, ",")
		for i, c := range cols {
			if c == s.From {
				cols[i] = s.Column
			}
		}
		return strings.Join(cols, ",")
	}
	have.primary = replace(have.primary)
	for i := range have.indexes {
		have.indexes[i].columns = replace(have.indexes[i].columns)
	}
	for i := range have.refs {
		have.refs[i].Columns = replace(have.refs[i].Columns)
	}
}

func (p *Plan) planTable(ctx context.Context, db Inspector, table core.StoreTableDDL, have catalog) error {
	var steps []step
	for _, v := range p.source.compiled {
		if v.Table != table.Name {
			continue
		}
		done := p.done[v.ID]
		if done && !have.exists {
			p.block(table.Name, v.ID, "previously migrated table is missing")
			continue
		}
		for _, s := range v.Steps {
			if s.Kind == "rename" {
				if have.exists {
					p.rename(table, &have, s, done)
				}
				continue
			}
			if _, ok := have.columns[s.Column]; !ok && done {
				p.block(table.Name, s.Column, "previously migrated column is missing")
			}
			if !done || v.Repeatable || s.Kind == "validate" {
				steps = append(steps, s)
			}
		}
	}
	if !have.exists || len(steps) == 0 {
		return p.table(ctx, db, table, have)
	}
	// Install required columns as nullable first when a transformation is
	// needed. Comparison still checks the original type and default.
	staged := table
	staged.ColumnDefs = slices.Clone(table.ColumnDefs)
	staged.Columns = slices.Clone(table.Columns)
	var tighten []column
	for i, c := range table.ColumnDefs {
		current, present := have.columns[c.Name]
		if !slices.ContainsFunc(steps, func(s step) bool { return s.Kind == "require" && s.Column == c.Name }) || current.Required {
			continue
		}
		if !present && p.source.normalize(c).Default != "" {
			continue
		}
		if !present {
			rows, err := exists(ctx, db, table.Qualified, "")
			if err != nil {
				return err
			}
			if !rows {
				continue
			}
		}
		if have.custom[c.Name] {
			p.block(table.Name, c.Name, "column attributes cannot be preserved while tightening the constraint")
			continue
		}
		if p.source.kind == "sqlite" {
			p.block(table.Name, c.Name, "SQLite cannot tighten an existing column in place on supported versions; use a constant default for new columns or ValidateNotNull")
			continue
		}
		staged.ColumnDefs[i].Required = false
		staged.Columns[i].SQL = strings.Replace(staged.Columns[i].SQL, " NOT NULL", "", 1)
		tighten = append(tighten, c)
	}
	if err := p.table(ctx, db, staged, have); err != nil {
		return err
	}
	if p.Validate() != nil {
		return nil
	}
	for _, s := range steps {
		if s.Kind == "add" {
			continue
		}
		c, _ := findColumn(table, s.Column)
		_, present := have.columns[s.Column]
		if !present && p.source.normalize(c).Default != "" {
			continue
		}
		where := ""
		if present {
			where = "WHERE " + p.source.quote(s.Column) + " IS NULL"
		}
		nulls, err := exists(ctx, db, table.Qualified, where)
		if err != nil {
			return err
		}
		if !nulls {
			continue
		}
		if s.Kind == "backfill" {
			if err := p.planBackfill(ctx, db, table, have, s, where); err != nil {
				return err
			}
		} else if !slices.ContainsFunc(steps, func(f step) bool { return f.Kind == "backfill" && f.Column == s.Column }) {
			p.block(table.Name, s.Column, "NULL values violate validation")
		}
	}
	for _, c := range tighten {
		name := p.source.quote(c.Name)
		sql := "ALTER TABLE " + table.Qualified
		if p.source.mysql() {
			sql += " MODIFY COLUMN " + name + " " + c.Type + " NOT NULL"
			if c.Default != "" {
				sql += " DEFAULT " + c.Default
			}
		} else {
			sql += " ALTER COLUMN " + name + " SET NOT NULL"
		}
		p.add("require_not_null", table.Name, c.Name, sql)
	}
	return nil
}

func (p *Plan) planBackfill(ctx context.Context, db Inspector, table core.StoreTableDDL, have catalog, s step, where string) error {
	if len(s.Sources) != 0 {
		var terms []string
		if where != "" {
			terms = append(terms, strings.TrimPrefix(where, "WHERE "))
		}
		definite := false
		for _, name := range s.Sources {
			if _, ok := have.columns[name]; ok {
				terms = append(terms, p.source.quote(name)+" IS NULL")
				continue
			}
			c, _ := findColumn(table, name)
			if p.source.normalize(c).Default != "" {
				definite = true
			}
		}
		if !definite {
			condition := ""
			if len(terms) > 0 {
				condition = "WHERE " + strings.Join(terms, " AND ")
			}
			bad, err := exists(ctx, db, table.Qualified, condition)
			if err != nil {
				return err
			}
			if bad {
				p.block(table.Name, s.Column, "backfill has rows with no non-NULL source")
				return nil
			}
		}
	}
	// A unique target needs a separately validated mapping. Otherwise a
	// partially committed MySQL backfill could fail halfway through.
	for _, key := range table.UniqueKeys {
		if slices.Contains(strings.Split(key, ","), s.Column) {
			p.block(table.Name, s.Column, "backfill before declaring a unique key")
			return nil
		}
	}
	for _, idx := range have.indexes {
		if idx.unique && slices.Contains(strings.Split(idx.columns, ","), s.Column) {
			p.block(table.Name, s.Column, "backfill touches a unique index")
			return nil
		}
	}
	for _, idx := range table.Indexes {
		if idx.Unique && slices.Contains(strings.Split(idx.Columns, ","), s.Column) {
			p.block(table.Name, s.Column, "backfill before declaring a unique index")
			return nil
		}
	}
	fill, err := p.source.compileFill(table, s)
	if err != nil {
		return fmt.Errorf("compile backfill: %w", err)
	}
	p.fills = append(p.fills, fill)
	p.add("backfill", table.Name, s.Column, "")
	return nil
}

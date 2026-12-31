package qcode

import (
	"fmt"
	"strconv"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

type SoftDeletePolicy struct {
	Column string `mapstructure:"column" json:"column" yaml:"column"`
}

type SoftDeleteMutation struct {
	Column  sdata.DBColumn
	Restore bool
}

func (co *Compiler) SoftDeletePolicy(schema, table string) (SoftDeletePolicy, bool) {
	if co == nil {
		return SoftDeletePolicy{}, false
	}
	p, ok := co.c.SoftDeletes[[2]string{schema, table}]
	return p, ok
}

func (co *Compiler) softDeleteFilter(t sdata.DBTable, deleted bool) *Exp {
	p, ok := co.SoftDeletePolicy(t.Schema, t.Name)
	if !ok {
		return nil
	}
	col, _ := t.ColumnExists(p.Column)
	exp := newExpOp(OpEquals)
	exp.Left.Col = col
	exp.Right.ValType = ValBool
	exp.Right.Val = strconv.FormatBool(deleted)
	if co.s.DBType() == "mongodb" && !deleted {
		// MongoDB does not apply column defaults on insert. Missing markers
		// stay active until the first lifecycle write sets the field.
		exp.Op, exp.Right.Val = OpNotEquals, "true"
	}
	return exp
}

func (co *Compiler) applySoftDelete(qc *QCode, sel *Select) error {
	p, protected := co.SoftDeletePolicy(sel.Ti.Schema, sel.Ti.Name)
	if qc.restore && sel.ParentID == -1 && !protected {
		return fmt.Errorf("restore requires soft deletion on %s", sel.Ti.Name)
	}
	if err := co.checkSoftDeleteRelations(sel.Where.Exp); err != nil {
		return err
	}
	if !protected {
		return nil
	}
	if sel.ParentID == -1 && qc.SType == QTDelete {
		col, _ := sel.Ti.ColumnExists(p.Column)
		qc.SoftDelete = &SoftDeleteMutation{Column: col, Restore: qc.restore}
		qc.RequireOne = true
	}
	if co.s.DBType() == "cassandra" && sel.ParentID == -1 && qc.SType == QTUpdate {
		qc.RequireOne = true
	}
	if qc.SType != QTInsert || sel.ParentID != -1 || qc.InsertConflictAction == ConflictGet {
		appendFilter := co.softDeleteFilter(sel.Ti, qc.restore && sel.ParentID == -1)
		addAndFilterLast(&sel.Where, appendFilter)
	}
	return nil
}

func (co *Compiler) checkSoftDeleteRelations(exp *Exp) error {
	if exp == nil || len(co.c.SoftDeletes) == 0 {
		return nil
	}
	for _, join := range exp.Joins {
		for _, t := range []sdata.DBTable{join.Rel.Left.Ti, join.Rel.Right.Ti} {
			if _, ok := co.SoftDeletePolicy(t.Schema, t.Name); ok {
				return fmt.Errorf("relationship predicate on %s needs a direct active-row selection with soft deletion", t.Name)
			}
		}
	}
	for _, child := range exp.Children {
		if err := co.checkSoftDeleteRelations(child); err != nil {
			return err
		}
	}
	return nil
}

func (co *Compiler) checkSoftDeleteWrite(qc *QCode, m *Mutate) error {
	p, ok := co.SoftDeletePolicy(m.Ti.Schema, m.Ti.Name)
	if !ok {
		return nil
	}
	switch m.Type {
	case MTDelete:
		if m.ParentID != -1 || qc.SoftDelete == nil || len(qc.Mutates) != 1 {
			return fmt.Errorf("soft deletion requires one root on %s", m.Ti.Name)
		}
	case MTUpsert, MTConnect, MTDisconnect:
		return fmt.Errorf("soft deletion on %s does not allow a write that can reuse an archived row", m.Ti.Name)
	case MTUpdate:
		if m.ParentID != -1 {
			addAndFilterLast(&m.Where, co.softDeleteFilter(m.Ti, false))
		}
		fallthrough
	case MTInsert:
		if m.Type == MTInsert && co.s.DBType() == "cassandra" {
			m.ArchiveColumn = p.Column
		}
		for _, col := range m.Cols {
			if col.Col.Name == p.Column {
				return fmt.Errorf("use delete or restore to change %s.%s", m.Ti.Name, p.Column)
			}
		}
		for _, col := range m.RCols {
			if col.Col.Name == p.Column {
				return fmt.Errorf("cannot assign the soft deletion column %s.%s", m.Ti.Name, p.Column)
			}
		}
	}
	return nil
}

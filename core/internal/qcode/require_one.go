package qcode

import "errors"

func checkRequireOne(qc *QCode) error {
	if !qc.RequireOne {
		return nil
	}
	if len(qc.Roots) != 1 || len(qc.Mutates) != 1 || len(qc.HasuraMutations) != 0 ||
		qc.Revision != nil || qc.Remotes != 0 {
		return errors.New("require_one needs one database table update or delete")
	}
	m := &qc.Mutates[0]
	sel := &qc.Selects[qc.Roots[0]]
	if m.SelID != sel.ID || m.ParentID != -1 || !m.WritesTable ||
		(m.Type != MTUpdate && m.Type != MTDelete) || m.Array || len(m.RCols) != 0 ||
		m.Where.Exp != nil || sel.Where.Exp == nil || sel.SkipRender != SkipTypeNone ||
		m.Ti.Type != "" || len(m.Ti.PrimaryCols) == 0 {
		return errors.New("require_one needs a flat update or delete with a filter on a keyed table")
	}
	for _, col := range m.Cols {
		if col.Col.PrimaryKey || col.Col.MergeOnUpdate {
			return errors.New("require_one cannot change a primary key or a merge-on-update column")
		}
	}
	return nil
}

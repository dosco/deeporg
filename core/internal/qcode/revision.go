package qcode

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

func (co *Compiler) compileRevisionArgs(qc *QCode, sel *Select, args []graph.Arg) error {
	var expected, key *graph.Node
	var undo bool
	for _, a := range args {
		switch a.Name {
		case "id":
			if key != nil {
				return errors.New("multiple revision row keys")
			}
			key = a.Val
		case "undo", "if_revision":
			if expected != nil {
				return errors.New("supply exactly one revision precondition")
			}
			if err := validateArg(a, graph.NodeVar, graph.NodeStr); err != nil {
				return err
			}
			expected = a.Val
			undo = a.Name == "undo"
		case "update":
		default:
			return fmt.Errorf("unsupported argument on a revision update: %s", a.Name)
		}
	}
	if expected == nil {
		return nil
	}
	policy, ok := co.c.Revisions[[2]string{sel.Ti.Schema, sel.Ti.Name}]
	if !ok || qc.SType != QTUpdate || sel.ParentID != -1 || key == nil || qc.Revision != nil {
		return errors.New("revision preconditions require a single protected update by primary key")
	}
	if undo && len(policy.HistoryColumns) == 0 {
		return errors.New("undo requires revision history")
	}
	if co.s.DBType() != "mongodb" && sel.Ti.HasCompositePK() && key.Type != graph.NodeObj {
		return errors.New("revision update requires the complete primary key")
	}
	single := Select{Ti: sel.Ti, Field: Field{ParentID: -1}}
	if err := co.compileArgID(&single, graph.Arg{Name: "id", Val: key}); err != nil {
		return err
	}
	qc.Revision = &RevisionUpdate{Policy: policy, Expected: expected, Key: single.Where.Exp, Undo: undo}
	return nil
}

func (co *Compiler) checkRevisionTargets(qc *QCode) error {
	if len(co.c.Revisions) == 0 {
		return nil
	}
	if qc.Revision != nil && (len(qc.Mutates) != 1 || len(qc.Roots) != 1 || !qc.Mutates[0].WritesTable) {
		return errors.New("revision checks require exactly one row mutation")
	}
	for i := range qc.Mutates {
		m := &qc.Mutates[i]
		if !m.WritesTable {
			continue
		}
		policy, ok := co.c.Revisions[[2]string{m.Ti.Schema, m.Ti.Name}]
		if !ok {
			continue
		}
		if qc.Revision == nil || len(qc.Mutates) != 1 || len(qc.Roots) != 1 || m.Type != MTUpdate || m.ParentID != -1 || m.Array || m.Data.Type == graph.NodeList || len(m.RCols) > 0 || len(qc.HasuraMutations) > 0 {
			return fmt.Errorf("%s requires a single update by id with if_revision, or undo", m.Ti.Name)
		}
		if m.Where.Exp != nil {
			return errors.New("row inputs cannot carry extra revision predicates")
		}
		if qc.Selects[m.SelID].SkipRender != SkipTypeNone {
			return errors.New("conditional revision roots are unsupported")
		}
		if qc.Remotes != 0 {
			return errors.New("remote selections cannot participate in a revision update")
		}
		// Source owner/account presets restate the equality condition that
		// already pins this row. Keep the predicate and omit the redundant
		// assignment, including when undo restores other columns.
		m.Cols = slices.DeleteFunc(m.Cols, func(c MColumn) bool {
			return c.Set && (c.Value == "$account_id" || c.Value == "$user_id") && revisionPresetGuard(qc.Selects[m.SelID].Where.Exp, c)
		})
		for _, col := range m.Cols {
			if col.Col.PrimaryKey || col.Col.Name == policy.Column || col.Col.MergeOnUpdate {
				return fmt.Errorf("cannot assign key, revision or merge-on-update column %s", col.Col.Name)
			}
			if len(policy.HistoryColumns) > 0 && (!slices.Contains(policy.HistoryColumns, col.Col.Name) || col.Set) {
				return fmt.Errorf("audited updates require a restorable column: %s", col.Col.Name)
			}
		}
	}
	return nil
}

func revisionPresetGuard(ex *Exp, c MColumn) bool {
	if ex == nil {
		return false
	}
	if ex.Op == OpAnd {
		return slices.ContainsFunc(ex.Children, func(child *Exp) bool { return revisionPresetGuard(child, c) })
	}
	return ex.Op == OpEquals && ex.Left.Col.Table == c.Col.Table && ex.Left.Col.Name == c.Col.Name && ex.Right.ValType == ValVar && c.Value == "$"+ex.Right.Val && len(ex.Joins) == 0 && len(ex.Left.Path) == 0 && ex.CastType == ""
}

// RevisionPolicy returns the compiled policy for a physical table.
func (co *Compiler) RevisionPolicy(schema, table string) (RevisionPolicy, bool) {
	if co == nil {
		return RevisionPolicy{}, false
	}
	p, ok := co.c.Revisions[[2]string{schema, table}]
	return p, ok
}

package psql

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

type MatchPlan struct {
	Find, Count, Write, Result MutationStatement
	ReadBefore                 *qcode.Select
}

func MatchKeyName(i int) string { return "@match_key:" + strconv.Itoa(i) }

func AddMatchKey(sel *qcode.Select, keys []sdata.DBColumn) {
	for i, key := range keys {
		equals := &qcode.Exp{Op: qcode.OpEquals}
		equals.Left.ID, equals.Left.Col = -1, key
		equals.Right.ID, equals.Right.ValType, equals.Right.Val = -1, qcode.ValVar, MatchKeyName(i)
		if sel.Where.Exp == nil {
			sel.Where.Exp = equals
		} else {
			sel.Where.Exp = &qcode.Exp{Op: qcode.OpAnd, Children: []*qcode.Exp{sel.Where.Exp, equals}}
		}
	}
}

// CompileMatch uses the same write filter for candidate selection and the
// mutation. The captured key prevents a different row from taking the place
// of the candidate between statements.
func (co *Compiler) CompileMatch(qc *qcode.QCode, mode dialect.MatchSQL) (*MatchPlan, error) {
	if next, ok := co.dialect.(dialect.RenderScoped); ok {
		scoped := *co
		scoped.dialect = next.ForRender()
		co = &scoped
	}
	m := qc.Mutates[0]
	sel := qc.Selects[m.SelID]
	d := co.dialect
	target := d.QuoteIdentifier(m.Ti.SQLName())
	if schema := m.Ti.SQLSchema(); schema != "" {
		target = d.QuoteIdentifier(schema) + "." + target
	}
	var buildErr error
	compile := func(render func(*compilerContext)) MutationStatement {
		var b bytes.Buffer
		var md Metadata
		c := compilerContext{Compiler: co, qc: qc, md: &md, w: &b, mutation: true, columnScope: m.Ti}
		render(&c)
		if c.err != nil {
			buildErr = c.err
		}
		return MutationStatement{SQL: b.String(), Metadata: md}
	}
	filter := func(c *compilerContext) {
		c.renderExp(m.Ti, sel.Where.Exp, false)
	}
	candidate := func(c *compilerContext) {
		c.WriteString(mode.SelectPrefix)
		for i, key := range m.Ti.PrimaryCols {
			if i > 0 {
				c.WriteString(", ")
			}
			c.WriteString(d.QuoteIdentifier(key.SQLName()))
		}
		c.WriteString(" FROM " + target + " WHERE ")
		filter(c)
		c.WriteString(mode.SelectSuffix)
	}
	count := func(c *compilerContext) {
		c.WriteString("SELECT COUNT(*) FROM (")
		candidate(c)
		c.WriteString(") " + d.QuoteIdentifier("_gj_matches"))
	}
	keyOnly := qcode.Select{Ti: m.Ti}
	AddMatchKey(&keyOnly, m.Ti.PrimaryCols)
	warehouse, _ := dialect.RevisionSQLFor(d.Name())
	p := &MatchPlan{Find: compile(candidate)}
	if d.Name() == "bigquery" {
		p.Count = compile(count)
	}
	if mode.LockRange {
		p.Count = compile(func(c *compilerContext) {
			c.WriteString("SELECT COUNT(*) FROM " + target + " WHERE (")
			filter(c)
			c.WriteString(") AND (")
			c.renderExp(m.Ti, keyOnly.Where.Exp, false)
			c.WriteString(")")
		})
	}
	p.Write = compile(func(c *compilerContext) {
		if soft := qc.SoftDelete; soft != nil {
			c.WriteString("UPDATE " + target + " SET " + d.QuoteIdentifier(soft.Column.SQLName()) + " = ")
			d.RenderLiteral(c, strconv.FormatBool(!soft.Restore), qcode.ValBool)
		} else if m.Type == qcode.MTDelete {
			c.WriteString("DELETE FROM " + target)
		} else {
			c.WriteString("UPDATE " + target + " SET ")
			for i, col := range m.Cols {
				if i > 0 {
					c.WriteString(", ")
				}
				c.WriteString(d.QuoteIdentifier(col.Col.SQLName()) + " = ")
				if m.IsJSON && !col.Set {
					renderMatchPatch(c, col)
				} else {
					c.renderColumnValue(m, col)
				}
			}
		}
		c.WriteString(" WHERE (")
		filter(c)
		c.WriteString(") AND (")
		c.renderExp(m.Ti, keyOnly.Where.Exp, false)
		c.WriteString(")")
		if !mode.LockRange && d.Name() != "bigquery" {
			c.WriteString(" AND (")
			count(c)
			c.WriteString(") = 1")
		}
		if warehouse.CheckKeyCount {
			// A warehouse may accept duplicate declared primary keys. Avoid
			// selecting or returning a sibling row with the same key.
			c.WriteString(" AND (SELECT COUNT(*) FROM " + target + " WHERE ")
			c.renderExp(m.Ti, keyOnly.Where.Exp, false)
			c.WriteString(") = 1")
		}
	})
	if buildErr != nil {
		return nil, fmt.Errorf("compile require_one: %w", buildErr)
	}
	return p, nil
}

func renderMatchPatch(c *compilerContext, col qcode.MColumn) {
	bind := func() { c.renderParam(Param{Name: "@field:" + col.FieldName, Type: col.Col.Type}) }
	if renderer, ok := c.dialect.(dialect.RevisionPatchRenderer); ok {
		renderer.RenderRevisionPatch(c, bind, col.Col)
		return
	}
	c.dialect.RenderCast(c, bind, col.Col.Type)
}

func (co *Compiler) CompileMongoMatch(qc *qcode.QCode) (*MatchPlan, error) {
	d := co.dialect.(*dialect.MongoDBDialect).ForRender().(*dialect.MongoDBDialect)
	scoped := *co
	scoped.dialect = d
	var find, write bytes.Buffer
	p := new(MatchPlan)
	c := compilerContext{Compiler: &scoped, qc: qc, md: &p.Find.Metadata, w: &find, mutation: true}
	d.RenderMatchCandidates(&c, qc)
	if c.err != nil {
		return nil, c.err
	}
	writePlan := *qc
	writePlan.Selects = append([]qcode.Select(nil), qc.Selects...)
	root := &writePlan.Selects[qc.Roots[0]]
	AddMatchKey(root, root.Ti.PrimaryCols[:1])
	c.w, c.md = &write, &p.Write.Metadata
	c.qc = &writePlan
	d.CompileFullMutation(&c, &writePlan)
	p.Find.SQL, p.Write.SQL = find.String(), write.String()
	return p, c.err
}

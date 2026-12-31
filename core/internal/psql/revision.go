package psql

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

type MutationStatement struct {
	SQL      string
	Metadata Metadata
}
type RevisionPlan struct{ KeyCount, Before, Update, After, Verify, Result MutationStatement }

// CompileRevision uses the same role predicates and parameter renderer as ordinary
// updates. Snapshots copy native SQL values straight between tables.
func (co *Compiler) CompileRevision(qc *qcode.QCode) (*RevisionPlan, error) {
	if next, ok := co.dialect.(dialect.RenderScoped); ok {
		scoped := *co
		scoped.dialect = next.ForRender()
		co = &scoped
	}
	if mongo, ok := co.dialect.(*dialect.MongoDBDialect); ok {
		var b bytes.Buffer
		var md Metadata
		c := compilerContext{Compiler: co, qc: qc, md: &md, w: &b, mutation: true}
		mongo.CompileFullMutation(&c, qc)
		return &RevisionPlan{Update: MutationStatement{SQL: b.String(), Metadata: md}}, c.err
	}
	m := qc.Mutates[0]
	sel := qc.Selects[m.SelID]
	r := qc.Revision
	d := co.dialect
	quote := d.QuoteIdentifier
	ti := m.Ti
	base := quote(ti.SQLName())
	history := quote(dialect.RevisionHistoryName(d.Name(), ti.SQLName()))
	if schema := ti.SQLSchema(); schema != "" {
		prefix := quote(schema) + "."
		base = prefix + base
		history = prefix + history
	}
	rev, _ := ti.ColumnExists(r.Policy.Column)
	revCol := quote(rev.SQLName())
	fields := make([]string, 0, len(ti.PrimaryCols)+len(r.Policy.HistoryColumns))
	for _, pk := range ti.PrimaryCols {
		fields = append(fields, quote(pk.SQLName()))
	}
	for _, name := range r.Policy.HistoryColumns {
		col, _ := ti.ColumnExists(name)
		fields = append(fields, quote(col.SQLName()))
	}
	cols := strings.Join(fields, ", ")
	var buildErr error
	compile := func(render func(*compilerContext)) MutationStatement {
		var b bytes.Buffer
		var md Metadata
		c := compilerContext{Compiler: co, qc: qc, md: &md, w: &b, mutation: true, columnScope: ti}
		render(&c)
		if c.err != nil {
			buildErr = c.err
		}
		return MutationStatement{b.String(), md}
	}
	param := func(c *compilerContext, name string) { c.renderParam(Param{Name: "@" + name, Type: "text"}) }
	caps, _ := dialect.RevisionSQLFor(d.Name())
	// Preserve native UUID equality. Text revisions are opaque identifiers,
	// including when the column normally folds case. CHAR pads its values.
	prefix, suffix := caps.TextPrefix, caps.TextSuffix
	typ := strings.ToLower(strings.SplitN(rev.Type, "(", 2)[0])
	switch typ {
	case "uuid":
		prefix, suffix = "", ""
	case "char", "character", "nchar":
		prefix, suffix = prefix+"RTRIM(", ")"+suffix
	}
	predicate := func(c *compilerContext, after bool) {
		c.WriteString("(")
		if after {
			c.renderExp(ti, r.Key, false)
		} else {
			c.renderExp(ti, sel.Where.Exp, false)
		}
		c.WriteString(") AND " + prefix + revCol + suffix + " = " + prefix)
		if after {
			param(c, "match_next")
		} else {
			param(c, "match_seen")
		}
		c.WriteString(suffix)
	}
	original := func(c *compilerContext, col string) {
		c.WriteString("SELECT " + col + " FROM " + history + " h WHERE h.gj_change = ")
		param(c, "seen")
		c.WriteString(" AND h.gj_phase = 'before' AND h.gj_shape = ")
		param(c, "shape")
		c.WriteString(" AND (" + caps.TextPrefix + "h.gj_scope" + caps.TextSuffix + " = " + caps.TextPrefix)
		param(c, "scope")
		c.WriteString(caps.TextSuffix + " OR (h.gj_scope IS NULL AND ")
		c.renderParam(Param{Name: "@unscoped", Type: "integer"})
		c.WriteString(" = 1))")
		keys := r.Key.Children
		if r.Key.Op != qcode.OpAnd {
			keys = []*qcode.Exp{r.Key}
		}
		for _, k := range keys {
			c.WriteString(" AND h." + quote(k.Left.Col.SQLName()) + " = ")
			ec := expContext{compilerContext: c, ti: ti}
			ec.renderVal(k)
		}
	}
	snapshot := func(after bool) MutationStatement {
		return compile(func(c *compilerContext) {
			c.WriteString("INSERT INTO " + history + " (gj_change,gj_phase,gj_previous,gj_undo,gj_actor,gj_role,gj_scope,gj_shape,gj_at," + cols + ") SELECT ")
			param(c, "next")
			if after {
				c.WriteString(", 'after', ")
			} else {
				c.WriteString(", 'before', ")
			}
			param(c, "seen")
			c.WriteString(", ")
			if r.Undo {
				param(c, "seen")
			} else {
				c.WriteString("NULL")
			}
			for _, name := range []string{"actor", "role", "scope", "shape"} {
				c.WriteString(", ")
				param(c, name)
			}
			c.WriteString(", CURRENT_TIMESTAMP, " + cols + " FROM " + base)
			if !after {
				c.WriteString(caps.ReadHint)
			}
			c.WriteString(" WHERE ")
			predicate(c, after)
			if !after {
				c.WriteString(caps.LockSuffix)
			}
		})
	}
	p := new(RevisionPlan)
	if caps.CheckKeyCount {
		p.KeyCount = compile(func(c *compilerContext) {
			c.WriteString("SELECT COUNT(*) FROM " + base + " WHERE ")
			c.renderExp(ti, r.Key, false)
		})
	}
	if len(r.Policy.HistoryColumns) > 0 {
		p.Before = snapshot(false)
		p.After = snapshot(true)
	} else {
		p.Verify = compile(func(c *compilerContext) {
			c.WriteString("SELECT COUNT(*) FROM " + base + " WHERE ")
			predicate(c, true)
		})
	}
	p.Update = compile(func(c *compilerContext) {
		c.WriteString("UPDATE " + base + " SET ")
		for _, col := range m.Cols {
			c.WriteString(quote(col.Col.SQLName()) + " = ")
			switch {
			case r.Undo:
				c.WriteString("(")
				original(c, "h."+quote(col.Col.SQLName()))
				c.WriteString(")")
			case m.IsJSON && !col.Set:
				bind := func() { c.renderParam(Param{Name: "@field:" + col.FieldName, Type: col.Col.Type}) }
				if values, ok := d.(dialect.RevisionPatchRenderer); ok {
					values.RenderRevisionPatch(c, bind, col.Col)
				} else {
					bind()
				}
			default:
				c.renderColumnValue(m, col)
			}
			c.WriteString(", ")
		}
		c.WriteString(revCol + " = ")
		param(c, "next")
		c.WriteString(" WHERE ")
		predicate(c, false)
		if r.Undo {
			c.WriteString(" AND EXISTS (")
			original(c, "1")
			c.WriteString(")")
		}
	})
	if buildErr != nil {
		return nil, fmt.Errorf("compile revision update: %w", buildErr)
	}
	return p, nil
}

package psql

import (
	"bytes"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// CompileRevisionRead only addresses the validated history table and key. The
// caller separately authorizes the current source row and visible columns.
func (co *Compiler) CompileRevisionRead(t sdata.DBTable, key *qcode.Exp, columns []sdata.DBColumn, byTime bool) (MutationStatement, error) {
	var b bytes.Buffer
	var md Metadata
	c := compilerContext{Compiler: co, w: &b, md: &md, mutation: true, columnScope: t}
	caps, _ := dialect.RevisionSQLFor(co.dialect.Name())
	q := co.dialect.QuoteIdentifier
	history := q(dialect.RevisionHistoryName(co.dialect.Name(), t.SQLName()))
	source := q(t.SQLName())
	if t.SQLSchema() != "" {
		history = q(t.SQLSchema()) + "." + history
		source = q(t.SQLSchema()) + "." + source
	}
	names := []string{"gj_change", "gj_previous", "gj_phase"}
	if byTime {
		names[2] = "gj_at"
	}
	for _, col := range columns {
		names = append(names, q(col.SQLName()))
	}
	// Qualify the stored key with the alias used by the source predicate.
	c.WriteString("SELECT " + strings.Join(names, ", ") + " FROM " + history + " " + q(t.SQLName()) + " WHERE (")
	c.renderExp(t, key, false)
	param := func(name string) { c.renderParam(Param{Name: name, Type: "text"}) }
	if byTime {
		c.WriteString(") AND gj_phase = 'after'")
	} else {
		c.WriteString(") AND (gj_change = ")
		param("@history_revision")
		c.WriteString(" OR (gj_previous = ")
		param("@history_revision")
		c.WriteString(" AND gj_phase = 'before'))")
	}
	c.WriteString(" AND gj_shape = ")
	param("@history_shape")
	c.WriteString(" AND ((" + caps.TextPrefix + "gj_scope" + caps.TextSuffix + " = " + caps.TextPrefix)
	param("@history_scope")
	c.WriteString(caps.TextSuffix + ") OR (gj_scope IS NULL AND ")
	c.renderParam(Param{Name: "@history_unscoped", Type: "integer"})
	c.WriteString(" = 1))")
	if caps.CheckKeyCount {
		// An informational key cannot safely join an authorized row to
		// history if another source row with the same key is present.
		c.WriteString(" AND (SELECT COUNT(*) FROM " + source + " " + q(t.SQLName()) + " WHERE ")
		c.renderExp(t, key, false)
		c.WriteString(") = 1")
	}
	return MutationStatement{SQL: b.String(), Metadata: md}, c.err
}

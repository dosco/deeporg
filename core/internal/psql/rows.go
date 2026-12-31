package psql

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// RowTable comes from exactly the same schema as the migration plan.
type RowTable struct {
	Ti        sdata.DBTable
	Qualified string
	Keys      []string
}

// rowContext emits one statement with native row/command results. It is only
// used with trusted service documents, never by an HTTP GraphQL request.
type rowContext struct {
	*compilerContext
	rd      dialect.RowDialect
	tables  map[string]RowTable
	aliases map[string]sdata.DBTable
	project map[string]bool
	base    RowTable
	alias   string
}
type rowArgs map[string]*graph.Node

func argsOf(args []graph.Arg) rowArgs {
	m := rowArgs{}
	for _, a := range args {
		m[a.Name] = a.Val
	}
	return m
}

func object(n *graph.Node) rowArgs {
	m := rowArgs{}
	if n != nil {
		for _, v := range n.Children {
			m[v.Name] = v
		}
	}
	return m
}

func (a rowArgs) val(k string) string {
	if n := a[k]; n != nil {
		return n.Val
	}
	return ""
}

func (r *rowContext) allow(a rowArgs, keys ...string) {
	for k := range a {
		if !slices.Contains(keys, k) {
			r.fail("unsupported argument %q", k)
		}
	}
}

func (r *rowContext) fail(f string, v ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(f, v...)
	}
}

func (r *rowContext) write(s string)     { r.w.WriteString(s) }
func (r *rowContext) qi(s string) string { return r.dialect.QuoteIdentifier(s) }

// Reject duplicate input fields rather than discarding one side of a
// condition when lowering an object to named arguments.
func checkRowObject(n *graph.Node) error {
	if n == nil {
		return fmt.Errorf("missing row argument")
	}
	if n.Type == graph.NodeObj && len(n.Children) != len(object(n)) {
		return fmt.Errorf("duplicate input field in %s", n.Name)
	}
	for _, child := range n.Children {
		if err := checkRowObject(child); err != nil {
			return err
		}
	}
	return nil
}

func (c *Compiler) CompileRows(tables map[string]RowTable, op graph.Operation) (string, Metadata, error) {
	rd, ok := c.dialect.(dialect.RowDialect)
	if !ok {
		return "", Metadata{}, fmt.Errorf("unsupported row dialect %q", c.dialect.Name())
	}
	if len(op.Fields) < 2 || len(op.Fields[0].Children) != len(op.Fields)-1 || len(op.Directives) != 0 {
		return "", Metadata{}, fmt.Errorf("expected one flat store operation")
	}
	var b bytes.Buffer
	var md Metadata
	r := rowContext{compilerContext: &compilerContext{Compiler: c, w: &b, md: &md}, rd: rd, tables: tables, aliases: map[string]sdata.DBTable{}}
	root := op.Fields[0]
	for _, f := range op.Fields {
		for _, arg := range f.Args {
			if err := checkRowObject(arg.Val); err != nil {
				return "", md, err
			}
		}
		if len(f.Directives) > 0 {
			return "", md, fmt.Errorf("store directives are unsupported")
		}
	}
	a := argsOf(root.Args)
	if len(a) != len(root.Args) {
		return "", md, fmt.Errorf("duplicate argument")
	}
	r.scope(root.Name, a)
	switch op.Type {
	case graph.OpQuery:
		r.allow(a, "as", "join", "where", "order_by", "limit", "offset", "group_by", "lock", "distinct")
		r.write("SELECT ")
		if a.val("distinct") == "true" {
			r.write("DISTINCT ")
		}
		for i, f := range op.Fields[1:] {
			if i != 0 {
				r.write(", ")
			}
			fa := argsOf(f.Args)
			r.allow(fa, "from", "expr")
			if n := fa["expr"]; n != nil {
				r.value(n)
			} else {
				name := f.Name
				if t := fa.val("from"); t != "" {
					name = t + "." + name
				}
				r.column(name)
			}
			if f.Alias != "" {
				if r.project == nil {
					r.project = make(map[string]bool)
				}
				if r.project[f.Alias] {
					r.fail("duplicate projection alias %q", f.Alias)
				}
				r.project[f.Alias] = true
				r.write(" AS " + r.qi(f.Alias))
			}
		}
		r.from(a)
		r.filter(a, false)
		r.page(a)
		if a["lock"] != nil {
			if a.val("lock") != "update" || rd.RowLock() == "" {
				r.fail("row lock unsupported")
			}
			r.write(rd.RowLock())
		}
	case graph.OpMutate:
		if len(op.Fields) != 2 || len(op.Fields[1].Args) != 0 {
			r.fail("expected one mutation result")
		}
		result := op.Fields[1].Name
		if a["insert"] != nil {
			r.allow(a, "insert", "on_conflict", "from")
			r.insert(a)
			if result != "affected_rows" {
				if !r.dialect.SupportsReturning() || !strings.HasPrefix(result, "return_") {
					r.fail("expected affected_rows or return_column")
				} else {
					r.write(" RETURNING ")
					r.write(r.target(strings.TrimPrefix(result, "return_")))
				}
			}
		} else {
			if result != "affected_rows" {
				r.fail("expected affected_rows")
			}
			if a.val("delete") == "true" && a["delete"].Type == graph.NodeBool {
				r.allow(a, "delete", "where", "all")
				r.write("DELETE FROM " + r.base.Qualified)
			} else {
				r.allow(a, "update", "update_expr", "where", "all")
				r.write("UPDATE " + r.base.Qualified + " SET ")
				if r.assign(a, false) == 0 {
					r.fail("empty update")
				}
			}
			r.filter(a, true)
		}
	default:
		r.fail("unsupported operation")
	}
	return b.String(), md, r.err
}

func (r *rowContext) scope(name string, a rowArgs) {
	t, ok := r.tables[name]
	if !ok {
		r.fail("unknown store table %q", name)
		return
	}
	r.base = t
	r.alias = a.val("as")
	if r.alias == "" {
		r.alias = t.Ti.Name
	} else if a["as"].Type != graph.NodeLabel {
		r.fail("invalid alias")
	}
	r.aliases[r.alias] = t.Ti
	if n := a["join"]; n != nil {
		for _, j := range n.Children {
			p := object(j)
			r.allow(p, "table", "as", "kind", "on")
			jt, ok := r.tables[p.val("table")]
			alias := p.val("as")
			if !ok || alias == "" || p["as"].Type != graph.NodeLabel {
				r.fail("invalid join")
				return
			}
			if _, exists := r.aliases[alias]; exists {
				r.fail("duplicate alias %q", alias)
			}
			r.aliases[alias] = jt.Ti
		}
	}
}

func (r *rowContext) from(a rowArgs) {
	r.write(" FROM " + r.base.Qualified)
	if a["as"] != nil {
		r.write(" AS " + r.qi(r.alias))
	}
	if n := a["join"]; n != nil {
		for _, j := range n.Children {
			p := object(j)
			switch p.val("kind") {
			case "left":
				r.write(" LEFT JOIN ")
			case "cross":
				r.write(" CROSS JOIN ")
			case "", "inner":
				r.write(" JOIN ")
			default:
				r.fail("invalid join kind")
			}
			r.write(r.tables[p.val("table")].Qualified + " AS " + r.qi(p.val("as")))
			if p.val("kind") != "cross" {
				r.write(" ON ")
				r.predicate(p["on"], " AND ")
			}
		}
	}
}

func (r *rowContext) resolve(name string) (sdata.DBColumn, error) {
	alias, col, ok := strings.Cut(name, ".")
	if !ok {
		alias, col = r.alias, name
	}
	t, ok := r.aliases[alias]
	if !ok {
		return sdata.DBColumn{}, fmt.Errorf("unknown alias %q", alias)
	}
	c, err := t.GetColumn(col)
	c.Table = alias
	return c, err
}

func (r *rowContext) target(name string) string {
	col, err := r.base.Ti.GetColumn(name)
	if err != nil {
		r.fail("%v", err)
	}
	return r.qi(col.Name)
}

func (r *rowContext) column(name string) {
	c, err := r.resolve(name)
	if err != nil {
		r.fail("%v", err)
		return
	}
	r.colWithTable(c.Table, c.Name)
}

func (r *rowContext) filter(a rowArgs, write bool) {
	if n := a["where"]; n != nil {
		if a["all"] != nil {
			r.fail("cannot combine where and all")
		}
		r.write(" WHERE ")
		r.predicate(n, " AND ")
	} else if write && (a.val("all") != "true" || a["all"].Type != graph.NodeBool) {
		r.fail("store writes require where or all:true")
	}
}

func (r *rowContext) predicate(n *graph.Node, sep string) {
	if n == nil || len(n.Children) == 0 {
		r.fail("empty predicate")
		return
	}
	r.write("(")
	for i, v := range n.Children {
		if i != 0 {
			r.write(sep)
		}
		switch v.Name {
		case "", "and":
			r.predicate(v, " AND ")
		case "or":
			r.predicate(v, " OR ")
		case "not":
			r.write("NOT ")
			r.predicate(v, " AND ")
		case "exists":
			sub := *r
			sub.aliases = maps.Clone(r.aliases)
			p := object(v)
			r.allow(p, "table", "as", "join", "where")
			sub.scope(p.val("table"), p)
			r.write("EXISTS (SELECT 1")
			sub.from(p)
			sub.filter(p, false)
			r.write(")")
		case "always":
			if v.Type != graph.NodeBool {
				r.fail("expected a boolean")
			}
			r.write(v.Val)
		default:
			if _, ok := r.aliases[v.Name]; ok {
				sub := *r
				sub.alias = v.Name
				sub.predicate(v, " AND ")
				continue
			}
			col, err := r.resolve(v.Name)
			if err != nil || len(v.Children) == 0 {
				r.fail("invalid predicate %q on %s", v.Name, r.alias)
				return
			}
			for k, x := range v.Children {
				if k > 0 {
					r.write(" AND ")
				}
				if x.Name == "coalesce_eq" && len(x.Children) == 2 {
					r.write("COALESCE(")
					r.colWithTable(col.Table, col.Name)
					r.write(", ")
					r.value(x.Children[0])
					r.write(") = ")
					r.value(x.Children[1])
					continue
				}
				if x.Name == "exact" {
					r.write(r.rd.ExactColumn(r.qi(col.Table)+"."+r.qi(col.Name)) + " = ")
					r.value(x)
					continue
				}
				ex, err := qcode.RowComparison(col, x, r.resolve)
				if err != nil {
					r.fail("%v", err)
					return
				}
				r.renderExp(r.base.Ti, ex, false)
			}
		}
	}
	r.write(")")
}

func (r *rowContext) page(a rowArgs) {
	if n := a["group_by"]; n != nil {
		r.write(" GROUP BY ")
		for i, g := range n.Children {
			if i != 0 {
				r.write(", ")
			}
			r.column(g.Val)
		}
	}
	if n := a["order_by"]; n != nil {
		r.write(" ORDER BY ")
		for i, v := range n.Children {
			if i != 0 {
				r.write(", ")
			}
			name, dir := v.Name, v.Val
			if v.Type == graph.NodeObj {
				p := object(v)
				name, dir = p.val("col"), p.val("dir")
			}
			if r.project[name] {
				r.write(r.qi(name))
			} else {
				r.column(name)
			}
			switch dir {
			case "asc":
				r.write(" ASC")
			case "desc":
				r.write(" DESC")
			default:
				r.fail("invalid ordering")
			}
		}
	}
	name := r.dialect.Name()
	if name == "mssql" || name == "oracle" {
		if a["limit"] == nil && a["offset"] == nil {
			return
		}
		if a["order_by"] == nil && name == "mssql" {
			r.fail("SQL Server pagination requires ordering")
			return
		}
		if off := a["offset"]; off != nil {
			r.write(" OFFSET ")
			r.value(off)
			r.write(" ROWS")
		} else if name == "mssql" {
			r.write(" OFFSET 0 ROWS")
		}
		if limit := a["limit"]; limit != nil {
			r.write(" FETCH NEXT ")
			r.value(limit)
			r.write(" ROWS ONLY")
		}
		return
	}
	for _, k := range []string{"limit", "offset"} {
		if n := a[k]; n != nil {
			if n.Type != graph.NodeNum && n.Type != graph.NodeVar {
				r.fail("invalid %s", k)
			}
			r.write(" " + strings.ToUpper(k) + " ")
			r.value(n)
		}
	}
}

func (r *rowContext) value(v *graph.Node) {
	if v == nil {
		r.fail("missing value")
		return
	}
	switch v.Type {
	case graph.NodeVar:
		r.renderParam(Param{Name: v.Val})
	case graph.NodeStr:
		r.dialect.RenderLiteral(r, v.Val, qcode.ValStr)
	case graph.NodeNum:
		r.dialect.RenderLiteral(r, v.Val, qcode.ValNum)
	case graph.NodeBool:
		r.dialect.RenderLiteral(r, v.Val, qcode.ValBool)
	case graph.NodeLabel:
		if v.Val == "null" {
			r.write("NULL")
		} else {
			r.column(v.Val)
		}
	case graph.NodeObj:
		if len(v.Children) != 1 {
			r.fail("invalid scalar expression")
			return
		}
		c := v.Children[0]
		switch c.Name {
		case "col":
			r.column(c.Val)
		case "avg", "count", "max", "min", "sum":
			r.write(strings.ToUpper(c.Name) + "(")
			if c.Val == "*" && c.Name == "count" {
				r.write("*")
			} else {
				r.column(c.Val)
			}
			r.write(")")
		case "coalesce":
			r.write("COALESCE(")
			for i, x := range c.Children {
				if i > 0 {
					r.write(", ")
				}
				r.value(x)
			}
			r.write(")")
		case "case":
			a := object(c)
			r.allow(a, "when", "then", "else")
			r.write("CASE WHEN ")
			r.predicate(a["when"], " AND ")
			r.write(" THEN ")
			r.value(a["then"])
			r.write(" ELSE ")
			r.value(a["else"])
			r.write(" END")
		default:
			ex, err := qcode.RowExpression(r.base.Ti, v)
			if err == nil {
				err = r.renderScalarExp(nil, ex)
			}
			if err != nil {
				r.fail("%v", err)
			}
		}
	default:
		r.fail("unsupported value for %q", v.Name)
	}
}

func (r *rowContext) assign(a rowArgs, conflict bool) int {
	seen := map[string]bool{}
	for _, key := range []string{"set", "update", "update_expr"} {
		n := a[key]
		if n == nil {
			continue
		}
		for _, f := range n.Children {
			name := f.Name
			if key == "set" {
				name = f.Val
			}
			if seen[name] {
				r.fail("duplicate assignment to %q", name)
			}
			if len(seen) > 0 {
				r.write(", ")
			}
			seen[name] = true
			q := r.target(name)
			r.write(q + " = ")
			if key == "set" && conflict {
				r.write(r.rd.IncomingColumn(q))
			} else {
				r.value(f)
			}
		}
	}
	return len(seen)
}

func (r *rowContext) insert(a rowArgs) {
	rows := []*graph.Node{a["insert"]}
	if rows[0].Type == graph.NodeList {
		rows = rows[0].Children
	}
	if len(rows) == 0 || len(rows[0].Children) == 0 {
		r.fail("empty insert")
		return
	}
	fields := rows[0].Children
	r.write("INSERT INTO " + r.base.Qualified + " (")
	for i, f := range fields {
		if i > 0 {
			r.write(", ")
		}
		r.write(r.target(f.Name))
	}
	r.write(") ")
	sub := *r
	src := object(a["from"])
	if a["from"] != nil {
		r.allow(src, "table", "as", "join", "where")
		sub.aliases = map[string]sdata.DBTable{}
		sub.scope(src.val("table"), src)
		if len(rows) != 1 {
			r.fail("insert from requires a single mapping")
		}
		r.write("SELECT ")
	} else {
		r.write("VALUES ")
	}
	for i, row := range rows {
		if i != 0 {
			r.write(", ")
		}
		if a["from"] == nil {
			r.write("(")
		}
		if len(row.Children) != len(fields) {
			r.fail("inconsistent insert columns")
			return
		}
		for k, v := range row.Children {
			if k != 0 {
				r.write(", ")
			}
			if fields[k].Name != v.Name {
				r.fail("inconsistent insert columns")
				return
			}
			sub.value(v)
		}
		if a["from"] == nil {
			r.write(")")
		}
	}
	if a["from"] != nil {
		sub.from(src)
		sub.filter(src, false)
	}
	if n := a["on_conflict"]; n != nil {
		p := object(n)
		r.allow(p, "columns", "action", "set", "update_expr")
		var names, cols []string
		if cs := p["columns"]; cs != nil {
			for _, c := range cs.Children {
				names = append(names, c.Val)
				cols = append(cols, r.target(c.Val))
			}
		}
		if len(cols) == 0 || !slices.Contains(r.base.Keys, strings.Join(names, ",")) {
			r.fail("invalid conflict target %v on %s", names, r.base.Ti.Name)
			return
		}
		if r.rd.ImplicitConflictTarget() {
			provided := object(rows[0])
			for _, key := range r.base.Keys {
				if key == strings.Join(names, ",") {
					continue
				}
				complete := true
				for _, name := range strings.Split(key, ",") {
					if provided[name] == nil {
						complete = false
						break
					}
				}
				if complete {
					r.fail("ambiguous conflict target, also matches %s", key)
					return
				}
			}
		}
		ignore := p.val("action") == "ignore"
		if ignore && (p["set"] != nil || p["update_expr"] != nil) {
			r.fail("ignore cannot update columns")
			return
		}
		clause := r.rd.RowConflict(strings.Join(cols, ", "), cols[0], ignore)
		if clause == "" {
			r.fail("store conflict clause is unsupported")
			return
		}
		r.write(clause)
		if !ignore && (p.val("action") != "update" || r.assign(p, true) == 0) {
			r.fail("invalid conflict action")
		}
	}
}

package core

import (
	"context"
	"errors"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/internal/util"
	"github.com/dosco/graphjin/core/v4/whereop"
)

// CompletionRequest describes the cursor, without the query, literals or
// variables. Path contains field names, never the response aliases.
type CompletionRequest struct {
	Operation string   `json:"operation"`
	Path      []string `json:"path"`
	Scope     string   `json:"scope"`
	Prefix    string   `json:"prefix"`
}

type Completion struct {
	Label  string `json:"label"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

const completionLimit = 40

func (r CompletionRequest) Valid() bool {
	switch r.Operation {
	case "query", "subscription", "mutation":
	default:
		return false
	}
	switch r.Scope {
	case "field", "argument", "where", "order_by", "directive":
	case "insert", "update", "upsert":
		if r.Operation != "mutation" || len(r.Path) != 1 {
			return false
		}
	default:
		return false
	}
	if len(r.Path) > 16 || len(r.Prefix) > 256 || (r.Prefix != "" && !isPublicGraphQLName(r.Prefix)) {
		return false
	}
	for _, part := range r.Path {
		if len(part) > 256 || !isPublicGraphQLName(part) {
			return false
		}
	}
	return true
}

// Complete returns a bounded prefix match from the current compiler. Only
// unfiltered names are indexed. Every lookup, including a typed path,
// checks the caller again and never builds an introspection document.
func (g *GraphJin) Complete(ctx context.Context, r CompletionRequest) ([]Completion, error) {
	if !r.Valid() {
		return nil, errors.New("invalid completion context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	c := completionSearch{CompletionRequest: r, visibility: gj.metadataVisibility(ctx), items: []Completion{}}
	if !c.visibility.allowed {
		return nil, errors.New("data role unavailable")
	}
	c.Prefix = strings.ToLower(r.Prefix)
	if r.Scope == "directive" {
		for _, d := range dirTypes {
			c.add(d.name, "directive", "")
		}
	} else {
		for _, name := range gj.sortedDatabaseNames() {
			if db := gj.databases[name]; db != nil && db.schema != nil && db.qcodeCompiler != nil {
				c.search(db)
			}
			if len(c.items) == completionLimit || ctx.Err() != nil {
				break
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !SourceAccessStillCurrent(ctx) || g.Load() != gj {
		return nil, errors.New("access or schema changed during completion")
	}
	return c.items, nil
}

type completionSearch struct {
	CompletionRequest
	visibility metadataVisibility
	items      []Completion
}

func (c *completionSearch) name(name string) string {
	if c.visibility.gj.conf.EnableCamelcase {
		return util.ToCamel(name)
	}
	return name
}

func (c *completionSearch) add(label, kind, detail string) bool {
	if len(c.items) >= completionLimit {
		return false
	}
	if len(label) <= 256 && strings.HasPrefix(strings.ToLower(label), c.Prefix) && isPublicGraphQLName(label) {
		for _, item := range c.items {
			if item.Label == label {
				return true
			}
		}
		if len(detail) > 96 {
			detail = ""
		}
		c.items = append(c.items, Completion{label, kind, detail})
	}
	return len(c.items) < completionLimit
}

var completionWrites = []struct {
	name string
	op   qcode.QType
}{{"insert", qcode.QTInsert}, {"update", qcode.QTUpdate}, {"upsert", qcode.QTUpsert}, {"delete", qcode.QTDelete}}

func (c *completionSearch) visible(db *dbContext, t sdata.DBTable, root bool) bool {
	v := c.visibility
	if t.Blocked || t.Type == "virtual" {
		return false
	}
	if t.Type == "openapi_mutation" {
		op, _, ok := v.gj.openapiRuntime.MutationByRoot(t.Name)
		return root && c.Operation == "mutation" && ok && v.gj.conf.authorizeOpenAPIOperation(v.ctx, op, v.role).Allowed
	}
	if !v.table(db.name, t) || !db.qcodeCompiler.CompletionAllowed(v.role, t, qcode.QTQuery, "") {
		return false
	}
	if !root || c.Operation != "mutation" {
		return true
	}
	if t.Type == "remote" || v.gj.conf.Resolved.Databases[db.name].ReadOnly || v.gj.tableReadOnly(db.name, t.Schema, t.Name) {
		return false
	}
	if _, declared := v.gj.conf.SourceByName(db.name); declared && !SourceAccessAllowed(v.ctx, db.name, true) {
		return false
	}
	for _, w := range completionWrites {
		if db.qcodeCompiler.CompletionAllowed(v.role, t, w.op, "") {
			return true
		}
	}
	return false
}

func (c *completionSearch) edgeVisible(db *dbContext, edge sdata.TEdge) bool {
	v := c.visibility
	if !c.visible(db, edge.LT, false) || !v.column(db.name, edge.LT, edge.L) || !v.column(db.name, edge.RT, edge.R) {
		return false
	}
	for _, pair := range edge.ExtraPairs {
		if !v.column(db.name, edge.LT, pair.L) || !v.column(db.name, edge.RT, pair.R) {
			return false
		}
	}
	return true
}

func (c *completionSearch) search(db *dbContext) {
	co, v := db.qcodeCompiler, c.visibility
	if len(c.Path) == 0 {
		if c.Scope == "field" {
			detail := db.name
			if _, declared := v.gj.conf.SourceByName(db.name); !declared {
				detail = ""
			}
			for name, table := range co.MatchingRoots(c.Prefix) {
				if v.ctx.Err() != nil || c.visible(db, *table, true) && !c.add(name, "table", detail) {
					return
				}
			}
		}
		return
	}
	t, err := co.Find("", co.ParseName(c.Path[0]))
	if err != nil || !c.visible(db, t, true) {
		return
	}
	for i, part := range c.Path[1:] {
		if c.Scope == "where" && i == len(c.Path)-2 {
			if col, ok := t.ColumnExists(co.ParseName(part)); ok && v.column(db.name, t, col) {
				c.operators(col)
				return
			}
		}
		found := false
		for name, edge := range db.schema.DirectEdges(t) {
			if c.name(name) == part && c.edgeVisible(db, edge) {
				t, found = edge.LT, true
				break
			}
		}
		if !found {
			return
		}
	}
	if c.Scope == "argument" {
		c.arguments(db, t)
		return
	}
	var writeOp qcode.QType
	for _, w := range completionWrites {
		if c.Scope == w.name {
			writeOp = w.op
			break
		}
	}
	for name, col := range co.MatchingColumns(t.Columns, c.Prefix) {
		if !v.column(db.name, t, *col) || (writeOp != qcode.QTUnknown && !co.CompletionAllowed(v.role, t, writeOp, col.Name)) {
			continue
		}
		if !c.add(name, "column", col.Type) {
			return
		}
	}
	if c.Scope == "field" || c.Scope == "where" {
		for name, edge := range db.schema.DirectEdges(t) {
			label := c.name(name)
			if strings.HasPrefix(strings.ToLower(label), c.Prefix) && c.edgeVisible(db, edge) && !c.add(label, "relationship", c.name(edge.LT.Name)) {
				return
			}
		}
	}
	if c.Scope == "where" {
		for _, name := range []string{"and", "or", "not"} {
			c.add(name, "operator", "")
		}
	}
	if (c.Scope == "field" || c.Scope == "order_by") && t.Type != "remote" && t.Type != "openapi_mutation" && co.AggregateCompletionAllowed(v.role, t) {
		c.aggregates(db, t)
	}
}

// The suffix of sum_price (or sumPrice) uses the same index as price.
// Avoid generating all five names and result types for every column.
func (c *completionSearch) aggregates(db *dbContext, t sdata.DBTable) {
	v := c.visibility
	for _, fn := range []string{"count", "sum", "avg", "min", "max"} {
		start := fn + "_"
		if v.gj.conf.EnableCamelcase {
			start = fn
		}
		suffix, match := strings.CutPrefix(c.Prefix, start)
		if !match {
			if !strings.HasPrefix(start, c.Prefix) {
				continue
			}
			suffix = ""
		}
		for _, col := range db.qcodeCompiler.MatchingColumns(t.Columns, suffix) {
			if !v.column(db.name, t, *col) || (fn != "count" && !isIntroNumericColumn(*col)) {
				continue
			}
			if !c.add(c.name(fn+"_"+col.Name), "aggregate", aggregateTypeName(fn, *col)) {
				return
			}
		}
	}
}

func (c *completionSearch) arguments(db *dbContext, t sdata.DBTable) {
	if t.Type == "openapi_mutation" {
		c.add("call", "argument", "")
		return
	}
	if t.Type == "remote" {
		for _, arg := range t.Args {
			if !arg.Blocked && !c.add(c.name(arg.Name), "argument", arg.Type) {
				return
			}
		}
		return
	}
	if c.Operation == "mutation" && len(c.Path) == 1 {
		for _, w := range completionWrites {
			if db.qcodeCompiler.CompletionAllowed(c.visibility.role, t, w.op, "") {
				c.add(w.name, "argument", "")
			}
		}
		c.add("where", "argument", "")
		return
	}
	for _, name := range []string{"where", "order_by", "limit", "offset", "first", "after", "last", "before", "distinct_on"} {
		c.add(c.name(name), "argument", "")
	}
	if t.PrimaryCol.Name != "" && c.visibility.column(db.name, t, t.PrimaryCol) {
		c.add("id", "argument", "ID")
	}
	for _, col := range t.FullText {
		if !c.visibility.column(db.name, t, col) {
			return
		}
	}
	if len(t.FullText) > 0 {
		c.add("search", "argument", "")
	}
}

func (c *completionSearch) operators(col sdata.DBColumn) {
	for _, name := range whereop.Operators(col.Type, col.Array) {
		c.add(c.name(name), "operator", "")
	}
}

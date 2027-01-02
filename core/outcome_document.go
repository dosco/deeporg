package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// Keep the database aggregate independent of the bounded list. Comparing
// them is what prevents an incomplete or role-limited page explaining a total.
const maxOutcomeRows = 1000

var errOutcomeShape = errors.New("@outcome requires one aggregate or two comparable aggregates on the same keyed table")
var errOutcomeFilter = errors.New("use scalar column comparisons or and/or groups in an outcome filter")

type outcomeSpec struct {
	historical                             bool
	read                                   ReviewQuery
	source, schema, table, key, op, column string
	labels                                 []string
	want                                   goalValues
	inputs                                 map[string]bool
	boundOp, bound                         string
}

// ValidateOutcomeDocument checks shape and known bindings without accessing
// data. Preparation additionally resolves the caller-visible table and fields.
func ValidateOutcomeDocument(doc Document, bound map[string]json.RawMessage) error {
	if !doc.IsQuery() {
		return errOutcomeShape
	}
	op := graph.Unwrap(doc)
	s := gstate{r: GraphqlReq{document: op, name: op.Name, operation: qcode.QTQuery}, vmap: bound}
	d, err := s.dataDirectives()
	if err != nil {
		return err
	}
	if !d.outcome {
		return errOutcomeShape
	}
	_, err = s.outcomeDocument(nil, true, d)
	return err
}

func (s *gstate) resolveOutcome(ctx context.Context, partial bool, d dataDirectives) (outcomeSpec, error) {
	return s.resolveOutcomeOn(ctx, partial, d, nil)
}

func (s *gstate) resolveOutcomeOn(ctx context.Context, partial bool, d dataDirectives, tx *sql.Tx) (outcomeSpec, error) {
	if ctx.Value(reportSourceKey{}) != nil || s.management || s.trustedReservedRole || s.tx() != tx || s.r.requestconfig != nil && len(s.r.requestconfig.Vars) != 0 {
		return outcomeSpec{}, errors.New("outcome requires a scoped data query without transaction or variable overrides")
	}
	if err := ctx.Err(); err != nil {
		return outcomeSpec{}, err
	}
	if err := s.authorizeDataRole(ctx); err != nil {
		return outcomeSpec{}, err
	}
	return s.outcomeDocument(&metadataVisibility{s.gj, ctx, s.role, true}, partial, d)
}

func outcomeMeasure(f graph.Field) (op, column string, err error) {
	if len(f.Children) != 0 || f.Type != 0 || len(f.Directives) != 0 {
		return "", "", errOutcomeShape
	}
	switch {
	case len(f.Args) == 0:
		op, column, _ = strings.Cut(f.Name, "_")
	case len(f.Args) == 1 && f.Args[0].Name == "column" && f.Args[0].Val.Type == graph.NodeLabel:
		op, column = f.Name, f.Args[0].Val.Val
	}
	if (op != "count" && op != "sum") || !graph.ValidName(column) {
		return "", "", errOutcomeShape
	}
	return op, column, nil
}

func (s *gstate) outcomeDocument(vis *metadataVisibility, partial bool, d dataDirectives) (outcomeSpec, error) {
	var spec outcomeSpec
	var query strings.Builder
	vars := goalValues{}
	query.WriteString("query { ")
	fields := s.r.document.Fields
	if len(fields) != 2 && len(fields) != 4 {
		return spec, errOutcomeShape
	}
	for _, f := range fields {
		if f.ParentID != -1 {
			continue
		}
		if f.Type != 0 || len(f.Children) != 1 || !graph.ValidName(f.Name) {
			return spec, errOutcomeShape
		}
		op, col, err := outcomeMeasure(fields[f.Children[0]])
		if err != nil {
			return spec, err
		}
		source, schema, ok := s.goalLocation(f)
		if !ok {
			return spec, errOutcomeShape
		}
		r := &goalRow{}
		var pk string
		if vis != nil {
			if err = s.resolveGoalTable(f, r, *vis, source, schema); err != nil {
				return spec, err
			}
			pk = r.table.PrimaryCols[0].Name
			schema = r.table.Schema
			if !r.readable(*vis, col) || op == "count" && col != pk {
				return spec, errOutcomeShape
			}
			if op == "sum" {
				c, _ := r.table.GetColumn(col)
				typ, _, _ := strings.Cut(strings.ToLower(c.Type), "(")
				switch strings.TrimSuffix(typ, " unsigned") {
				case "bigint", "int", "integer", "int2", "int4", "int8", "mediumint", "smallint", "tinyint":
				default:
					return spec, errors.New("outcome sums require an integer column, such as minor currency units")
				}
			}
		}
		label := f.Alias
		if label == "" {
			label = f.Name
		}
		i := len(spec.labels)
		if i == 0 {
			spec = outcomeSpec{source: source, schema: schema, table: f.Name, key: pk, op: op, column: col, inputs: map[string]bool{col: true}}
		} else if i > 1 || label == spec.labels[0] || spec.table != f.Name || (vis != nil && (spec.source != source || spec.schema != schema)) || spec.op != op || spec.column != col {
			return spec, errOutcomeShape
		}
		spec.labels = append(spec.labels, label)
		var filters []string
		seen := map[string]bool{}
		for _, arg := range f.Args {
			if seen[arg.Name] {
				return spec, errOutcomeShape
			}
			seen[arg.Name] = true
			switch arg.Name {
			case "where":
				where, err := s.outcomeFilter(arg.Val, vis, r, partial, vars, spec.inputs, 0)
				if err != nil {
					return spec, err
				}
				filters = append(filters, "where:"+where)
			case "as_of":
				spec.historical = true
				if vis != nil {
					temporal, ok := r.db.qcodeCompiler.TemporalPolicy(schema, r.table.Name)
					if !ok || !r.readable(*vis, temporal.From) || !r.readable(*vis, temporal.To) {
						return spec, errors.New("as_of requires visible temporal columns on a configured table")
					}
				}
				value, err := s.goalValue(arg.Val, partial)
				if err != nil {
					return spec, err
				}
				if value != nil && goalScalar(value) == nil {
					return spec, errOutcomeShape
				}
				key := "outcome_time_" + strconv.Itoa(i)
				vars[key] = value
				filters = append(filters, "as_of:$"+key)
			case "want":
				if len(fields) != 2 {
					return spec, errors.New("want requires one current outcome")
				}
				spec.want, err = s.goalWant(arg.Val, partial)
				if err != nil {
					return spec, err
				}
				for name := range spec.want {
					if !graph.ValidName(name) || vis != nil && (!r.readable(*vis, name) || name == pk) {
						return spec, errOutcomeShape
					}
				}
			default:
				return spec, errOutcomeShape
			}
		}
		if seen["as_of"] && seen["want"] {
			return spec, errors.New("cannot plan against historical contributions")
		}
		if partial {
			continue
		}
		suffix := dataTableLocation(source, schema)
		predicate := strings.Join(filters, ",")
		args := ""
		if predicate != "" {
			args = "(" + predicate + ")"
			predicate += ","
		}
		extra, selection := "", ""
		if op == "sum" {
			extra = " value:sum(column:" + col + ")"
			if col != pk {
				selection = " " + col
			}
		}
		fmt.Fprintf(&query, " totals%d:%s%s%s { n:count(column:%s)%s }", i, f.Name, args, suffix, pk, extra)
		fmt.Fprintf(&query, " rows%d:%s(%slimit:%d,order_by:{%s:asc})%s { %s%s }", i, f.Name, predicate, maxOutcomeRows+1, pk, suffix, pk, selection)
	}
	if len(spec.labels)*2 != len(fields) {
		return spec, errOutcomeShape
	}
	if d.outcomeBound != nil {
		raw, err := s.goalValue(d.outcomeBound, partial)
		if err != nil {
			return spec, err
		}
		if raw != nil {
			if len(raw) > 80 {
				return spec, errOutcomeBound
			}
			value, ok := new(big.Int).SetString(string(raw), 10)
			if !ok {
				return spec, errOutcomeBound
			}
			spec.boundOp, spec.bound = d.outcomeOp, value.String()
		}
	}
	query.WriteString(" }")
	spec.read.Query = query.String()
	var err error
	spec.read.Variables, err = json.Marshal(vars)
	return spec, err
}

func dataTableLocation(source, schema string) string {
	dirs := " @database(name:" + jsonLiteral(source) + ")"
	if schema != "" {
		dirs += " @schema(name:" + jsonLiteral(schema) + ")"
	}
	return dirs
}

// Rebind all operands. Only validated identifiers and a closed set of
// operators enter generated documents. The SQL compiler evaluates filters.
func (s *gstate) outcomeFilter(n *graph.Node, vis *metadataVisibility, r *goalRow, partial bool, vars goalValues, inputs map[string]bool, depth int) (string, error) {
	if depth > 8 || n.Type != graph.NodeObj || len(n.Children) == 0 {
		return "", errOutcomeFilter
	}
	var terms []string
	seen := map[string]bool{}
	for _, c := range n.Children {
		if seen[c.Name] || !graph.ValidName(c.Name) {
			return "", errOutcomeFilter
		}
		seen[c.Name] = true
		if c.Name == "and" || c.Name == "or" {
			if c.Type != graph.NodeList || len(c.Children) == 0 {
				return "", errOutcomeFilter
			}
			var nested []string
			for _, child := range c.Children {
				expr, err := s.outcomeFilter(child, vis, r, partial, vars, inputs, depth+1)
				if err != nil {
					return "", err
				}
				nested = append(nested, expr)
			}
			terms = append(terms, c.Name+":["+strings.Join(nested, ",")+"]")
			continue
		}
		if c.Type != graph.NodeObj || len(c.Children) != 1 || vis != nil && !r.readable(*vis, c.Name) {
			return "", errOutcomeFilter
		}
		inputs[c.Name] = true
		term := c.Children[0]
		switch term.Name {
		case "eq", "neq", "gt", "gte", "lt", "lte":
		default:
			return "", errOutcomeFilter
		}
		v, err := s.goalValue(term, partial)
		if err != nil {
			return "", err
		}
		if len(vars) >= 64 || v != nil && goalScalar(v) == nil {
			return "", errOutcomeFilter
		}
		key := "outcome_arg_" + strconv.Itoa(len(vars))
		vars[key] = v
		terms = append(terms, c.Name+":{"+term.Name+":$"+key+"}")
	}
	return "{" + strings.Join(terms, ",") + "}", nil
}

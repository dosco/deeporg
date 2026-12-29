package core

import (
	"context"
	"errors"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// MeasureDimension identifies the unit discriminator for a numeric field.
// Agent callers opt in. Public GraphQL callers keep their existing semantics.
type MeasureDimension struct{ Database, Schema, Table, Column, Dimension string }
type measureDimensionsKey struct{}
type measurePolicy struct {
	bindings []MeasureDimension
	scalar   bool
}

func WithMeasureDimensions(ctx context.Context, bindings []MeasureDimension, scalar bool) context.Context {
	return context.WithValue(ctx, measureDimensionsKey{}, measurePolicy{bindings, scalar})
}

// MoneyDimension recognizes conventional minor-unit columns. Other measures
// require an explicit binding. Never infer a currency code from a name.
func MoneyDimension(column string, has func(string) bool) string {
	if strings.HasSuffix(column, "_cents") {
		for _, key := range []string{"currency", "currency_code"} {
			if has(key) {
				return key
			}
		}
	}
	return ""
}

func fixedDimension(e *qcode.Exp, table, key string) bool {
	if e == nil || len(e.Joins) > 0 || len(e.RelPath) > 0 {
		return false
	}
	if e.Op == qcode.OpAnd {
		for _, child := range e.Children {
			if fixedDimension(child, table, key) {
				return true
			}
		}
		return false
	}
	return e.Op == qcode.OpEquals && e.Left.Col.Name == key && e.Left.Col.Table == table && len(e.Left.Path) == 0 && (e.Right.ValType == qcode.ValStr || e.Right.ValType == qcode.ValVar)
}

var errMeasureDimension = errors.New("a monetary aggregate needs a single currency filter or grouping by its currency field")

// Check each select independently, after authorization and before result
// caching. Aliases and multiple roots cannot supply a sibling's dimension.
func checkMeasureDimensions(p measurePolicy, database string, qc *qcode.QCode) error {
	if qc == nil || qc.Type != qcode.QTQuery {
		return nil
	}
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.SkipRender != qcode.SkipTypeNone {
			continue
		}
		db := sel.Ti.Database
		if db == "" {
			db = database
		}
		check := func(col string, window bool) error {
			if col == "" {
				return nil
			}
			key := MoneyDimension(col, func(name string) bool { _, ok := sel.Ti.GetColumnIndex(name); return ok })
			for _, b := range p.bindings {
				if b.Database == db && b.Schema == sel.Ti.Schema && b.Table == sel.Ti.Name && b.Column == col {
					key = b.Dimension
					break
				}
			}
			if key == "" || fixedDimension(sel.Where.Exp, sel.Ti.Name, key) {
				return nil
			}
			if !p.scalar && !window {
				for j := range sel.Fields {
					f := &sel.Fields[j]
					if f.Type == qcode.FieldTypeCol && f.Col.Name == key && f.SkipRender == qcode.SkipTypeNone {
						return nil
					}
				}
			}
			return errMeasureDimension
		}
		for j := range sel.Fields {
			f := &sel.Fields[j]
			if f.SkipRender != qcode.SkipTypeNone || (!f.Func.Agg && !isAggregateName(f.Func.Name)) || f.Func.Name == "count" {
				continue
			}
			if err := check(f.Col.Name, f.Window != nil); err != nil {
				return err
			}
			for k := range f.Args {
				arg := &f.Args[k]
				if err := check(arg.Col.Name, f.Window != nil); err != nil {
					return err
				}
				if arg.Expr != nil {
					var invalid error
					err := walkSourceExpression(arg.Expr, func(*sdata.DBRel) error { return nil }, func(e *qcode.Exp) {
						for _, name := range []string{e.Left.Col.Name, e.Right.Col.Name} {
							if err := check(name, f.Window != nil); err != nil {
								invalid = err
							}
						}
					})
					if err != nil {
						return err
					}
					if invalid != nil {
						return invalid
					}
				}
			}
		}
	}
	return nil
}

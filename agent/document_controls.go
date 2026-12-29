package agent

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/queryshape"
)

// A control is a leaf input. Only definitions can consume inputs and only
// views can consume definitions, so cyclic dependencies are unrepresentable.
type DocumentControl struct {
	Variable string   `json:"variable"`
	Type     string   `json:"type"`
	Default  any      `json:"default"`
	Options  []string `json:"options,omitempty"`
}

var controlVariable = regexp.MustCompile(`^filter_[a-z][a-z0-9_]{0,39}$`)

type DocumentBindings map[string]queryshape.FilterVariable

func (b DocumentBindings) Dated() bool {
	_, present := b["from"]
	return present
}

func (b DocumentBindings) validate() error {
	_, end := b["to"]
	if b.Dated() != end {
		return errors.New("from and to must be used together")
	}
	for name, binding := range b {
		typ := binding.Type
		if name == "from" || name == "to" {
			if typ != "" && typ != "String" && typ != "Date" && typ != "DateTime" {
				return errors.New("invalid date variable type")
			}
			typ = "String"
		} else if !controlVariable.MatchString(name) {
			return errors.New("use a declared filter_ variable")
		}
		if binding.Default != nil && !validControlValue(typ, binding.Default) {
			return errors.New("invalid filter default")
		}
		if typ != "String" && typ != "Float" && typ != "Int" && typ != "Boolean" {
			return errors.New("use a declared filter_ variable of type String, Int, Float or Boolean")
		}
	}
	return nil
}

func (c DocumentControl) scalar() string {
	switch c.Type {
	case "select", "text":
		return "String"
	case "checkbox":
		return "Boolean"
	case "integer":
		return "Int"
	case "number":
		return "Float"
	}
	return ""
}

func validControlValue(typ string, value any) bool {
	switch v := value.(type) {
	case string:
		return typ == "String" && len(v) <= 256 && !strings.ContainsRune(v, 0)
	case bool:
		return typ == "Boolean"
	case float64:
		return typ == "Float" && !math.IsNaN(v) && !math.IsInf(v, 0) ||
			typ == "Int" && v == math.Trunc(v) && v >= math.MinInt32 && v <= math.MaxInt32
	}
	return false
}

func (c DocumentControl) accepts(value any) bool {
	if !validControlValue(c.scalar(), value) {
		return false
	}
	if c.Type != "select" {
		return len(c.Options) == 0
	}
	return slices.Contains(c.Options, value.(string))
}

func (c DocumentControl) validate() error {
	if !controlVariable.MatchString(c.Variable) {
		return errors.New("copy the exact variable including the filter_ prefix from sources")
	}
	if len(c.Options) > 50 || !c.accepts(c.Default) {
		return fmt.Errorf("invalid type, options or default for control %q", c.Variable)
	}
	for i, opt := range c.Options {
		if strings.TrimSpace(opt) == "" || !validControlValue("String", opt) || slices.Contains(c.Options[:i], opt) {
			return errors.New("expected distinct nonempty select options")
		}
	}
	return nil
}

// Inputs resolves defaults into a fresh snapshot. No arbitrary caller
// variables, coercion or mutation of the saved revision.
func (d WorkDocument) Inputs(overrides map[string]any) (map[string]any, error) {
	values := map[string]any{}
	for _, b := range d.Blocks {
		if b.Kind != "control" {
			continue
		}
		c := b.Control
		if c == nil {
			return nil, errors.New("missing control")
		}
		if err := c.validate(); err != nil {
			return nil, err
		}
		if _, exists := values[c.Variable]; exists {
			return nil, errors.New("duplicate control variable")
		}
		value, ok := overrides[c.Variable]
		if !ok {
			value = c.Default
		}
		if !c.accepts(value) {
			return nil, fmt.Errorf("invalid value for %s", c.Variable)
		}
		values[c.Variable] = value
	}
	for name := range overrides {
		if _, ok := values[name]; !ok {
			return nil, errors.New("unknown control")
		}
	}
	if len(values) > 16 {
		return nil, errors.New("at most 16 controls are supported")
	}
	return values, nil
}

// Resolve returns just the variables this definition consumes. Unrelated
// controls never enter either the query or its cache key.
func (b DocumentBindings) Resolve(period *DocumentPeriod, inputs map[string]any) (map[string]any, error) {
	return b.resolve(period, inputs, DocumentPeriod.Valid)
}

// ResolveReport also accepts full quarters and years from a calendar run
// or an authorized frozen report. Use Resolve for user-supplied dates.
func (b DocumentBindings) ResolveReport(period *DocumentPeriod, inputs map[string]any) (map[string]any, error) {
	return b.resolve(period, inputs, DocumentPeriod.ValidReport)
}

func (b DocumentBindings) resolve(period *DocumentPeriod, inputs map[string]any, valid func(DocumentPeriod) bool) (map[string]any, error) {
	if _, end := b["to"]; (b.Dated() || end) && (period == nil || !valid(*period)) {
		return nil, errors.New("invalid date range")
	}
	vars := map[string]any{}
	for name, binding := range b {
		typ := binding.Type
		if name == "from" || name == "to" {
			vars["from"], vars["to"] = period.From, period.To
			continue
		}
		if !validControlValue(typ, inputs[name]) {
			return nil, fmt.Errorf("missing or invalid %s input %s", typ, name)
		}
		vars[name] = inputs[name]
	}
	return vars, nil
}

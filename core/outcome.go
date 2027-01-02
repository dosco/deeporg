package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
)

// OutcomeReport reconciles a database aggregate with the rows visible to
// this caller. Totals and deltas are signed integer strings to preserve
// precision in JSON clients. A positive delta means current minus baseline.
type OutcomeReport struct {
	Source        string                `json:"source"`
	Schema        string                `json:"schema,omitempty"`
	Table         string                `json:"table"`
	Measure       string                `json:"measure"`
	Baseline      *OutcomeReading       `json:"baseline,omitempty"`
	Current       OutcomeReading        `json:"current"`
	Delta         string                `json:"delta,omitempty"`
	Contributions []OutcomeContribution `json:"contributions"`
	Check         *OutcomeCheck         `json:"check,omitempty"`
	Routes        []OutcomeReading      `json:"routes,omitempty"`
}

// OutcomeCheck compares the measured current total with one inclusive bound.
// Gap is how far the result still needs to move. It is zero when Met is true.
type OutcomeCheck struct {
	Operator string `json:"operator"`
	Target   string `json:"target"`
	Met      bool   `json:"met"`
	Gap      string `json:"gap"`
}

var errOutcomeBound = errors.New("outcome bound must be an integer of at most 80 bytes")

type OutcomeReading struct {
	Label string `json:"label"`
	Rows  int    `json:"rows"`
	Total string `json:"total"`
}

// OutcomeContribution identifies one scalar primary key. An absent value
// means the row was outside that selection. Zero is an explicit "0".
type OutcomeContribution struct {
	ID     json.RawMessage `json:"id"`
	Kind   string          `json:"kind"`
	Before string          `json:"before,omitempty"`
	After  string          `json:"after,omitempty"`
	Delta  string          `json:"delta,omitempty"`
	Route  *OutcomeRoute   `json:"route,omitempty"`
}

// OutcomeRoute reports whether registered actions can reach the requested
// row state. It is advisory and cannot be submitted for approval.
type OutcomeRoute struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Actions []string `json:"actions,omitempty"`
	Cost    int      `json:"cost"`
	// MeasureInputs lists explicitly filtered or summed fields assigned by
	// the route. Touching a field does not prove a change in the metric.
	MeasureInputs []string `json:"measureInputs"`
}

var ErrOutcomeIncomplete = errors.New("outcome needs complete, distinct, non-null integer contributions matching the aggregate")
var ErrOutcomeLimit = errors.New("outcome exceeds the contributor or investigation limit")

type outcomeSet struct {
	reading OutcomeReading
	values  map[string]string
}

func (spec *outcomeSpec) decode(data json.RawMessage, i int) (outcomeSet, error) {
	var roots map[string]json.RawMessage
	var totals []struct {
		N     *int
		Value json.RawMessage
	}
	var rows []goalValues
	index := strconv.Itoa(i)
	var set outcomeSet
	if json.Unmarshal(data, &roots) != nil || json.Unmarshal(roots["totals"+index], &totals) != nil || len(totals) != 1 || totals[0].N == nil {
		return set, ErrOutcomeIncomplete
	}
	n := *totals[0].N
	if n > maxOutcomeRows || spec.want != nil && n > maxGoalRows {
		return set, ErrOutcomeLimit
	}
	if json.Unmarshal(roots["rows"+index], &rows) != nil || rows == nil || n != len(rows) {
		return set, ErrOutcomeIncomplete
	}
	set.values = make(map[string]string, n)
	var sum big.Int
	for _, row := range rows {
		key := string(goalScalar(row[spec.key]))
		if key == "" || set.values[key] != "" {
			return outcomeSet{}, ErrOutcomeIncomplete
		}
		v := "1"
		if spec.op == "sum" {
			v = string(row[spec.column])
		}
		value, ok := new(big.Int).SetString(v, 10)
		if !ok {
			return outcomeSet{}, ErrOutcomeIncomplete
		}
		set.values[key] = value.String()
		sum.Add(&sum, value)
	}
	if spec.op == "sum" && !(n == 0 && string(totals[0].Value) == "null") && sum.String() != string(totals[0].Value) {
		return outcomeSet{}, ErrOutcomeIncomplete
	}
	set.reading = OutcomeReading{spec.labels[i], n, sum.String()}
	return set, nil
}

func outcomeDelta(before, after string) string {
	var b, a big.Int
	if before != "" {
		b.SetString(before, 10)
	}
	if after != "" {
		a.SetString(after, 10)
	}
	return a.Sub(&a, &b).String()
}

func (spec *outcomeSpec) check(total string) *OutcomeCheck {
	if spec.boundOp != "" {
		gap := outcomeDelta(total, spec.bound)
		if spec.boundOp == "at_most" {
			gap = outcomeDelta(spec.bound, total)
		}
		if gap[0] == '-' {
			gap = "0"
		}
		return &OutcomeCheck{Operator: spec.boundOp, Target: spec.bound, Met: gap == "0", Gap: gap}
	}
	return nil
}

func (spec *outcomeSpec) reconcile(base *outcomeSet, current outcomeSet) OutcomeReport {
	report := OutcomeReport{Source: spec.source, Schema: spec.schema, Table: spec.table, Measure: spec.op + "_" + spec.column, Current: current.reading, Check: spec.check(current.reading.Total)}
	keys := maps.Clone(current.values)
	if base != nil {
		report.Baseline = &base.reading
		report.Delta = outcomeDelta(base.reading.Total, current.reading.Total)
		maps.Copy(keys, base.values)
	}
	report.Contributions = make([]OutcomeContribution, 0, len(keys))
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		c := OutcomeContribution{ID: json.RawMessage(k), Kind: "included", After: current.values[k]}
		if base != nil {
			c.Before = base.values[k]
			c.Delta = outcomeDelta(c.Before, c.After)
			switch {
			case c.Before == "":
				c.Kind = "entered"
			case c.After == "":
				c.Kind = "left"
			case c.Before == c.After:
				c.Kind = "unchanged"
			default:
				c.Kind = "changed"
			}
		}
		report.Contributions = append(report.Contributions, c)
	}
	return report
}

func (s *gstate) runOutcome(ctx context.Context, d dataDirectives) error {
	ctx = WithoutDataCache(ctx)
	s.freshRead = true
	spec, err := s.resolveOutcome(ctx, false, d)
	if err != nil {
		return err
	}
	doc, err := ParseDocument(spec.read.Query)
	if err != nil {
		return err
	}
	req, err := s.gj.documentRequest(doc, spec.read.Variables, &RequestConfig{ns: &s.r.namespace})
	if err != nil {
		return err
	}
	result, err := s.gj.queryWithResult(ctx, req)
	if err != nil {
		return err
	}
	if result.role != s.role || len(result.Errors) != 0 {
		return ErrOutcomeIncomplete
	}
	current, err := spec.decode(result.Data, len(spec.labels)-1)
	if err != nil {
		return err
	}
	var base *outcomeSet
	if len(spec.labels) == 2 {
		b, err := spec.decode(result.Data, 0)
		if err != nil {
			return err
		}
		base = &b
	}
	report := spec.reconcile(base, current)
	if spec.want != nil {
		if err = s.investigateOutcome(ctx, spec, &report); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !SourceAccessStillCurrent(ctx) {
		return ErrOutcomeIncomplete
	}
	s.data, err = json.Marshal(map[string]OutcomeReport{"outcome": report})
	s.dhash = sha256.Sum256(s.data)
	return err
}

// Use normal goal authorization, costs, task policy and planning limits.
// Each route is an independent fresh observation, never a combined plan.
func (s *gstate) investigateOutcome(ctx context.Context, spec outcomeSpec, report *OutcomeReport) error {
	doc, err := ParseDocument("query @goal { " + spec.table + "(id:$key,want:$want)" + dataTableLocation(spec.source, spec.schema) + " }")
	if err != nil {
		return err
	}
	groups := map[string]OutcomeReading{}
	for i := range report.Contributions {
		c := &report.Contributions[i]
		vars, err := json.Marshal(map[string]any{"key": c.ID, "want": spec.want})
		if err != nil {
			return err
		}
		req, err := s.gj.documentRequest(doc, vars, &RequestConfig{ns: &s.r.namespace})
		if err != nil {
			return err
		}
		state, err := newGState(ctx, s.gj, req)
		if err != nil {
			return err
		}
		if _, err = state.dataDirectives(); err != nil {
			return err
		}
		m, err := state.goalModel(ctx)
		if err != nil {
			return err
		}
		if state.role != s.role || !sameGoalValue(m.rows[0].current[spec.key], c.ID) {
			return ErrOutcomeIncomplete
		}
		p := m.plan
		route := &OutcomeRoute{Status: p.Status, Cost: p.Cost, Reason: p.Reason}
		if route.Status == "found" && len(p.Steps) == 0 {
			route.Status = "satisfied"
		}
		touched := map[string]bool{}
		for _, step := range p.Steps {
			for field := range step.After {
				if spec.inputs[field] && !sameGoalValue(step.Before[field], step.After[field]) {
					touched[field] = true
				}
			}
			route.Actions = append(route.Actions, step.Action)
		}
		route.MeasureInputs = slices.Sorted(maps.Keys(touched))
		if route.MeasureInputs == nil {
			route.MeasureInputs = []string{}
		}
		c.Route = route
		group := groups[route.Status]
		group.Label = route.Status
		group.Rows++
		var total, value big.Int
		if group.Total != "" {
			total.SetString(group.Total, 10)
		}
		value.SetString(c.After, 10)
		group.Total = total.Add(&total, &value).String()
		groups[route.Status] = group
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		report.Routes = append(report.Routes, groups[name])
	}
	return nil
}

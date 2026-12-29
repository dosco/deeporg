package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Keep extensions to shared definitions separate from the grammar for
// personal corrections. Only catalog-bound identifiers can reach the query.
type calculationOptions struct {
	Distinct   bool              `json:"distinct,omitempty"`
	Divisor    *metricDefinition `json:"divisor,omitempty"`
	Days       int               `json:"days,omitempty"`
	DateColumn string            `json:"date_column,omitempty"`
	DateType   string            `json:"date_type,omitempty"`
	Compare    bool              `json:"compare,omitempty"`
}

var rollingPattern = regexp.MustCompile(`(?i) last ([1-9][0-9]{0,2}) days on ([a-z][a-z0-9_]*)( compare previous)?$`)
var errUndefinedRatio = errors.New("the ratio is undefined because its denominator is zero")
var errDistinctLimit = errors.New("too many groups for a verified distinct count")

func parseCalculation(name, formula string) (metricDefinition, calculationOptions, error) {
	var opt calculationOptions
	var zero metricDefinition
	text := metricWords(formula)
	if match := rollingPattern.FindStringSubmatch(text); match != nil {
		opt.Days, _ = strconv.Atoi(match[1])
		opt.DateColumn = match[2]
		opt.Compare = match[3] != ""
		text = strings.TrimSuffix(text, match[0])
	}
	if left, right, ok := strings.Cut(text, " / "); ok {
		if opt.Days > 0 {
			return zero, opt, errMetricSyntax
		}
		divisor, err := parseMetric(name, right)
		if err != nil {
			return zero, opt, err
		}
		opt.Divisor = &divisor
		text = left
	}
	if strings.HasPrefix(strings.ToLower(text), "count distinct ") {
		opt.Distinct = true
		text = "count " + text[len("count distinct "):]
	}
	rule, err := parseMetric(name, text)
	if err == nil && opt.Distinct && rule.Column == "" {
		err = errMetricSyntax
	}
	return rule, opt, err
}

func (s *graphjinService) bindCalculation(ctx context.Context, snap *core.CatalogSnapshot, r *definitionRecord) error {
	d, opt := r.Rule, &r.Options
	if opt.Divisor != nil {
		other, err := s.bindMetricIn(ctx, *opt.Divisor, snap)
		if err != nil || !s.canReadMetricColumns(other, s.gj().RequestRole(ctx)) {
			return errMetricUnavailable
		}
		if other.Table != d.Table || other.Database != d.Database || other.Schema != d.Schema {
			link, ok := s.definitionCard(ctx, snap, r.Entry.RelatedCard)
			if !ok || link.TableName != other.Table || link.DatabaseName != other.Database || link.SchemaName != other.Schema || link.ColumnName != "" && link.ColumnName != other.Column {
				return errDefinitionAccess
			}
		}
		// Sum ratios must have known, compatible units. A count divisor also
		// allows an average per record, retaining the numerator's units.
		if other.Operation == "sum" && (d.Operation != "sum" || d.Unit == "number" || other.Unit != d.Unit || other.Measure.Scale != d.Measure.Scale) {
			return errMetricUnavailable
		}
		opt.Divisor = &other
	}
	if opt.Days > 0 {
		schema, err := s.gj().GetTableSchemaFor(ctx, d.Database, d.Table)
		if err != nil || schema == nil || !metricIdentifier.MatchString(opt.DateColumn) {
			return errMetricUnavailable
		}
		idx := slices.IndexFunc(schema.Columns, func(c core.ColumnInfo) bool { return c.Name == opt.DateColumn && isDateColumn(c) })
		if idx < 0 || opt.DateType != "" && opt.DateType != schema.Columns[idx].Type {
			return errMetricUnavailable
		}
		opt.DateType = schema.Columns[idx].Type
		// Include the period filter in permission checks as well as the aggregate.
		q, vars := d.calculationQuery(*opt, "2000-01-01", "2000-01-02")
		plan, err := s.gj().ExplainQueryForDatabase(d.Database, q, vars, s.gj().RequestRole(ctx))
		if err != nil || plan == nil || len(plan.Errors) > 0 {
			return errMetricUnavailable
		}
		if slices.ContainsFunc(d.Filters, func(f metricFilter) bool { return f.Column == opt.DateColumn }) {
			return errMetricSyntax
		}
	}
	return nil
}

// Periods end at the next local midnight. AddDate preserves wall time
// through daylight-saving transitions. Date fields use local dates.
func (o calculationOptions) bounds(op *gjagent.OperatingContext, previous bool) (string, string, error) {
	loc, err := time.LoadLocation(op.Reporting.Zone)
	if err != nil {
		return "", "", err
	}
	now := op.AsOf.In(loc)
	end := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	if previous {
		end = end.AddDate(0, 0, -o.Days)
	}
	start := end.AddDate(0, 0, -o.Days)
	if strings.EqualFold(o.DateType, "date") {
		return start.Format(time.DateOnly), end.Format(time.DateOnly), nil
	}
	return start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339), nil
}

const distinctLimit = 1000

// Count one group for each non-null value. Group values are never returned
// to the caller or the model. Reject any partial result.
func (s *graphjinService) readDistinct(ctx context.Context, ns string, d metricDefinition, q string, vars json.RawMessage) (metricExecution, error) {
	rc := &core.RequestConfig{}
	if ns != "" {
		rc.SetNamespace(ns)
	}
	guarded, err := s.measureContext(ctx, false)
	if err != nil {
		return metricExecution{}, err
	}
	res, err := s.gj().GraphQL(withAgentCaller(guarded), q, vars, rc)
	if err != nil || res == nil || len(res.Errors) > 0 {
		return metricExecution{}, errMetricUnavailable
	}
	columns := res.Columns()
	if len(columns) != 2 || columns[0].Root != d.Table || columns[0].Aggregate != "count" || columns[1].Name != d.Column || columns[1].Aggregate != "" {
		return metricExecution{}, errMetricUnavailable
	}
	var data map[string][]map[string]json.RawMessage
	if json.Unmarshal(res.Data, &data) != nil || data[d.Table] == nil {
		return metricExecution{}, errMetricUnavailable
	}
	rows := data[d.Table]
	if len(rows) > distinctLimit || len(res.TruncatedRoots()) > 0 {
		return metricExecution{}, errDistinctLimit
	}
	count := 0
	for _, row := range rows {
		if len(row[d.Column]) == 0 {
			return metricExecution{}, errMetricUnavailable
		}
		if string(row[d.Column]) != "null" {
			count++
		}
	}
	return metricExecution{ID: taskRandomHex(), Query: q, ParametersHash: hashString(string(vars)), Value: strconv.Itoa(count)}, nil
}

type calculationResult struct {
	Display string
	Reads   []metricExecution
}

func (s *graphjinService) calculate(ctx context.Context, ns string, r definitionRecord) (calculationResult, error) {
	var result calculationResult
	opt := r.Options
	op, _ := ctx.Value(operatingKey{}).(*gjagent.OperatingContext)
	if op == nil && opt.Days > 0 {
		layers, err := s.operatingLayers(ctx)
		if err != nil {
			return result, err
		}
		op = layers.resolve(s.operatingNow())
	}
	run := func(d metricDefinition, options calculationOptions, previous bool) (metricExecution, error) {
		var from, to string
		if options.Days > 0 {
			var err error
			from, to, err = options.bounds(op, previous)
			if err != nil {
				return metricExecution{}, err
			}
		}
		q, vars := d.calculationQuery(options, from, to)
		var read metricExecution
		var err error
		if options.Distinct {
			read, err = s.readDistinct(ctx, ns, d, q, vars)
		} else {
			read, err = s.readMetric(ctx, ns, q, vars, d.Table, d.Operation+"_"+d.Column)
		}
		if err != nil {
			return read, err
		}
		if read.Currency == "" {
			read.Currency = d.Measure.Currency
		}
		result.Reads = append(result.Reads, read)
		return read, nil
	}
	d := *r.Rule
	first, err := run(d, opt, false)
	if err != nil {
		return result, err
	}
	result.Display = d.display(first.Value, first.Currency)
	if opt.Compare {
		prev, err := run(d, opt, true)
		if err != nil {
			return result, err
		}
		if prev.Currency != first.Currency {
			return result, errMetricUnavailable
		}
		result.Display += fmt.Sprintf(" (previous %d days: %s)", opt.Days, d.display(prev.Value, prev.Currency))
	}
	if opt.Divisor != nil {
		second, err := run(*opt.Divisor, calculationOptions{}, false)
		if err != nil {
			return result, err
		}
		if opt.Divisor.Operation == "sum" && first.Currency != second.Currency {
			return result, errMetricUnavailable
		}
		a, ok := new(big.Rat).SetString(first.Value)
		b, valid := new(big.Rat).SetString(second.Value)
		if !ok || !valid {
			return result, errMetricUnavailable
		}
		if b.Sign() == 0 {
			return result, errUndefinedRatio
		}
		amount := strings.TrimRight(strings.TrimRight(a.Quo(a, b).FloatString(8), "0"), ".")
		if (amount == "0" || amount == "-0") && a.Sign() != 0 {
			amount = a.RatString()
		}
		result.Display = amount
		if d.Operation == "sum" && opt.Divisor.Operation == "count" {
			result.Display = d.display(amount, first.Currency) + " per record"
		}
	}
	return result, nil
}

func (s *graphjinService) answerCalculation(ctx context.Context, req gjagent.Request, r definitionRecord) gjagent.Response {
	result, err := s.calculate(ctx, req.Namespace, r)
	if err != nil {
		return metricFailure(err)
	}
	var actions []gjagent.ActionEvent
	for i, read := range result.Reads {
		event := gjagent.ActionEvent{Index: i + 1, Source: "catalog_metric", Tool: "execute_graphql", Status: "ok", Args: map[string]any{"query": read.Query}, Summary: map[string]any{"has_data": true, "execution_id": read.ID, "parameters_hash": read.ParametersHash, "metric_revision": r.Version}}
		actions = append(actions, event)
		if req.Observer != nil {
			req.Observer(event)
		}
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: fmt.Sprintf("%s is %s using the published definition (%s).", r.Entry.Name, result.Display, r.Entry.Formula), Actions: actions, Data: map[string]any{"display": result.Display}, Evidence: map[string]any{"catalog_metric": map[string]any{"revision": r.Version, "name": r.Entry.Name, "formula": r.Entry.Formula}}}
}

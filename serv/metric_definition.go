package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/whereop"
)

// A metric is data, never a saved GraphQL string or a prompt. Only this
// deliberately small aggregation language can be learned from a correction.
type metricDefinition struct {
	Measure   measureBinding `json:"measure,omitzero"`
	Name      string         `json:"name"`
	Database  string         `json:"database"`
	Schema    string         `json:"schema"`
	Table     string         `json:"table"`
	Operation string         `json:"operation"`
	Column    string         `json:"column"`
	Unit      string         `json:"unit"`
	Types     []string       `json:"types"`
	Filters   []metricFilter `json:"filters,omitempty"`
}

type metricFilter struct {
	Column string          `json:"column"`
	Value  json.RawMessage `json:"value"`
}

var (
	metricIdentifier  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z_0-9]*$`)
	metricNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9 _-]{0,63}$`)
	metricQuestion    = regexp.MustCompile(`(?i)^(?:(?:what(?:'s| is| are)|show(?: me)?|give me|tell me|how many|how much is) )?(?:(?:my|our|the|current|total|personal) )*([a-z][a-z0-9 _-]{0,63})$`)
	metricTeach       = regexp.MustCompile(`(?i)^(?:define (.+?) as |(?:when i ask for|for) (.+?), |(?:my )?(.+?) means )(.+)$`)
	metricFormula     = regexp.MustCompile(`(?i)^(sum|count)(?: of)? ([a-z][a-z0-9_]*)(?: (?:on|in|from) ([a-z][a-z0-9_]*))?(?: where (.+))?$`)
	metricQualified   = regexp.MustCompile(`(?i)^(?:(?:we|i) )?(?:only )?(?:use|include|count|sum)(?: only)? ([a-z][a-z0-9_-]*) ([a-z][a-z0-9_]*)$`)
	metricOnce        = regexp.MustCompile(`(?i)\b(?:this (?:time|question|answer|report|once|month|week|year)|just (?:today|now|once)|for now|one[- ]time|today|yesterday|last (?:week|year|month))\b`)
	// A total cannot answer a follow-up, ranking, comparison or breakdown.
	// Apply the same restriction when recovering a name from a rated answer.
	metricComplex        = regexp.MustCompile(`(?i)^(?:and|what|which|who|how|when|where|why|is|are|can|could|show|give|tell|find|compare|list|rank|break|please|for|do|does|did)\b|\b(?:by|per|versus|vs|including|excluding|without|except|during|since|until|from|for|between|last|previous|next|this|top|bottom|highest|lowest|most|least|largest|smallest|ytd|q[1-4])\b`)
	metricExclusion      = regexp.MustCompile(`(?i)^(?:(?:we|i) )?exclude [a-z0-9_-]+ [a-z0-9_]+$`)
	metricAnd            = regexp.MustCompile(`(?i) +and +`)
	metricValue          = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,99}$`)
	errMetricEmpty       = errors.New("The calculation returned no number. Check the filters and your access")
	errMetricUnavailable = errors.New("I can't verify that calculation with the current schema and your access")
	errMetricSyntax      = errors.New("Please specify one calculation, for example “sum amount_cents on invoices where status = paid” or “count orders where status = open”")
)

func metricWords(s string) string {
	return strings.Join(strings.Fields(strings.TrimRight(strings.TrimSpace(strings.ReplaceAll(s, "’", "'")), "?.!")), " ")
}

// Require a whole-question match. "Top account by MRR", "MRR by plan"
// and "MRR including cancelled subscriptions" have different meanings.
func metricSubject(question string) string {
	m := metricQuestion.FindStringSubmatch(metricWords(question))
	if m == nil || metricComplex.MatchString(m[1]) || metricOnce.MatchString(m[1]) {
		return ""
	}
	return m[1]
}

func metricKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(name, "_", " ")), " "))
}

func (d metricDefinition) matches(subject string) bool {
	if metricKey(d.Name) == metricKey(subject) {
		return true
	}
	return subject != "" && d.initials() == strings.ToLower(subject)
}

func (d metricDefinition) initials() string {
	words := strings.Fields(metricKey(d.Name))
	if len(words) < 3 {
		return ""
	}
	var initials strings.Builder
	for _, w := range words {
		initials.WriteByte(w[0])
	}
	return initials.String()
}

func metricCorrection(text string) (name, calculation string) {
	m := metricTeach.FindStringSubmatch(metricWords(text))
	if m == nil {
		return "", ""
	}
	return m[1] + m[2] + m[3], m[4]
}

func parseMetric(name, calculation string) (metricDefinition, error) {
	d := metricDefinition{Name: metricWords(name)}
	if !metricNamePattern.MatchString(d.Name) || metricSubject(d.Name) != d.Name {
		return d, errors.New("Give the metric a short name, for example “monthly recurring revenue”")
	}
	text := metricWords(calculation)
	if metricExclusion.MatchString(text) {
		return d, errors.New("Which statuses should count? Specify the one to include, for example “For " + d.Name + ", use only active subscriptions”")
	}
	if m := metricQualified.FindStringSubmatch(text); m != nil && !metricFormula.MatchString(text) {
		// "For MRR, use only active subscriptions" can be resolved only
		// when the table has a corresponding measure or this is a count.
		d.Table = strings.ToLower(m[2])
		d.Operation = "sum"
		if strings.HasPrefix(strings.ToLower(text), "count ") && !strings.Contains(strings.ToLower(text), "only") {
			d.Operation, d.Column = "count", ""
		}
		status, _ := json.Marshal(strings.ToLower(m[1]))
		d.Filters = []metricFilter{{"status", status}}
		return d, nil
	}
	m := metricFormula.FindStringSubmatch(text)
	if m == nil {
		return d, errMetricSyntax
	}
	d.Operation, d.Column, d.Table = strings.ToLower(m[1]), m[2], m[3]
	if d.Table == "" {
		if d.Operation != "count" {
			return d, errMetricSyntax
		}
		d.Table, d.Column = d.Column, ""
	}
	if m[4] == "" {
		return d, nil
	}
	seen := map[string]bool{}
	for _, part := range metricAnd.Split(m[4], -1) {
		col, value, ok := strings.Cut(part, "=")
		col, value = strings.TrimSpace(col), strings.TrimSpace(value)
		if !ok || !metricIdentifier.MatchString(col) || seen[col] || len(seen) >= 8 || len(value) > 128 {
			return d, errMetricSyntax
		}
		seen[col] = true
		var raw json.RawMessage
		switch {
		case value == "true" || value == "false":
			raw = []byte(value)
		case metricValue.MatchString(value):
			raw, _ = json.Marshal(value)
		case strings.HasPrefix(value, "\""):
			var str string
			if json.Unmarshal([]byte(value), &str) != nil || str == "" || !metricValue.MatchString(str) {
				return d, errMetricSyntax
			}
			raw, _ = json.Marshal(str)
		default:
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return d, errMetricSyntax
			}
			raw, _ = json.Marshal(n)
		}
		d.Filters = append(d.Filters, metricFilter{col, raw})
	}
	sort.Slice(d.Filters, func(i, j int) bool { return d.Filters[i].Column < d.Filters[j].Column })
	return d, nil
}

// Resolve against the caller's visible table. Refuse an ambiguous unqualified
// name rather than quietly binding a correction to a different source.
func (s *graphjinService) bindMetric(ctx context.Context, d metricDefinition) (metricDefinition, error) {
	return s.bindMetricIn(ctx, d, s.metricCatalog(ctx))
}

func (s *graphjinService) metricCatalog(ctx context.Context) *core.CatalogSnapshot {
	if !s.sourceModeRootAccessAllowed("gj_catalog", runtimeRoleClass(ctx)) {
		return nil
	}
	snap, err := s.catalogSnapshotForContext(ctx)
	if err != nil {
		return nil
	}
	return snap
}

func (s *graphjinService) bindMetricIn(ctx context.Context, d metricDefinition, snap *core.CatalogSnapshot) (metricDefinition, error) {
	if snap == nil || !metricIdentifier.MatchString(d.Table) || strings.HasPrefix(strings.ToLower(d.Table), "gj_") {
		return d, errMetricUnavailable
	}
	var target *core.CatalogCard
	for i := range snap.Cards {
		c := &snap.Cards[i]
		if c.Kind != "table" || c.TableName != d.Table {
			continue
		}
		if d.Database != "" && (d.Database != c.DatabaseName || d.Schema != c.SchemaName) {
			continue
		}
		if target != nil {
			return d, errors.New("That table name is ambiguous across data sources")
		}
		target = c
	}
	if target == nil {
		return d, errMetricUnavailable
	}
	schema, err := s.gj().GetTableSchemaFor(ctx, target.DatabaseName, d.Table)
	if err != nil || schema.Blocked || schema.Name != d.Table || schema.Schema != target.SchemaName {
		return d, errMetricUnavailable
	}
	cols := map[string]core.ColumnInfo{}
	for _, c := range schema.Columns {
		if !c.Array && metricIdentifier.MatchString(c.Name) {
			cols[c.Name] = c
		}
	}
	if d.Database == "" {
		if d.Operation == "count" && d.Column == "" {
			d.Column = schema.PrimaryKey
		}
		if d.Operation == "sum" && d.Column == "" {
			// Only infer the measure for the natural-language shorthand.
			// An explicitly named column must exist exactly as written.
			d.Column = strings.ReplaceAll(metricKey(d.Name), " ", "_")
			if cols[d.Column].Name != "" && cols[d.Column+"_cents"].Name != "" {
				return d, errMetricSyntax
			}
			if cols[d.Column].Name == "" {
				d.Column += "_cents"
			}
		}
		d.Database, d.Schema = target.DatabaseName, target.SchemaName
		d.Unit = "number"
		if d.Operation == "sum" && strings.HasSuffix(d.Column, "_cents") {
			d.Unit = "cents"
		}
	}
	if cols[d.Column].Name == "" || d.Database == "" || (d.Operation != "sum" && d.Operation != "count") {
		return d, errMetricUnavailable
	}
	if d.Operation == "sum" && !isNumericColumn(cols[d.Column]) {
		return d, errMetricUnavailable
	}
	measure, err := s.metricMeasure(ctx, d, cols)
	if err != nil {
		return d, err
	}
	if d.Types != nil && d.Measure != measure && !(d.Measure == (measureBinding{}) && measure == (measureBinding{Unit: "cents", Scale: 2})) {
		return d, errMetricUnavailable
	}
	d.Measure = measure
	if measure.Unit != "" {
		d.Unit = measure.Unit
	}
	types := []string{cols[d.Column].Type}
	if measure.CurrencyColumn != "" {
		types = append(types, cols[measure.CurrencyColumn].Type)
	}
	for _, filter := range d.Filters {
		c := cols[filter.Column]
		if c.Name == "" || len(filter.Value) == 0 {
			return d, errMetricUnavailable
		}
		kind := whereop.Numeric
		switch filter.Value[0] {
		case '"':
			kind = whereop.Text
		case 't', 'f':
			kind = whereop.Boolean
		}
		if whereop.Classify(c.Type, c.Array) != kind {
			return d, errMetricUnavailable
		}
		types = append(types, c.Type)
	}
	if d.Types != nil && !slices.Equal(d.Types, types) {
		return d, errMetricUnavailable
	}
	d.Types = types
	return d, nil
}

func (d metricDefinition) query() (string, json.RawMessage, error) {
	return d.calculationQuery(calculationOptions{}, "", "")
}

func (d metricDefinition) aggregateSelection() gql.Query {
	aggregate := gql.Field(d.Operation).As(d.Operation+"_"+d.Column).Arg("column", gql.Enum(d.Column))
	query := gql.From(d.Table).Database(d.Database).Schema(d.Schema).Select(aggregate)
	if currency := d.Measure.CurrencyColumn; currency != "" {
		query = query.Select(currency)
	}
	return query
}

func (d metricDefinition) filteredAggregate() (gql.Query, gql.Vars, error) {
	query := d.aggregateSelection()
	vars := make(gql.Vars, len(d.Filters)+2)
	for i, filter := range d.Filters {
		if !json.Valid(filter.Value) {
			return gql.Query{}, nil, fmt.Errorf("invalid metric value for %s", filter.Column)
		}
		key := "v" + strconv.Itoa(i)
		query = query.Where(gql.Eq(filter.Column, gql.Param(key)))
		vars[key] = filter.Value
	}
	return query, vars, nil
}

func (d metricDefinition) calculationQuery(opt calculationOptions, from, to string) (string, json.RawMessage, error) {
	query, vars, err := d.filteredAggregate()
	if err != nil {
		return "", nil, err
	}
	if opt.Days > 0 {
		query = query.Where(gql.Gte(opt.DateColumn, gql.Param("periodStart")), gql.Lt(opt.DateColumn, gql.Param("periodEnd")))
		vars["periodStart"], vars["periodEnd"] = from, to
	}
	if opt.Distinct {
		query = query.Limit(distinctLimit + 1).Select(d.Column)
	} else if d.Measure.CurrencyColumn != "" {
		query = query.Limit(2)
	}
	doc, raw, err := query.Build(vars)
	if err != nil {
		return "", nil, err
	}
	// Existing metric checks hash {} for definitions without filters.
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return doc.String(), raw, nil
}

// legacyQuery is used only to verify the checks and routine pins persisted
// before the fluent builder. New executions use calculationQuery.
func (d metricDefinition) legacyQuery() (string, json.RawMessage) {
	var declarations, conditions []string
	values := make(map[string]json.RawMessage, len(d.Filters))
	for i, filter := range d.Filters {
		if !json.Valid(filter.Value) {
			return "", nil
		}
		key := "v" + strconv.Itoa(i)
		typ := "Int"
		switch filter.Value[0] {
		case '"':
			typ = "String"
		case 't', 'f':
			typ = "Boolean"
		}
		declarations = append(declarations, "$"+key+": "+typ+"!")
		conditions = append(conditions, filter.Column+": { eq: $"+key+" }")
		values[key] = filter.Value
	}
	var args, where string
	if len(conditions) > 0 {
		args = "(" + strings.Join(declarations, ", ") + ")"
		where = "(where: { " + strings.Join(conditions, ", ") + " })"
	}
	db, _ := json.Marshal(d.Database)
	target := " @database(name: " + string(db) + ")"
	if d.Schema != "" {
		schema, _ := json.Marshal(d.Schema)
		target += " @schema(name: " + string(schema) + ")"
	}
	field := fmt.Sprintf("%s_%s: %s(column: %s)", d.Operation, d.Column, d.Operation, d.Column)
	if code := d.Measure.CurrencyColumn; code != "" {
		if where == "" {
			where = "(limit: 2)"
		} else {
			where = strings.TrimSuffix(where, ")") + ", limit: 2)"
		}
		field += " " + code
	}
	raw, _ := json.Marshal(values)
	return fmt.Sprintf("query%s { %s%s%s { %s } }", args, d.Table, where, target, field), raw
}

func (d metricDefinition) description() string {
	desc := d.Operation + " of " + d.Column + " on " + d.Table
	if len(d.Filters) > 0 {
		parts := make([]string, len(d.Filters))
		for i, f := range d.Filters {
			parts[i] = f.Column + " = " + string(f.Value)
		}
		desc += " where " + strings.Join(parts, " and ")
	}
	return desc
}

func (s *graphjinService) canReadMetricColumns(d metricDefinition, role string) bool {
	query, vars, err := d.query()
	if err != nil {
		return false
	}
	plan, err := s.gj().ExplainQueryForDatabase(d.Database, query, vars, role)
	return err == nil && plan != nil && len(plan.Errors) == 0
}

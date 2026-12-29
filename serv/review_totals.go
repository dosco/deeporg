package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A narrow extension of the personal metric shorthand "only active orders".
// Require the whole question and every option to fit. Never silently discard
// a time window, extra context, a contradiction, or a second dimension.
var (
	reviewTotalQuestion = regexp.MustCompile(`(?i)^(?:for ([a-z][a-z0-9 _-]{0,63}), )?(?:(?:what is|show|compare) (?:the )?)?(?:total|sum(?: of)?) ([a-z][a-z0-9_]*)( in cents)?(?: (?:under|for) each (?:choice|option|rule))?(?:,? excluding ([a-z][a-z0-9_-]*) ([a-z][a-z0-9_]*))?$`)
	reviewStatusOption  = regexp.MustCompile(`(?i)^(?:only )?([a-z][a-z0-9_-]*(?: and [a-z][a-z0-9_-]*){0,4}) ([a-z][a-z0-9_]*)$`)
)

type reviewTotalPlan struct {
	measure metricDefinition
	states  [][]string
}

func reviewTotals(q humanReview) (reviewTotalPlan, bool) {
	var plan reviewTotalPlan
	if q.Context != "" || len(q.Options) < 2 || len(q.Options) > 6 {
		return plan, false
	}
	m := reviewTotalQuestion.FindStringSubmatch(metricWords(q.Question))
	if m == nil {
		return plan, false
	}
	d := metricDefinition{Name: m[1], Operation: "sum", Column: m[2]}
	if m[1] != "" && !d.matches(strings.TrimSuffix(d.Column, "_cents")) ||
		m[3] != "" && !strings.HasSuffix(d.Column, "_cents") {
		return plan, false
	}
	for _, option := range q.Options {
		parts := reviewStatusOption.FindStringSubmatch(strings.ToLower(metricWords(option)))
		if parts == nil || d.Table != "" && d.Table != parts[2] || m[5] != "" && !strings.EqualFold(m[5], parts[2]) {
			return plan, false
		}
		d.Table = parts[2]
		states := strings.Split(parts[1], " and ")
		if slices.Contains(states, strings.ToLower(m[4])) {
			return plan, false
		}
		plan.states = append(plan.states, states)
	}
	first, _ := json.Marshal(plan.states[0][0])
	d.Filters = []metricFilter{{Column: "status", Value: first}}
	plan.measure = d
	return plan, true
}

// Reuse the schema, role, execution and aggregate checks for personal metrics.
// An empty or denied read never becomes a zero or a model-generated estimate.
func (s *graphjinService) readReviewTotals(ctx context.Context, ns string, plan reviewTotalPlan) (string, error) {
	ctx = withAgentCaller(ctx)
	d, err := s.bindMetric(ctx, plan.measure)
	if err != nil || !s.canReadMetricColumns(d, s.gj().RequestRole(ctx)) {
		return "", errReviewComparison
	}
	query := d.aggregateQuery("($states: [String!]!)", "(where: { status: { in: $states } })")
	var text strings.Builder
	fmt.Fprintf(&text, "Sum of `%s` on `%s` using your current access", d.Column, d.Table)
	if d.Unit != "" && d.Unit != "number" {
		fmt.Fprintf(&text, " (%s)", d.Unit)
	}
	text.WriteString("\n\n| Included statuses | Total |\n| --- | ---: |\n")
	for _, states := range plan.states {
		vars, _ := json.Marshal(map[string][]string{"states": states})
		result, err := s.readMetric(ctx, ns, query, vars, d.Table, "sum_"+d.Column)
		if err != nil {
			return "", errReviewComparison
		}
		amount := result.Value
		if result.Currency != "" || d.Measure.Currency != "" {
			amount += " (" + d.display(result.Value, result.Currency) + ")"
		}
		fmt.Fprintf(&text, "| `%s` | %s |\n", strings.Join(states, "`, `"), amount)
	}
	return text.String(), nil
}

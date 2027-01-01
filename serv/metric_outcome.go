package serv

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Names are ambiguous across private definitions and publications. Resolve
// the exact active revision with today's grants on every use. Reading the
// book here must never reconcile or write the owner's sharing preferences.
func (s *graphjinService) outcomeRevision(ctx context.Context, ns, id string) (metricRevision, error) {
	if id == "" || !core.SourceAccessStillCurrent(ctx) {
		return metricRevision{}, errMetricUnavailable
	}
	book, err := s.readMetricBook(ctx, ns)
	if err != nil {
		return metricRevision{}, errMetricUnavailable
	}
	var selected metricRevision
	for _, m := range book.Active {
		if m.ID == id {
			selected = m
			break
		}
	}
	if selected.ID == "" {
		shared, err := s.eligibleWorkMetrics(ctx, ns)
		if err != nil {
			return metricRevision{}, errMetricUnavailable
		}
		for _, p := range shared {
			if p.ID != id {
				continue
			}
			if selected.ID != "" && workFormula(selected.Rule) != workFormula(p.Rule) {
				return metricRevision{}, errMetricUnavailable
			}
			selected = p.metricRevision
		}
	}
	if selected.ID == "" || !s.visibleMetricRule(ctx, selected.Rule) || selected.Rule.Measure.CurrencyColumn != "" || workFormula(selected.Rule) == "" {
		return metricRevision{}, errMetricUnavailable
	}
	return selected, nil
}

var errMetricTarget = errors.New("use gte or lte and an integer in the metric's stored units, such as cents")

// A string preserves amounts larger than a client can represent as a JSON
// number. Reject already rounded floats, exponents and fractional amounts.
func metricTarget(raw any) (string, error) {
	var v string
	switch n := raw.(type) {
	case json.RawMessage:
		if json.Unmarshal(n, &v) != nil {
			v = string(n)
		}
	case json.Number:
		v = n.String()
	case int:
		v = strconv.Itoa(n)
	case int64:
		v = strconv.FormatInt(n, 10)
	case float64:
		if math.Abs(n) >= 1<<53 || math.Trunc(n) != n {
			return "", errMetricTarget
		}
		v = strconv.FormatFloat(n, 'f', 0, 64)
	case string:
		v = n
	default:
		return "", errMetricTarget
	}
	if len(v) == 0 || len(v) > 80 {
		return "", errMetricTarget
	}
	n, ok := new(big.Int).SetString(v, 10)
	if !ok || n.String() != v {
		return "", errMetricTarget
	}
	return v, nil
}

func (m metricRevision) outcomeRead(op, target string, want map[string]json.RawMessage) (core.ReviewQuery, error) {
	root, vars, err := m.Rule.filteredAggregate()
	if err != nil {
		return core.ReviewQuery{}, errMetricUnavailable
	}
	if want != nil {
		values := gql.Values{}
		for k, v := range want {
			values[k] = v
		}
		root = root.Want(values)
	}
	q := gql.Outcome(root)
	switch op {
	case "gte":
		q = q.AtLeast(json.Number(target))
	case "lte":
		q = q.AtMost(json.Number(target))
	case "":
		if target != "" {
			return core.ReviewQuery{}, errMetricTarget
		}
	default:
		return core.ReviewQuery{}, errMetricTarget
	}
	doc, bindings, err := q.Build(vars)
	if err != nil {
		return core.ReviewQuery{}, errMetricUnavailable
	}
	return core.ReviewQuery{Query: doc.String(), Variables: bindings}, nil
}

func (s *graphjinService) readMetricOutcome(ctx context.Context, ns string, query core.ReviewQuery) (core.OutcomeReport, error) {
	var data struct{ Outcome *core.OutcomeReport }
	ctx, err := s.measureContext(ctx, true)
	if err != nil {
		return core.OutcomeReport{}, errMetricUnavailable
	}
	ctx, err = core.WithDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
	if err != nil {
		return core.OutcomeReport{}, err
	}
	res, err := s.gj().GraphQL(withAgentCaller(core.WithoutDataCache(ctx)), query.Query, query.Variables, goalRequestConfig(ns))
	if errors.Is(err, core.ErrOutcomeLimit) {
		return core.OutcomeReport{}, core.ErrOutcomeLimit
	}
	if errors.Is(err, core.ErrOutcomeIncomplete) {
		return core.OutcomeReport{}, core.ErrOutcomeIncomplete
	}
	if err != nil || res == nil || len(res.Errors) != 0 || json.Unmarshal(res.Data, &data) != nil || data.Outcome == nil || !core.SourceAccessStillCurrent(ctx) {
		return core.OutcomeReport{}, errMetricUnavailable
	}
	return *data.Outcome, nil
}

type metricOutcomeResponse struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Unit    string             `json:"unit,omitempty"`
	Outcome core.OutcomeReport `json:"outcome"`
}

func (s *graphjinService) explainMetric(ctx context.Context, ns string, cmd metricCommand) (metricOutcomeResponse, error) {
	var empty metricOutcomeResponse
	m, err := s.outcomeRevision(ctx, ns, cmd.ID)
	if err != nil {
		return empty, err
	}
	var target string
	if cmd.Op != "" || len(cmd.Value) != 0 {
		target, err = metricTarget(cmd.Value)
		if err != nil {
			return empty, err
		}
	}
	read, err := m.outcomeRead(cmd.Op, target, cmd.Want)
	if err != nil {
		return empty, err
	}
	report, err := s.readMetricOutcome(ctx, ns, read)
	if err != nil {
		return empty, err
	}
	return metricOutcomeResponse{ID: m.ID, Name: m.Rule.Name, Unit: m.Rule.Unit, Outcome: report}, nil
}

// Saved watches re-bind the active definition at each tick. Only the total
// and the exact comparison leave Core for the schedule's existing checkpoint.
func (s *graphjinService) savedWatchObservation(ctx context.Context, condition watchMetric, query, variablesJSON string) (watchMetricObservation, error) {
	var empty watchMetricObservation
	if query != "" || variablesJSON != "" && variablesJSON != "{}" && variablesJSON != "null" {
		return empty, errors.New("omit query and variables_json when watching a saved metric")
	}
	target, err := metricTarget(condition.Threshold)
	if err != nil || condition.Op != "gte" && condition.Op != "lte" {
		return empty, errMetricTarget
	}
	m, err := s.outcomeRevision(ctx, "", condition.MetricID)
	if err != nil {
		return empty, err
	}
	read, err := m.outcomeRead(condition.Op, target, nil)
	if err != nil {
		return empty, err
	}
	report, err := s.readMetricOutcome(ctx, "", read)
	if err != nil || report.Check == nil {
		return empty, errMetricUnavailable
	}
	return watchMetricObservation{Value: report.Current.Total, met: report.Check.Met}, nil
}

package serv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

var errDocumentPlan = errors.New("Could not compare plans. Check the saved metrics, access and scenario-safe actions.")

type documentPlanMetric struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Unit   string `json:"unit,omitempty"`
	Source string `json:"source"`
}

func (s *graphjinService) documentPlanMetrics(ctx context.Context, ns string, v documentView, cmd documentCommand) ([]documentPlanMetric, error) {
	if isAgentCaller(ctx) || cmd.Revision < 1 || cmd.Capture != "" || v.Access.Role == docReport {
		return nil, errDocumentAccess
	}
	if v.Head != cmd.Revision {
		return nil, errDocumentConflict
	}
	if cmd.Block != "" {
		for _, b := range v.Document.Blocks {
			if b.ID != cmd.Block || b.Plan == nil {
				continue
			}
			query, err := s.documentPlanQuery(ctx, ns, *b.Plan)
			if err != nil {
				return nil, err
			}
			choices := make([]documentPlanMetric, 0, len(query.Measures))
			for i, m := range query.Measures {
				choices = append(choices, documentPlanMetric{b.Plan.Measures[i].MetricID, m.Label, m.Unit, query.Source})
			}
			return choices, nil
		}
		return nil, errDocumentAccess
	}
	if !v.Access.editable() || v.Access.Limited || !s.documentAllowed(ctx, systemActionUpdate) {
		return nil, errDocumentAccess
	}
	_, revisions, err := s.visibleMetricRevisionsIn(ctx, ns)
	if err != nil {
		return nil, errDocumentPlan
	}
	choices := make([]documentPlanMetric, 0, len(revisions))
	for id, m := range revisions {
		if m.Rule.Measure.CurrencyColumn == "" && workFormula(m.Rule) != "" {
			choices = append(choices, documentPlanMetric{id, m.Rule.Name, m.Rule.Unit, m.Rule.Database})
		}
	}
	slices.SortFunc(choices, func(a, b documentPlanMetric) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return choices, nil
}

func (s *graphjinService) documentPlanQuery(ctx context.Context, ns string, plan gjagent.DocumentPlan) (core.ObjectiveSearch, error) {
	query := core.ObjectiveSearch{Namespace: ns, Reserve: make(map[string]string)}
	if err := plan.Validate(); err != nil {
		return query, err
	}
	for i, m := range plan.Measures {
		rev, err := s.outcomeRevision(ctx, ns, m.MetricID)
		if err != nil {
			return query, errDocumentAccess
		}
		if i == 0 {
			query.Source = rev.Rule.Database
		}
		if query.Source != rev.Rule.Database {
			return query, errDocumentPlan
		}
		read, err := rev.outcomeRead(m.Op, m.Value, nil)
		if err != nil {
			return query, errDocumentPlan
		}
		name := fmt.Sprintf("m%d", i+1)
		if m.Reserve != "" {
			query.Reserve[name] = m.Reserve
		}
		query.Measures = append(query.Measures, core.ScenarioMeasure{Name: name, Label: rev.Rule.Name, Unit: rev.Rule.Unit, Outcome: read, Prefer: m.Prefer})
	}
	return query, nil
}

func (s *graphjinService) documentPlanVisible(ctx context.Context, ns string, plan *gjagent.DocumentPlan) bool {
	_, err := s.documentPlanQuery(ctx, ns, *plan)
	return err == nil
}

func (s *graphjinService) checkDocumentPlanChanges(ctx context.Context, ns string, before, next gjagent.WorkDocument) error {
	old := make(map[string]*gjagent.DocumentPlan)
	for _, b := range before.Blocks {
		if b.Plan != nil {
			old[b.ID] = b.Plan
		}
	}
	for _, b := range next.Blocks {
		if b.Plan == nil || documentHash(b.Plan) == documentHash(old[b.ID]) {
			continue
		}
		if _, err := s.documentPlanQuery(ctx, ns, *b.Plan); err != nil {
			return err
		}
	}
	return nil
}

type documentPlanStep struct {
	Action string `json:"action"`
	Table  string `json:"table"`
	ID     string `json:"id"`
}

type documentPlanChoice struct {
	Name    string                `json:"name"`
	Metrics []core.ScenarioMetric `json:"metrics"`
	Steps   []documentPlanStep    `json:"steps,omitempty"`
}

type documentPlanResult struct {
	Status    string                `json:"status"`
	Trials    int                   `json:"trials"`
	Best      string                `json:"best,omitempty"`
	Frontier  []string              `json:"frontier,omitempty"`
	Choices   []documentPlanChoice  `json:"choices,omitempty"`
	Conflicts [][]string            `json:"conflicts,omitempty"`
	Limits    []core.ObjectiveLimit `json:"limits,omitempty"`
}

func projectDocumentPlan(report core.FeasibilityReport) documentPlanResult {
	result := documentPlanResult{Status: report.Status, Trials: report.Trials}
	if report.Status == "limited" {
		return result
	}
	result.Best, result.Frontier, result.Conflicts, result.Limits = report.Best, report.Frontier, report.Conflicts, report.Limits
	keep := map[string]bool{"baseline": true, report.Best: true}
	for _, name := range report.Frontier {
		keep[name] = true
	}
	for _, limit := range report.Limits {
		keep[limit.Witness] = true
	}
	for _, choice := range report.Choices {
		if !keep[choice.Name] {
			continue
		}
		display := documentPlanChoice{Name: choice.Name, Metrics: choice.Metrics}
		for _, step := range choice.Steps {
			display.Steps = append(display.Steps, documentPlanStep{step.Action, step.Table, fmt.Sprint(step.ID)})
		}
		result.Choices = append(result.Choices, display)
	}
	return result
}

func (s *graphjinService) compareDocumentPlans(ctx context.Context, ns string, v documentView, cmd documentCommand) (documentPlanResult, error) {
	var empty documentPlanResult
	if isAgentCaller(ctx) || cmd.Revision <= 0 || cmd.Capture != "" || v.Access.Role == docReport {
		return empty, errDocumentAccess
	}
	if v.Head != cmd.Revision {
		return empty, errDocumentConflict
	}
	i := slices.IndexFunc(v.Document.Blocks, func(b gjagent.DocumentBlock) bool { return b.ID == cmd.Block && b.Plan != nil })
	if i < 0 {
		return empty, errDocumentAccess
	}
	plan := *v.Document.Blocks[i].Plan
	plan.Measures = slices.Clone(plan.Measures)
	applied := 0
	for i, m := range plan.Measures {
		if value, ok := cmd.Reserves[m.MetricID]; ok {
			if m.Op == "" {
				return empty, errReportInputs
			}
			applied++
			plan.Measures[i].Reserve = value
		}
	}
	if applied != len(cmd.Reserves) || plan.Validate() != nil {
		return empty, errReportInputs
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	query, err := s.documentPlanQuery(ctx, ns, plan)
	if err != nil {
		return empty, err
	}
	measureCtx, err := s.measureContext(ctx, true)
	if err != nil {
		return empty, errDocumentPlan
	}
	measureCtx, err = core.WithPhysicalDatabaseCallBudget(measureCtx, workerDatabaseCallsPerOperation)
	if err != nil {
		return empty, errDocumentPlan
	}
	report, err := s.gj().PlanObjectives(measureCtx, query)
	if err != nil {
		return empty, errDocumentPlan
	}
	// The simulation has rolled back. Recheck the document and metrics
	// outside its transaction so an expiring or replaced grant cannot
	// authorize returning a result from an older document or scope.
	current, err := s.loadDocument(ctx, ns, cmd.DocumentRef)
	if err != nil || current.Access.Grant != v.Access.Grant || current.Access.Visibility != v.Access.Visibility ||
		!slices.ContainsFunc(current.Document.Blocks, func(b gjagent.DocumentBlock) bool { return b.ID == cmd.Block && b.Plan != nil }) {
		return empty, errDocumentAccess
	}
	if current.Head != v.Head {
		return empty, errDocumentConflict
	}
	checked, err := s.documentPlanQuery(ctx, ns, plan)
	if err != nil || documentHash(query) != documentHash(checked) || !core.SourceAccessStillCurrent(ctx) {
		return empty, errDocumentAccess
	}
	return projectDocumentPlan(report), nil
}

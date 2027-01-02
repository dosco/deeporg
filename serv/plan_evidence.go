package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Chat retains only the interpreted question and opaque comparisons. The
// records, formulas and alternatives for the explorer are always read anew.
type planReview struct {
	Spec        planSpec `json:"spec"`
	Binding     string   `json:"binding"`
	Fingerprint string   `json:"fingerprint"`
}

func (r *feasibilityRuntime) binding(ctx context.Context, spec planSpec) string {
	return documentHash("plan-review-v1", proposalScope(ctx, "", "", ""), r.allowed, spec)
}

func planRowNames(rows []core.ObjectiveRow) string {
	var names []string
	for _, v := range rows {
		names = append(names, fmt.Sprintf("%s ID %s", v.Table, v.ID))
	}
	return strings.Join(names, ", ")
}

// Use actual contributions, including unchanged records, for the arithmetic.
// Never print a prefix of a sum as if it were the complete calculation.
func planExplanation(x core.ObjectiveExploration, formulas map[string]string) string {
	p, r := x.Protection, x.Report
	var lines []string
	if len(p.Unavailable) > 0 {
		lines = append(lines, fmt.Sprintf("Excluding future assignments on %s leaves %d of %d feasible plans. Existing readings stay fixed.", planRowNames(p.Unavailable), p.Remaining, p.Before))
	} else {
		noun := "plans"
		if p.Remaining == 1 {
			noun = "plan"
		}
		lines = append(lines, fmt.Sprintf("%d feasible %s among %d possibilities including doing nothing.", p.Remaining, noun, len(r.Choices)))
	}
	if len(p.Required) > 0 {
		lines = append(lines, "Every remaining plan needs "+planRowNames(p.Required)+".")
	}
	for _, group := range p.Conflicts {
		lines = append(lines, "Blocking combination of exclusions — "+planRowNames(group)+".")
	}
	for _, group := range p.Restore {
		lines = append(lines, "One way to restore feasibility is to allow "+planRowNames(group)+".")
	}
	for _, c := range r.Choices {
		if c.Name != r.Best && c.Name != "baseline" {
			continue
		}
		for _, m := range c.Metrics {
			v, err := x.Evidence.Calculation(c.Name, m.Name)
			if err != nil || v.VerifyArithmetic() != nil {
				continue
			}
			var terms []string
			for _, item := range v.Contributions {
				if item.After != "" {
					terms = append(terms, fmt.Sprintf("%s (ID %s)", item.After, item.ID))
				}
			}
			calculation := strings.Join(terms, " + ")
			if len(terms) == 0 {
				calculation = "no contributing rows"
			}
			if len(terms) > 6 || len(calculation) > 320 {
				calculation = fmt.Sprintf("%d contributing records", len(terms))
			}
			when := "Current"
			if c.Name != "baseline" {
				when = "Projected"
			}
			lines = append(lines, fmt.Sprintf("%s %s (%s) — %s = %s.", when, m.Label, formulas[m.Name], calculation, objectiveAmount(m.Total, m.Unit)))
		}
	}
	for _, c := range r.Choices {
		if c.Eligible || c.Name == "baseline" {
			continue
		}
		var actions, misses []string
		for _, s := range c.Steps {
			actions = append(actions, fmt.Sprintf("%s ID %s", s.Action, s.ID))
		}
		for _, m := range c.Metrics {
			if m.Check != nil && !m.Check.Met {
				misses = append(misses, m.Label+" misses by "+objectiveAmount(m.Check.Gap, m.Unit))
			}
		}
		lines = append(lines, fmt.Sprintf("Rejected %s — %s.", strings.Join(actions, ", "), strings.Join(misses, ", ")))
		break
	}
	return strings.Join(lines, "\n") + "\n\n"
}

type planInspection struct {
	Thread    string                   `json:"thread"`
	Message   string                   `json:"message"`
	Snapshot  string                   `json:"snapshot"`
	Variation *core.ObjectiveVariation `json:"variation"`
	Choice    string                   `json:"choice"`
	Measure   string                   `json:"measure"`
	Offset    int                      `json:"offset"`
	Remember  bool                     `json:"remember,omitempty"`
}

type planChoice struct {
	Name        string                `json:"name"`
	Assignments []string              `json:"assignments,omitempty"`
	Cost        string                `json:"cost"`
	Comparison  core.PlanComparison   `json:"comparison"`
	Eligible    bool                  `json:"eligible"`
	Metrics     []core.ScenarioMetric `json:"metrics"`
}

type planRecord struct {
	ID     string `json:"id"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Delta  string `json:"delta,omitempty"`
	Kind   string `json:"kind"`
}

type planInspectionView struct {
	Snapshot    string                   `json:"snapshot"`
	Matches     bool                     `json:"matches"`
	Protection  core.ObjectiveProtection `json:"protection"`
	Choices     []planChoice             `json:"choices"`
	Formulas    map[string]string        `json:"formulas"`
	Candidates  []core.ObjectiveRow      `json:"candidates"`
	Best        string                   `json:"best"`
	Limits      []core.ObjectiveLimit    `json:"limits"`
	Conflicts   [][]string               `json:"conflicts"`
	MaxSteps    int                      `json:"max_steps"`
	Choice      string                   `json:"choice"`
	Measure     string                   `json:"measure"`
	Records     []planRecord             `json:"records"`
	TotalRows   int                      `json:"total_rows"`
	Offset      int                      `json:"offset"`
	History     []planCheck              `json:"history,omitempty"`
	CanRemember bool                     `json:"can_remember"`
}

func planID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	return string(raw)
}

func inspectionView(x core.ObjectiveExploration, formulas map[string]string, cmd planInspection, saved planReview) (planInspectionView, error) {
	var empty planInspectionView
	r := x.Report
	if r.Status == "limited" || x.Evidence.Fingerprint == "" {
		return empty, errObjectiveUnavailable
	}
	out := planInspectionView{Snapshot: x.Evidence.Fingerprint, Matches: x.Evidence.Fingerprint == saved.Fingerprint, Protection: x.Protection, Formulas: formulas, Best: r.Best, Limits: r.Limits, Conflicts: r.Conflicts, MaxSteps: r.MaxSteps, Choice: cmd.Choice, Measure: cmd.Measure, Offset: cmd.Offset}
	for _, c := range x.Original.Choices {
		for _, s := range c.Steps {
			row := core.ObjectiveRow{Table: s.Table, Schema: s.Schema, ID: planID(s.ID)}
			if !slices.Contains(out.Candidates, row) {
				out.Candidates = append(out.Candidates, row)
			}
		}
	}
	why := r.Comparisons()
	for _, c := range r.Choices {
		p := planChoice{Name: c.Name, Comparison: why[c.Name], Cost: fmt.Sprint(c.Cost), Eligible: c.Eligible, Metrics: c.Metrics}
		for _, s := range c.Steps {
			p.Assignments = append(p.Assignments, fmt.Sprintf("%s on %s ID %s", s.Action, s.Table, planID(s.ID)))
		}
		out.Choices = append(out.Choices, p)
	}
	if out.Choice == "" {
		out.Choice = r.Best
		if out.Choice == "" {
			out.Choice = "baseline"
		}
	}
	if out.Measure == "" {
		out.Measure = r.Choices[0].Metrics[0].Name
	}
	calc, err := x.Evidence.Calculation(out.Choice, out.Measure)
	if err != nil || calc.VerifyArithmetic() != nil || cmd.Offset < 0 || cmd.Offset > len(calc.Contributions) {
		return empty, errObjectiveUnavailable
	}
	out.TotalRows = len(calc.Contributions)
	for _, c := range calc.Contributions[cmd.Offset:min(cmd.Offset+25, out.TotalRows)] {
		out.Records = append(out.Records, planRecord{planID(c.ID), c.Before, c.After, c.Delta, c.Kind})
	}
	return out, nil
}

func (s *graphjinService) inspectPlan(ctx context.Context, cmd planInspection) (planInspectionView, error) {
	var empty planInspectionView
	if !s.metricsEnabled(ctx) || !s.hasObjectiveActions() || isAgentCaller(ctx) {
		return empty, errObjectiveUnavailable
	}
	thread, err := s.ownedThreadStoreRow(ctx, cmd.Thread)
	if err != nil || !privateMetricThread(ctx, thread) {
		return empty, errObjectiveUnavailable
	}
	_, response, err := s.readChatArtifactMessage(ctx, cmd.Thread, cmd.Message)
	if err != nil || response.Status != gjagent.StatusAnswered || response.PermissionContext || response.Approval != nil {
		return empty, errObjectiveUnavailable
	}
	view, err := s.recheckPlan(ctx, response.PlanReview, cmd)
	if err != nil {
		return empty, err
	}
	view.CanRemember = s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionUpdate)
	if cmd.Remember && (!view.CanRemember || cmd.Variation == nil || cmd.Offset != 0 || cmd.Measure != "" || cmd.Choice != "") {
		return empty, errObjectiveUnavailable
	}
	if err = s.planChecks(ctx, cmd, &view); err != nil {
		return empty, err
	}
	return view, nil
}

func (s *graphjinService) recheckPlan(ctx context.Context, raw json.RawMessage, cmd planInspection) (planInspectionView, error) {
	var empty planInspectionView
	var saved planReview
	cfg := agentConfigFromService(s.conf())
	if cfg.ReadOnly || cfg.HeldWritesOnly || cfg.WriteApproval != gjagent.WriteApprovalRequired || json.Unmarshal(raw, &saved) != nil || saved.Fingerprint == "" || len(saved.Spec.Measures) < 1 || len(saved.Spec.Measures) > 4 {
		return empty, errObjectiveUnavailable
	}
	if cmd.Snapshot == "" && (cmd.Variation != nil || cmd.Choice != "" || cmd.Measure != "" || cmd.Offset != 0) {
		return empty, errObjectiveUnavailable
	}
	ctx = withAgentCaller(ctx)
	names, err := s.visibleObjectiveNames(ctx)
	if err != nil {
		return empty, errObjectiveUnavailable
	}
	rt := &feasibilityRuntime{serviceAgentRuntime: &serviceAgentRuntime{service: s}, allowed: map[string]string{}}
	for _, m := range saved.Spec.Measures {
		k := metricKey(m.Name)
		rt.allowed[k] = names[k]
	}
	ctx = context.WithValue(context.WithValue(ctx, comparisonChatKey{}, true), feasibilityKey{}, rt)
	if !rt.current(ctx) || saved.Binding != rt.binding(ctx, saved.Spec) {
		return empty, errObjectiveUnavailable
	}
	q, formulas, err := rt.compilePlan(ctx, saved.Spec, false)
	if err != nil {
		return empty, errObjectiveUnavailable
	}
	ctx, err = rt.planningContext(ctx)
	if err != nil {
		return empty, errObjectiveUnavailable
	}
	var change core.ObjectiveVariation
	if cmd.Variation == nil {
		for _, id := range saved.Spec.Unavailable {
			change.Unavailable = append(change.Unavailable, core.ObjectiveRow{ID: id})
		}
	} else {
		change = *cmd.Variation
	}
	x, err := s.gj().ExploreObjectives(ctx, q, change, cmd.Snapshot)
	if err != nil {
		return empty, err
	}
	if !rt.current(ctx) || rt.binding(ctx, saved.Spec) != saved.Binding {
		return empty, errObjectiveUnavailable
	}
	return inspectionView(x, formulas, cmd, saved)
}

func (s *graphjinService) servePlanInspection(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var cmd planInspection
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	dec.DisallowUnknownFields()
	if !consoleSameOrigin(r) || dec.Decode(&cmd) != nil || dec.Decode(&struct{}{}) != io.EOF {
		workspaceError(w, 400, "Invalid plan inspection.")
		return
	}
	view, err := s.inspectPlan(ctx, cmd)
	if errors.Is(err, core.ErrReviewedDataChanged) {
		workspaceError(w, 409, "The evidence changed. Verify again before comparing alternatives.")
		return
	}
	if errors.Is(err, core.ErrObjectiveVariation) {
		workspaceError(w, 400, "Check the limits and available records.")
		return
	}
	if err != nil {
		workspaceError(w, 404, "This plan cannot be verified with current access and data.")
		return
	}
	writeJSONStatus(w, 200, view)
}

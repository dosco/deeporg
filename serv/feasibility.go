package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func (s *graphjinService) hasObjectiveActions() bool {
	g := s.conf().GoalPlanning
	return len(g.Actions)+len(g.StateMachines) > 0
}

type feasibilityKey struct{}

type feasibilityRuntime struct {
	*serviceAgentRuntime
	allowed  map[string]string
	question string
	mu       sync.Mutex
	report   *core.FeasibilityReport
}

type feasibilityWorker struct {
	graphjinAgentRunner
	rt *feasibilityRuntime
}

// Only the server can turn a private question into a bounded search. The
// worker sees names and units, never the owner's registry or revision IDs.
func (r leadRunner) planObjectives(ctx context.Context, req gjagent.Request, d gjagent.DelegateRequest) (gjagent.Response, error) {
	if !d.Feasibility || !d.ReadOnly || d.Proposal || d.StatedChange || d.Goal || d.Compare || d.Objective || d.KeepOpen || d.ReplyTo != nil || req.Namespace != "" || !r.comparisonsEnabled(ctx, req) || !r.service.hasObjectiveActions() {
		return gjagent.Response{}, errObjectiveUnavailable
	}
	names, err := r.service.visibleObjectiveNames(ctx)
	if err != nil {
		return gjagent.Response{}, err
	}
	mentioned := mentionedObjectives(names, req.Instruction)
	if len(mentioned) == 0 || len(mentioned) > 4 {
		return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Which one to four saved metrics and limits should I check together?"}, nil
	}
	cfg := readOnlyAgentConfig(r.conf)
	// The server already selected the only relevant skill and measurements.
	cfg.Selection.Enabled = false
	base, err := newServiceAgentRuntime(r.service, cfg)
	if err != nil {
		return gjagent.Response{}, err
	}
	rt := &feasibilityRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), allowed: map[string]string{}, question: req.Instruction}
	units := map[string]string{}
	for _, name := range mentioned {
		rev, e := r.service.outcomeRevision(ctx, "", names[name])
		if e != nil {
			return gjagent.Response{}, errObjectiveUnavailable
		}
		rt.allowed[name] = rev.ID
		units[name] = rev.Rule.Unit
	}
	worker, err := newGraphJinAgentRunner(r.service, cfg, gjagent.WithRuntime(rt))
	if err != nil {
		return gjagent.Response{}, err
	}
	ctx = context.WithValue(ctx, auditDelegateKey{}, d.Index)
	ctx = context.WithValue(ctx, feasibilityKey{}, rt)
	// A multi-action simulation depends on guards, rejected candidates and
	// private definitions beyond a single shareable query. Fail closed for
	// history, shared documents and replay of this answer as model context.
	if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil {
		rec.record(context.WithValue(ctx, auditDryRunKey{}, true), core.ExecutionAudit{Operation: "query", Partial: true})
	}
	resp, err := checkpointWorker(ctx, d, feasibilityWorker{worker, rt}, gjagent.Request{
		Operating: req.Operating.Worker(), Capabilities: req.Capabilities, Observer: d.Observer, FeasibilityOnly: true,
		Context:     map[string]any{"metrics_and_units": units},
		Instruction: req.Instruction + "\nRun one read-only joint feasibility search. Use execute_graphql with objectives only. Include every name from inputs.context.metrics_and_units exactly once. Use quoted integer values in those units. Ask for clarification if any required metric or unit is missing. Use result.data.feasibility.answer as the verified answer. Record IDs identify the assignments. No names or titles are needed.",
	})
	if err != nil {
		return gjagent.Response{}, err
	}
	if !rt.current(ctx) {
		return gjagent.Response{}, errObjectiveUnavailable
	}
	return resp, nil
}

func (r *feasibilityRuntime) current(ctx context.Context) bool {
	if ctx.Value(feasibilityKey{}) != r || ctx.Value(comparisonChatKey{}) != true || !core.SourceAccessStillCurrent(ctx) || !r.service.conf().MCP.AllowMutations || !r.service.approvalsEnabled() || r.service.goalPermitted(withAgentCaller(ctx)) != nil {
		return false
	}
	names, err := r.service.visibleObjectiveNames(ctx)
	if err != nil {
		return false
	}
	for key, id := range r.allowed {
		if id == "" || names[key] != id {
			return false
		}
	}
	return true
}

func (w feasibilityWorker) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	resp, err := w.graphjinAgentRunner.Run(ctx, req)
	if err != nil {
		return gjagent.Response{}, err
	}
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	if resp.Approval != nil || len(resp.Errors) > 0 || resp.Status != gjagent.StatusAnswered || w.rt.report == nil {
		return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "I couldn't verify a joint plan. Check the saved metric names, units and limits.", Usage: resp.Usage}, nil
	}
	resp.Data = map[string]any{"feasibility": w.rt.report}
	resp.Answer = feasibilityAnswer(*w.rt.report)
	return resp, nil
}

func (r *feasibilityRuntime) ExecuteGraphQL(context.Context, map[string]any) (any, error) {
	return nil, errObjectiveUnavailable
}

func (r *feasibilityRuntime) ProposeWrite(context.Context, map[string]any) (any, *gjagent.Approval, error) {
	return nil, nil, errObjectiveUnavailable
}

var errFeasibilityInput = errors.New("use every supplied metric_name once with inclusive op gte or lte, quoted integer value, optional reserve and optional prefer min or max")

// Keep a fractional, signed or grouped number together so a substring
// cannot justify a different reserve. Only normalize thousands separators.
var requestNumber = regexp.MustCompile(`[-+−]?(?:[0-9]+(?:[.,][0-9]+)*|[.][0-9]+)(?:[eE][-+]?[0-9]+)?%?`)
var groupedInteger = regexp.MustCompile(`^[1-9][0-9]{0,2}(,[0-9]{3})+$`)

func statedAmounts(question string) map[string]int {
	counts := make(map[string]int)
	for _, s := range requestNumber.FindAllString(question, -1) {
		if groupedInteger.MatchString(s) {
			s = strings.ReplaceAll(s, ",", "")
		}
		counts[s]++
	}
	return counts
}

func (r *feasibilityRuntime) PlanObjectives(ctx context.Context, input any) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.report != nil {
		return nil, errors.New("one joint search per question. Use the verified result already returned")
	}
	ctx = withAgentCaller(ctx)
	if !r.current(ctx) {
		return nil, errObjectiveUnavailable
	}
	var spec struct {
		Measures []struct {
			Name    string `json:"metric_name"`
			Op      string `json:"op"`
			Value   string `json:"value"`
			Prefer  string `json:"prefer"`
			Reserve string `json:"reserve"`
		} `json:"measures"`
	}
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > 4096 {
		return nil, errFeasibilityInput
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&spec) != nil || len(spec.Measures) == 0 || len(spec.Measures) != len(r.allowed) {
		return nil, errFeasibilityInput
	}
	q := core.ObjectiveSearch{Reserve: map[string]string{}}
	seen := map[string]bool{}
	// A reserve is an extra input. A ceiling alone is not evidence for
	// setting aside that amount. Never count numbers in worker instructions.
	amounts := statedAmounts(r.question)
	for _, m := range spec.Measures {
		amounts[m.Value]--
	}
	for i, m := range spec.Measures {
		key := metricKey(m.Name)
		id := r.allowed[key]
		if id == "" || seen[id] || m.Prefer != "" && m.Prefer != "min" && m.Prefer != "max" {
			return nil, errFeasibilityInput
		}
		seen[id] = true
		if m.Op == "" {
			if m.Prefer == "" || m.Reserve != "" || m.Value != "" {
				return nil, errFeasibilityInput
			}
		} else if _, e := metricTarget(m.Value); e != nil || m.Op != "gte" && m.Op != "lte" {
			return nil, errFeasibilityInput
		}
		rev, e := r.service.outcomeRevision(ctx, "", id)
		if e != nil {
			return nil, errObjectiveUnavailable
		}
		if i == 0 {
			q.Source = rev.Rule.Database
		}
		if q.Source != rev.Rule.Database {
			return nil, errObjectiveUnavailable
		}
		read, e := rev.outcomeRead(m.Op, m.Value, nil)
		if e != nil {
			return nil, errFeasibilityInput
		}
		name := fmt.Sprintf("m%d", i+1)
		if m.Reserve != "" {
			if _, e := metricTarget(m.Reserve); e != nil || strings.HasPrefix(m.Reserve, "-") {
				return nil, errFeasibilityInput
			}
			if amounts[m.Reserve] <= 0 {
				return nil, errors.New("reserve requires a separate integer amount in the original question. For a question about spare capacity omit reserve and read headroom")
			}
			amounts[m.Reserve]--
			q.Reserve[name] = m.Reserve
		}
		q.Measures = append(q.Measures, core.ScenarioMeasure{Name: name, Label: rev.Rule.Name, Unit: rev.Rule.Unit, Outcome: read, Prefer: m.Prefer})
	}
	ctx, err = r.service.measureContext(ctx, true)
	if err != nil {
		return nil, errObjectiveUnavailable
	}
	ctx, err = core.WithPhysicalDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
	if err != nil {
		return nil, err
	}
	report, err := r.service.gj().PlanObjectives(ctx, q)
	if err != nil || !r.current(ctx) {
		return nil, errObjectiveUnavailable
	}
	// Keep only the needed action references, never guard values, mutation
	// payloads, source names or evidence for unrelated losing candidates.
	keep := map[string]bool{"baseline": true, report.Best: true}
	for _, l := range report.Limits {
		keep[l.Witness] = true
	}
	for _, name := range report.Frontier {
		keep[name] = true
	}
	choices := report.Choices[:0]
	for _, c := range report.Choices {
		if !keep[c.Name] {
			continue
		}
		for j, step := range c.Steps {
			c.Steps[j] = core.GoalStep{Action: step.Action, Table: step.Table, ID: step.ID, Cost: step.Cost}
		}
		choices = append(choices, c)
	}
	report.Choices = choices
	r.report = &report
	// The worker only has to convey the verified decision. Keep the
	// structured report with the host for the lead and its evidence. This
	// also avoids round-tripping integer keys through JavaScript numbers.
	return map[string]any{"data": map[string]any{"feasibility": map[string]string{
		"status": report.Status, "answer": feasibilityAnswer(report),
	}}}, nil
}

// Keep the numerical answer tied to Core even if the worker or lead summarizes
// a losing option, rounds a large total, or claims the actions ran.
func feasibilityAnswer(r core.FeasibilityReport) string {
	if r.Status == "limited" {
		return "The search exceeded its limits. Feasibility is unknown. No changes were made."
	}
	labels := map[string]string{}
	units := map[string]string{}
	var bounds []string
	for _, m := range r.Choices[0].Metrics {
		labels[m.Name], units[m.Name] = m.Label, m.Unit
		entry := m.Label
		if m.Check != nil {
			op := "at most"
			if m.Check.Operator == "at_least" {
				op = "at least"
			}
			entry += " " + op + " " + objectiveAmount(m.Check.Target, m.Unit)
		}
		if m.Prefer == "min" {
			entry += " (minimize)"
		} else if m.Prefer == "max" {
			entry += " (maximize)"
		}
		bounds = append(bounds, entry)
	}
	// A maximum margin can come from a different plan than the winner.
	// Identify the particular combination behind each conditional figure.
	describe := func(name string) (string, string) {
		for _, c := range r.Choices {
			if c.Name != name {
				continue
			}
			var actions, totals []string
			for _, step := range c.Steps {
				actions = append(actions, fmt.Sprintf("%s on %s ID %s", step.Action, step.Table, step.ID))
			}
			if len(actions) == 0 {
				actions = []string{"keep the current assignments"}
			}
			for _, m := range c.Metrics {
				totals = append(totals, m.Label+" "+objectiveAmount(m.Total, m.Unit))
			}
			return strings.Join(actions, ", "), strings.Join(totals, ", ")
		}
		return "", ""
	}
	var lines []string
	if r.Best != "" {
		actions, totals := describe(r.Best)
		lines = append(lines, "Feasible. Best plan under the stated priorities — "+actions+".", "Projected totals — "+totals+".")
	} else {
		lines = append(lines, "No feasible plan within this search.")
		for _, group := range r.Conflicts {
			var names []string
			for _, key := range group {
				names = append(names, labels[key])
			}
			lines = append(lines, "Incompatible limits — "+strings.Join(names, " and ")+".")
		}
	}
	lines = append(lines, "Checked "+strings.Join(bounds, ", ")+".")
	if len(r.Limits) > 1 {
		lines = append(lines, "Each calculation below holds the other limits fixed.")
	}
	for _, l := range r.Limits {
		amount := func(n string) string { return objectiveAmount(n, units[l.Name]) }
		label := labels[l.Name]
		if l.Reserve != "" {
			line := fmt.Sprintf("For %s the original limit was %s with %s reserved.", label, amount(l.Original), amount(l.Reserve))
			if l.MaxReserve != "" {
				line += " Maximum possible reserve is " + amount(l.MaxReserve) + "."
			}
			lines = append(lines, line)
		}
		if l.Witness == "" {
			lines = append(lines, "Changing "+label+" alone cannot meet the other limits.")
		} else if l.Gap != "0" {
			line := fmt.Sprintf("The closest attainable value for %s is %s. The gap is %s.", label, amount(l.Attainable), amount(l.Gap))
			if l.RequiredLimit != "" {
				line += " With the reserve, the required limit is " + amount(l.RequiredLimit) + "."
			}
			actions, totals := describe(l.Witness)
			lines = append(lines, line+" Hypothetical plan — "+actions+". Projected totals — "+totals+".")
		} else if l.Headroom != "" {
			line := fmt.Sprintf("Maximum margin for %s is %s.", label, amount(l.Headroom))
			if l.Witness != r.Best {
				actions, totals := describe(l.Witness)
				line += " A different plan gives that margin — " + actions + ". Projected totals — " + totals + "."
			}
			lines = append(lines, line)
		}
	}
	lines = append(lines, fmt.Sprintf("Simulated up to %d assignments on visible records. No changes were made.", r.MaxSteps))
	return strings.Join(lines, "\n\n")
}

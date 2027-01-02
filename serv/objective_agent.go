package serv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/queryshape"
)

type objectiveSetupKey struct{}

func mentionedObjectives(names map[string]string, question string) []string {
	var mentioned []string
	instruction := " " + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' {
			return r
		}
		return ' '
	}, metricKey(question)) + " "
	for name, id := range names {
		if name == "" || !strings.Contains(instruction, " "+name+" ") {
			continue
		}
		// visibleObjectiveNames leaves an empty ID when two visible
		// definitions share a name. Never silently drop that constraint.
		if id == "" {
			return nil
		}
		mentioned = append(mentioned, name)
	}
	slices.Sort(mentioned)
	return mentioned
}

// The request selects names, never revision IDs, definitions, private notes or
// rows. The watch handler binds names to currently visible unique revisions.
func (r leadRunner) setupObjective(ctx context.Context, req gjagent.Request, d gjagent.DelegateRequest) (gjagent.Response, error) {
	if !d.Objective || !r.comparisonsEnabled(ctx, req) || !r.service.watchesEnabled() || req.Namespace != "" || d.ReadOnly || d.ReplyTo != nil || d.KeepOpen || d.Compare || d.Goal || d.Proposal || d.StatedChange {
		return gjagent.Response{}, errWatchObjective
	}
	names, err := r.service.visibleObjectiveNames(ctx)
	if err != nil {
		return gjagent.Response{}, err
	}
	mentioned := mentionedObjectives(names, req.Instruction)
	if len(mentioned) == 0 || len(mentioned) > 12 {
		return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Which saved metric names should I use for the objective and its limits?"}, nil
	}
	guide, ok := core.LookupGuide("go:objectives")
	if !ok {
		return gjagent.Response{}, errWatchObjective
	}
	base, err := newServiceAgentRuntime(r.service, r.conf)
	if err != nil {
		return gjagent.Response{}, err
	}
	rt := &objectiveRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), allowed: map[string]bool{}}
	for _, key := range mentioned {
		rt.allowed[names[key]] = true
	}
	worker, err := newGraphJinAgentRunner(r.service, r.conf, gjagent.WithRuntime(rt))
	if err != nil {
		return gjagent.Response{}, err
	}
	ctx = context.WithValue(ctx, auditDelegateKey{}, d.Index)
	ctx = context.WithValue(ctx, objectiveSetupKey{}, rt)
	resp, err := checkpointWorker(ctx, d, worker, gjagent.Request{
		Operating: req.Operating.Worker(), Capabilities: req.Capabilities, Observer: d.Observer, PrefetchCatalogIDs: []string{"help:watches"},
		Context:     map[string]any{"saved_metric_names": mentioned, "objective_guide": guide.Limits},
		Instruction: req.Instruction + "\nSet up one standing objective using watch_write. The authorized saved names in inputs.context.saved_metric_names are verified. Use them directly in metric_name, without searching physical tables or revision IDs. Follow inputs.context.objective_guide and the prepared help:watches. Use when on_drift for proposals only after a missed limit. Use prefer for ranking. Only an explicit request for suggestions while healthy permits even_when_healthy. Use literal quoted base-10 digits for each threshold, removing thousands separators. Submit one watch insert. Correct a malformed input only if validation failed before submission. Never apply a corrective action.",
	})
	if err != nil || resp.Status != gjagent.StatusAnswered || len(resp.Errors) > 0 || resp.Approval != nil {
		return resp, err
	}
	answer, err := r.service.objectiveConfirmation(ctx, rt)
	if err != nil {
		resp.Data = nil
		resp.Status = gjagent.StatusNeedsClarification
		resp.Answer = "I couldn't verify the saved objective. Check your watches before trying again."
		return resp, nil
	}
	resp.Answer = answer
	return resp, nil
}

// Read the persisted definition after insertion or recovery. Model text and
// historical responses are not proof of an active watch or its current terms.
func (s *graphjinService) objectiveConfirmation(ctx context.Context, rt *objectiveRuntime) (string, error) {
	id, _ := rt.saved.Load().(string)
	owner, ok := artifactUserID(ctx)
	if !ok || id == "" {
		return "", errObjectiveUnavailable
	}
	row, err := s.internalWatchStoreRow(ctx, id)
	if err != nil || row == nil || !matchesThreadOwner(row, owner, workAccountID(ctx)) || !watchRowRunnable(row) {
		return "", errObjectiveUnavailable
	}
	m, ok := parseWatchMetricJSON(jsonMapString(row, "metric_json"))
	if !ok || m.Objective == nil {
		return "", errObjectiveUnavailable
	}
	o, err := s.resolveObjective(ctx, m)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return "", errObjectiveUnavailable
	}
	target, err := metricTarget(m.Threshold)
	if err != nil {
		return "", errObjectiveUnavailable
	}
	limits := append([]objectiveConstraint{{m.MetricID, m.Op, target}}, m.Objective.Constraints...)
	var bounds []string
	for i, c := range limits {
		if !rt.allowed[c.MetricID] {
			return "", errObjectiveUnavailable
		}
		op := "at most"
		if c.Op == "gte" {
			op = "at least"
		}
		bounds = append(bounds, fmt.Sprintf("%s %s %s", o.Measures[i].Label, op, objectiveAmount(c.Threshold, o.Measures[i].Unit)))
	}
	cadence := "on cron `" + stringMapValue(row, "schedule_cron") + "`"
	cron := strings.Fields(stringMapValue(row, "schedule_cron"))
	if len(cron) == 5 && strings.Join(cron[1:], " ") == "* * * *" && strings.HasPrefix(cron[0], "*/") {
		if n, e := strconv.Atoi(cron[0][2:]); e == nil && n > 1 && 60%n == 0 {
			cadence = fmt.Sprintf("every %d minutes", n)
		}
	}
	direction := "Minimize"
	if m.Objective.Prefer == "max" {
		direction = "Maximize"
	}
	when := "only if a limit is missed"
	if o.Improve {
		when = "even when all limits are met"
	}
	return fmt.Sprintf("Your objective is active. It runs %s in %s. %s %s. Keep %s.\n\nProposals go to your Inbox %s. Changes need your approval and never run automatically. Watch ID `%s`.", cadence, stringMapValue(row, "schedule_tz"), direction, o.Measures[0].Label, strings.Join(bounds, " and "), when, id), nil
}

var errObjectiveSubmitted = errors.New("this objective was already submitted. Do not repeat the change")

type objectiveRuntime struct {
	*serviceAgentRuntime
	mu        sync.Mutex
	submitted atomic.Bool
	saved     atomic.Value
	allowed   map[string]bool
}

func (r *objectiveRuntime) ProposeWrite(context.Context, map[string]any) (any, *gjagent.Approval, error) {
	return nil, nil, errWatchObjective
}

func (r *objectiveRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	shape, err := queryshape.Inspect(stringArg(args, "query"))
	if err != nil || ctx.Value(objectiveSetupKey{}) != r || len(shape.Roots) != 1 || shape.Roots[0].Name != watchesRootTable || shape.Roots[0].Nested || shape.Roots[0].Schema != "" || stringArg(args, "namespace") != "" {
		return nil, errWatchObjective
	}
	if shape.Operation == "query" {
		return r.serviceAgentRuntime.ExecuteGraphQL(ctx, args)
	}
	if shape.Operation != "mutation" {
		return nil, errWatchObjective
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.submitted.Load() {
		return nil, errObjectiveSubmitted
	}
	out, err := r.serviceAgentRuntime.ExecuteGraphQL(ctx, args)
	// A resumed worker can receive a saved success without passing through
	// the watch handler. Restore its one-write guard before the next call.
	if err == nil && mapFromAny(out)["data"] != nil {
		r.submitted.Store(true)
	}
	return out, err
}

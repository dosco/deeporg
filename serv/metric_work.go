package serv

import (
	"context"
	"errors"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A job follows a particular publication, never the current chat preference.
// A new edition may run without a decision only if its executable definition
// is identical and the saved check still passes.
func workFormula(d metricDefinition) string {
	q, vars, err := d.query()
	if err != nil {
		return ""
	}
	return metricFormulaKey(d, q, string(vars))
}

func (m workMetric) matchesFormula(d metricDefinition) bool {
	if current := workFormula(d); current != "" && m.Formula == current {
		return true
	}
	query, vars := d.legacyQuery()
	return query != "" && m.Formula == metricFormulaKey(d, query, string(vars))
}

func metricFormulaKey(d metricDefinition, q, vars string) string {
	parts := []string{metricKey(d.Name), q, vars, d.Unit, mustMarshalString(d.Types)}
	// Preserve existing pins for ordinary numbers and unbound cents.
	if d.Measure.Database != "" || d.Measure.CurrencyColumn != "" {
		parts = append(parts, mustMarshalString(d.Measure))
	}
	return reviewKey(parts...)
}

type workPublication struct {
	team string
	metricRevision
}

func (p workPublication) origin() metricOrigin {
	return metricOrigin{team: p.team, organization: p.team == ""}
}

func (p workPublication) view() map[string]string {
	return map[string]string{"id": p.ID, "team": p.team, "name": p.Rule.Name, "calculation": p.Rule.description()}
}

func (s *graphjinService) eligibleWorkMetrics(ctx context.Context, ns string) ([]workPublication, error) {
	teams, err := s.metricPublications(ctx, ns, s.metricTeams(ctx), "")
	if err != nil {
		return nil, err
	}
	org, err := s.organizationDefaults(ctx, ns, "")
	if err != nil {
		return nil, err
	}
	var out []workPublication
	for _, p := range teams {
		if p.Current != nil && s.visibleMetricRule(ctx, p.Current.Revision.Rule) {
			out = append(out, workPublication{p.team, p.Current.Revision})
		}
	}
	for _, m := range org {
		if s.visibleMetricRule(ctx, m.Rule) {
			out = append(out, workPublication{"", m})
		}
	}
	return out, nil
}

// A scheduled run has no interactive group claims. The owner's explicit
// grant covers only this exact formula on this routine. Never copy group
// claims into a worker or enumerate a team's other metrics offline.
func (s *graphjinService) currentWorkMetric(ctx context.Context, ns string, m workMetric, scheduled bool) (workPublication, error) {
	var none workPublication
	if !s.metricsEnabled(ctx) {
		return none, nil
	}
	if m.Team == "" {
		defaults, err := s.organizationDefaults(ctx, ns, m.Name)
		if err != nil {
			return none, err
		}
		for _, d := range defaults {
			if metricKey(d.Rule.Name) == metricKey(m.Name) && s.visibleMetricRule(ctx, d.Rule) {
				return workPublication{"", d}, nil
			}
		}
		return none, nil
	}
	if (strings.HasPrefix(m.Team, workspaceTeamPrefix) || !scheduled) && !slices.Contains(s.metricTeams(ctx), m.Team) ||
		!strings.HasPrefix(m.Team, workspaceTeamPrefix) && !s.conf().Memory.metricTeamAllowed(m.Team) {
		return none, nil
	}
	pubs, err := s.metricPublications(ctx, ns, []string{m.Team}, m.Name)
	if err != nil {
		return none, err
	}
	for _, p := range pubs {
		if p.Current != nil && metricKey(p.Name) == metricKey(m.Name) && s.visibleMetricRule(ctx, p.Current.Revision.Rule) {
			return workPublication{m.Team, p.Current.Revision}, nil
		}
	}
	return none, nil
}

func (s *graphjinService) replayWorkMetric(ctx context.Context, ns string, p workPublication) (gjagent.Response, bool) {
	ctx = withAgentCaller(ctx)
	question := p.Check.Question
	var choices metricChoices
	source := "organization_metric"
	if p.team == "" {
		choices.organization = []metricRevision{p.metricRevision}
	} else {
		source = "team_metric"
		choices.teams = []metricTeam{{id: p.team, defaults: []metricRevision{p.metricRevision}}}
	}
	chosen, err := choices.selectMetric(question, p.team, func(d metricDefinition) bool { return s.visibleMetricRule(ctx, d) })
	if err != nil || chosen.revision.ID != p.ID {
		return gjagent.Response{}, false
	}
	resp := s.executeSelectedMetric(ctx, gjagent.Request{Namespace: ns, Instruction: question}, p.metricRevision, p.origin())
	return resp, s.checkMetricReplay(ctx, ns, p.metricRevision, resp, source) == "passed"
}

// Check routine health as its executor. Viewing the actual calculation
// remains subject to the signed-in owner's current membership and access.
func (s *graphjinService) workMetricState(ctx context.Context, ns string, j metricJob, m workMetric) (workPublication, bool, error) {
	if m.Revision == "" {
		return workPublication{}, false, nil
	}
	scheduled := j.routineCtx != nil && j.pin == m.Pin
	executor := ctx
	if scheduled {
		executor = j.routineCtx
	}
	p, err := s.currentWorkMetric(executor, ns, m, scheduled)
	if err != nil || p.ID == "" {
		return workPublication{}, false, err
	}
	visible := !scheduled || s.metricsEnabled(ctx) && (m.Team == "" || slices.Contains(s.metricTeams(ctx), m.Team)) && s.visibleMetricRule(ctx, p.Rule)
	return p, visible, nil
}

func (m workMetric) status(j metricJob, p workPublication) string {
	switch {
	case m.Revision == "":
		return "unbound"
	case m.Pin != j.pin:
		return "work_changed"
	case p.ID == "":
		return "unavailable"
	case !m.matchesFormula(p.Rule):
		return "changed"
	case m.Failed:
		return "check_failed"
	default:
		return "active"
	}
}

func (s *graphjinService) canManageWorkMetric(ctx context.Context, ns, id string) bool {
	root := tasksRootTable
	if strings.HasPrefix(id, routineMetricPrefix) {
		// A scheduler cannot reconstruct a per-request route namespace.
		if ns != s.reviewNamespace(context.Background()) {
			return false
		}
		root = watchesRootTable
	}
	return !s.conf().Agent.ReadOnly && !s.conf().artifactSourceReadOnly() && s.reviewAllowed(ctx, systemActionRead) &&
		s.nativeReviewAccess(ctx, root, systemActionRead) && s.nativeReviewAccess(ctx, root, systemActionUpdate)
}

// The owner opens a specific task/routine to select a definition. The
// ordinary Inbox projects only problems, once per work item, without
// creating a request on every tick or running any aggregates while polling.
func (s *graphjinService) workMetricRows(ctx context.Context, ns, id string) ([]map[string]any, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || !s.reviewAllowed(ctx, systemActionUpdate) {
		return nil, nil
	}
	account := workAccountID(ctx)
	scope := labelStorageKey(ctx, workMetricScope(owner, account, ns))
	links, err := s.workMetrics(ctx, scope, id)
	if errors.Is(err, errReviewAccess) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if id != "" && len(links) == 0 {
		links = []workMetric{{ID: id}}
	}
	var rows []map[string]any
	for _, m := range links {
		if id == "" && m.Revision == "" || !s.canManageWorkMetric(ctx, ns, m.ID) {
			continue
		}
		j, err := s.metricJob(ctx, owner, account, m.ID)
		if errors.Is(err, errReviewAccess) {
			continue
		}
		if err != nil {
			return nil, err
		}
		p, visible, err := s.workMetricState(ctx, ns, j, m)
		if err != nil {
			return nil, err
		}
		status := m.status(j, p)
		if status == "active" && id == "" {
			continue
		}
		d := map[string]any{"task_id": j.task, "watch_id": j.watch}
		var actions []string
		if m.Revision != "" {
			actions = append(actions, "unbind_metric")
			if visible {
				d["current"] = p.view()
			}
		}
		if s.metricsEnabled(ctx) {
			actions = append(actions, "bind_metric")
		}
		if len(actions) == 0 {
			continue
		}
		rows = append(rows, map[string]any{"id": m.ID, "version": reviewKey(j.pin, m.version, p.ID), "kind": "work_metric", "status": status, "title": j.title, "direction": "incoming", "actions": actions, "detail": d})
	}
	return rows, nil
}

func (s *graphjinService) decideWorkMetric(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	if cmd.Value != "" || cmd.Route != "" || cmd.Question != "" || cmd.MessageID != "" || len(cmd.Options) > 0 {
		return nil, errReviewInput
	}
	if !s.canManageWorkMetric(ctx, ns, cmd.ID) {
		return nil, errReviewAccess
	}
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	scope := labelStorageKey(ctx, workMetricScope(owner, account, ns))
	m, err := s.workMetric(ctx, scope, cmd.ID)
	if err != nil {
		return nil, err
	}
	j, err := s.metricJob(ctx, owner, account, cmd.ID)
	if err != nil {
		return nil, err
	}
	current, _, err := s.workMetricState(ctx, ns, j, m)
	if err != nil {
		return nil, err
	}
	if cmd.Version != reviewKey(j.pin, m.version, current.ID) {
		return nil, errReviewStale
	}
	next := workMetric{ID: cmd.ID, version: m.version}
	status := "unbound"
	switch cmd.Action {
	case "unbind_metric":
		if m.Revision == "" || cmd.Target != "" {
			return nil, errReviewInput
		}
	case "bind_metric":
		if !s.metricsEnabled(ctx) || cmd.Target == "" {
			return nil, errReviewAccess
		}
		options, err := s.eligibleWorkMetrics(ctx, ns)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(options, func(x workPublication) bool { return x.ID == cmd.Target })
		if i < 0 {
			return nil, errReviewStale
		}
		p := options[i]
		// Validate as the actual executor. The owner's interactive
		// membership and data access were checked when listing options.
		executor := ctx
		if j.routineCtx != nil {
			executor = j.routineCtx
			if !s.metricsEnabled(executor) {
				return nil, errReviewAccess
			}
		}
		if _, pass := s.replayWorkMetric(executor, ns, p); !pass {
			return nil, errReviewComparison
		}
		next.Team, next.Name, next.Revision = p.team, p.Rule.Name, p.ID
		next.Pin, next.Formula = j.pin, workFormula(p.Rule)
		fresh, err := s.currentWorkMetric(ctx, ns, next, false)
		if err != nil || fresh.ID != p.ID {
			return nil, errReviewStale
		}
		status = "active"
	default:
		return nil, errReviewInput
	}
	if fresh, err := s.metricJob(ctx, owner, account, cmd.ID); err != nil || fresh.pin != j.pin {
		return nil, errReviewStale
	}
	if err := s.saveWorkMetric(ctx, scope, &next); err != nil {
		return nil, err
	}
	return map[string]any{"id": m.ID, "status": status, "version": reviewKey(j.pin, next.version, next.Revision)}, nil
}

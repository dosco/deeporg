package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A model may suggest wording. It can never supply the metric, scope,
// filter, answer or check. Require a complete match to a known calculation.
var ruleMetricQuestion = regexp.MustCompile(`(?i)^(?:which ([a-z][a-z0-9_]*) count toward[s]? |how should we calculate )([a-z][a-z0-9 _-]{0,63})$`)

func decisionMetric(g *ruleEvidence) *metricDefinition {
	i := slices.Index(g.options, g.answer)
	if i < 0 {
		return nil
	}
	if plan, ok := reviewTotals(humanReview{Question: g.question, Options: g.options}); ok {
		d := plan.measure
		if len(plan.states[i]) != 1 || !metricNamePattern.MatchString(d.Name) || metricSubject(d.Name) != d.Name {
			return nil
		}
		d.Filters[0].Value, _ = json.Marshal(plan.states[i][0])
		return &d
	}
	m := ruleMetricQuestion.FindStringSubmatch(metricWords(g.question))
	if m == nil {
		return nil
	}
	table := m[1]
	for j, choice := range g.options {
		parts := reviewStatusOption.FindStringSubmatch(metricWords(choice))
		if parts == nil || table != "" && !strings.EqualFold(table, parts[2]) || j == i && strings.Contains(strings.ToLower(parts[1]), " and ") {
			return nil
		}
		table = parts[2]
	}
	d, err := parseMetric(m[2], "use "+g.answer)
	if err != nil {
		return nil
	}
	return &d
}

type ruleItem struct {
	evidence        *ruleEvidence
	rule            decisionRule
	pub             metricPublication
	defaults        []metricRevision
	status, version string
	actions         []string
}

func (s *graphjinService) ruleItems(ctx context.Context, ns, id string) ([]ruleItem, error) {
	var items []ruleItem
	for _, r := range s.ruleDestinations(ctx) {
		groups, err := s.ruleEvidence(ctx, ns, r)
		if err != nil {
			return nil, err
		}
		stored, err := s.readGuidance(ctx, ns, r.RuleTeam, strings.TrimPrefix(id, "rule_"))
		if err != nil {
			return nil, err
		}
		// An expert can still withdraw a published rule after the last
		// contributor has withdrawn or removed their private thread.
		for key, rule := range stored {
			if rule.Status != "published" || rule.Route != r.Name || groups[key] != nil ||
				key != scopedRuleKey(ctx, ns, r, rule.Question, rule.Options, rule.Source) {
				continue
			}
			groups[key] = &ruleEvidence{key: key, route: r, question: rule.Question, answer: rule.Answer, options: rule.Options, source: rule.Source}
		}
		if len(groups) == 0 {
			continue
		}
		pubs, err := s.metricPublications(ctx, ns, []string{r.RuleTeam}, "")
		if err != nil {
			return nil, err
		}
		var defaults []metricRevision
		byName := map[string]metricPublication{}
		for _, p := range pubs {
			byName[metricKey(p.Name)] = p
			if p.Current != nil {
				defaults = append(defaults, p.Current.Revision)
			}
		}
		for key, g := range groups {
			if id != "" && id != "rule_"+key {
				continue
			}
			item := ruleItem{evidence: g, rule: stored[key], defaults: defaults}
			// A new consensus can turn an advisory answer into a calculation.
			// Keep the old guidance withdrawable in its own store first.
			if item.rule.Status == "published" {
				g.metric = nil
			}
			if g.metric != nil {
				item.rule = decisionRule{}
				bound, err := s.bindMetric(ctx, *g.metric)
				if err != nil || !s.canReadMetricColumns(bound, s.gj().RequestRole(ctx)) {
					continue
				}
				g.metric = &bound
				p, ok := byName[metricKey(bound.Name)]
				if !ok {
					p = metricPublication{team: r.RuleTeam, Name: bound.Name}
				}
				if p.Current != nil && !s.visibleMetricRule(ctx, p.Current.Revision.Rule) {
					continue
				}
				item.pub = p
				if p.Decision != nil && p.Decision.Key == key {
					item.rule = *p.Decision
				}
			}
			item.prepare(s.metricThreshold())
			items = append(items, item)
		}
	}
	slices.SortFunc(items, func(a, b ruleItem) int { return strings.Compare(a.evidence.key, b.evidence.key) })
	return items, nil
}

func (x *ruleItem) prepare(threshold int) {
	g, p := x.evidence, x.pub
	rule := x.rule
	x.version = reviewKey(g.key, g.proof, rule.version, p.version, fmt.Sprint(threshold), mustMarshalString(g.metric))
	if rule.Status == "published" {
		x.status = "published"
		x.actions = []string{"withdraw_rule"}
		return
	}
	// Drop stale validation and endorsement details even when the new
	// evidence is divided and no action can be offered.
	if g.proof != rule.Proof || rule.Candidate != nil && (mustMarshalString(g.metric) != mustMarshalString(rule.Candidate) || rule.Base != x.base()) {
		x.rule = decisionRule{version: rule.version}
	}
	if g.answer == "" {
		x.status = "conflict"
		return
	}
	if g.metric != nil {
		if p.Current != nil && g.metric.equivalent(p.Current.Revision.Rule) {
			x.status = "published"
			x.rule = decisionRule{PublishedBy: p.Current.PublishedBy, PublishedAt: p.Current.PublishedAt, EndorsedBy: p.Current.Endorsement.EndorsedBy}
			return
		}
		if p.Pending != nil {
			x.status = "pending_definition"
			return
		}
		// A different proposal may have lost its support and disappeared
		// from the queue. Require an explicit, versioned replacement.
		if p.Decision != nil && p.Decision.Key != g.key && p.Decision.Status != "dismissed" {
			x.status = "pending_definition"
			x.actions = []string{"replace_draft"}
			return
		}
	}
	x.status = x.rule.Status
	switch x.status {
	case "dismissed":
		x.actions = []string{"reopen_rule"}
	case "endorsed":
		x.actions = []string{"publish_rule", "dismiss_rule"}
	case "validated":
		x.actions = []string{"endorse_rule", "validate_rule", "draft_rule", "dismiss_rule"}
	case "draft":
		x.actions = []string{"validate_rule", "draft_rule", "assist_rule", "dismiss_rule"}
	default:
		x.status = "suggested"
		x.actions = []string{"draft_rule", "assist_rule", "dismiss_rule"}
	}
}

func (x ruleItem) base() string {
	if x.pub.Current != nil {
		return x.pub.Current.Revision.ID
	}
	return ""
}

func (x ruleItem) row() map[string]any {
	g, r := x.evidence, x.rule
	d := map[string]any{"team": g.route.RuleTeam, "route": g.route.Name, "question": g.question, "answer": g.answer,
		"options": g.options, "counts": g.counts, "contributors": g.people, "cases": len(g.cases), "note": r.Note,
		"validated_at": r.ValidatedAt, "endorsed_by": r.EndorsedBy, "published_by": r.PublishedBy, "published_at": r.PublishedAt}
	if r.Status == "published" {
		d["answer"] = r.Answer
		d["disagreement"] = len(g.cases) > 0 && r.Answer != g.answer
	}
	if g.metric != nil {
		d["calculation"] = g.metric.description()
		d["metric"] = g.metric.Name
		if cur := x.pub.Current; cur != nil {
			d["previous"] = cur.Revision.Rule.description()
		}
	}
	return map[string]any{"id": "rule_" + g.key, "kind": "rule", "version": x.version, "status": x.status, "direction": "incoming", "title": g.question, "actions": x.actions, "detail": d}
}

func (s *graphjinService) ruleRows(ctx context.Context, ns, id string) ([]map[string]any, error) {
	items, err := s.ruleItems(ctx, ns, id)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, item.row())
	}
	return out, nil
}

func (s *graphjinService) resolveRule(ctx context.Context, ns string, cmd reviewCommand) (ruleItem, error) {
	items, err := s.ruleItems(ctx, ns, cmd.ID)
	if err != nil {
		return ruleItem{}, err
	}
	if len(items) != 1 {
		return ruleItem{}, errReviewAccess
	}
	x := items[0]
	if x.version != cmd.Version {
		return ruleItem{}, errReviewStale
	}
	if !slices.Contains(x.actions, cmd.Action) {
		return ruleItem{}, errReviewAccess
	}
	return x, nil
}

// Every gate replays the freshly scoped cases. For a metric also exercise
// live selection, the caller's schema and an independent aggregate check.
func (s *graphjinService) validateRule(ctx context.Context, ns string, x ruleItem) (metricRevision, map[string]any, error) {
	g := x.evidence
	var rev metricRevision
	if g.people < s.metricThreshold() || g.answer == "" || slices.ContainsFunc(g.cases, func(c ruleCase) bool { return c.answer != g.answer }) {
		return rev, nil, errReviewStale
	}
	detail := map[string]any{"matched": len(g.cases)}
	if g.metric == nil {
		return rev, detail, nil
	}
	ctx = withAgentCaller(ctx)
	rev, err := newMetricRevision(*g.metric, "What is our "+g.metric.Name+"?", true)
	if err != nil {
		return rev, nil, errReviewComparison
	}
	if err := s.validateTeamRevision(ctx, ns, g.route.RuleTeam, rev, x.defaults); err != nil {
		return rev, nil, errReviewComparison
	}
	compare := map[string]*metricDefinition{"preview": g.metric}
	if x.pub.Current != nil {
		compare["prior"] = &x.pub.Current.Revision.Rule
	}
	for field, d := range compare {
		preview, err := s.previewMetric(ctx, ns, *d)
		if err != nil {
			return rev, nil, errReviewComparison
		}
		detail[field] = preview["preview"]
	}
	return rev, detail, nil
}

func (s *graphjinService) decideRule(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	x, err := s.resolveRule(ctx, ns, cmd)
	if err != nil {
		return nil, err
	}
	g, p := x.evidence, x.pub
	r := x.rule
	fresh := decisionRule{Key: g.key, Proof: g.proof, version: r.version}
	owner, _ := artifactUserID(ctx)
	by, now := safeArtifactIdentity(owner, false), time.Now().UTC().Format(time.RFC3339Nano)
	var detail map[string]any
	switch cmd.Action {
	case "assist_rule":
		draft, err := s.assistRule(ctx, g)
		if err != nil {
			return nil, err
		}
		if _, err = s.resolveRule(ctx, ns, cmd); err != nil {
			return nil, err
		}
		return map[string]any{"id": cmd.ID, "version": cmd.Version, "status": x.status, "detail": draft}, nil
	case "draft_rule", "replace_draft":
		if cmd.Value != "" && !validReviewText(cmd.Value, 400) {
			return nil, errReviewInput
		}
		r = fresh
		r.Status, r.Note = "draft", cmd.Value
	case "dismiss_rule", "withdraw_rule":
		r = fresh
		r.Status = "dismissed"
	case "reopen_rule":
		r = fresh
		r.Status = "suggested"
	case "validate_rule", "endorse_rule", "publish_rule":
		rev, impact, err := s.validateRule(ctx, ns, x)
		if err != nil {
			return nil, err
		}
		if _, err = s.resolveRule(ctx, ns, cmd); err != nil {
			return nil, err
		}
		detail = impact
		switch cmd.Action {
		case "validate_rule":
			r.Status, r.ValidatedAt, r.Base, r.Candidate = "validated", now, x.base(), g.metric
		case "endorse_rule":
			r.Status, r.EndorsedAt, r.EndorsedBy = "endorsed", now, by
		case "publish_rule":
			if g.metric == nil {
				r.Status, r.PublishedAt, r.PublishedBy = "published", now, by
				r.Question, r.Options, r.Answer, r.Route, r.Source = g.question, g.options, g.answer, g.route.Name, g.source
			} else {
				if p.Current != nil {
					p.Previous = p.Current
				}
				p.Current = &metricEdition{Revision: rev, PublishedAt: now, PublishedBy: by,
					Endorsement: metricEndorsement{ID: taskRandomHex(), SuggestionID: cmd.ID, EndorsedAt: r.EndorsedAt, EndorsedBy: r.EndorsedBy}}
				r.Status = "published"
			}
		}
	default:
		return nil, errReviewInput
	}
	if g.metric != nil {
		p.Decision = &r
		if r.Status == "published" {
			p.Decision = nil
		}
		p.version, err = s.saveMetricPublication(ctx, ns, p)
	} else {
		err = s.saveGuidance(ctx, ns, g.route.RuleTeam, &r)
	}
	if err != nil {
		return nil, err
	}
	x.rule, x.pub = r, p
	x.prepare(s.metricThreshold())
	return map[string]any{"id": cmd.ID, "status": r.Status, "version": x.version, "detail": detail}, nil
}

func (s *graphjinService) assistRule(ctx context.Context, g *ruleEvidence) (map[string]any, error) {
	cfg := agentConfigFromService(s.conf())
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		return nil, errReviewComparison
	}
	scope := s.usageScope(ctx)
	if s.budgetsEnabled() {
		if _, over := s.checkBudget(ctx, scope); over {
			return nil, errReviewComparison
		}
	}
	summary, exception, usage, err := gjagent.DraftReviewRule(ctx, cfg, g.question, g.answer, g.options, opts...)
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	if err != nil || !validReviewText(summary, 200) || !validReviewText(exception, 198) ||
		s.matchReviewChoice(ctx, humanReview{Question: g.question, Options: g.options}, summary) != g.answer {
		return nil, errReviewComparison
	}
	return map[string]any{"draft": summary + " " + exception}, nil
}

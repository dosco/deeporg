package serv

import (
	"context"
	"slices"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Only explicit contributions count. A completed review remains the source
// of truth, so withdrawal or thread deletion removes the evidence too.
func (s *graphjinService) decisionConsent(q humanReview, r ReviewRoute) string {
	return reviewKey(q.ID, q.Account, q.Namespace, q.Owner, q.Route, q.Group, r.RuleTeam, r.RequesterGroup,
		q.Question, mustMarshalString(q.Options), q.Answer, decisionSource(q))
}

func decisionSource(q humanReview) string {
	if w := q.Workflow; w != nil {
		return reviewKey("workflow", w.Name, w.SourceHash, w.Next, w.NextHash)
	}
	return q.Ranking
}

func reusableDecision(q humanReview) bool {
	return q.Status == reviewDone && q.Owner != "" && q.Decider != "" && q.Owner != q.Decider &&
		q.Context == "" && q.ServicePin == "" && len(q.Options) >= 2 &&
		validReviewQuestion(q.Question, q.Options) && slices.Contains(q.Options, q.Answer)
}

func (s *graphjinService) decisionActions(ctx context.Context, q humanReview) []string {
	if !q.owned(ctx) || q.Status != reviewDone {
		return nil
	}
	// Losing team membership must not prevent withdrawing an old share.
	if q.RuleShare != "" {
		return []string{"keep_case"}
	}
	r, ok := s.reviewRouteFor(ctx, q.Route)
	if !ok || !reusableDecision(q) || r.Group != q.Group || r.RuleTeam == "" ||
		!s.canChangeMetric(ctx, systemActionUpdate) || !slices.Contains(s.metricTeams(ctx), r.RuleTeam) ||
		!slices.Contains(s.reviewRouteNames(ctx), r.Name) || len(q.History) >= 60 {
		return nil
	}
	if q.CaseOnly {
		return []string{"reconsider"}
	}
	return []string{"share_decision", "keep_case"}
}

func (s *graphjinService) decisionDetails(ctx context.Context, q humanReview, detail map[string]any) {
	r, ok := s.reviewRouteFor(ctx, q.Route)
	if q.RuleShare != "" {
		detail["shared"] = true
		if ok && q.RuleShare == s.decisionConsent(q, r) {
			detail["rule_team"] = r.RuleTeam
		}
		return
	}
	if q.CaseOnly {
		detail["case_only"] = true
	}
	if ok && slices.Contains(s.decisionActions(ctx, q), "share_decision") {
		detail["rule_team"] = r.RuleTeam
		detail["consent"] = s.decisionConsent(q, r)
	}
}

func (s *graphjinService) decisionRows(ctx context.Context, ns, kind, id string) ([]map[string]any, error) {
	if kind != "decision" {
		return s.ruleRows(ctx, ns, id)
	}
	if !s.metricsEnabled(ctx) || !s.reviewAllowed(ctx, systemActionRead) {
		return nil, nil
	}
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	cases, err := s.readReviews(ctx, gql.And(gql.Eq("requester", reviewKey(account, ns, owner)), gql.Eq("state", "completed")))
	if err != nil {
		return nil, err
	}
	slices.SortFunc(cases, func(a, b humanReview) int { return b.Created.Compare(a.Created) })
	// A person can see repetition in their own history without contributing.
	type pattern struct {
		total   int
		answers map[string]int
	}
	patterns := map[string]*pattern{}
	for _, q := range cases {
		r, ok := s.reviewRouteFor(ctx, q.Route)
		if !ok || r.Group != q.Group || !reusableDecision(q) || !q.owned(ctx) || q.Namespace != ns {
			continue
		}
		key := ruleKey(ctx, ns, r, q)
		if patterns[key] == nil {
			patterns[key] = &pattern{answers: map[string]int{}}
		}
		patterns[key].total++
		patterns[key].answers[q.Answer]++
	}
	rows := make([]map[string]any, 0, len(cases))
	for _, q := range cases {
		if !q.owned(ctx) || q.Namespace != ns || q.Status != reviewDone || id != "" && q.ID != id {
			continue
		}
		detail := map[string]any{"route": q.Route, "question": q.Question, "options": q.Options, "answer": q.Answer}
		s.decisionDetails(ctx, q, detail)
		if r, ok := s.reviewRouteFor(ctx, q.Route); ok && q.Group == r.Group && reusableDecision(q) {
			if p := patterns[ruleKey(ctx, ns, r, q)]; p != nil && p.total > 1 {
				detail["personal_matches"], detail["personal_cases"] = p.answers[q.Answer], p.total
			}
		}
		var actions []string
		if s.reviewAllowed(ctx, systemActionUpdate) && !s.conf().Agent.ReadOnly {
			actions = s.decisionActions(ctx, q)
		}
		at := q.Created
		for _, ev := range q.History {
			if ev.Action == reviewDone && !ev.At.IsZero() {
				at = ev.At
			}
		}
		rows = append(rows, map[string]any{"id": q.ID, "version": q.Version, "kind": "decision", "direction": "outgoing",
			"thread_id": q.Thread, "title": q.Question, "detail": detail, "status": reviewDone, "actions": actions, "created_at": notificationTime(at)})
	}
	return rows, nil
}

// A route never confers publishing rights. Its reviewers must separately
// qualify as publishers for the designated team in the same tenant.
func (s *graphjinService) ruleDestinations(ctx context.Context) []ReviewRoute {
	if !s.reviewAllowed(ctx, systemActionRead) || !s.reviewAllowed(ctx, systemActionUpdate) {
		return nil
	}
	teams := s.metricPublishingTeams(ctx)
	var routes []ReviewRoute
	for _, r := range s.reviewRoutesFor(ctx) {
		if r.RuleTeam != "" && reviewGroup(ctx, r.Group) && slices.Contains(teams, r.RuleTeam) {
			routes = append(routes, r)
		}
	}
	return routes
}

func ruleKey(ctx context.Context, ns string, r ReviewRoute, q humanReview) string {
	return scopedRuleKey(ctx, ns, r, q.Question, q.Options, decisionSource(q))
}

func scopedRuleKey(ctx context.Context, ns string, r ReviewRoute, question string, options []string, source string) string {
	return reviewKey(metricTeamScope(ctx, ns, r.RuleTeam), r.Name, r.Group, r.RequesterGroup, question, mustMarshalString(options), source)
}

type ruleCase struct {
	key, version, owner, answer string
}
type ruleEvidence struct {
	route                                ReviewRoute
	key, question, source, answer, proof string
	options                              []string
	cases                                []ruleCase
	counts                               []int
	people                               int
	metric                               *metricDefinition
}

func (s *graphjinService) ruleEvidence(ctx context.Context, ns string, r ReviewRoute) (map[string]*ruleEvidence, error) {
	account := workAccountID(ctx)
	rows, err := s.readReviews(ctx, gql.And(gql.Eq("audience", reviewKey(account, ns, r.Name, r.Group)), gql.Eq("state", "completed")))
	if err != nil {
		return nil, err
	}
	out := map[string]*ruleEvidence{}
	for _, q := range rows {
		if !labelMatches(ctx, q.LabelScope) || q.Account != account || q.Namespace != ns || q.Route != r.Name || q.Group != r.Group ||
			!reusableDecision(q) || q.RuleShare == "" || q.RuleShare != s.decisionConsent(q, r) {
			continue
		}
		key := ruleKey(ctx, ns, r, q)
		g := out[key]
		if g == nil {
			g = &ruleEvidence{route: r, key: key, question: q.Question, options: q.Options, source: decisionSource(q)}
			out[key] = g
		}
		g.cases = append(g.cases, ruleCase{q.ID, q.Version, q.Owner, q.Answer})
	}
	for key, g := range out {
		people := map[string]bool{}
		var proofs []string
		g.counts = make([]int, len(g.options))
		for _, c := range g.cases {
			people[c.owner] = true
			g.counts[slices.Index(g.options, c.answer)]++
			proofs = append(proofs, reviewKey(c.key, c.version, c.answer))
		}
		g.people = len(people)
		if g.people < s.metricThreshold() {
			delete(out, key)
			continue
		}
		slices.Sort(proofs)
		g.proof = reviewKey(key, reviewKey(proofs...))
		for i, n := range g.counts {
			if n == len(g.cases) {
				g.answer = g.options[i]
			}
		}
		if g.answer != "" && g.source == "" {
			g.metric = decisionMetric(g)
		}
	}
	return out, nil
}

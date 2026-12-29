package serv

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// The model only scores facts. The service maps slots to eligible groups
// and renders the explanation from the same facts it supplied.
type routeEvidence struct {
	name, fact, reason string
	exact              bool
	score              float64
}

func reviewPhrase(value string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

func (s *graphjinService) reviewRecommendation(ctx context.Context, ns string, cmd reviewCommand, work humanReview) (map[string]any, error) {
	p := &gjagent.ReviewProposal{Knowledge: cmd.Target == "knowledge", Question: cmd.Question, Options: cmd.Options}
	s.recommendReview(ctx, ns, p, true)
	// A send in another tab can finish while the selector is running.
	existing, err := s.loadReview(ctx, cmd.ID)
	if err != nil || !s.reviewWorkCurrent(ctx, work) || existing == nil && work.Version != "" ||
		existing != nil && (existing.Status != reviewDraft || existing.Version != work.Version || existing.expired(time.Now())) {
		return nil, errReviewStale
	}
	return map[string]any{"id": cmd.ID, "status": "draft", "detail": p}, nil
}

// A matching, successfully completed request is useful to its own author.
// Bound the lookup. Neither the old answer nor any identifying information
// is sent to a model. A redirect credits only the final team.
func (s *graphjinService) previousReviewRoutes(ctx context.Context, ns string, p *gjagent.ReviewProposal) []string {
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("human_reviews", "document").
		Where(gql.Eq("requester", reviewKey(account, ns, owner)), gql.Eq("state", "completed")).
		OrderBy(gql.Asc("id")).
		Limit(64))
	if err != nil {
		return nil
	}
	var matched []string
	for _, row := range rows {
		var q humanReview
		if json.Unmarshal([]byte(jsonMapString(row, "document")), &q) != nil || !q.owned(ctx) || q.Namespace != ns || q.Status != reviewDone || q.Question != p.Question || !slices.Equal(q.Options, p.Options) {
			continue
		}
		if r, ok := s.reviewRouteFor(ctx, q.Route); ok && q.Group == r.Group && !slices.Contains(matched, r.Name) {
			matched = append(matched, r.Name)
		}
	}
	return matched
}

func (s *graphjinService) routeEvidence(ctx context.Context, ns string, p *gjagent.ReviewProposal, names []string) []routeEvidence {
	question := " " + reviewPhrase(p.Question) + " "
	contains := func(value string) bool {
		key := reviewPhrase(value)
		return key != "" && strings.Contains(question, " "+key+" ")
	}
	var facts []routeEvidence
	var needWorkflows bool
	for _, name := range names {
		r, _ := s.reviewRouteFor(ctx, name)
		if r.Ranking != nil && r.Ranking.Question == p.Question && slices.Equal(r.Ranking.options(), p.Options) {
			facts = append(facts, routeEvidence{name: name, exact: true, reason: "This team owns the saved ranking question."})
		}
		for _, subject := range r.Subjects {
			facts = append(facts, routeEvidence{name: name, fact: subject, exact: contains(subject), reason: "This team handles " + subject + "."})
		}
		needWorkflows = needWorkflows || len(r.Workflows) > 0
	}
	if s.metricsEnabled(ctx) {
		teams := s.metricTeams(ctx)
		teams = slices.DeleteFunc(teams, func(team string) bool { return !slices.Contains(names, team) })
		if len(teams) > 0 {
			defaults, _, err := s.metricPublicationViews(ctx, ns, teams, nil, nil)
			if err == nil {
				for _, d := range defaults {
					facts = append(facts, routeEvidence{name: d.Team, fact: "Published metric: " + d.Name, exact: contains(d.Name), reason: "This team publishes the " + d.Name + " definition."})
				}
			}
		}
	}
	if needWorkflows && systemRootAllowed(s.conf(), "gj_workflow", systemActionRead, runtimeRoleClass(ctx)) {
		rt := &serviceAgentRuntime{service: s}
		if rt.requireCatalogAccess(ctx) == nil {
			if snap, err := rt.agentCatalogSnapshot(ctx); err == nil && snap != nil {
				for _, card := range snap.Cards {
					if card.Kind != "workflow" {
						continue
					}
					workflow := strings.TrimPrefix(card.ID, "workflow:")
					for _, name := range names {
						r, _ := s.reviewRouteFor(ctx, name)
						if slices.Contains(r.Workflows, workflow) {
							facts = append(facts, routeEvidence{name: name, fact: "Maintains workflow: " + reviewPhrase(workflow), exact: contains(workflow), reason: "This team maintains the " + workflow + " workflow."})
						}
					}
				}
			}
		}
	}
	return facts
}

func (s *graphjinService) recommendReview(ctx context.Context, ns string, p *gjagent.ReviewProposal, allowModel bool) {
	names := s.reviewRouteNames(ctx)
	if p.Knowledge {
		owner, _ := artifactUserID(ctx)
		names = s.knowledgeRoutes(ctx, owner)
		allowModel = allowModel && s.conf().Agent.Selection.Reviews
	}
	p.Route, p.Reason, p.Alternatives = "", "Choose a team. There isn’t a clear match.", nil
	if len(names) == 0 {
		return
	}
	var facts []routeEvidence
	if p.Knowledge {
		facts = s.knowledgeEvidence(ctx, p, names)
	} else {
		facts = s.routeEvidence(ctx, ns, p, names)
	}
	var exact []string
	var reason string
	for _, f := range facts {
		if f.exact && !slices.Contains(exact, f.name) {
			exact = append(exact, f.name)
			reason = f.reason
		}
	}
	if len(exact) == 0 {
		for _, name := range s.previousReviewRoutes(ctx, ns, p) {
			if slices.Contains(names, name) {
				exact = append(exact, name)
			}
		}
		reason = "This team resolved the same question for you before."
	}
	switch len(exact) {
	case 1:
		p.Route, p.Reason = exact[0], reason
		return
	case 0:
	default:
		p.Reason, p.Alternatives = "Several teams cover this question. Choose which one to ask.", exact
		return
	}
	if !allowModel || len(facts) == 0 || len(facts) > 16 {
		return
	}
	candidates := make([]string, len(facts))
	for i, f := range facts {
		candidates[i] = f.fact
	}
	scores := s.scoreReview(ctx, p.Question, "", candidates)
	if len(scores) != len(facts) {
		p.Reason = "Suggestions are unavailable. Choose a team."
		return
	}
	for i := range facts {
		facts[i].score = scores[i]
	}
	slices.SortStableFunc(facts, func(a, b routeEvidence) int { return cmp.Compare(b.score, a.score) })
	var ranked []string
	var distinct []float64
	for _, f := range facts {
		if !slices.Contains(ranked, f.name) {
			ranked = append(ranked, f.name)
			distinct = append(distinct, f.score)
		}
	}
	for i, name := range ranked {
		if distinct[i] >= 1.75 && len(p.Alternatives) < 3 {
			p.Alternatives = append(p.Alternatives, name)
		}
	}
	if clearReviewWinner(distinct) {
		p.Route, p.Reason = ranked[0], facts[0].reason
		p.Alternatives = p.Alternatives[1:]
	}
}

func clearReviewWinner(ranked []float64) bool {
	if len(ranked) == 0 || ranked[0] < 2.3 {
		return false
	}
	if len(ranked) == 1 {
		return ranked[0] >= 2.5
	}
	// A clear preference can fall between adjacent score bands. Only
	// accept it below 2.5 if all competing evidence is tangential at best.
	return ranked[1] <= 1 || (ranked[0] >= 2.5 && ranked[1] < 2 && ranked[0]-ranked[1] >= 0.6)
}

// Use the same provider limiter and per-person budget as a normal turn.
// Refusals and timeouts leave all allowed human choices available.
func (s *graphjinService) scoreReview(ctx context.Context, question, note string, candidates []string) []float64 {
	conf := agentConfigFromService(s.conf())
	opts, err := s.agentModelOptions(conf)
	if err != nil {
		return nil
	}
	scope := s.usageScope(ctx)
	if s.budgetsEnabled() {
		if _, over := s.checkBudget(ctx, scope); over {
			return nil
		}
	}
	scores, usage, err := gjagent.ReviewScores(ctx, conf, question, note, candidates, opts...)
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	if err != nil {
		return nil
	}
	return scores
}

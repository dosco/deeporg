package serv

import (
	"context"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A global hasReviewer bit cannot tell us whether anyone on the requester's
// label can answer. Return only team IDs, never the names of the reviewers.
var knowledgeTeamRows = mustStoreRows(gql.Rows(colWSTeamGrants).As("g").
	Join("inner", colWSMembers, "m", gql.At("m",
		gql.Match(colWSMembers.ID, "eq", gql.Ref("g", colWSTeamGrants.MembershipID)),
		gql.Match(colWSMembers.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
		gql.Match(colWSMembers.Active, "eq", 1))).
	Join("inner", colWSLabelAssignments, "a", gql.At("a",
		gql.Match(colWSLabelAssignments.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
		gql.Match(colWSLabelAssignments.MembershipID, "eq", gql.Ref("g", colWSTeamGrants.MembershipID)))).
	Where(gql.At("g", gql.Match(colWSTeamGrants.AccountID, "eq", gql.Param("v1")), gql.Match(colWSTeamGrants.MembershipID, "neq", gql.Param("v2")), gql.Match(colWSTeamGrants.CanReview, "eq", 1)),
		gql.At("a", gql.Match(colWSLabelAssignments.LabelID, "eq", gql.Param("v3")))).
	Select(rowField("g", colWSTeamGrants.TeamID)))

func (s *graphjinService) knowledgeRoutes(ctx context.Context, owner string) []string {
	if !s.canReadCommunity(ctx) {
		return nil
	}
	return s.labelReviewTeams(ctx, owner)
}

func (s *graphjinService) labelReviewTeams(ctx context.Context, owner string) []string {
	d := s.workspaceDirectory
	account, ok := positiveWorkspaceID(workAccountID(ctx))
	member, valid := positiveWorkspaceID(owner)
	scope := workspaceScope(ctx)
	if d == nil || !ok || !valid || scope.label == "" || !s.canAskReview(ctx) {
		return nil
	}
	ids, err := accessRows(ctx, d.db, d.statement(knowledgeTeamRows), scanAccessText, account, member, scope.label)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	var routes []string
	for _, team := range workspaceTeams(ctx) {
		if route, ok := workspaceReviewRoute(team); ok && slices.Contains(ids, team.ID) {
			routes = append(routes, route.Name)
		}
	}
	return routes
}

func (s *graphjinService) questionRoutes(ctx context.Context, q humanReview) []string {
	if q.Knowledge {
		return s.knowledgeRoutes(ctx, q.Owner)
	}
	return s.reviewRouteNames(ctx)
}

func (s *graphjinService) knowledgeExpertCurrent(ctx context.Context, expert, team string) bool {
	if expert == "" || !strings.HasPrefix(team, workspaceTeamPrefix) {
		return false
	}
	who := s.ownerContext(ctx, expert, accountRoleUser, workAccountID(ctx))
	t, err := activeLabel(ctx)
	return err == nil && t.key != "" && who.Err() == nil && labelMatches(who, t.key) && core.SourceAccessStillCurrent(who) && reviewGroup(who, team) && s.reviewAllowed(who, systemActionRead)
}

func (s *graphjinService) canSuggestAnswer(ctx context.Context, q humanReview) bool {
	return q.Knowledge && q.owned(ctx) && (q.Status == reviewReady || q.Status == reviewDone) && q.Answer != "" && q.Decider != q.Owner && s.knowledgeExpertCurrent(ctx, q.Decider, q.Group) && len(s.definitionTeams(ctx)) > 0
}

// Match only this member's still-open factual questions. Task and routine
// continuation pins are independent and must never be coalesced across work.
func knowledgeQuestionKey(text string) string {
	return strings.ToLower(strings.TrimSuffix(strings.Join(strings.Fields(text), " "), "?"))
}

func (s *graphjinService) openKnowledgeQuestion(ctx context.Context, ns, question string) (string, error) {
	owner, _ := artifactUserID(ctx)
	rows, err := s.readReviews(ctx, gql.And(gql.Eq("requester", reviewKey(workAccountID(ctx), ns, owner)), gql.In("state", []string{reviewWaiting, reviewContext, reviewReady})))
	if err != nil {
		return "", err
	}
	key := knowledgeQuestionKey(question)
	for _, q := range rows {
		if q.Knowledge && q.TaskID == "" && q.WatchID == "" && q.owned(ctx) && q.Namespace == ns && !q.expired(time.Now()) && knowledgeQuestionKey(q.Question) == key && s.reviewWorkCurrent(ctx, q) {
			return q.ID, nil
		}
	}
	return "", nil
}

// Prefer published, visible ownership evidence before asking the optional
// selector. Only route subjects and names are supplied to the selector.
func (s *graphjinService) knowledgeEvidence(ctx context.Context, p *gjagent.ReviewProposal, names []string) []routeEvidence {
	var facts []routeEvidence
	if t, err := activeLabel(ctx); err == nil && t.key != "" {
		if b, err := s.definitionBook(ctx, t.key, -1); err == nil {
			var snap *core.CatalogSnapshot
			for _, key := range sortedDefinitionNames(b.Published) {
				r := b.Published[key]
				if !slices.Contains(names, r.Team) || !r.Entry.Mentioned(p.Question) {
					continue
				}
				if r.Entry.CardID != "" {
					if !s.canReadDefinitions(ctx) {
						continue
					}
					if snap == nil {
						snap = s.metricCatalog(ctx)
					}
				}
				if s.bindDefinition(ctx, snap, &r) == nil {
					facts = append(facts, routeEvidence{name: r.Team, exact: true, reason: "This team publishes the definition of " + r.Entry.Name + "."})
				}
			}
		}
	}
	if len(facts) > 0 {
		return facts
	}
	question := " " + reviewPhrase(p.Question) + " "
	for _, team := range workspaceTeams(ctx) {
		name := workspaceTeamPrefix + team.ID
		if !slices.Contains(names, name) {
			continue
		}
		f := routeEvidence{name: name, fact: team.Name, reason: "This team’s responsibilities match the question."}
		for _, subject := range team.Subjects {
			f.fact += " · " + subject
			if key := reviewPhrase(subject); key != "" && strings.Contains(question, " "+key+" ") {
				f.exact = true
				f.reason = "This team handles " + subject + "."
			}
		}
		facts = append(facts, f)
	}
	return facts
}

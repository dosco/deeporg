package serv

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// A policy lists the domain owners. It never authorizes an administrator
// or an agent to vote. A name or its initials must resolve to one policy.
func validateOrganizationMetrics(memory MemoryConfig) error {
	names := map[string]bool{}
	for i, c := range memory.OrganizationMetrics {
		if !metricNamePattern.MatchString(c.Name) || c.Name != metricWords(c.Name) || metricSubject(c.Name) != c.Name || len(c.Teams) < 2 {
			return fmt.Errorf("memory.organization_metrics[%d] needs a simple metric name and at least two teams", i)
		}
		for _, key := range []string{metricKey(c.Name), (metricDefinition{Name: c.Name}).initials()} {
			if key == "" {
				continue
			}
			if names[key] {
				return fmt.Errorf("memory.organization_metrics[%d] has a duplicate or ambiguous name", i)
			}
			names[key] = true
		}
		for j, t := range c.Teams {
			duplicate := slices.ContainsFunc(c.Teams[:j], func(old string) bool { return strings.EqualFold(old, t) })
			granted := slices.ContainsFunc(memory.MetricPublishers, func(g MetricPublisherConfig) bool { return g.Team == t })
			accountID, accountTeam := strings.CutPrefix(t, workspaceTeamPrefix)
			eligible := memory.metricTeamAllowed(t) && granted
			if accountTeam {
				eligible = validWorkspacePolicyName(accountID, accountID)
			}
			if duplicate || !eligible {
				return fmt.Errorf("memory.organization_metrics[%d] requires distinct eligible teams with publisher grants", i)
			}
		}
	}
	return nil
}

type organizationVote struct {
	Team  string `json:"team"`
	Actor string `json:"actor"`
	At    string `json:"at"`
}
type metricConsensus struct {
	Proof       string             `json:"proof"`
	Votes       []organizationVote `json:"votes,omitempty"`
	Published   *metricRevision    `json:"published,omitempty"`
	PublishedBy string             `json:"published_by,omitempty"`
	PublishedAt string             `json:"published_at,omitempty"`
}

// A four-element key cannot collide with the three-element team scope,
// even when the identity provider uses a team named "organization".
func organizationScope(ctx context.Context, ns string) string {
	account := workAccountID(ctx)
	return labelStorageKey(ctx, reviewKey("organization", account, ns, "metrics"))
}

type consensusItem struct {
	policy                 OrganizationMetricConfig
	record                 metricPublication
	state                  metricConsensus
	candidate              metricDefinition
	proof, version, status string
	missing                []string
}

func (x consensusItem) approved(team string) bool {
	return slices.ContainsFunc(x.state.Votes, func(v organizationVote) bool { return v.Team == team })
}

func (x consensusItem) unanimous() bool {
	if len(x.state.Votes) != len(x.policy.Teams) {
		return false
	}
	seen := map[string]bool{}
	for _, v := range x.state.Votes {
		if v.Actor == "" || seen[v.Actor] {
			return false
		}
		seen[v.Actor] = true
	}
	for _, team := range x.policy.Teams {
		if !x.approved(team) {
			return false
		}
	}
	return true
}

// Compare compiler-owned definitions, including the data source, status
// values, unit and column types. Equal totals alone never prove agreement.
func sameOrganizationMetric(a, b metricDefinition) bool {
	return metricKey(a.Name) == metricKey(b.Name) && a.equivalent(b) && slices.Equal(a.Types, b.Types)
}

func buildConsensus(policy OrganizationMetricConfig, memory MemoryConfig, records map[string]metricPublication) consensusItem {
	rec, ok := records[""]
	if !ok {
		rec.Name = policy.Name
	}
	x := consensusItem{policy: policy, record: rec, status: "proposed"}
	teams := slices.Clone(policy.Teams)
	slices.Sort(teams)
	parts := []string{policy.Name}
	for _, team := range teams {
		var publishers []string
		for _, grant := range memory.MetricPublishers {
			if grant.Team == team {
				publishers = append(publishers, grant.Group)
			}
		}
		slices.Sort(publishers)
		parts = append(parts, team, mustMarshalString(publishers))
		ed := records[team].Current
		if ed == nil || len(publishers) == 0 || !memory.metricTeamAllowed(team) {
			x.missing = append(x.missing, team)
			parts = append(parts, "")
			continue
		}
		rev := ed.Revision
		parts = append(parts, rev.ID, mustMarshalString(rev.Rule))
		if x.candidate.Name == "" {
			x.candidate = rev.Rule
			x.candidate.Name = policy.Name
		}
		if rev.ID == "" || !sameOrganizationMetric(x.candidate, rev.Rule) {
			x.status = "conflict"
		}
	}
	x.proof = reviewKey(parts...)
	x.version = reviewKey(x.proof, rec.version)
	x.state.Proof = x.proof
	if len(x.missing) > 0 {
		x.status = "waiting"
	}
	if x.status != "proposed" {
		return x
	}
	if rec.Consensus != nil && rec.Consensus.Proof == x.proof {
		x.state = *rec.Consensus
		if x.unanimous() {
			x.status = "ready"
			if m := x.state.Published; m != nil && m.ID != "" && sameOrganizationMetric(m.Rule, x.candidate) {
				x.status = "published"
			}
		}
	}
	return x
}

// Read the versioned record and its source editions together. A stale record
// can never serve chat, even if a team changes during a publication race.
// The empty team key exists only inside this query and is never a claim.
func (s *graphjinService) consensusItems(ctx context.Context, ns, subject string, review bool) ([]consensusItem, error) {
	memory := s.conf().Memory
	if len(memory.OrganizationMetrics) == 0 || !s.metricsEnabled(ctx) {
		return nil, nil
	}
	if account, _ := identityVarString(ctx, "account_id"); strings.TrimSpace(account) == "" && sourceModeNeedsNamespace(&s.conf().Core) {
		return nil, nil
	}
	// Account team publishers are delegated in the account directory.
	// Give those teams the same proof binding as a configured publisher
	// group without adding a claim to the caller's external identity.
	memory.MetricTeams = slices.Clone(memory.MetricTeams)
	memory.MetricPublishers = slices.Clone(memory.MetricPublishers)
	for _, team := range workspaceTeams(ctx) {
		if !team.hasPublisher {
			continue
		}
		id := workspaceTeamPrefix + team.ID
		if len(memory.MetricTeams) > 0 {
			memory.MetricTeams = append(memory.MetricTeams, id)
		}
		memory.MetricPublishers = append(memory.MetricPublishers, MetricPublisherConfig{Team: id, Group: id + ":publish"})
	}

	var publishers []string
	if review {
		if !s.reviewAllowed(ctx, systemActionRead) || !s.reviewAllowed(ctx, systemActionUpdate) {
			return nil, nil
		}
		publishers = s.metricPublishingTeams(ctx)
		if len(publishers) == 0 {
			return nil, nil
		}
	}
	var policies []OrganizationMetricConfig
	var ids []string
	org := organizationScope(ctx, ns)
	scopes := map[string]string{org: ""}
	for _, p := range memory.OrganizationMetrics {
		if subject != "" && !(metricDefinition{Name: p.Name}).matches(subject) {
			continue
		}
		if review && !slices.ContainsFunc(p.Teams, func(t string) bool { return slices.Contains(publishers, t) }) {
			continue
		}
		policies = append(policies, p)
		// Fetch only the explicitly configured publications, never a
		// participating team's unrelated definitions or decision history.
		ids = append(ids, publicationKey(org, p.Name))
		for _, team := range p.Teams {
			scope := metricTeamScope(ctx, ns, team)
			scopes[scope] = team
			ids = append(ids, publicationKey(scope, p.Name))
		}
	}
	if len(policies) == 0 {
		return nil, nil
	}
	states, err := s.readPublications(ctx, scopes, gql.In("id", ids))
	if err != nil {
		return nil, err
	}
	grouped := map[string]map[string]metricPublication{}
	for _, p := range states {
		key := metricKey(p.Name)
		if grouped[key] == nil {
			grouped[key] = map[string]metricPublication{}
		}
		grouped[key][p.team] = p
	}
	var out []consensusItem
	for _, p := range policies {
		x := buildConsensus(p, memory, grouped[metricKey(p.Name)])
		if review && len(x.missing) == len(p.Teams) && x.record.version == "" {
			continue
		}
		out = append(out, x)
	}
	return out, nil
}

func (s *graphjinService) organizationDefaults(ctx context.Context, ns, subject string) ([]metricRevision, error) {
	items, err := s.consensusItems(ctx, ns, subject, false)
	if err != nil {
		return nil, err
	}
	var defaults []metricRevision
	for _, x := range items {
		if x.status == "published" {
			defaults = append(defaults, *x.state.Published)
		}
	}
	return defaults, nil
}

func (s *graphjinService) checkOrganizationMetric(ctx context.Context, ns string, m metricRevision) (verdict, preview string) {
	ctx = withAgentCaller(ctx)
	req := gjagent.Request{Instruction: m.Check.Question, Namespace: ns}
	choices := metricChoices{organization: []metricRevision{m}}
	chosen, err := choices.selectMetric(req.Instruction, "", func(d metricDefinition) bool { return s.visibleMetricRule(ctx, d) })
	if err != nil || chosen.revision.ID != m.ID {
		return "selection_changed", ""
	}
	resp := s.executeSelectedMetric(ctx, req, m, metricOrigin{organization: true})
	verdict = s.checkMetricReplay(ctx, ns, m, resp, "organization_metric")
	if verdict != "passed" {
		return verdict, ""
	}
	// Show the exact value that passed the check. A third query could
	// return a different amount on a busy database.
	return verdict, stringMapValue(mapFromAny(resp.Data), "display")
}

type consensusReview struct {
	item     consensusItem
	id, team string
	actions  []string
}

func (s *graphjinService) consensusReviews(ctx context.Context, ns, id string) ([]consensusReview, error) {
	items, err := s.consensusItems(ctx, ns, "", true)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	owner, _ := artifactUserID(ctx)
	publishers := s.metricPublishingTeams(ctx)
	scope := organizationScope(ctx, ns)
	actor := reviewKey(scope, owner)
	var out []consensusReview
	for _, x := range items {
		active := x.status != "conflict" && x.status != "waiting"
		readable := active && s.visibleMetricRule(ctx, x.candidate)
		for _, team := range x.policy.Teams {
			if !slices.Contains(publishers, team) {
				continue
			}
			key := "consensus_" + reviewKey(scope, metricKey(x.policy.Name), team)
			if id != "" && id != key {
				continue
			}
			r := consensusReview{item: x, id: key, team: team}
			if active && !readable {
				// Keep a broken calculation removable without exposing the
				// formula, data or any new approval path.
				switch {
				case x.status == "published":
					r.actions = []string{"withdraw_organization"}
				case x.approved(team):
					r.actions = []string{"retract_endorsement"}
				default:
					continue
				}
			} else if readable {
				r.actions = []string{"validate_organization"}
				if x.status == "published" {
					r.actions = append(r.actions, "withdraw_organization")
				} else {
					if x.approved(team) {
						if x.status == "ready" {
							r.actions = append(r.actions, "publish_organization")
						}
						r.actions = append(r.actions, "retract_endorsement")
					} else if !slices.ContainsFunc(x.state.Votes, func(v organizationVote) bool { return v.Actor == actor }) {
						r.actions = append(r.actions, "endorse_organization")
					}
					r.actions = append(r.actions, "assist_organization")
				}
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *graphjinService) consensusRows(ctx context.Context, ns, id string) ([]map[string]any, error) {
	reviews, err := s.consensusReviews(ctx, ns, id)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(reviews))
	for _, r := range reviews {
		x := r.item
		d := map[string]any{"team": r.team, "name": x.policy.Name, "teams": x.policy.Teams, "missing": x.missing,
			"published_at": x.state.PublishedAt, "paused": x.record.Consensus != nil && x.record.Consensus.Published != nil && x.record.Consensus.Proof != x.proof}
		var endorsed []string
		for _, v := range x.state.Votes {
			endorsed = append(endorsed, v.Team)
		}
		d["endorsed"] = endorsed
		if slices.Contains(r.actions, "validate_organization") {
			d["calculation"] = x.candidate.description()
		}
		rows = append(rows, map[string]any{"kind": "consensus", "id": r.id, "title": x.policy.Name, "version": x.version, "direction": "incoming", "status": x.status, "actions": r.actions, "detail": d})
	}
	return rows, nil
}

func (s *graphjinService) resolveConsensus(ctx context.Context, ns string, cmd reviewCommand) (consensusReview, error) {
	items, err := s.consensusReviews(ctx, ns, cmd.ID)
	if err != nil {
		return consensusReview{}, err
	}
	if len(items) != 1 {
		return consensusReview{}, errReviewAccess
	}
	r := items[0]
	if r.item.version != cmd.Version {
		return consensusReview{}, errReviewStale
	}
	if !slices.Contains(r.actions, cmd.Action) {
		return consensusReview{}, errReviewAccess
	}
	return r, nil
}

func (s *graphjinService) decideConsensus(ctx context.Context, ns string, cmd reviewCommand) (map[string]any, error) {
	r, err := s.resolveConsensus(ctx, ns, cmd)
	if err != nil {
		return nil, err
	}
	x := r.item
	if cmd.Target != "" || cmd.Value != "" || cmd.Route != "" || cmd.Question != "" || len(cmd.Options) > 0 || cmd.MessageID != "" {
		return nil, errReviewInput
	}
	owner, _ := artifactUserID(ctx)
	scope := organizationScope(ctx, ns)
	actor := reviewKey(scope, owner)
	state := x.state
	result := map[string]any{"id": r.id, "status": x.status, "version": x.version}
	switch cmd.Action {
	case "withdraw_organization":
		state = metricConsensus{Proof: x.proof}
	case "retract_endorsement":
		state.Votes = slices.DeleteFunc(slices.Clone(state.Votes), func(v organizationVote) bool { return v.Team == r.team })
	case "assist_organization":
		// Use the existing tool-free lead and review selector. Models receive
		// only the common calculation and name, never votes, data or team lists.
		formula := x.candidate.description()
		draft, err := s.assistRule(ctx, &ruleEvidence{
			question: "Which calculation should be the organization default for " + x.policy.Name + "?",
			answer:   formula,
			options:  []string{formula, "Keep separate team definitions without a common default"},
		})
		if err != nil {
			return nil, err
		}
		if _, err = s.resolveConsensus(ctx, ns, cmd); err != nil {
			return nil, err
		}
		result["detail"] = draft
		return result, nil
	case "validate_organization", "endorse_organization", "publish_organization":
		var m metricRevision
		if state.Published != nil {
			m = *state.Published
		} else {
			m, err = newMetricRevision(x.candidate, "What is our "+x.policy.Name+"?", true)
			if err != nil {
				return nil, err
			}
		}
		verdict, preview := s.checkOrganizationMetric(ctx, ns, m)
		if verdict != "passed" {
			return nil, errReviewComparison
		}
		if _, err = s.resolveConsensus(ctx, ns, cmd); err != nil {
			return nil, err
		}
		result["detail"] = map[string]string{"preview": preview}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		switch cmd.Action {
		case "validate_organization":
			return result, nil
		case "endorse_organization":
			state.Votes = append(state.Votes, organizationVote{Team: r.team, Actor: actor, At: now})
		case "publish_organization":
			if !x.unanimous() {
				return nil, errReviewStale
			}
			state.Published, state.PublishedBy, state.PublishedAt = &m, actor, now
		}
	default:
		return nil, errReviewInput
	}
	rec := x.record
	rec.Consensus = &state
	version, err := s.writePublication(ctx, scope, rec)
	if err != nil {
		return nil, err
	}
	result["version"] = reviewKey(x.proof, version)
	result["status"] = "proposed"
	if state.Published != nil {
		result["status"] = "published"
	} else if len(state.Votes) == len(x.policy.Teams) {
		result["status"] = "ready"
	}
	return result, nil
}

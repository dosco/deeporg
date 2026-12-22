package serv

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v3"
)

const ruleMRR = "For monthly recurring revenue, what is the total mrr_cents in cents under each rule, excluding cancelled subscriptions?"
const ruleQueue = `query {gj_review(where:{kind:{eq:"rule"}}){id kind version actions status title detail}}`
const decisionList = `query {gj_review(where:{kind:{eq:"decision"}}){id kind version actions status title detail thread_id}}`

func ruleConfig(c *Config) {
	teamMetricConfig(c)
	c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance leads", RuleTeam: "Finance"}}
}
func ruleExpert() context.Context {
	return metricMember("expert", "org", "Finance", "Accountants", "Finance leads")
}
func completedDecision(t *testing.T, s *graphjinService, owner, question string, i int) humanReview {
	t.Helper()
	ctx := metricMember(owner, "org", "Finance")
	q := humanReview{ID: "question_" + taskRandomHex(), Thread: taskRandomHex(), Account: "org", Owner: owner, Goal: "private goal", Route: "Finance", Group: "Finance leads", Status: reviewDone, Question: question, Options: []string{"Active and past_due subscriptions", "Only active subscriptions"}, Decider: "private reviewer", Created: time.Now().UTC()}
	q.Answer = q.Options[i]
	if err := s.saveReview(ctx, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func shareDecision(t *testing.T, s *graphjinService, q humanReview) humanReview {
	t.Helper()
	ctx := metricMember(q.Owner, "org", "Finance")
	r, _ := s.reviewRoute(q.Route)
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "share_decision", Target: s.decisionConsent(q, r)}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.loadReview(ctx, q.ID)
	if err != nil || stored == nil || stored.RuleShare == "" {
		t.Fatal(err)
	}
	return *stored
}

func currentRule(t *testing.T, s *graphjinService, status string) ruleItem {
	t.Helper()
	items, err := s.ruleItems(ruleExpert(), "", "")
	if err != nil || len(items) != 1 || items[0].status != status {
		t.Fatalf("want %s got %+v %v", status, items, err)
	}
	return items[0]
}
func (x ruleItem) command(action string) reviewCommand {
	return reviewCommand{ID: "rule_" + x.evidence.key, Version: x.version, Action: action}
}
func ruleStep(t *testing.T, s *graphjinService, status, action string) map[string]any {
	t.Helper()
	cmd := currentRule(t, s, status).command(action)
	result, err := s.reviewDecision(ruleExpert(), "", cmd)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return result
}

func TestDecisionMemoryConsentScopeAndReplay(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	ctx := metricMember("requester-a", "org", "Finance")
	q := completedDecision(t, s, "requester-a", ruleMRR, 1)
	if out := reviewGraph(t, s, ctx, decisionList, nil); !strings.Contains(out, "share_decision") || strings.Contains(out, q.Goal) {
		t.Fatal(out)
	}
	if out := reviewGraph(t, s, ruleExpert(), decisionList, nil); strings.Contains(out, q.ID) {
		t.Fatal(out)
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "share_decision", Target: "another team"}); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	shareDecision(t, s, q)
	shareDecision(t, s, completedDecision(t, s, q.Owner, ruleMRR, 1))
	if got := reviewGraph(t, s, ctx, `query ($kind:String!) {gj_review(where:{kind:{eq:$kind}}){detail}}`, map[string]any{"kind": "decision"}); !strings.Contains(got, `"personal_matches":2`) {
		t.Fatal(got)
	}
	b := completedDecision(t, s, "requester-b", ruleMRR, 1)
	if items, err := s.ruleItems(ruleExpert(), "", ""); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	b = shareDecision(t, s, b)
	for _, other := range []context.Context{ctx, metricMember("x", "org", "Finance", "Accountants"), metricMember("x", "org", "Finance", "Finance leads"), metricMember("x", "elsewhere", "Finance", "Finance leads", "Accountants")} {
		if items, err := s.ruleItems(other, "", ""); err != nil || len(items) != 0 {
			t.Fatal(items, err)
		}
	}
	if items, err := s.ruleItems(ruleExpert(), "other", ""); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	out := reviewGraph(t, s, ruleExpert(), ruleQueue, nil)
	if !strings.Contains(out, "suggested") || strings.Contains(out, q.Thread) || strings.Contains(out, q.Decider) || strings.Contains(out, q.Owner) || strings.Contains(out, q.Goal) {
		t.Fatal(out)
	}
	item := currentRule(t, s, "suggested")
	if item.evidence.people != 2 || len(item.evidence.cases) != 3 {
		t.Fatal(out)
	}
	if _, err := s.reviewDecision(ruleExpert(), "", item.command("publish_rule")); !errors.Is(err, errReviewAccess) {
		t.Fatal(err)
	}
	cmd := item.command("draft_rule")
	if out = reviewGraph(t, s, ruleExpert(), reviewChangeQuery, map[string]any{"id": cmd.ID, "input": map[string]any{"action": cmd.Action, "expected_version": cmd.Version}}); !strings.Contains(out, "draft") {
		t.Fatal(out)
	}
	if _, err := s.reviewDecision(ruleExpert(), "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	result := ruleStep(t, s, "draft", "validate_rule")
	if got := result["detail"].(map[string]any); got["matched"] != 3 || got["preview"] != "$14,600.00" {
		t.Fatal(result)
	}
	ruleStep(t, s, "validated", "endorse_rule")
	publish := currentRule(t, s, "endorsed").command("publish_rule")
	if _, err := s.reviewDecision(ctx, "", publish); !errors.Is(err, errReviewAccess) {
		t.Fatal(err)
	}
	conflict := shareDecision(t, s, completedDecision(t, s, "requester-c", ruleMRR, 0))
	if x := currentRule(t, s, "conflict"); len(x.actions) != 0 || !slices.Equal(x.evidence.counts, []int{1, 3}) {
		t.Fatal(x)
	}
	if _, err := s.reviewDecision(ruleExpert(), "", publish); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	for _, q := range []humanReview{conflict, b} {
		if _, err := s.reviewDecision(metricMember(q.Owner, "org"), "", reviewCommand{ID: q.ID, Version: q.Version, Action: "keep_case"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.reviewDecision(ruleExpert(), "", publish); !errors.Is(err, errReviewAccess) {
		t.Fatal(err)
	}
}

func TestReviewRuleGuidance(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	const question = "Which customers should we follow up with?"
	a := shareDecision(t, s, completedDecision(t, s, "a", question, 0))
	shareDecision(t, s, completedDecision(t, s, "b", question, 0))
	ruleStep(t, s, "suggested", "dismiss_rule")
	ruleStep(t, s, "dismissed", "reopen_rule")
	ruleStep(t, s, "suggested", "draft_rule")
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	ruleStep(t, s, "endorsed", "publish_rule")
	a.Status = reviewWaiting
	reviewer := metricMember("r", "org", "Finance", "Finance leads")
	if got := s.publishedGuidance(reviewer, a); got != a.Answer {
		t.Fatal(got)
	}
	if got := s.publishedGuidance(metricMember("r", "org", "Finance leads"), a); got != "" {
		t.Fatal(got)
	}
	other := a
	other.Context = "different situation"
	if got := s.publishedGuidance(reviewer, other); got != "" {
		t.Fatal(got)
	}
	other = a
	other.Options = []string{a.Options[1], a.Options[0]}
	if got := s.publishedGuidance(reviewer, other); got != "" {
		t.Fatal(got)
	}
	if _, err := s.reviewDecision(metricMember("a", "org"), "", reviewCommand{ID: a.ID, Version: a.Version, Action: "keep_case"}); err != nil {
		t.Fatal(err)
	}
	s.conf().ReviewRoutes[0].RequesterGroup = "Other"
	if rows, err := s.ruleRows(ruleExpert(), "", ""); err != nil || len(rows) != 0 {
		t.Fatal("old publication leaked across route change", rows, err)
	}
	s.conf().ReviewRoutes[0].RequesterGroup = ""
	ruleStep(t, s, "published", "withdraw_rule")
	if got := s.publishedGuidance(reviewer, a); got != "" {
		t.Fatal(got)
	}
}

func exerciseRulePublication(t *testing.T, live bool) {
	t.Helper()
	s, db, _ := newMetricServiceWithConfig(t, func(c *Config) {
		if live {
			liveReviewConfig(c)
		}
		ruleConfig(c)
	})
	for _, owner := range []string{"one", "two"} {
		shareDecision(t, s, completedDecision(t, s, owner, ruleMRR, 1))
	}
	cmd := currentRule(t, s, "suggested").command("draft_rule")
	if live {
		start := time.Now()
		res := ruleStep(t, s, "suggested", "assist_rule")
		cmd.Value = stringMapValue(res["detail"].(map[string]any), "draft")
		t.Logf("expert draft %q in %s", cmd.Value, time.Since(start))
		if !strings.Contains(strings.ToLower(cmd.Value), "active") || !strings.Contains(cmd.Value, "?") || strings.Contains(cmd.Value, "private") {
			t.Fatal(cmd.Value)
		}
	}
	if _, err := s.reviewDecision(ruleExpert(), "", cmd); err != nil {
		t.Fatal(err)
	}
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	peer := metricMember("peer", "org", "Finance")
	ask := func() string {
		r, _ := s.answerPersonalMetric(peer, gjagent.Request{Instruction: "What is our MRR?"})
		return r.Answer
	}
	if strings.Contains(ask(), "14,600") {
		t.Fatal("endorsement published early")
	}
	ruleStep(t, s, "endorsed", "publish_rule")
	currentRule(t, s, "published")
	if got := ask(); !strings.Contains(got, "14,600") {
		t.Fatal(got)
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=1742000 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if got := ask(); !strings.Contains(got, "17,420") {
		t.Fatal(got)
	}
}

func TestReviewRuleMetricPublication(t *testing.T) { exerciseRulePublication(t, false) }

func TestReviewRuleReplacesDefaultAndRollsBack(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	initial := suggestForReview(t, s, "Finance", "subscriptions", "sum mrr_cents on subscriptions where status = past_due")
	old := publishTestMetric(t, s, ruleExpert(), initial, "")
	for _, owner := range []string{"a", "b"} {
		shareDecision(t, s, completedDecision(t, s, owner, "Which subscriptions count toward MRR?", 1))
	}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return nil, errors.New("offline") }
	if _, err := s.reviewDecision(ruleExpert(), "", currentRule(t, s, "suggested").command("assist_rule")); err == nil {
		t.Fatal("offline assistance succeeded")
	}
	ruleStep(t, s, "suggested", "draft_rule")
	result := ruleStep(t, s, "draft", "validate_rule")
	d := result["detail"].(map[string]any)
	if d["prior"] != "$5,200.00" || d["preview"] != "$14,600.00" || result["version"] != currentRule(t, s, "validated").version {
		t.Fatal(result)
	}
	if got := reviewGraph(t, s, ruleExpert(), ruleQueue, nil); strings.Contains(got, "14,600") {
		t.Fatal("private preview stored", got)
	}
	ruleStep(t, s, "validated", "endorse_rule")
	result = ruleStep(t, s, "endorsed", "publish_rule")
	if result["version"] != currentRule(t, s, "published").version {
		t.Fatal("returned version does not match persisted publication")
	}
	pubs, err := s.metricPublications(ruleExpert(), "", []string{"Finance"}, "")
	if err != nil || len(pubs) != 1 || pubs[0].Previous == nil || pubs[0].Previous.Revision.ID != old["id"] {
		t.Fatal(pubs, err)
	}
	publicationStep(t, s, ruleExpert(), "Finance", "rollback", old["id"], pubs[0].version)
	currentRule(t, s, "suggested")
}

func TestReviewRuleStaleSupportAndCompetingDraft(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	for _, owner := range []string{"a", "b"} {
		shareDecision(t, s, completedDecision(t, s, owner, ruleMRR, 1))
	}
	ruleStep(t, s, "suggested", "draft_rule")
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	old := currentRule(t, s, "endorsed").command("publish_rule")
	shareDecision(t, s, completedDecision(t, s, "c", ruleMRR, 1))
	if _, err := s.reviewDecision(ruleExpert(), "", old); !errors.Is(err, errReviewStale) {
		t.Fatal("new support accepted on an old tab", err)
	}
	currentRule(t, s, "suggested")
	for _, owner := range []string{"a", "b"} {
		shareDecision(t, s, completedDecision(t, s, owner, "For monthly recurring revenue, compare total mrr_cents", 1))
	}
	items, err := s.ruleItems(ruleExpert(), "", "")
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	var other ruleItem
	for _, x := range items {
		if x.status == "pending_definition" {
			other = x
		}
	}
	if !slices.Equal(other.actions, []string{"replace_draft"}) {
		t.Fatal("missing explicit replacement", items)
	}
	if _, err := s.reviewDecision(ruleExpert(), "", other.command("replace_draft")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ruleExpert(), "", old); !errors.Is(err, errReviewStale) {
		t.Fatal("stale competing publication", err)
	}
}

func TestDecisionMemoryExcludesPrivateContextAndOneOffs(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	a := metricMember("a", "org", "Finance")
	q := completedDecision(t, s, "a", ruleMRR, 1)
	for _, change := range []func(*humanReview){
		func(q *humanReview) { q.Context = "private" }, func(q *humanReview) { q.ServicePin = "service" },
		func(q *humanReview) { q.Answer = "free text" }, func(q *humanReview) { q.Decider = q.Owner },
		func(q *humanReview) { q.Status = reviewReady },
	} {
		other := q
		change(&other)
		if len(s.decisionActions(a, other)) != 0 {
			t.Fatal("shared ineligible decision", other)
		}
	}
	if len(s.decisionActions(metricMember(q.Owner, "org", "Sales"), q)) != 0 {
		t.Fatal("missing verified team")
	}
	if _, err := s.reviewDecision(a, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "keep_case"}); err != nil {
		t.Fatal(err)
	}
	stored, _ := s.loadReview(a, q.ID)
	if !stored.CaseOnly || stored.RuleShare != "" || !slices.Equal(s.decisionActions(a, *stored), []string{"reconsider"}) {
		t.Fatal(stored)
	}
	if _, err := s.reviewDecision(a, "", reviewCommand{ID: q.ID, Version: stored.Version, Action: "reconsider"}); err != nil {
		t.Fatal(err)
	}
	stored, _ = s.loadReview(a, q.ID)
	if stored.CaseOnly || stored.RuleShare != "" {
		t.Fatal("reconsider shared without consent")
	}
}

func TestDecisionMemorySaaSOpsConfig(t *testing.T) {
	c, err := ReadInConfig("../examples/saas-ops/agentic.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateReviewRoutes(c.ReviewRoutes); err != nil {
		t.Fatal(err)
	}
	if !c.Memory.Enabled || !slices.ContainsFunc(c.ReviewRoutes, func(r ReviewRoute) bool { return r.Name == "Finance" && r.RuleTeam == "Finance" }) ||
		!slices.ContainsFunc(c.Memory.MetricPublishers, func(p MetricPublisherConfig) bool { return p.Team == "Finance" && p.Group == "Accountants" }) {
		t.Fatal("missing Finance rule settings")
	}
	if len(c.Memory.OrganizationMetrics) != 1 || c.Memory.OrganizationMetrics[0].Name != "MRR" ||
		!slices.Equal(c.Memory.OrganizationMetrics[0].Teams, []string{"Finance", "Sales"}) {
		t.Fatal("missing MRR agreement settings")
	}
	if validateReviewRoutes([]ReviewRoute{{Name: "R", Group: "Team", RuleTeam: " invalid "}}) == nil {
		t.Fatal("invalid rule team")
	}
}

// A question can move between advisory and executable answers as the
// supporting cases change. Published guidance must remain withdrawable
// through the guidance store before a calculation can take its place.
func TestReviewRuleGuidanceToMetric(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	var original []humanReview
	for _, owner := range []string{"one", "two"} {
		original = append(original, shareDecision(t, s, completedDecision(t, s, owner, ruleMRR, 0)))
	}
	ruleStep(t, s, "suggested", "draft_rule")
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	ruleStep(t, s, "endorsed", "publish_rule")
	for _, q := range original {
		if _, err := s.reviewDecision(metricMember(q.Owner, "org", "Finance"), "", reviewCommand{ID: q.ID, Version: q.Version, Action: "keep_case"}); err != nil {
			t.Fatal(err)
		}
		shareDecision(t, s, completedDecision(t, s, q.Owner, ruleMRR, 1))
	}
	x := currentRule(t, s, "published")
	d := x.row()["detail"].(map[string]any)
	if d["answer"] != original[0].Answer || d["calculation"] != nil || d["disagreement"] != true {
		t.Fatal("published guidance was mixed with a new calculation", d)
	}
	ruleStep(t, s, "published", "withdraw_rule")
	reviewer := metricMember("r", "org", "Finance", "Finance leads")
	if got := s.publishedGuidance(reviewer, original[0]); got != "" {
		t.Fatal("guidance still active", got)
	}
	if x := currentRule(t, s, "suggested"); x.evidence.metric == nil {
		t.Fatal("missing new metric")
	}
	ruleStep(t, s, "suggested", "draft_rule")
	result := ruleStep(t, s, "draft", "validate_rule")
	if result["version"] != currentRule(t, s, "validated").version {
		t.Fatal("version from old guidance leaked into validation")
	}
}

func TestReviewRuleConflictingEvidenceClearsValidation(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, ruleConfig)
	const question = "Which subscriptions should the team call first?"
	for _, owner := range []string{"a", "b"} {
		shareDecision(t, s, completedDecision(t, s, owner, question, 0))
	}
	ruleStep(t, s, "suggested", "draft_rule")
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	shareDecision(t, s, completedDecision(t, s, "c", question, 1))
	x := currentRule(t, s, "conflict")
	d := x.row()["detail"].(map[string]any)
	if d["validated_at"] != "" || d["endorsed_by"] != "" || len(x.actions) > 0 {
		t.Fatal("conflicting cases show an old endorsement", d)
	}
}

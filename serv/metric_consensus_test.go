package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

const consensusList = `query ($kind:String!) {gj_review(where:{kind:{eq:$kind}}){id title version status actions detail}}`

func consensusConfig(c *Config) {
	teamMetricConfig(c)
	c.Memory.OrganizationMetrics = []OrganizationMetricConfig{{Name: "MRR", Teams: []string{"Finance", "Sales"}}}
}

func orgPublisher(t *testing.T, s *graphjinService, team string) context.Context {
	if team == "Operations" {
		return scopedMetricMember(t, s, "ops-editor", "org", "Operations", "Ops leads")
	}
	if team == "Finance" {
		return scopedMetricMember(t, s, "fin-editor", "org", "Finance", "Accountants")
	}
	return scopedMetricMember(t, s, "sales-editor", "org", "Sales", "Sales leads")
}

// Exercise the normal independent contribution, suggestion and publishing
// path, using separate people on each team.
func orgTeamDefault(t *testing.T, s *graphjinService, team, formula string) map[string]string {
	t.Helper()
	for _, suffix := range []string{"1", "2"} {
		contributeMetric(t, s, scopedMetricMember(t, s, team+suffix, "org", team), team, formula)
	}
	ctx := orgPublisher(t, s, team)
	items, err := s.metricSuggestions(ctx, "", metricBook{}, "")
	if err != nil || len(items) != 1 {
		t.Fatalf("missing %s suggestion %+v %v", team, items, err)
	}
	return publishTestMetric(t, s, ctx, items[0], "")
}

func consensusFor(t *testing.T, s *graphjinService, team, expected string) consensusReview {
	t.Helper()
	rows, err := s.consensusReviews(orgPublisher(t, s, team), "", "")
	if err != nil || len(rows) != 1 || rows[0].item.status != expected {
		t.Fatalf("want %s for %s got %+v %v", expected, team, rows, err)
	}
	return rows[0]
}
func (r consensusReview) command(action string) reviewCommand {
	return reviewCommand{ID: r.id, Version: r.item.version, Action: action}
}
func consensusStep(t *testing.T, s *graphjinService, team, status, action string) map[string]any {
	t.Helper()
	r := consensusFor(t, s, team, status)
	out, err := s.reviewDecision(orgPublisher(t, s, team), "", r.command(action))
	if err != nil {
		t.Fatalf("%s %s: %v (%v)", team, action, err, r.actions)
	}
	return out
}
func publishOrganization(t *testing.T, s *graphjinService) {
	t.Helper()
	consensusStep(t, s, "Finance", "proposed", "endorse_organization")
	consensusStep(t, s, "Sales", "proposed", "endorse_organization")
	consensusStep(t, s, "Finance", "ready", "publish_organization")
}

func TestOrganizationMetricLifecycle(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, func(c *Config) {
		consensusConfig(c)
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	})
	peer := scopedMetricMember(t, s, "outsider", "org")
	ask := func(ctx context.Context, ns string) gjagent.Response {
		t.Helper()
		if member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok {
			ctx = s.attachWorkspacePolicy(ctx, member)
		}
		r, _ := s.answerPersonalMetric(ctx, gjagent.Request{Namespace: ns, Instruction: "What's our MRR?"})
		return r
	}
	finance := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	if r := consensusFor(t, s, "Finance", "waiting"); len(r.actions) != 0 {
		t.Fatal(r)
	}
	orgTeamDefault(t, s, "Sales", activeMetricFormula)
	r := consensusFor(t, s, "Finance", "proposed")
	out := reviewGraph(t, s, orgPublisher(t, s, "Finance"), consensusList, map[string]any{"kind": "consensus"})
	if !strings.Contains(out, r.id) || !strings.Contains(out, "endorse_organization") || strings.Contains(out, "1460000 cents") {
		t.Fatal(out)
	}
	for _, ctx := range []context.Context{peer, contextWithUserRole(peer, "admin"), scopedMetricMember(t, s, "x", "org", "Accountants"), scopedMetricMember(t, s, "x", "org", "Finance"), orgPublisher(t, s, "Sales"), scopedMetricMember(t, s, "x", "elsewhere", "Finance", "Accountants"), withAgentCaller(orgPublisher(t, s, "Finance"))} {
		if _, err := s.reviewDecision(ctx, "", r.command("endorse_organization")); !errors.Is(err, errReviewAccess) {
			t.Fatalf("unauthorized vote %v", err)
		}
	}
	if _, err := s.reviewDecision(orgPublisher(t, s, "Finance"), "", r.command("publish_organization")); !errors.Is(err, errReviewAccess) {
		t.Fatal("published without all votes", err)
	}
	got := reviewGraph(t, s, orgPublisher(t, s, "Finance"), reviewChangeQuery, map[string]any{"id": r.id, "input": map[string]any{"action": "validate_organization", "expected_version": r.item.version}})
	if !strings.Contains(got, "1460000 cents") {
		t.Fatal(got)
	}
	oldSales := consensusFor(t, s, "Sales", "proposed").command("endorse_organization")
	got = reviewGraph(t, s, orgPublisher(t, s, "Finance"), reviewChangeQuery, map[string]any{"id": r.id, "input": map[string]any{"action": "endorse_organization", "expected_version": r.item.version}})
	if !strings.Contains(got, "proposed") {
		t.Fatal(got)
	}
	if _, err := s.reviewDecision(orgPublisher(t, s, "Sales"), "", oldSales); !errors.Is(err, errReviewStale) {
		t.Fatal("stale vote", err)
	}
	same := scopedMetricMember(t, s, "fin-editor", "org", "Finance", "Accountants", "Sales", "Sales leads")
	sales := consensusFor(t, s, "Sales", "proposed")
	if _, err := s.reviewDecision(same, "", sales.command("endorse_organization")); !errors.Is(err, errReviewAccess) {
		t.Fatal("one person cast two votes", err)
	}
	consensusStep(t, s, "Sales", "proposed", "endorse_organization")
	if got := ask(peer, ""); got.Answer != "" {
		t.Fatal("agreement published early", got)
	}
	stale := consensusFor(t, s, "Sales", "ready").command("publish_organization")
	consensusStep(t, s, "Finance", "ready", "retract_endorsement")
	if _, err := s.reviewDecision(orgPublisher(t, s, "Sales"), "", stale); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	consensusStep(t, s, "Finance", "proposed", "endorse_organization")
	consensusStep(t, s, "Sales", "ready", "publish_organization")
	if got := ask(peer, ""); !strings.Contains(got.Answer, "1460000 cents") || mapFromAny(got.Evidence)["organization_metric"] == nil {
		t.Fatal(got)
	}
	if got := ask(orgPublisher(t, s, "Finance"), ""); mapFromAny(got.Evidence)["team_metric"] == nil {
		t.Fatal(got)
	}
	for _, got := range []gjagent.Response{ask(scopedMetricMember(t, s, "x", "other"), ""), ask(peer, "other")} {
		if got.Answer != "" {
			t.Fatal("escaped tenant", got)
		}
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=1700000 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if got := ask(peer, ""); !strings.Contains(got.Answer, "1700000 cents") {
		t.Fatal(got)
	}
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", routeAgentMetrics, nil)
	claims := jwt.MapClaims{"sub": "outsider", "account_id": "org"}
	accountID := seedAccountMemberFixture(t, s, verifiedSourceModeContext(t, s, claims))
	claims["account_id"] = strconv.FormatInt(accountID, 10)
	req = req.WithContext(context.WithValue(req.Context(), workspaceRequestedKey{}, accountID))
	req.Header.Set("Authorization", "Bearer "+signSourceModeJWT(t, claims))
	w := httptest.NewRecorder()
	hs.AgentMetrics(ah, nil).ServeHTTP(w, req)
	var data map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(anySliceFrom(data["organization_defaults"])) != 1 || strings.Contains(w.Body.String(), "fin-editor") || strings.Contains(w.Body.String(), "1700000 cents") {
		t.Fatal(w.Code, w.Body.String())
	}
	rev := consensusFor(t, s, "Finance", "published").item.state.Published
	peer = s.attachWorkspacePolicy(peer, peer.Value(workspaceContextKey{}).(workspaceMembership))
	if v, err := s.metricCommand(peer, "", metricCommand{Action: "check_organization", ID: rev.ID}); err != nil || v.(map[string]string)["verdict"] != "passed" {
		t.Fatal(v, err)
	}
	if _, _, err := s.learnMetric(peer, "", "MRR", "sum mrr_cents on accounts"); err != nil {
		t.Fatal(err)
	}
	if got := ask(peer, ""); mapFromAny(got.Evidence)["personal_metric"] == nil {
		t.Fatal(got)
	}
	staleWithdrawal := consensusFor(t, s, "Finance", "published").command("withdraw_organization")
	stopped := publicationStep(t, s, orgPublisher(t, s, "Finance"), "Finance", "unpublish", finance["id"], finance["version"])
	if got := ask(scopedMetricMember(t, s, "new", "org"), ""); got.Answer != "" {
		t.Fatal("withdrawn source still in use", got)
	}
	if _, err := s.metricCommand(peer, "", metricCommand{Action: "check_organization", ID: rev.ID}); !errors.Is(err, errPublicationChanged) {
		t.Fatal(err)
	}
	x := consensusFor(t, s, "Sales", "waiting")
	if len(x.item.state.Votes) > 0 {
		t.Fatal("stale votes", x)
	}
	// Restoring an identical calculation creates a new revision. Experts
	// must agree on that revision before it can be used again.
	publicationStep(t, s, orgPublisher(t, s, "Finance"), "Finance", "rollback", finance["id"], stopped["version"])
	if _, err := s.reviewDecision(orgPublisher(t, s, "Finance"), "", staleWithdrawal); !errors.Is(err, errReviewStale) {
		t.Fatal("old publication was actionable", err)
	}
	if got := ask(scopedMetricMember(t, s, "new", "org"), ""); got.Answer != "" {
		t.Fatal("restoring a team revision restored organization approval", got)
	}
	if out := reviewGraph(t, s, orgPublisher(t, s, "Sales"), consensusList, map[string]any{"kind": "consensus"}); !strings.Contains(out, `"paused":true`) {
		t.Fatal(out)
	}
	publishOrganization(t, s)
	if got := ask(scopedMetricMember(t, s, "new", "org"), ""); !strings.Contains(got.Answer, "1700000 cents") {
		t.Fatal(got)
	}
}

func TestOrganizationMetricAccess(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, consensusConfig)
	for _, team := range []string{"Finance", "Sales"} {
		orgTeamDefault(t, s, team, "sum mrr_cents on accounts where status = active")
	}
	r := consensusFor(t, s, "Finance", "proposed")
	limited := contextWithUserRole(orgPublisher(t, s, "Finance"), "limited")
	if rows, err := s.consensusReviews(limited, "", ""); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := s.reviewDecision(limited, "", r.command("endorse_organization")); !errors.Is(err, errReviewAccess) {
		t.Fatal(err)
	}
	forged := r.command("endorse_organization")
	forged.Value = "sum mrr_cents on subscriptions"
	if _, err := s.reviewDecision(orgPublisher(t, s, "Finance"), "", forged); !errors.Is(err, errReviewInput) {
		t.Fatal(err)
	}
	publishOrganization(t, s)
	reader := contextWithUserRole(metricMember("reader", "org"), "limited")
	resp, ok := s.answerPersonalMetric(reader, gjagent.Request{Instruction: "MRR"})
	if !ok || resp.Status != gjagent.StatusBlocked || strings.Contains(resp.Answer, "accounts") || resp.Data != nil {
		t.Fatal(resp)
	}
	rev := consensusFor(t, s, "Finance", "published").item.state.Published
	if _, err := s.metricCommand(reader, "", metricCommand{Action: "check_organization", ID: rev.ID}); !errors.Is(err, errPublicationChanged) {
		t.Fatal(err)
	}
	// Revoked data access must not keep an obsolete calculation online.
	view := reviewGraph(t, s, limited, consensusList, map[string]any{"kind": "consensus"})
	if strings.Contains(view, "accounts") || strings.Contains(view, "validate_organization") || !strings.Contains(view, "withdraw_organization") {
		t.Fatal(view)
	}
	if _, err := s.reviewDecision(limited, "", consensusFor(t, s, "Finance", "published").command("withdraw_organization")); err != nil {
		t.Fatal(err)
	}
	consensusFor(t, s, "Sales", "proposed")
}

func TestOrganizationMetricDisagreement(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, consensusConfig)
	orgTeamDefault(t, s, "Finance", activeMetricFormula)
	// Same total today, different table. Neither the amount nor the
	// acronym authorizes combining these rules.
	orgTeamDefault(t, s, "Sales", "sum mrr_cents on accounts where status = active")
	if x := consensusFor(t, s, "Finance", "conflict"); len(x.actions) != 0 {
		t.Fatal(x)
	}
	if got := reviewGraph(t, s, orgPublisher(t, s, "Finance"), consensusList, map[string]any{"kind": "consensus"}); strings.Contains(got, "accounts") || strings.Contains(got, "1460000 cents") {
		t.Fatal(got)
	}
}

func TestOrganizationMetricWithdrawalAndReapproval(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		consensusConfig(c)
		c.Memory.MetricPublishers = append(c.Memory.MetricPublishers, MetricPublisherConfig{Team: "Operations", Group: "Ops leads"})
	})
	for _, team := range []string{"Finance", "Sales"} {
		orgTeamDefault(t, s, team, activeMetricFormula)
	}
	orgTeamDefault(t, s, "Operations", "sum mrr_cents on subscriptions where status = past_due")
	publishOrganization(t, s)
	ask := func(ctx context.Context, question string) gjagent.Response {
		r, _ := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: question})
		return r
	}
	both := metricMember("reader", "org", "Finance", "Operations")
	if got := ask(both, "MRR"); got.Status != gjagent.StatusNeedsClarification || len(mapFromAny(got.Evidence)["metric_choices"].([]map[string]string)) != 2 {
		t.Fatal(got)
	}
	if got := ask(both, "MRR for Operations"); !strings.Contains(got.Answer, "520000 cents") {
		t.Fatal(got)
	}
	if got := ask(metricMember("reader", "org", "Other"), "MRR for Other"); got.Status != gjagent.StatusNeedsClarification || strings.Contains(got.Answer, "$") {
		t.Fatal("explicit team fell through", got)
	}
	s.conf().Memory.MetricPublishers[1].Group = "New Sales experts"
	if got := ask(metricMember("visitor", "org"), "MRR"); got.Answer != "" {
		t.Fatal("changed publisher policy", got)
	}
	s.conf().Memory.MetricPublishers[1].Group = "Sales leads"
	consensusStep(t, s, "Sales", "published", "withdraw_organization")
	if got := ask(metricMember("visitor", "org"), "MRR"); got.Answer != "" {
		t.Fatal(got)
	}
	if got := ask(orgPublisher(t, s, "Finance"), "MRR"); !strings.Contains(got.Answer, "1460000 cents") {
		t.Fatal("team default lost", got)
	}
	if len(consensusFor(t, s, "Finance", "proposed").item.state.Votes) > 0 {
		t.Fatal("votes retained")
	}
}

func TestOrganizationMetricConcurrentEndorsements(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, consensusConfig)
	// Both reviewers read while one commits. Use the installation store's
	// WAL mode so SQLite can serve the competing read during the commit.
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	for _, team := range []string{"Finance", "Sales"} {
		orgTeamDefault(t, s, team, activeMetricFormula)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, team := range []string{"Finance", "Sales"} {
		r := consensusFor(t, s, team, "proposed")
		go func() {
			<-start
			_, err := s.reviewDecision(orgPublisher(t, s, r.team), "", r.command("endorse_organization"))
			results <- err
		}()
	}
	close(start)
	accepted := 0
	for range 2 {
		err := <-results
		if err == nil {
			accepted++
		} else if !errors.Is(err, errReviewStale) && !errors.Is(err, errPublicationChanged) {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d endorsements for one version", accepted)
	}
	x := consensusFor(t, s, "Finance", "proposed").item
	if len(x.state.Votes) != 1 {
		t.Fatal(x.state)
	}
	remaining := "Finance"
	if x.approved(remaining) {
		remaining = "Sales"
	}
	consensusStep(t, s, remaining, "proposed", "endorse_organization")
	consensusFor(t, s, "Finance", "ready")
}

func TestOrganizationMetricConfig(t *testing.T) {
	const base = "memory:\n  metric_publishers: [{team: Finance, group: Accountants}, {team: Sales, group: Editors}]\n  organization_metrics: "
	for _, bad := range []string{"[{name: MRR, teams: [Finance]}]", "[{name: MRR, teams: [Finance, Finance]}]", "[{name: MRR, teams: [Finance, Other]}]", "[{name: monthly recurring revenue, teams: [Finance, Sales]}, {name: MRR, teams: [Sales, Finance]}]"} {
		if _, err := NewConfig(base+bad+"\n", "yaml"); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	c, err := NewConfig(base+"[{name: MRR, teams: [Sales, Finance]}]\n", "yaml")
	if err != nil || len(c.Memory.OrganizationMetrics) != 1 {
		t.Fatal(err)
	}
}

// A decision-backed Finance rule and a Sales community suggestion should
// produce compatible defaults without sharing the private source cases.
func mixedOrganizationDefaults(t *testing.T, s *graphjinService) {
	t.Helper()
	for _, owner := range []string{"one", "two"} {
		shareDecision(t, s, completedDecision(t, s, owner, "Which subscriptions count toward MRR?", 1))
	}
	orgTeamDefault(t, s, "Sales", activeMetricFormula)
	ruleStep(t, s, "suggested", "draft_rule")
	ruleStep(t, s, "draft", "validate_rule")
	ruleStep(t, s, "validated", "endorse_rule")
	consensusFor(t, s, "Sales", "waiting")
	ruleStep(t, s, "endorsed", "publish_rule")
	consensusFor(t, s, "Sales", "proposed")
}

func TestOrganizationMetricFromDecisionsAndSuggestions(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) { ruleConfig(c); consensusConfig(c) })
	mixedOrganizationDefaults(t, s)
	out := reviewGraph(t, s, orgPublisher(t, s, "Sales"), consensusList, map[string]any{"kind": "consensus"})
	if strings.Contains(out, "private") || strings.Contains(out, "Which subscriptions") || !strings.Contains(out, "mrr_cents") {
		t.Fatal(out)
	}
	publishOrganization(t, s)
	reader := metricMember("new", "org")
	resp, ok := s.answerPersonalMetric(reader, gjagent.Request{Instruction: "MRR"})
	if !ok || !strings.Contains(resp.Answer, "1460000 cents using the organization default") {
		t.Fatal(resp)
	}
}

func TestLiveReviewOrganizationConsensus(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("run scripts/agent-review-eval.sh")
	}
	s, db, _ := newMetricServiceWithConfig(t, func(c *Config) { liveReviewConfig(c); ruleConfig(c); consensusConfig(c) })
	mixedOrganizationDefaults(t, s)
	res := consensusStep(t, s, "Finance", "proposed", "assist_organization")
	note := stringMapValue(mapFromAny(res["detail"]), "draft")
	t.Logf("model=%s selector=%s expert brief=%q", os.Getenv("GJ_REVIEW_MODEL"), os.Getenv("GJ_AGENT_SELECTION_MODEL"), note)
	if !strings.Contains(strings.ToLower(note), "active") || !strings.Contains(note, "?") || strings.Contains(note, "fin-editor") || strings.Contains(note, "1460000 cents") {
		t.Fatal(note)
	}
	if x := consensusFor(t, s, "Finance", "proposed"); len(x.item.state.Votes) != 0 {
		t.Fatal("model voted")
	}
	publishOrganization(t, s)
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=1875000 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	peer := metricMember("new", "org")
	got, ok := s.answerPersonalMetric(peer, gjagent.Request{Instruction: "What's our MRR?"})
	if !ok || !strings.Contains(got.Answer, "1875000 cents") || mapFromAny(got.Evidence)["organization_metric"] == nil {
		t.Fatal(got)
	}
}

// The organization fallback must survive a restart and still respect a
// one-turn team request when no local definition has been published.
func TestOrganizationMetricThreadAfterRestart(t *testing.T) {
	dsn := "file:" + t.TempDir() + "/organization.db"
	s, db := openMetricStore(t, dsn, `CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, mrr_cents INTEGER, status TEXT);
		INSERT INTO subscriptions VALUES (1,100,'active'),(2,400,'past_due');`)
	consensusConfig(s.conf())
	for _, team := range []string{"Finance", "Sales"} {
		orgTeamDefault(t, s, team, activeMetricFormula)
	}
	publishOrganization(t, s)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, _ = openMetricStore(t, dsn, "UPDATE subscriptions SET mrr_cents=250 WHERE id=1")
	consensusConfig(s.conf())
	reader := metricMember("reader", "org", "Support")
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "general agent"}})
	thread, err := s.createThread(reader, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(text string) threadAgentResponse {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": text})
		w := postThreadTurn(t, hs, reader, string(body), false)
		var r threadAgentResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return r
	}
	if r := ask("What's our MRR?"); !strings.Contains(r.Answer, "250 cents using the organization default") || mapFromAny(r.Evidence)["organization_metric"] == nil {
		t.Fatal("missing organization answer after restart", r)
	}
	if r := ask("MRR for Support"); r.Status != gjagent.StatusNeedsClarification || strings.Contains(r.Answer, "$") {
		t.Fatal("missing team default handed to the general agent", r)
	}
	if r := ask("Show open orders for Support"); r.Answer != "general agent" {
		t.Fatal("unrelated question was intercepted", r)
	}
}

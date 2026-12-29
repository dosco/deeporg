package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func teamMetricConfig(c *Config) {
	c.Memory.MetricSuggestionThreshold = 2
	c.Memory.MetricPublishers = []MetricPublisherConfig{{Team: "Finance", Group: "Accountants"}, {Team: "Sales", Group: "Sales leads"}}
}

func suggestForReview(t *testing.T, s *graphjinService, team, name, formula string) metricSuggestion {
	t.Helper()
	for _, suffix := range []string{"a", "b"} {
		contributeMetric(t, s, scopedMetricMember(t, s, name+suffix, "org", team), team, formula)
	}
	options, err := s.metricSuggestions(scopedMetricMember(t, s, "reader", "org", team), "", metricBook{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, option := range options {
		if strings.HasPrefix(option.Calculation, "sum of mrr_cents on "+name) {
			return option
		}
	}
	t.Fatalf("missing suggestion: %+v", options)
	return metricSuggestion{}
}

func publicationStep(t *testing.T, s *graphjinService, ctx context.Context, team, action, id, version string) map[string]string {
	t.Helper()
	result, err := s.metricCommand(ctx, "", metricCommand{Action: action, Team: team, ID: id, Version: version})
	if err != nil {
		t.Fatalf("%s %s: %v", team, action, err)
	}
	return result.(map[string]string)
}

func publishTestMetric(t *testing.T, s *graphjinService, ctx context.Context, item metricSuggestion, version string) map[string]string {
	t.Helper()
	pending := publicationStep(t, s, ctx, item.Team, "endorse", item.ID, version)
	return publicationStep(t, s, ctx, item.Team, "publish", pending["id"], pending["version"])
}

func TestTeamMetricPublicationLifecycle(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, teamMetricConfig)
	finance := metricMember("editor", "org", "Finance", "Accountants")
	reader := metricMember("reader", "org", "Finance")
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	// A reviewer with a conflicting personal definition must still be able to review.
	if _, _, err := s.learnMetric(finance, "", "MRR", "sum mrr_cents on accounts"); err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context, text string) gjagent.Response {
		t.Helper()
		r, ok := s.answerPersonalMetric(ctx, gjagent.Request{Instruction: text})
		if !ok {
			t.Fatalf("no answer for %q", text)
		}
		return r
	}
	if !slices.Equal(s.metricTeams(finance), []string{"Finance"}) {
		t.Fatal("publisher group became a team")
	}
	if got := publicationStep(t, s, finance, "Finance", "preview_review", item.ID, ""); got["preview"] != "1460000 cents" {
		t.Fatal(got)
	}
	pending := publicationStep(t, s, finance, "Finance", "endorse", item.ID, "")
	preview := metricCommand{Action: "preview_review", ID: item.ID, Team: "Finance"}
	if _, err := s.metricCommand(finance, "", preview); !errors.Is(err, errPublicationChanged) {
		t.Fatal("preview accepted an outdated review", err)
	}
	publicationStep(t, s, finance, "Finance", "preview_review", item.ID, pending["version"])
	if r := ask(reader, "MRR"); r.Status != gjagent.StatusNeedsClarification || strings.Contains(r.Answer, "14,600") {
		t.Fatal(r)
	}
	publish := metricCommand{Action: "publish", ID: pending["id"], Version: pending["version"], Team: "Finance"}
	for _, ctx := range []context.Context{reader, contextWithUserRole(reader, "admin"), metricMember("no-team", "org", "Accountants"), metricMember("wrong", "org", "Finance", "Sales leads")} {
		if _, err := s.metricCommand(ctx, "", publish); !errors.Is(err, errMetricDisabled) {
			t.Fatalf("published without authority: %v", err)
		}
	}
	if _, err := s.metricCommand(finance, "another", publish); !errors.Is(err, errPublicationChanged) {
		t.Fatal("namespace", err)
	}
	if _, err := s.metricCommand(metricMember("editor", "another", "Finance", "Accountants"), "", publish); !errors.Is(err, errPublicationChanged) {
		t.Fatal("account", err)
	}
	s.conf().Agent.ReadOnly = true
	if _, err := s.metricCommand(finance, "", publish); !errors.Is(err, errMetricDisabled) {
		t.Fatal("read only", err)
	}
	s.conf().Agent.ReadOnly = false
	v1 := publicationStep(t, s, metricMember("second", "org", "Finance", "Accountants"), "Finance", "publish", pending["id"], pending["version"])
	if _, err := s.metricCommand(finance, "", publish); !errors.Is(err, errPublicationChanged) {
		t.Fatal("replayed approval", err)
	}
	if r := ask(reader, "What's our MRR?"); r.Status != gjagent.StatusAnswered || !strings.Contains(r.Answer, "1460000 cents using the Finance team default") || mapFromAny(mapFromAny(r.Evidence)["team_metric"])["revision"] != v1["id"] {
		t.Fatal(r)
	}
	if r := ask(finance, "MRR"); !strings.Contains(r.Answer, "1980000 cents using your personal") {
		t.Fatal(r)
	}
	if r := ask(finance, "What is MRR for Finance?"); !strings.Contains(r.Answer, "1460000 cents using the Finance") {
		t.Fatal(r)
	}
	if b, err := s.metricBook(reader, ""); err != nil || len(b.Active) != 0 {
		t.Fatal("default saved as personal", b, err)
	}
	if got := publicationStep(t, s, reader, "Finance", "check_default", v1["id"], ""); got["verdict"] != "passed" {
		t.Fatal(got)
	}
	if _, ok := s.answerPersonalMetric(metricMember("reader", "org", "Sales"), gjagent.Request{Instruction: "MRR"}); ok {
		t.Fatal("default crossed team boundary")
	}
	alt := suggestForReview(t, s, "Finance", "accounts", "sum mrr_cents on accounts")
	v2 := publishTestMetric(t, s, finance, alt, v1["version"])
	if r := ask(reader, "MRR"); !strings.Contains(r.Answer, "1980000 cents") {
		t.Fatal(r)
	}
	if r := ask(contextWithUserRole(reader, "limited"), "MRR"); r.Status != gjagent.StatusBlocked || strings.Contains(r.Answer, "accounts") {
		t.Fatal(r)
	}
	if _, err := s.metricCommand(finance, "", metricCommand{Action: "unpublish", Team: "Finance", ID: v1["id"], Version: v1["version"]}); !errors.Is(err, errPublicationChanged) {
		t.Fatal("stale", err)
	}
	restored := publicationStep(t, s, finance, "Finance", "rollback", v1["id"], v2["version"])
	if restored["id"] == v1["id"] || !strings.Contains(ask(reader, "MRR").Answer, "1460000 cents") {
		t.Fatal("rollback", restored)
	}
	stopped := publicationStep(t, s, finance, "Finance", "unpublish", restored["id"], restored["version"])
	if r := ask(reader, "MRR"); r.Status != gjagent.StatusNeedsClarification {
		t.Fatal(r)
	}
	// A new publication after a gap must still allow restoring the old one.
	republished := publishTestMetric(t, s, finance, alt, stopped["version"])
	reinstated := publicationStep(t, s, finance, "Finance", "rollback", restored["id"], republished["version"])
	stopped = publicationStep(t, s, finance, "Finance", "unpublish", reinstated["id"], reinstated["version"])
	publicationStep(t, s, finance, "Finance", "rollback", reinstated["id"], stopped["version"])
	if r := ask(reader, "MRR"); !strings.Contains(r.Answer, "1460000 cents") {
		t.Fatal(r)
	}
}

func TestTeamMetricWithdrawalAndReview(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, teamMetricConfig)
	actor := metricMember("subscriptionsa", "org", "Finance", "Accountants")
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	pending := publicationStep(t, s, actor, "Finance", "endorse", item.ID, "")
	b, err := s.metricBook(actor, "")
	if err != nil {
		t.Fatal(err)
	}
	withdraw := func() {
		t.Helper()
		if _, err := s.metricCommand(actor, "", metricCommand{Action: "withdraw", Team: "Finance", ID: b.Active[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	withdraw()
	cmd := metricCommand{Action: "publish", Team: "Finance", ID: pending["id"], Version: pending["version"]}
	if _, err := s.metricCommand(actor, "", cmd); !errors.Is(err, errPublicationChanged) {
		t.Fatal("stale consent", err)
	}
	cancelled := publicationStep(t, s, actor, "Finance", "cancel_endorsement", pending["id"], pending["version"])
	contributeMetric(t, s, actor, "Finance", activeMetricFormula)
	publishTestMetric(t, s, actor, item, cancelled["version"])
	withdraw()
	reader := metricMember("new", "org", "Finance")
	suggestionsFor(t, s, reader, "", 0)
	if r, ok := s.answerPersonalMetric(reader, gjagent.Request{Instruction: "MRR"}); !ok || !strings.Contains(r.Answer, "1460000 cents") {
		t.Fatal("lost publication", r)
	}
}

func TestTeamMetricRestartAndSchemaChange(t *testing.T) {
	dsn := "file:" + t.TempDir() + "/metrics.db"
	s, db := openMetricStore(t, dsn, `CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, mrr_cents INTEGER, status TEXT);
		INSERT INTO subscriptions VALUES (1,100,'active'),(2,400,'past_due');`)
	teamMetricConfig(s.conf())
	expert := metricMember("expert", "org", "Finance", "Accountants")
	reader := metricMember("reader", "org", "Finance")
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	pending := publicationStep(t, s, expert, "Finance", "endorse", item.ID, "")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, db = openMetricStore(t, dsn, "")
	teamMetricConfig(s.conf())
	old, err := s.metricPublications(expert, "", []string{"Finance"}, "MRR")
	if err != nil || len(old) != 1 {
		t.Fatal(old, err)
	}
	pub := publicationStep(t, s, expert, "Finance", "publish", pending["id"], pending["version"])
	// A second replica that read the pending endorsement before publication
	// cannot cancel it after the first replica has committed the default.
	old[0].Pending = nil
	if _, err := s.saveMetricPublication(expert, "", old[0]); !errors.Is(err, errPublicationChanged) {
		t.Fatal("stale decision overwrote publication", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, db = openMetricStore(t, dsn, "UPDATE subscriptions SET mrr_cents=250 WHERE id=1")
	teamMetricConfig(s.conf())
	req := gjagent.Request{Instruction: "MRR"}
	if r, ok := s.answerPersonalMetric(reader, req); !ok || !strings.Contains(r.Answer, "250 cents using the Finance") {
		t.Fatal("expected live value after restart", r)
	}
	if got := publicationStep(t, s, reader, "Finance", "check_default", pub["id"], ""); got["verdict"] != "passed" {
		t.Fatal(got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ = openMetricStore(t, dsn, "ALTER TABLE subscriptions RENAME COLUMN mrr_cents TO amount")
	teamMetricConfig(s.conf())
	if r, ok := s.answerPersonalMetric(reader, req); !ok || r.Status != gjagent.StatusBlocked {
		t.Fatal("changed schema", r)
	}
	defaults, reviews, err := s.metricPublicationViews(expert, "", s.metricTeams(expert), s.metricPublishingTeams(expert), nil)
	if err != nil || len(defaults) != 0 || len(reviews) != 1 || reviews[0].Current == nil ||
		reviews[0].Current.Calculation != "" || reviews[0].Name != "Unavailable definition" {
		t.Fatal("expected a redacted default", defaults, reviews, err)
	}
	publicationStep(t, s, expert, "Finance", "unpublish", reviews[0].Current.ID, reviews[0].Version)
}

func TestTeamMetricThreadSelection(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, teamMetricConfig)
	finance := metricMember("fin", "org", "Finance", "Accountants")
	sales := metricMember("sales", "org", "Sales", "Sales leads")
	a := publishTestMetric(t, s, finance, suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula), "")
	publishTestMetric(t, s, sales, suggestForReview(t, s, "Sales", "accounts", "sum mrr_cents on accounts"), "")
	reader := metricMember("reader", "org", "Finance", "Sales")
	hs := &HttpService{}
	hs.Store(s)
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "fallback"}})
	thread, err := s.createThread(reader, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context, text string, choice ...string) threadAgentResponse {
		t.Helper()
		payload := map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": text}
		if len(choice) != 0 {
			payload["metric_choice_revision"] = choice[0]
		}
		body, _ := json.Marshal(payload)
		w := postThreadTurn(t, hs, ctx, string(body), false)
		var r threadAgentResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return r
	}
	if r := ask(reader, "What's our MRR?"); r.Status != gjagent.StatusNeedsClarification || len(anySliceFrom(mapFromAny(r.Evidence)["metric_choices"])) != 2 || strings.Contains(r.Answer, "$") {
		t.Fatal(r)
	}
	if r := ask(reader, "Use Finance", a["id"]); !strings.Contains(r.Answer, "1460000 cents") {
		t.Fatal(r)
	}
	if r := ask(reader, "MRR"); r.Status != gjagent.StatusNeedsClarification {
		t.Fatal("pinned one-time choice", r)
	}
	if r := ask(reader, "Sales"); !strings.Contains(r.Answer, "1980000 cents") {
		t.Fatal(r)
	}
	question, revision, err := s.metricSource(reader, stringMapValue(thread, "id")+"-00000008")
	if err != nil || question != "MRR" || revision != "" {
		t.Fatalf("personal feedback on Sales: %q %q %v", question, revision, err)
	}
	// A button from an old tab must never become a generic agent command
	// or select a different metric in the thread's newest clarification.
	if r := ask(reader, "Use Finance", a["id"]); r.Status != gjagent.StatusNeedsClarification {
		t.Fatal("replayed a choice after the thread moved on", r)
	}
	ask(reader, "MRR")
	if r := ask(reader, "Use Finance", "different-revision"); r.Status != gjagent.StatusNeedsClarification || len(mapFromAny(r.Evidence)) != 0 {
		t.Fatal("selected a different revision", r)
	}
	ask(reader, "MRR")
	if r := ask(metricMember("reader", "org", "Sales"), "Use Finance", a["id"]); r.Status != gjagent.StatusBlocked || strings.Contains(r.Answer, "$") {
		t.Fatal("applied choice after membership was revoked", r)
	}
	// The console streams the same guarded request, including for readers
	// with no permission to save metric changes.
	s.conf().Agent.ReadOnly = true
	ask(reader, "MRR")
	body, _ := json.Marshal(map[string]string{
		"instruction": "Use Finance", "thread_id": stringMapValue(thread, "id"), "metric_choice_revision": a["id"],
	})
	stream := postThreadTurn(t, hs, reader, string(body), true)
	if stream.Code != 200 || !strings.Contains(stream.Body.String(), "event: result") ||
		!strings.Contains(stream.Body.String(), "1460000 cents using the Finance team default") {
		t.Fatal("streamed choice", stream.Code, stream.Body.String())
	}
	s.conf().Agent.ReadOnly = false
	if w := postThreadTurn(t, hs, reader, `{"instruction":"Use Finance","metric_choice_revision":"obsolete"}`, false); w.Code != 400 {
		t.Fatal("accepted a button without a thread", w.Code, w.Body.String())
	}
	for _, question := range []string{"MRR by plan", "Show open orders for Finance"} {
		if r := ask(reader, question); r.Answer != "fallback" {
			t.Fatal(r)
		}
	}
	if r := ask(contextWithUserRole(reader, "limited"), "MRR"); r.Status != gjagent.StatusBlocked {
		t.Fatal("silently chose Finance", r)
	}
	ask(reader, "MRR")
	publicationStep(t, s, finance, "Finance", "unpublish", a["id"], a["version"])
	if r := ask(reader, "Finance"); r.Status != gjagent.StatusNeedsClarification || strings.Contains(r.Answer, "$") {
		t.Fatal("accepted stale choice", r)
	}
	if r := ask(reader, "MRR for Finance"); r.Status != gjagent.StatusNeedsClarification || strings.Contains(r.Answer, "$") {
		t.Fatal("fell back to another team", r)
	}
	ask(reader, "MRR for Sales")
	if r := ask(reader, "We only count active subscriptions."); !strings.Contains(r.Answer, "MRR is 1460000 cents using your personal") {
		t.Fatal("personal correction of a team answer", r)
	}
	if r := ask(reader, "MRR for Sales"); !strings.Contains(r.Answer, "1980000 cents using the Sales") {
		t.Fatal("changed team definition", r)
	}
}

func TestTeamMetricName(t *testing.T) {
	teams := []string{"Finance", "finance", "Sales"}
	for reply, want := range map[string]string{"Finance": "Finance", "finance": "finance", "sales.": "Sales", "Other": ""} {
		if got, err := metricTeamName(teams, reply); err != nil || got != want {
			t.Errorf("reply %q selected %q: %v", reply, got, err)
		}
	}
	if _, err := metricTeamName(teams, "FINANCE"); !errors.Is(err, errMetricTeam) {
		t.Fatal("ambiguous team selected", err)
	}
}

func TestTeamMetricPublisherJWT(t *testing.T) {
	c, err := NewConfig("memory:\n  metric_publishers:\n    - team: Finance\n      group: Accountants\n", "yaml")
	if err != nil || len(c.Memory.MetricPublishers) != 1 || c.Memory.MetricPublishers[0].Group != "Accountants" {
		t.Fatal(c, err)
	}
	if _, err = NewConfig("memory:\n  metric_publishers: [{team: Finance, group: Finance}]\n", "yaml"); err == nil {
		t.Fatal("publisher grant allowed automatic promotion")
	}
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		teamMetricConfig(c)
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	})
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	call := func(groups []string, cmd metricCommand, code int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(cmd)
		method := "POST"
		if cmd.Action == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, routeAgentMetrics, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Groups", "Finance,Accountants")
		claims := jwt.MapClaims{"sub": "subscriptionsa", "account_id": "org", "roles": []string{"admin"}, "departments": groups}
		account := seedAccountMemberFixture(t, s, verifiedSourceModeContext(t, s, claims))
		claims["account_id"] = strconv.FormatInt(account, 10)
		req = req.WithContext(context.WithValue(req.Context(), workspaceRequestedKey{}, account))
		req.Header.Set("Authorization", "Bearer "+signSourceModeJWT(t, claims))
		w := httptest.NewRecorder()
		hs.AgentMetrics(ah, nil).ServeHTTP(w, req)
		var out map[string]any
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return out
	}
	expert, member := []string{"Finance", "Accountants"}, []string{"Finance"}
	endorse := metricCommand{Action: "endorse", ID: item.ID, Team: "Finance"}
	call(member, endorse, 403)
	call([]string{"Accountants"}, endorse, 403)
	data := call(expert, metricCommand{}, 200)
	if len(anySliceFrom(data["reviews"])) != 1 || len(anySliceFrom(data["suggestions"])) != 0 {
		t.Fatal("reviewer with a personal rule", data)
	}
	draft := call(expert, endorse, 200)
	call(expert, endorse, 409)
	pub := metricCommand{Action: "publish", Team: "Finance", ID: stringMapValue(draft, "id"), Version: stringMapValue(draft, "version")}
	call(member, pub, 403)
	call(expert, pub, 200)
	data = call(member, metricCommand{}, 200)
	if len(anySliceFrom(data["reviews"])) != 0 || len(anySliceFrom(data["team_defaults"])) != 1 {
		t.Fatal(data)
	}
	if res, err := s.gj().GraphQL(approvalUserCtx("someone"), `query { _graphjin_metric_publications { id document } }`, nil, nil); err == nil && len(res.Errors) == 0 && strings.Contains(string(res.Data), "subscriptions") {
		t.Fatal("raw publication exposed")
	}
}

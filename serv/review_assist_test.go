package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	core "github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
)

func TestReviewRecommendationScope(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		teamMetricConfig(c)
		c.ReviewRoutes = []ReviewRoute{
			{Name: "Sales", Group: "Sales leads", Subjects: []string{"customers", "retention"}},
			{Name: "Finance", Group: "Accountants", Subjects: []string{"invoices", "retention"}},
			{Name: "Restricted", Group: "Managers", RequesterGroup: "Directors", Subjects: []string{"invoices"}},
		}
	})
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { t.Fatal("unexpected model call"); return nil, nil }
	owner := metricMember("owner", "org", "Finance")
	p := &gjagent.ReviewProposal{Question: "How should we handle overdue INVOICES?"}
	s.recommendReview(owner, "", p, true)
	if p.Route != "Finance" || !strings.Contains(p.Reason, "invoices") || len(p.Alternatives) > 0 {
		t.Fatal(p)
	}
	s.recommendReview(metricMember("manager", "org", "Directors"), "", p, true)
	if p.Route != "" || !slices.Equal(p.Alternatives, []string{"Finance", "Restricted"}) {
		t.Fatal(p)
	}
	p.Question = "Is retention measured annually?"
	s.recommendReview(owner, "", p, true)
	if p.Route != "" || len(p.Alternatives) != 2 {
		t.Fatal(p)
	}
	p.Question = "How do we measure MRR?"
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	s.recommendReview(owner, "", p, false)
	if p.Route != "" {
		t.Fatal("unpublished suggestion affected routing")
	}
	publishTestMetric(t, s, metricMember("editor", "org", "Finance", "Accountants"), item, "")
	s.recommendReview(owner, "", p, true)
	if p.Route != "Finance" || !strings.Contains(p.Reason, "MRR") || strings.Contains(p.Reason, "editor") {
		t.Fatal(p)
	}
	for _, user := range []context.Context{metricMember("owner", "another", "Finance"), metricMember("owner", "org", "Sales")} {
		s.recommendReview(user, "", p, false)
		if p.Route != "" || strings.Contains(p.Reason, "MRR") {
			t.Fatal("metric leaked across access boundary", p)
		}
	}
	s.recommendReview(owner, "elsewhere", p, false)
	if p.Route != "" {
		t.Fatal("metric leaked across namespaces")
	}
}

func TestReviewRecommendationWorkflow(t *testing.T) {
	service := func(enabled bool) *graphjinService {
		return newArtifactOverlayTestServiceWithOptions(t, map[string]string{"/workflows/renewal_check.js": "function main() { return {}; }"}, core.ArtifactsConfig{Enabled: true, Source: "main"}, func(c *Config) {
			c.ReviewRoutes = []ReviewRoute{{Name: "Billing", Group: "Billing leads", Workflows: []string{"renewal_check", "hidden_check"}}}
			c.Core.Workflows.Capabilities = map[string]bool{featurecap.KeyWorkflowRead: enabled}
		})
	}
	ctx := artifactUserCtx("viewer")
	p := &gjagent.ReviewProposal{Question: "How do I interpret the renewal check?"}
	if facts := service(false).routeEvidence(ctx, "", p, []string{"Billing"}); len(facts) != 0 {
		t.Fatal("workflow visible with read disabled", facts)
	}
	s := service(true)
	facts := s.routeEvidence(ctx, "", p, []string{"Billing"})
	if len(facts) != 1 || !facts[0].exact || !strings.Contains(facts[0].reason, "renewal_check") {
		t.Fatal(facts)
	}
}

func TestReviewRecommendationHistory(t *testing.T) {
	s, owner, _, q := openReview(t)
	q.Status = reviewDone
	q.Question = "How should we resolve a dispute?"
	q.Answer = "PRIVATE DECISION"
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	p := &gjagent.ReviewProposal{Question: q.Question, Options: q.Options}
	s.recommendReview(owner, "", p, false)
	if p.Route != q.Route || !strings.Contains(p.Reason, "before") || strings.Contains(p.Reason, "PRIVATE") {
		t.Fatal(p)
	}
	s.recommendReview(metricMember("another", "org", "Operations"), "", p, false)
	if p.Route != "" {
		t.Fatal("exposed another requester's resolution")
	}
	s.conf().ReviewRoutes[0].Group = "New reviewers"
	s.recommendReview(owner, "", p, false)
	if p.Route != "" {
		t.Fatal("old resolution sent to new group")
	}
}

func TestReviewPrivateAssistance(t *testing.T) {
	s, owner, runner, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	cmd := reviewCommand{ID: q.ID, Action: "compare", Version: q.Version}
	for _, bad := range []context.Context{owner, metricMember("sam", "other", "Support leads"), metricMember("sam", "org"), withAgentCaller(reviewer)} {
		if _, err := s.reviewDecision(bad, "", cmd); err == nil {
			t.Fatal("unauthorized comparison")
		}
	}
	runner.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Private assessment", Data: map[string]any{"secret": "rows"}, Evidence: map[string]any{"secret": "trail"}}
	got := reviewGraph(t, s, reviewer, reviewChangeQuery, map[string]any{"id": q.ID, "input": map[string]any{"action": "compare", "expected_version": q.Version}})
	if !strings.Contains(got, "Private assessment") || strings.Contains(got, "secret") {
		t.Fatal(got)
	}
	who, _ := artifactUserID(runner.ctx)
	if who != "sam" || !runner.conf.ReadOnly || runner.conf.Lead.Enabled || runner.conf.HeldWritesOnly || runner.conf.WriteApproval != gjagent.WriteApprovalOff || len(runner.req.History) > 0 || runner.req.Context["question"] != q.Question || len(runner.req.ReviewRoutes) != 0 || strings.Contains(mustMarshalString(runner.req), "private customer") {
		t.Fatalf("wrong assistance context %+v", runner.req)
	}
	if info := runThreadFrom(runner.ctx); info.threadID != "" {
		t.Fatal("private investigation attached to a chat")
	}
	preview, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "match", Value: "deadline FIRST"})
	if err != nil || !strings.Contains(mustMarshalString(preview), "Deadline first") {
		t.Fatal(preview, err)
	}
	after, err := s.loadReview(owner, q.ID)
	if err != nil || mustMarshalString(after) != mustMarshalString(q) {
		t.Fatal("private actions changed the review")
	}
	if got := reviewGraph(t, s, owner, reviewListQuery, nil); strings.Contains(got, "Private assessment") {
		t.Fatal("assessment shared with requester")
	}
	runner.resp.Figures = []gjagent.Figure{{Text: "1234"}}
	if _, err := s.reviewDecision(reviewer, "", cmd); !errors.Is(err, errReviewComparison) {
		t.Fatal("unverified comparison", err)
	}
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "claim"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(reviewer, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal("stale comparison", err)
	}
	q, _ = s.loadReview(owner, q.ID)
	cmd.Version = q.Version
	if _, err := s.reviewDecision(metricMember("other", "org", "Support leads"), "", cmd); !errors.Is(err, errReviewAccess) {
		t.Fatal("claimed comparison", err)
	}
}

func TestReviewAssistanceChangedWhileScoring(t *testing.T) {
	s, owner, _, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) {
		if _, err := s.reviewDecision(owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "cancel"}); err != nil {
			t.Fatal(err)
		}
		return nil, errors.New("offline")
	}
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "match", Value: "order by due date"}); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
}

func TestReviewDecisionFailureIsManual(t *testing.T) {
	s, owner, _, q := openReview(t)
	s.conf().Agent.Selection = gjagent.SelectionConfig{Reviews: true, Provider: "typesafe", Model: "jev-latest", APIKeyEnv: "TYPESAFE_API_KEY"}
	calls := 0
	s.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
		calls++
		if c.Provider != "typesafe" {
			t.Fatal("retried with execution model")
		}
		return nil, errors.New("offline")
	}
	p := &gjagent.ReviewProposal{Question: "Which team knows about this?"}
	s.recommendReview(owner, "", p, true)
	if p.Route != "" || calls != 1 {
		t.Fatal(p, calls)
	}
	reviewer := metricMember("sam", "org", "Support leads")
	if s.matchReviewChoice(reviewer, *q, "No clear preference") != "" || calls != 2 {
		t.Fatal("guessed after failure")
	}
	if !slices.Contains(s.reviewActions(reviewer, *q, time.Now()), "answer") {
		t.Fatal("lost manual control")
	}
	for _, scores := range [][]float64{{2.4, 0.8}, {2.9}, {2.8, 1.9}} {
		if !clearReviewWinner(scores) {
			t.Fatal("clear", scores)
		}
	}
	for _, scores := range [][]float64{{2.4, 1.4}, {2.4}, {2.2, 0}, {2.8, 2.8}, {3, 2}, {2.9, 2.5}, {1.5, 0}, {}} {
		if clearReviewWinner(scores) {
			t.Fatal("ambiguous", scores)
		}
	}
}

func TestReviewRecommendAPI(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Accountants", Subjects: []string{"revenue"}}, {Name: "Support", Group: "Support leads", Subjects: []string{"escalation"}}}
	})
	owner := metricMember("user", "org")
	reviewer := metricMember("sam", "org", "Support leads")
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Here is your analysis."}})
	hs := &HttpService{}
	hs.Store(s)
	thread, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	w := postThreadTurn(t, hs, owner, `{"thread_id":"`+id+`","instruction":"Compare the support plans."}`, false)
	var result threadAgentResponse
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Review == nil {
		t.Fatal(w.Body.String())
	}
	draftID := result.Review.ID
	message := id + "-00000002"
	input := map[string]any{"action": "recommend", "message_id": message, "question": "Who sets revenue rules?", "options": []string{}}
	out := reviewGraph(t, s, owner, reviewChangeQuery, map[string]any{"id": draftID, "input": input})
	if !strings.Contains(out, `"route":"Finance"`) || !strings.Contains(out, "handles revenue") {
		t.Fatal(out)
	}
	if existing, err := s.loadReview(owner, draftID); err != nil || existing != nil {
		t.Fatal("recommendation persisted a review")
	}
	cmd := reviewCommand{ID: draftID, MessageID: message, Action: "recommend", Question: "Who sets revenue rules?"}
	if _, err := s.reviewDecision(reviewer, "", cmd); err == nil {
		t.Fatal("unowned draft")
	}
	if _, err := s.reviewDecision(owner, "wrong", cmd); err == nil {
		t.Fatal("wrong namespace")
	}
	if _, err := s.reviewDecision(withAgentCaller(owner), "", cmd); err == nil {
		t.Fatal("agent initiated a review")
	}
	// Simulate another tab sending while an edited question is being scored.
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) {
		send := cmd
		send.Action, send.Route, send.Options = "send", "Support", []string{}
		if _, err := s.reviewDecision(owner, "", send); err != nil {
			t.Fatal(err)
		}
		return nil, errors.New("offline")
	}
	edited := cmd
	edited.Question = "What is the deadline?"
	if _, err := s.reviewDecision(owner, "", edited); !errors.Is(err, errReviewStale) {
		t.Fatal("suggestion returned after another tab sent the question", err)
	}
	input["action"], input["route"] = "send", "Support"
	if sent := reviewGraph(t, s, owner, reviewChangeQuery, map[string]any{"id": draftID, "input": input}); !strings.Contains(sent, reviewWaiting) {
		t.Fatal(sent)
	}
	if _, err := s.reviewDecision(owner, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	if seen := reviewGraph(t, s, reviewer, reviewListQuery, nil); !strings.Contains(seen, draftID) || strings.Contains(seen, "Finance") {
		t.Fatal(seen)
	}
}

func TestReviewStatusTotals(t *testing.T) {
	s, db, viewer := newMetricService(t)
	q := humanReview{Question: "Compare the sum of mrr_cents for each option", Options: []string{"Only active accounts", "Active and at_risk accounts"}}
	if _, err := db.Exec("UPDATE accounts SET mrr_cents=4300 WHERE status='at_risk'"); err != nil {
		t.Fatal(err)
	}
	withScriptedAgentRunner(t, &scriptedAgentRunner{})
	text, err := s.compareReview(viewer, q)
	if err != nil || !strings.Contains(text, "1460000") || !strings.Contains(text, "1464300") || !strings.Contains(text, "at_risk") {
		t.Fatal(text, err)
	}
	limited := contextWithUserRole(viewer, "limited")
	if _, err = s.compareReview(limited, q); !errors.Is(err, errReviewComparison) {
		t.Fatal("blocked source", err)
	}
	q.Options = []string{"Only active subscriptions", "Active and past_due subscriptions"}
	text, err = s.compareReview(limited, q)
	if err != nil || strings.Count(text, "1460000") != 2 || strings.Contains(text, "1980000") {
		t.Fatal("row filter", text, err)
	}
	q.Options[0] = "Unknown subscriptions"
	if _, err = s.compareReview(viewer, q); !errors.Is(err, errReviewComparison) {
		t.Fatal("empty aggregate", err)
	}
}

func TestReviewStatusTotalsScope(t *testing.T) {
	q := humanReview{Question: "For monthly recurring revenue, what is the total mrr_cents in cents under each rule, excluding cancelled subscriptions?", Options: []string{"Only active subscriptions", "Active and past_due subscriptions"}}
	if _, ok := reviewTotals(q); !ok {
		t.Fatal("expected a status comparison")
	}
	for _, bad := range []humanReview{
		{Question: q.Question, Options: q.Options, Context: "Last quarter only"},
		{Question: q.Question, Options: []string{"Active subscriptions", "Active and cancelled subscriptions"}},
		{Question: q.Question, Options: []string{"Active subscriptions", "Active accounts"}},
		{Question: q.Question, Options: []string{"Active subscriptions", "Other subscriptions this week"}},
		{Question: "Total mrr_cents in May", Options: q.Options},
		{Question: "For UK orders, what is the total mrr_cents?", Options: q.Options},
		{Question: "Total amount in cents", Options: q.Options},
	} {
		if _, ok := reviewTotals(bad); ok {
			t.Fatalf("ignored scope %+v", bad)
		}
	}
}

func TestReviewResumeOwnerTotal(t *testing.T) {
	s, owner, runner, q := openReview(t)
	q.Goal = "Sum mrr_cents using the approved statuses and report the amount in dollars."
	q.Question = "What is the total mrr_cents under each rule?"
	q.Options = []string{"Only active subscriptions", "Active and past_due subscriptions"}
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	reviewer := metricMember("sam", "org", "Support leads")
	detail, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Action: "compare", Version: q.Version})
	if err != nil || !strings.Contains(mustMarshalString(detail), "1980000") {
		t.Fatal(detail, err)
	}
	if _, err = s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[1]}); err != nil {
		t.Fatal(err)
	}
	q, err = s.loadReview(owner, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	runner.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Here is the result."}
	limited := contextWithUserRole(owner, "limited")
	if _, err = s.reviewDecision(limited, "", reviewCommand{ID: q.ID, Action: "continue", Version: q.Version}); err != nil {
		t.Fatal(err)
	}
	if runner.req.Context["original_goal"] != q.Goal || !strings.Contains(runner.req.Instruction, "units requested in original_goal") {
		t.Fatal("continuation lost the requester's choice of units")
	}
	total, _ := runner.req.Context["chosen_total"].(string)
	if !strings.Contains(total, "1460000") || strings.Contains(total, "1980000") || !strings.Contains(total, "past_due") || strings.Count(total, "1460000") != 1 {
		t.Fatal("expected only the chosen total under the requester's current permissions", total)
	}
}

func TestReviewResumeDeniedTotal(t *testing.T) {
	s, owner, runner, q := openReview(t)
	q.Goal = "Sum mrr_cents using the approved statuses."
	q.Question = "What is the total mrr_cents under each rule?"
	q.Options = []string{"Only active accounts", "Active and at_risk accounts"}
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	reviewer := metricMember("sam", "org", "Support leads")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[1]}); err != nil {
		t.Fatal(err)
	}
	q, err := s.loadReview(owner, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	runner.req = gjagent.Request{}
	runner.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "An unsupported guess"}
	limited := contextWithUserRole(owner, "limited")
	if _, err = s.reviewDecision(limited, "", reviewCommand{ID: q.ID, Action: "continue", Version: q.Version}); err != nil {
		t.Fatal(err)
	}
	q, err = s.loadReview(owner, q.ID)
	if err != nil || q.Status != reviewFailed || q.Answer != q.Options[1] || runner.req.Instruction != "" {
		t.Fatal("blocked calculation reached the model or lost the human decision", err, q.Status)
	}
	thread, err := s.threadStoreRow(owner, q.Thread)
	if err != nil || stringMapValue(thread, "active_run_id") != "" {
		t.Fatal("failed lookup left thread busy", err)
	}
}

func TestReviewDraftWithoutSuggestedTeam(t *testing.T) {
	s, owner, _, _ := openReview(t)
	ctx := withRunThread(owner, "draft-thread", "draft-run")
	req := gjagent.Request{ReviewRoutes: s.reviewRouteNames(ctx)}
	for _, tc := range []struct{ question, route string }{
		{"How should open tickets be prioritized?", "Support"},
		{"Who decides which rule applies?", ""},
	} {
		resp := gjagent.Response{Status: gjagent.StatusNeedsClarification, Review: &gjagent.ReviewProposal{Question: tc.question}}
		s.prepareReviewDraft(ctx, req, &resp)
		if resp.Review == nil || resp.Review.Question != tc.question || resp.Review.ID == "" || resp.Review.Route != tc.route {
			t.Fatalf("lost or misrouted a private question: %+v", resp.Review)
		}
	}
}

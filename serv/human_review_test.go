package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const reviewListQuery = `query {gj_review { id title direction kind status actions detail version thread_id created_at expires_at }}`
const reviewChangeQuery = `mutation Decide($id:String!,$input:JSON!) {gj_review(where:{id:{eq:$id}},update:$input){id status version detail}}`

func reviewGraph(t *testing.T, s *graphjinService, ctx context.Context, query string, args map[string]any) string {
	t.Helper()
	vars, _ := json.Marshal(args)
	res, err := s.gj().GraphQL(ctx, query, vars, nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Data)
}

func openReview(t *testing.T) (*graphjinService, context.Context, *scriptedAgentRunner, *humanReview) {
	t.Helper()
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		teamMetricConfig(c)
		c.ReviewRoutes = []ReviewRoute{{Name: "Support", Group: "Support leads", RequesterGroup: "Operations", Subjects: []string{"open tickets"}}, {Name: "Sales", Group: "Sales leads"}}
	})
	ctx := metricMember("jane", "org", "Operations", "Support leads")
	r := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Ask Support?", Review: &gjagent.ReviewProposal{Route: "Support", Question: "How should we rank open tickets?", Options: []string{"Severity first", "Deadline first"}}}}
	withScriptedAgentRunner(t, r)
	hs := &HttpService{}
	hs.Store(s)
	thread, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	body, _ := json.Marshal(map[string]string{"thread_id": id, "instruction": "Rank tickets for private customer."})
	w := postThreadTurn(t, hs, ctx, string(body), false)
	var resp threadAgentResponse
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Review == nil || resp.Review.ID == "" || resp.Review.Route != "Support" {
		t.Fatalf("missing draft: %s, routes %v", w.Body.String(), r.req.ReviewRoutes)
	}
	p := resp.Review
	reviewer := metricMember("sam", "org", "Support leads")
	if got := reviewGraph(t, s, reviewer, reviewListQuery, nil); strings.Contains(got, p.ID) {
		t.Fatal("draft leaked")
	}
	input := map[string]any{"id": p.ID, "input": map[string]any{"message_id": id + "-00000002", "action": "send", "route": p.Route, "question": p.Question, "options": p.Options}}
	if got := reviewGraph(t, s, ctx, reviewChangeQuery, input); !strings.Contains(got, reviewWaiting) {
		t.Fatal(got)
	}
	q, err := s.loadReview(ctx, p.ID)
	if err != nil || q == nil || len(q.Options) != 2 {
		t.Fatalf("stored %#v, %v", q, err)
	}
	return s, ctx, r, q
}

func TestHumanReviewRoundTrip(t *testing.T) {
	s, ctx, r, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	got := reviewGraph(t, s, reviewer, reviewListQuery, nil)
	if !strings.Contains(got, q.Question) || !strings.Contains(got, q.Options[0]) || strings.Contains(got, q.Thread) || strings.Contains(got, "private customer") {
		t.Fatal(got)
	}
	answer := reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[0]}
	for _, bad := range []context.Context{ctx, metricMember("sam", "org"), metricMember("sam", "elsewhere", "Support leads"), withAgentCaller(reviewer)} {
		if _, err := s.reviewDecision(bad, "", answer); err == nil {
			t.Fatal("unauthorized answer")
		}
	}
	if _, err := s.reviewDecision(reviewer, "elsewhere", answer); err == nil {
		t.Fatal("wrong namespace")
	}
	bad := answer
	bad.Value = "Delete every ticket"
	if _, err := s.reviewDecision(reviewer, "", bad); !errors.Is(err, errReviewInput) {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(reviewer, "", answer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(reviewer, "", answer); err != nil {
		t.Fatalf("lost receipt: %v", err)
	}
	current, _ := s.loadReview(ctx, q.ID)
	if current.Status != reviewReady {
		t.Fatal(current.Status)
	}
	if got := reviewGraph(t, s, reviewer, reviewListQuery, nil); strings.Contains(got, q.ID) {
		t.Fatal(got)
	}
	proceed := reviewCommand{ID: q.ID, Action: "continue", Version: current.Version}
	for _, bad := range []context.Context{reviewer, metricMember("jane", "org")} {
		if _, err := s.reviewDecision(bad, "", proceed); err == nil {
			t.Fatal("resumed without authority")
		}
	}
	r.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Here are the current results."}
	got = reviewGraph(t, s, ctx, reviewChangeQuery, map[string]any{"id": q.ID, "input": map[string]any{"action": "continue", "expected_version": current.Version}})
	if !strings.Contains(got, reviewDone) || !r.conf.ReadOnly || r.req.Context["original_goal"] != q.Goal || r.req.Context["answer"] != answer.Value || len(r.req.History) > 0 {
		t.Fatalf("%s %+v", got, r.req)
	}
	if owner, _ := artifactUserID(r.ctx); owner != q.Owner {
		t.Fatal(owner)
	}
	current, _ = s.loadReview(ctx, q.ID)
	current.Status = reviewRunning
	if err := s.saveReview(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err := s.sweepReviews(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(ctx, "", proceed); err != nil {
		t.Fatal(err)
	}
	current, _ = s.loadReview(ctx, q.ID)
	if got := reviewGraph(t, s, ctx, `query ($thread:String!){gj_review(where:{kind:{eq:"question"},thread_id:{eq:$thread}}){id status detail}}`, map[string]any{"thread": q.Thread}); !strings.Contains(got, "completed") || !strings.Contains(got, "result_run_id") {
		t.Fatal("completed review disappeared", got)
	}
	if current.Status != reviewDone || current.Attempt != 1 {
		t.Fatalf("recovery: %+v", current)
	}
}

func TestReviewReadUsesPrivateCachePolicy(t *testing.T) {
	svc, _, _, q := openReview(t)
	svc.conf().CacheControl = "public, max-age=180"
	hs := &HttpService{}
	hs.Store(svc)
	reviewer := metricMember("sam", "org", "Support leads")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/graphql?query="+url.QueryEscape(reviewListQuery), nil).WithContext(reviewer)
	rec := httptest.NewRecorder()
	hs.apiV1GraphQL(nil, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), q.ID) {
		t.Fatalf("expected the reviewer to receive their question: %d: %s", rec.Code, rec.Body.String())
	}
	if cache := rec.Header().Get("Cache-Control"); cache != "private, no-store" || rec.Header().Get("ETag") != "" {
		t.Fatalf("review response caching: Cache-Control=%q, ETag=%q", cache, rec.Header().Get("ETag"))
	}
}

func TestHumanReviewRouting(t *testing.T) {
	s, ctx, _, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	act := func(who context.Context, action, value string) {
		t.Helper()
		_, err := s.reviewDecision(who, "", reviewCommand{ID: q.ID, Action: action, Version: q.Version, Value: value, Route: "Sales"})
		if err != nil {
			t.Fatal(action, err)
		}
		q, _ = s.loadReview(ctx, q.ID)
	}
	old := q.Version
	act(reviewer, "claim", "")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Action: "answer", Version: old, Value: q.Options[1]}); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(metricMember("other", "org", "Support leads"), "", reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[1]}); err == nil {
		t.Fatal("stolen claim")
	}
	act(reviewer, "pass", "")
	act(reviewer, "ask_context", "Which team?")
	act(ctx, "context", "Only enterprise")
	act(ctx, "redirect", "")
	if q.Context != "" || s.reviewView(reviewer, *q, time.Now()) != nil {
		t.Fatal("redirect retained access")
	}
	if err := s.sweepReviews(ctx, q.Expires); err != nil {
		t.Fatal(err)
	}
	q, _ = s.loadReview(ctx, q.ID)
	if q.Status != reviewExpired {
		t.Fatal(q.Status)
	}
}

func TestReviewNativeApproval(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("requester")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	if got := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(got, a.Hash) {
		t.Fatal(got)
	}
	cmd := reviewCommand{ID: "approval_" + a.ID, Version: a.Hash, Action: "approve"}
	if _, err := s.reviewDecision(metricMember("publisher", "", "Finance", "Accountants"), "", cmd); err == nil {
		t.Fatal("signed another user's write")
	}
	stale := cmd
	stale.Version = "changed"
	if _, err := s.reviewDecision(ctx, "", stale); err == nil {
		t.Fatal("stale preview")
	}
	if _, err := s.reviewDecision(ctx, "", cmd); err != nil {
		t.Fatal(err)
	}
	if orderStatus(t, db, 1) != "closed" {
		t.Fatal("write missing")
	}
	if got := reviewGraph(t, s, ctx, reviewListQuery, nil); strings.Contains(got, a.Hash) {
		t.Fatal(got)
	}
}

func TestReviewNativeMetric(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, teamMetricConfig)
	ctx := metricMember("editor", "org", "Finance", "Accountants")
	item := suggestForReview(t, s, "Finance", "subscriptions", activeMetricFormula)
	if got := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(got, item.ID) {
		t.Fatal(got)
	}
	rows, err := s.nativeReviews(ctx, "", "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("%+v %v", rows, err)
	}
	cmd := reviewCommand{ID: stringMapValue(rows[0], "id"), Version: stringMapValue(rows[0], "version"), Action: "endorse", Target: item.ID}
	if _, err = s.reviewDecision(ctx, "", cmd); err != nil {
		t.Fatal(err)
	}
	if _, err = s.reviewDecision(ctx, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	rows, _ = s.nativeReviews(ctx, "", cmd.ID)
	cmd.Version = stringMapValue(rows[0], "version")
	cmd.Action = "publish"
	cmd.Target = rows[0]["detail"].(metricReview).Pending.ID
	if _, err = s.reviewDecision(ctx, "", cmd); err != nil {
		t.Fatal(err)
	}
}

func TestReviewNativeConfig(t *testing.T) {
	s, rt := configApprovalService(t)
	admin := configAdminCtx()
	_, a, err := rt.ProposeWrite(withAgentCaller(admin), map[string]any{"query": proposeBlocklistChange})
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if got := reviewGraph(t, s, admin, reviewListQuery, nil); !strings.Contains(got, "configuration") {
		t.Fatal(got)
	}
	cmd := reviewCommand{ID: "approval_" + a.ID, Version: a.Hash, Action: "approve"}
	if _, err = s.reviewDecision(approvalUserCtx("admin_1"), "", cmd); err == nil {
		t.Fatal("lost admin grant")
	}
	got := reviewGraph(t, s, admin, reviewChangeQuery, map[string]any{"id": cmd.ID, "input": map[string]any{"action": "approve", "expected_version": cmd.Version}})
	if !blocklisted(s, "users.name") {
		t.Fatal(got)
	}
}

func TestReviewNativeWatch(t *testing.T) {
	db, s := newSQLiteWatchService(t, 2)
	s.conf().Agent.Enabled = true
	if err := s.fs.Put("/workflows/notify.js", []byte(`function main(input) { return {event: input.event.id}; }`)); err != nil {
		t.Fatal(err)
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	client := &watchFlowTestClient{content: `{"verdict":"notify","severity":"critical","summary":"Act on this roast."}`}
	s.conf().Agent = AgentConfig{Enabled: true, Provider: "openai", APIKeyEnv: "IGNORED", TimeoutSeconds: 5}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return client, nil }
	ctx := approvalUserCtx("owner")
	w := insertFlowReviewWatch(t, newWatchControlPlane(s), ctx, "combined_review", "notify")
	if got := reviewGraph(t, s, ctx, reviewListQuery, nil); !strings.Contains(got, "watch_flow") || !strings.Contains(got, "watch_action") {
		t.Fatal(got)
	}
	act := func(part, action, value string) reviewCommand {
		t.Helper()
		id := "watch_" + part + "_" + stringMapValue(w, "id")
		rows, err := s.nativeReviews(ctx, "", id)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %+v %v", part, rows, err)
		}
		cmd := reviewCommand{ID: id, Action: action, Value: value, Version: stringMapValue(rows[0], "version")}
		if _, err := s.reviewDecision(ctx, "", cmd); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	cmd := act("flow", "preview", `[{"temperature":410}]`)
	cmd.Action = "approve"
	if _, err := s.reviewDecision(ctx, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	// Both tabs saw the same hash. The second decision arrives between
	// the inbox projection and the watch handler's own load.
	winner := act("flow", "approve", "")
	stale := core.ManagedMutationRoot{Table: "gj_watch", Operation: "update",
		Where: map[string]any{"id": map[string]any{"eq": w["id"]}},
		Input: map[string]any{"flow_review_json": map[string]any{"decision": "reject", "expected_flow_hash": w["flow_hash"]}}}
	if _, err := newWatchControlPlane(s).reviewWatchAtVersion(ctx, stale, winner.Version); !errors.Is(err, errReviewStale) {
		t.Fatalf("second decision at %s: %v", winner.Version, err)
	}
	act("action", "approve", "")
	if rows, err := s.nativeReviews(ctx, "", ""); err != nil || len(rows) > 0 {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestHumanReviewFreshRanking(t *testing.T) {
	r := &ReviewRanking{Question: "Rank open tickets?", SavedQuery: "ticket_sla_context", Root: "support_tickets", Columns: []string{"id", "subject", "severity", "sla_due_at"}, Choices: []ReviewOrder{
		{Label: "Severity first", Field: "severity", Priority: []string{"critical", "urgent", "high", "normal", "low"}},
		{Label: "Deadline first", Field: "sla_due_at"},
	}}
	db, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {
		c.Agent.Enabled = true
		c.Agent.Lead.Enabled = true
		c.Core.Threads.Enabled = true
		c.ReviewRoutes = []ReviewRoute{{Name: "Support", Group: "Support leads", Ranking: r}}
	})
	query, err := os.ReadFile("../examples/saas-ops/queries/ticket_sla_context.graphql")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.fs.Put("/queries/ticket_sla_context.graphql", query); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE support_tickets(id INTEGER PRIMARY KEY, subject TEXT, severity TEXT, sla_due_at TEXT, status TEXT, account_id INTEGER, user_id INTEGER, opened_at TEXT);
 CREATE TABLE accounts(id INTEGER PRIMARY KEY, name TEXT, plan TEXT);
 CREATE TABLE users(id INTEGER PRIMARY KEY,account_id INTEGER,name TEXT,email TEXT);
 INSERT INTO users VALUES (1,1,'Name','private@example.invalid');
 INSERT INTO support_tickets (id,subject,severity,sla_due_at,status) VALUES(1,'Outage','urgent','2026-09-20','open'),(2,'Account','high','2026-09-01','open');`); err != nil {
		t.Fatal(err)
	}
	if err = s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	ctx := metricMember("requester", "org")
	reviewer := metricMember("sam", "org", "Support leads")
	hs := &HttpService{}
	hs.Store(s)
	agent := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "Which ranking?"}}
	withScriptedAgentRunner(t, agent)
	th, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	thread := stringMapValue(th, "id")
	turn := postThreadTurn(t, hs, ctx, `{"thread_id":"`+thread+`","instruction":"Rank our open tickets."}`, false)
	var resp threadAgentResponse
	if json.Unmarshal(turn.Body.Bytes(), &resp) != nil || resp.Review == nil {
		t.Fatal(turn.Body.String())
	}
	cmd := reviewCommand{ID: resp.Review.ID, Action: "send", Route: "Support", Target: "ranking", Question: r.Question, Options: r.options(), MessageID: thread + "-00000002"}
	row, err := s.reviewDecision(ctx, "", cmd)
	if err != nil {
		t.Fatal("send", err)
	}
	compared, err := s.reviewDecision(reviewer, "", reviewCommand{ID: cmd.ID, Action: "compare", Version: stringMapValue(row, "version")})
	if err != nil || !strings.Contains(mustMarshalString(compared), "2 results change position") || strings.Contains(mustMarshalString(compared), "Outage") {
		t.Fatalf("ranking comparison: %v %v", compared, err)
	}
	if _, err = db.Exec(`UPDATE support_tickets SET severity='critical',subject='Escalated' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.reviewDecision(reviewer, "", reviewCommand{ID: cmd.ID, Action: "answer", Version: stringMapValue(row, "version"), Value: "Severity first"}); err != nil {
		t.Fatal(err)
	}
	agent.err = errors.New("model unreachable")
	q, _ := s.loadReview(ctx, cmd.ID)
	proceed := reviewCommand{ID: cmd.ID, Action: "continue", Version: q.Version}
	if _, err = s.reviewDecision(ctx, "", proceed); err != nil {
		t.Fatal(err)
	}
	if _, err = s.reviewDecision(ctx, "", proceed); err != nil {
		t.Fatal(err)
	}
	q, _ = s.loadReview(ctx, cmd.ID)
	messages, err := s.internalStoreRows(ctx, "messages", `where:{run_id:{eq:$run},role:{eq:"assistant"}}`, "status content response_json", map[string]any{"run": q.resumeRun()})
	if err != nil || len(messages) != 1 || q.Status != reviewDone {
		t.Fatalf("%+v %+v %v", q, messages, err)
	}
	var reply gjagent.Response
	if json.Unmarshal([]byte(jsonMapString(messages[0], "response_json")), &reply) != nil || len(reply.Display) != 1 {
		t.Fatal(messages[0])
	}
	if raw := mustMarshalString(reply); strings.Contains(raw, "private@example") || strings.Contains(raw, "account_id") || strings.Contains(raw, "user_id") {
		t.Fatal("saved query exposed unrelated fields")
	}
	answer := mustMarshalString(reply.Display[0].Rows)
	if !strings.Contains(answer, "Escalated") || strings.Contains(answer, "Account") || strings.Index(answer, "Outage") < strings.Index(answer, "Escalated") {
		t.Fatal(answer)
	}
	q.Answer = "Deadline first"
	if _, err = db.Exec(`UPDATE support_tickets SET sla_due_at='2026-10-20' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	result, err := (reviewRankingRunner{s, *q}).Run(ctx, gjagent.Request{})
	if err != nil || strings.Index(mustMarshalString(result.Data), "Outage") > strings.Index(mustMarshalString(result.Data), "Escalated") {
		t.Fatal(result, err)
	}
	var n int
	if db.QueryRow(`SELECT count(*) FROM support_tickets WHERE status='open'`).Scan(&n) != nil || n != 2 {
		t.Fatal(n)
	}
	r.Choices[0].Label = "Changed"
	if _, err := (reviewRankingRunner{s, *q}).Run(ctx, gjagent.Request{}); !errors.Is(err, errReviewStale) {
		t.Fatal("changed rule", err)
	}
}

func TestHumanReviewOneAnswerAndBusyThread(t *testing.T) {
	s, owner, agent, q := openReview(t)
	id := q.ID
	results := make(chan error, 2)
	for i, user := range []string{"expert-a", "expert-b"} {
		go func(reviewer context.Context, cmd reviewCommand) {
			_, err := s.reviewDecision(reviewer, "", cmd)
			results <- err
		}(metricMember(user, "org", "Support leads"), reviewCommand{ID: id, Action: "answer", Version: q.Version, Value: q.Options[i]})
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatalf("expected one winning decision: %v / %v", a, b)
	}
	q, _ = s.loadReview(owner, id)
	answer := q.Answer
	if q.Status != reviewReady || answer == "" {
		t.Fatal("decision lost")
	}
	if err := s.claimThreadRun(owner, q.Thread, "other_run"); err != nil {
		t.Fatal(err)
	}
	resume := func() {
		t.Helper()
		if _, err := s.reviewDecision(owner, "", reviewCommand{ID: id, Action: "continue", Version: q.Version}); err != nil {
			t.Fatal(err)
		}
		q, _ = s.loadReview(owner, id)
	}
	resume()
	if q.Status != reviewReady || q.Attempt != 0 || q.RetryAt.IsZero() {
		t.Fatal(q)
	}
	if err := s.releaseThreadRun(owner, q.Thread, "other_run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.appendMessage(owner, messageSpec{ThreadID: q.Thread, Role: "user", Content: "Unrelated new request", RunID: "other_run", AccountID: q.Account, OwnerID: q.Owner}); err != nil {
		t.Fatal(err)
	}
	q.RetryAt = time.Time{}
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	agent.err = errors.New("model unavailable")
	resume()
	if q.Status != reviewFailed || q.Answer != answer {
		t.Fatal("failed run lost the answer")
	}
	agent.err = nil
	agent.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Here is the list."}
	resume()
	if q.Status != reviewDone || q.Attempt != 2 || agent.req.Context["answer"] != answer || agent.req.Context["original_goal"] != q.Goal || len(agent.req.History) != 0 {
		t.Fatalf("wrong continuation: %v %+v", q.Status, agent.req)
	}
	if err := s.deleteThread(owner, q.Thread); err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.loadReview(owner, id); err != nil || deleted != nil {
		t.Fatal("review outlived thread")
	}
}

func TestHumanReviewCancellationAndRevocation(t *testing.T) {
	s, owner, _, q := openReview(t)
	group := metricMember("expert", "org", "Support leads")
	s.conf().ReviewRoutes[0].Group = "New group"
	for _, ctx := range []context.Context{group, metricMember("new", "org", "New group")} {
		if got := reviewGraph(t, s, ctx, reviewListQuery, nil); strings.Contains(got, q.ID) {
			t.Fatal("route remapping revealed old question")
		}
	}
	if _, err := s.reviewDecision(owner, "", reviewCommand{ID: q.ID, Action: "redirect", Route: q.Route, Version: q.Version}); !errors.Is(err, errReviewAccess) {
		t.Fatalf("same-name redirect to a replacement group: %v", err)
	}
	s.conf().ReviewRoutes[0].Group = "Support leads"
	if _, err := s.reviewDecision(owner, "", reviewCommand{ID: q.ID, Action: "cancel", Version: q.Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(group, "", reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[0]}); err == nil {
		t.Fatal("cancelled review reopened")
	}
	if got := reviewGraph(t, s, owner, reviewListQuery, nil); strings.Contains(got, q.ID) {
		t.Fatal("cancelled review in inbox")
	}
	if got := reviewGraph(t, s, group, reviewListQuery, nil); strings.Contains(got, q.ID) {
		t.Fatal("cancelled review still disclosed")
	}
}

func TestHumanReviewRouteValidation(t *testing.T) {
	for _, routes := range [][]ReviewRoute{
		{{Name: "Support", Group: ""}},
		{{Name: "Support", Group: "Leads", Subjects: []string{"time to reply", "Time-to-reply"}}},
		{{Name: "Support", Group: "Leads", Workflows: []string{"bad name"}}},
		{{Name: "Support", Group: "Leads"}, {Name: "support", Group: "Other"}},
		{{Name: "Support", Group: "Leads", Ranking: &ReviewRanking{SavedQuery: "invalid name"}}},
	} {
		if validateReviewRoutes(routes) == nil {
			t.Fatalf("accepted %+v", routes)
		}
	}
	if validReviewQuestion("Pick one", []string{"Yes", "yes"}) || validReviewQuestion("Question", []string{"One"}) || validReviewQuestion("Question\nprivate", nil) {
		t.Fatal("invalid answers allowed")
	}
}

func TestHumanReviewInterruptedContinuation(t *testing.T) {
	for _, stage := range []string{"claimed", "answered", "finished", "newer run"} {
		t.Run(stage, func(t *testing.T) {
			s, ctx, _, q := openReview(t)
			reviewer := metricMember("sam", "org", "Support leads")
			if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Action: "answer", Version: q.Version, Value: q.Options[0]}); err != nil {
				t.Fatal(err)
			}
			q, err := s.loadReview(ctx, q.ID)
			if err != nil {
				t.Fatal(err)
			}
			q.Status, q.Attempt = reviewRunning, 1
			if err := s.saveReview(ctx, q); err != nil {
				t.Fatal(err)
			}
			run := q.resumeRun()
			thread, err := s.threadStoreRow(ctx, q.Thread)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.claimThreadRun(ctx, q.Thread, run); err != nil {
				t.Fatal(err)
			}
			wantState, wantClaim := reviewFailed, ""
			if stage != "claimed" {
				wantState = reviewDone
				if err := s.insertRun(ctx, thread, run); err != nil {
					t.Fatal(err)
				}
				if _, err := s.appendMessage(ctx, messageSpec{ThreadID: q.Thread, Role: "assistant", Status: gjagent.StatusAnswered, Content: "Here are the results.", RunID: run, OwnerID: q.Owner, AccountID: q.Account}); err != nil {
					t.Fatal(err)
				}
				if stage != "answered" {
					if err := s.finishRun(ctx, run, runStatusDone, "", gjagent.Response{Status: gjagent.StatusAnswered}); err != nil {
						t.Fatal(err)
					}
				}
				if stage == "newer run" {
					wantClaim = "next_run"
					if err := s.releaseThreadRun(ctx, q.Thread, run); err != nil {
						t.Fatal(err)
					}
					if err := s.claimThreadRun(ctx, q.Thread, wantClaim); err != nil {
						t.Fatal(err)
					}
				}
			}
			now := time.Now().Add(12 * time.Hour)
			n, err := s.sweepExpiredRuns(ctx, now)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.sweepReviews(ctx, now); err != nil {
				t.Fatal(err)
			}
			q, err = s.loadReview(ctx, q.ID)
			if err != nil {
				t.Fatal(err)
			}
			thread, err = s.threadStoreRow(ctx, q.Thread)
			if err != nil {
				t.Fatal(err)
			}
			if got := stringMapValue(thread, "active_run_id"); got != wantClaim || q.Status != wantState || n != 0 {
				t.Fatalf("claim %q, status %q, lost runs %d; want claim %q, status %q, no lost runs", got, q.Status, n, wantClaim, wantState)
			}
			if wantState == reviewDone {
				messages, err := s.internalStoreRows(ctx, "messages", `where:{run_id:{eq:$run}}`, "status", map[string]any{"run": run})
				if err != nil || len(messages) != 1 || stringMapValue(messages[0], "status") != gjagent.StatusAnswered {
					t.Fatalf("unexpected messages %v: %v", messages, err)
				}
			}
		})
	}
}

func TestHumanReviewContextLimit(t *testing.T) {
	s, owner, _, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	for len(q.History) < reviewCoordinationLimit-1 {
		q.addEvent("pass", "sam", "", time.Now())
	}
	if got := s.reviewActions(reviewer, *q, time.Now()); !slices.Contains(got, "answer") || slices.Contains(got, "ask_context") || slices.Contains(got, "claim") {
		t.Fatalf("offered action without room for a reply: %v", got)
	}
	// If a previous server accepted a context request at the limit, its
	// requester must still be able to respond.
	q.Status = reviewContext
	q.addEvent("ask_context", "sam", "", time.Now())
	if err := s.saveReview(owner, q); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reviewDecision(owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "context", Value: "Only enterprise"}); err != nil {
		t.Fatal(err)
	}
	q, err := s.loadReview(owner, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.reviewActions(reviewer, *q, time.Now()); !slices.Contains(got, "answer") || slices.Contains(got, "ask_context") || slices.Contains(got, "claim") {
		t.Fatalf("unexpected options %v", got)
	}
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "answer", Value: q.Options[0]}); err != nil {
		t.Fatal(err)
	}
}

func TestHumanReviewConcurrentContinue(t *testing.T) {
	s, owner, runner, q := openReview(t)
	reviewer := metricMember("sam", "org", "Support leads")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "answer", Value: q.Options[1]}); err != nil {
		t.Fatal(err)
	}
	q, err := s.loadReview(owner, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	runner.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Ranked by deadline."}
	resume := reviewCommand{ID: q.ID, Version: q.Version, Action: "continue"}
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := s.reviewDecision(owner, "", resume)
			results <- err
		}()
	}
	close(start)
	// A concurrent requester can see the winner's receipt or a stale version.
	a, b := <-results, <-results
	if a != nil && b != nil || a != nil && !errors.Is(a, errReviewStale) || b != nil && !errors.Is(b, errReviewStale) {
		t.Fatalf("competing continuations: %v, %v", a, b)
	}
	q, err = s.loadReview(owner, q.ID)
	if err != nil || q.Status != reviewDone || q.Attempt != 1 {
		t.Fatalf("continuation: %+v, %v", q, err)
	}
	rows, err := s.internalStoreRows(owner, "messages", `where:{thread_id:{eq:$thread},role:{eq:"assistant"},status:{eq:"answered"}}`, "run_id content", map[string]any{"thread": q.Thread})
	if err != nil || len(rows) != 1 || stringMapValue(rows[0], "run_id") != q.resumeRun() || stringMapValue(rows[0], "content") != runner.resp.Answer {
		t.Fatalf("expected exactly one stored answer, got %v, %v", rows, err)
	}
}

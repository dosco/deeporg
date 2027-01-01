package serv

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const workMetricQuery = `query ($id:String!){ gj_review(where:{id:{eq:$id}}){id kind version status actions detail} }`
const workMetricInbox = `query {gj_review {id kind status actions version detail}}`

func workMetricConfig(c *Config) {
	consensusConfig(c)
	c.Core.Tasks.Enabled = true
}

func bindingRow(t *testing.T, s *graphjinService, ctx context.Context, id, status string) map[string]any {
	t.Helper()
	out := reviewGraph(t, s, ctx, workMetricQuery, map[string]any{"id": id})
	var v struct {
		Rows []map[string]any `json:"gj_review"`
	}
	if json.Unmarshal([]byte(out), &v) != nil || len(v.Rows) != 1 || v.Rows[0]["status"] != status || v.Rows[0]["kind"] != "work_metric" {
		t.Fatalf("want %s row %s, got %s", status, id, out)
	}
	return v.Rows[0]
}

func selectWorkMetric(t *testing.T, s *graphjinService, ctx context.Context, id, target, from string) {
	t.Helper()
	row := bindingRow(t, s, ctx, id, from)
	input := map[string]any{"action": "bind_metric", "target": target, "expected_version": row["version"]}
	status := "active"
	if target == "" {
		delete(input, "target")
		input["action"] = "unbind_metric"
		status = "unbound"
	}
	result := reviewGraph(t, s, ctx, reviewChangeQuery, map[string]any{"id": id, "input": input})
	next := bindingRow(t, s, ctx, id, status)
	if !strings.Contains(result, stringMapValue(next, "version")) {
		t.Fatalf("wrong result %s", result)
	}
}

func askMetricTask(t *testing.T, s *graphjinService, ctx context.Context, task, prompt string) threadAgentResponse {
	t.Helper()
	h := &HttpService{}
	h.Store(s)
	thread, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"thread_id": thread["id"], "task_id": task, "instruction": prompt})
	w := postThreadTurn(t, h, ctx, string(body), false)
	var turn threadAgentResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &turn) != nil {
		t.Fatalf("task: %d %s", w.Code, w.Body.String())
	}
	return turn
}

func TestWorkMetricTask(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, workMetricConfig)
	owner := metricMember("user", "org", "Finance")
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "regular answer"}}
	withScriptedAgentRunner(t, runner)
	initial := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	task := workTask(t, s, owner)
	id := workMetricID(task, "")
	if _, _, err := s.learnMetric(owner, "", "MRR", "sum mrr_cents on accounts"); err != nil {
		t.Fatal(err)
	}
	if got := askMetricTask(t, s, owner, task, "MRR"); got.Answer != "regular answer" {
		t.Fatal(got)
	}
	start := bindingRow(t, s, owner, id, "unbound")
	cmd := reviewCommand{ID: id, Action: "bind_metric", Target: initial["id"], Version: stringMapValue(start, "version")}
	for _, other := range []context.Context{metricMember("stranger", "org", "Finance"), metricMember("user", "other", "Finance"), metricMember("user", "org"), withAgentCaller(owner)} {
		if _, err := s.reviewDecision(other, "", cmd); err == nil {
			t.Fatal("unauthorized binding")
		}
	}
	selectWorkMetric(t, s, owner, id, initial["id"], "unbound")
	if _, err := s.reviewDecision(owner, "", cmd); !errors.Is(err, errReviewStale) {
		t.Fatal("stale binding", err)
	}
	if _, err := s.reviewDecision(owner, "another", cmd); err == nil {
		t.Fatal("cross namespace")
	}
	if got := askMetricTask(t, s, owner, task, "MRR"); !strings.Contains(got.Answer, "1460000 cents using the Finance team default") {
		t.Fatal(got)
	}
	ms := &mcpServer{service: s, ctx: owner}
	result, err := ms.handleAskGraphJinAgent(owner, newToolRequest(map[string]any{"task_id": task, "instruction": "What is our MRR?"}))
	if err != nil || result == nil || result.IsError || !strings.Contains(assertToolSuccess(t, result), "1460000 cents using the Finance team default") {
		t.Fatal("MCP lost the explicit definition", result, err)
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=2111100 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	got := askMetricTask(t, s, owner, task, "Write the report")
	if got.Answer != "regular answer" || mapFromAny(got.Evidence)["work_metric"] == nil || !strings.Contains(mustMarshalString(runner.req.Context["published_metric"]), "2111100") {
		t.Fatal(got, runner.req.Context)
	}
	if out := reviewGraph(t, s, owner, workMetricInbox, nil); strings.Contains(out, id) {
		t.Fatal("healthy task in Inbox", out)
	}
	alternate := suggestForReview(t, s, "Finance", "accounts", "sum mrr_cents on accounts")
	next := publishTestMetric(t, s, orgPublisher(t, s, "Finance"), alternate, initial["version"])
	if out := reviewGraph(t, s, owner, workMetricInbox, nil); strings.Count(out, id) != 1 || !strings.Contains(out, "changed") || strings.Contains(out, "2111100") {
		t.Fatal(out)
	}
	if got := askMetricTask(t, s, owner, task, "MRR"); got.Status != gjagent.StatusBlocked || strings.Contains(got.Answer, "1980000 cents") {
		t.Fatal(got)
	}
	selectWorkMetric(t, s, owner, id, next["id"], "changed")
	if got := askMetricTask(t, s, owner, task, "MRR"); !strings.Contains(got.Answer, "1980000 cents") {
		t.Fatal(got)
	}
	if got := askMetricTask(t, s, metricMember("user", "org"), task, "MRR"); got.Status != gjagent.StatusBlocked {
		t.Fatal(got)
	}
	selectWorkMetric(t, s, owner, id, "", "check_failed")
	if got := askMetricTask(t, s, owner, task, "MRR"); got.Answer != "regular answer" {
		t.Fatal(got)
	}
}

func TestWorkMetricRoutine(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, workMetricConfig)
	owner := metricMember("reader", "org", "Finance")
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "unexpected"}}
	withScriptedAgentRunner(t, runner)
	fin := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	watch := workWatch(t, s, owner, "", "What is our MRR?")
	id := workMetricID("", watch)
	if rows, err := s.workMetricRows(owner, "another-route", id); err != nil || len(rows) != 0 {
		t.Fatal("offered routine in a namespace the schedule cannot use", rows, err)
	}
	selectWorkMetric(t, s, owner, id, fin["id"], "unbound")
	expert := orgPublisher(t, s, "Finance")
	stopped := publicationStep(t, s, expert, "Finance", "unpublish", fin["id"], fin["version"])
	publicationStep(t, s, expert, "Finance", "rollback", fin["id"], stopped["version"])
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=1688200 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	r := workTick(t, s, owner, watch)
	messages, err := s.threadMessages(owner, stringMapValue(r, "thread_id"))
	if err != nil || len(messages) != 2 || !strings.Contains(stringMapValue(messages[1], "content"), "1688200 cents") || runner.ctx != nil {
		t.Fatal(r, messages, err)
	}
	orgTeamDefault(t, s, "Sales", activeMetricFormula)
	publishOrganization(t, s)
	org := consensusFor(t, s, "Finance", "published").item.state.Published
	selectWorkMetric(t, s, owner, id, org.ID, "active")
	r = workTick(t, s, owner, watch)
	if r["answer_status"] != gjagent.StatusAnswered {
		t.Fatal(r)
	}
	consensusStep(t, s, "Sales", "published", "withdraw_organization")
	for range 2 {
		r = workTick(t, s, owner, watch)
		if r["answer_status"] != gjagent.StatusBlocked || r["review_id"] != id || runner.ctx != nil {
			t.Fatal(r)
		}
	}
	if out := reviewGraph(t, s, owner, workMetricInbox, nil); strings.Count(out, id) != 1 || !strings.Contains(out, "unavailable") {
		t.Fatal(out)
	}
	if out := reviewGraph(t, s, orgPublisher(t, s, "Sales"), workMetricInbox, nil); strings.Contains(out, id) {
		t.Fatal("private routine leaked", out)
	}
	selectWorkMetric(t, s, owner, id, "", "unavailable")
}

func TestLiveReviewWorkMetrics(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("run scripts/agent-review-eval.sh")
	}
	s, db, setup := newMetricServiceWithConfig(t, func(c *Config) { liveReviewConfig(c); ruleConfig(c); workMetricConfig(c) })
	// Both runs need a verified currency before converting cents to dollars.
	m := measureBinding{Database: "app", Schema: "main", Table: "subscriptions", Column: "mrr_cents", Unit: "cents", Scale: 2, Currency: "USD"}
	if err := s.saveOperating(setup, "installation", operatingLayer{operatingSettings: operatingSettings{Measures: []measureBinding{m}}}); err != nil {
		t.Fatal(err)
	}
	mixedOrganizationDefaults(t, s)
	brief := consensusStep(t, s, "Sales", "proposed", "assist_organization")
	note := stringMapValue(mapFromAny(brief["detail"]), "draft")
	if !strings.Contains(strings.ToLower(note), "active") || !strings.Contains(note, "?") {
		t.Fatal(note)
	}
	publishOrganization(t, s)
	org := consensusFor(t, s, "Finance", "published").item.state.Published
	ctx := metricMember("reader", "org")
	task := workTask(t, s, ctx)
	prompt := "Give me one sentence for our weekly update with the published MRR in dollars and which subscriptions count."
	watch := workWatch(t, s, ctx, "", prompt)
	for _, id := range []string{workMetricID(task, ""), workMetricID("", watch)} {
		selectWorkMetric(t, s, ctx, id, org.ID, "unbound")
	}
	check := func(answer, want, wrong string) {
		t.Helper()
		t.Logf("model=%s selector=%s answer=%s", os.Getenv("GJ_REVIEW_MODEL"), os.Getenv("GJ_AGENT_SELECTION_MODEL"), answer)
		line := strings.ReplaceAll(strings.ToLower(answer), ",", "")
		amount := regexp.MustCompile(`(?:(?:[$]|\busd)\s*` + want + `(?:\.00)?(?:[^.\w]|\.(?:\D|$)|$)|(?:^|[^.\w])` + want + `(?:\.00)?\s*(?:dollars|usd)\b)`)
		if !amount.MatchString(line) || strings.Contains(line, wrong) || !regexp.MustCompile(`\bactive\b`).MatchString(line) {
			t.Fatal(answer)
		}
	}
	turn := askMetricTask(t, s, ctx, task, prompt)
	if turn.Status != gjagent.StatusAnswered || mapFromAny(turn.Evidence)["work_metric"] == nil {
		t.Fatal(turn)
	}
	check(turn.Answer, "14600", "19800")
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=1789100 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	r := workTick(t, s, ctx, watch)
	msg, err := s.threadMessages(ctx, stringMapValue(r, "thread_id"))
	if err != nil || len(msg) != 2 || r["answer_status"] != gjagent.StatusAnswered || r["review_id"] != nil {
		t.Fatal(r, msg, err)
	}
	check(stringMapValue(msg[1], "content"), "17891", "14600")
	consensusStep(t, s, "Finance", "published", "withdraw_organization")
	if r := workTick(t, s, ctx, watch); r["answer_status"] != gjagent.StatusBlocked || r["review_id"] != workMetricID("", watch) {
		t.Fatal(r)
	}
}

func TestWorkMetricCheckFailureAndGoalChange(t *testing.T) {
	s, db, _ := newMetricServiceWithConfig(t, workMetricConfig)
	ctx := metricMember("reader", "org", "Finance")
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "unexpected"}}
	withScriptedAgentRunner(t, runner)
	fin := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	task := workTask(t, s, ctx)
	id := workMetricID(task, "")
	selectWorkMetric(t, s, ctx, id, fin["id"], "unbound")
	scope := workMetricScope("reader", "org", "")
	before, err := s.workMetric(ctx, scope, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents = NULL WHERE status='active'"); err != nil {
		t.Fatal(err)
	}
	var actions int
	req := gjagent.Request{TaskID: task, Instruction: "MRR", Observer: func(gjagent.ActionEvent) { actions++ }}
	got, err := s.taskMetricRunner(ctx, req, runner).Run(ctx, req)
	if err != nil || got.Status != gjagent.StatusBlocked || runner.ctx != nil || actions != 0 {
		t.Fatal(got, err, actions)
	}
	bindingRow(t, s, ctx, id, "check_failed")
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents = 310000 WHERE status='active'"); err != nil {
		t.Fatal(err)
	}
	selectWorkMetric(t, s, ctx, id, fin["id"], "check_failed")
	before.Failed = true
	if err := s.saveWorkMetric(ctx, scope, &before); !errors.Is(err, errReviewStale) {
		t.Fatal("stale check overwrote a newer link", err)
	}
	req.Context = map[string]any{"published_metric": map[string]any{"value": 123}}
	got, err = s.taskMetricRunner(ctx, req, runner).Run(ctx, req)
	if err != nil || !strings.Contains(got.Answer, "310000 cents") || actions != 1 || runner.ctx != nil {
		t.Fatal(got, err, actions)
	}
	selection := bindingRow(t, s, ctx, id, "active")
	if _, err := newTaskControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: tasksRootTable, Operation: "update", Where: map[string]any{"id": task}, Input: map[string]any{"goal": "Now report on a different region"}}); err != nil {
		t.Fatal(err)
	}
	bindingRow(t, s, ctx, id, "work_changed")
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: id, Action: "unbind_metric", Version: stringMapValue(selection, "version")}); !errors.Is(err, errReviewStale) {
		t.Fatal(err)
	}
	if got := askMetricTask(t, s, ctx, task, "Write my report"); got.Status != gjagent.StatusBlocked || runner.ctx != nil {
		t.Fatal(got)
	}
}

func TestWorkMetricRoutineAuthority(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) { workMetricConfig(c); serviceReviewConfig(c) })
	owner := contextWithUserRole(metricMember("admin_1", "org", "Finance", "Sales"), "admin")
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "unexpected"}}
	withScriptedAgentRunner(t, runner)
	profile := createOpsAgent(t, s)
	blocked := orgTeamDefault(t, s, "Finance", "sum mrr_cents on accounts")
	allowed := orgTeamDefault(t, s, "Sales", "sum mrr_cents on subscriptions")
	watch := workProfileWatch(t, s, owner, "", "MRR", profile)
	id := workMetricID("", watch)
	start := bindingRow(t, s, owner, id, "unbound")
	// The admin can read accounts, the service role cannot.
	if _, err := s.reviewDecision(owner, "", reviewCommand{ID: id, Action: "bind_metric", Target: blocked["id"], Version: stringMapValue(start, "version")}); !errors.Is(err, errReviewComparison) {
		t.Fatal("expected service data check to fail", err)
	}
	selectWorkMetric(t, s, owner, id, allowed["id"], "unbound")
	r := workTick(t, s, owner, watch)
	msg, err := s.threadMessages(owner, stringMapValue(r, "thread_id"))
	if err != nil || len(msg) != 2 || !strings.Contains(stringMapValue(msg[1], "content"), "1460000 cents") || runner.ctx != nil {
		t.Fatal(r, msg, err)
	}
	s.conf().Agent.ServiceIdentity.UserID = "rotated"
	bindingRow(t, s, owner, id, "work_changed")
	if r := workTick(t, s, owner, watch); r["answer_status"] != gjagent.StatusBlocked || r["review_id"] != id || runner.ctx != nil {
		t.Fatal(r)
	}
}

func TestWorkMetricInvalidatesEarlierDraft(t *testing.T) {
	s, ctx, _, task := workFixture(t)
	teamMetricConfig(s.conf())
	ctx = metricMember("owner", "org", "Finance")
	revision := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	thread, draft := workThread(t, s, ctx, task, workPrompt)
	id := workMetricID(task, "")
	selectWorkMetric(t, s, ctx, id, revision["id"], "unbound")
	selectWorkMetric(t, s, ctx, id, "", "active")
	if _, err := s.reviewDecision(ctx, "", workSend(draft.ID, thread)); err == nil {
		t.Fatal("earlier draft survived a change of definition")
	}
}

func TestWorkMetricTeamTaskNeedsLiveMembershipToResume(t *testing.T) {
	s, _, runner, task := workFixture(t)
	teamMetricConfig(s.conf())
	s.conf().ReviewDelegations = []ReviewDelegation{backgroundOwner("owner", "org", "user")}
	ctx := metricMember("owner", "org", "Finance")
	fin := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	id := workMetricID(task, "")
	selectWorkMetric(t, s, ctx, id, fin["id"], "unbound")
	thread, draft := workThread(t, s, ctx, task, workPrompt)
	send := workSend(draft.ID, thread)
	row, err := s.reviewDecision(ctx, "", send)
	if err != nil {
		t.Fatal(err)
	}
	if mapFromAny(row["detail"])["background_offer"] != nil {
		t.Fatal("offered a continuation that cannot verify membership")
	}
	reviewer := metricMember("expert", "org", "Finance leads")
	if _, err := s.reviewDecision(reviewer, "", reviewCommand{ID: draft.ID, Action: "answer", Version: stringMapValue(row, "version"), Value: send.Options[0]}); err != nil {
		t.Fatal(err)
	}
	q := mustReview(t, s, draft.ID)
	resume := reviewCommand{ID: q.ID, Action: "continue", Version: q.Version}
	if _, err := s.reviewDecision(metricMember("owner", "org"), "", resume); err == nil {
		t.Fatal("spent the decision without current group claims")
	}
	runner.resp = gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Done."}
	if _, err := s.reviewDecision(ctx, "", resume); err != nil {
		t.Fatal(err)
	}
	if mustReview(t, s, draft.ID).Status != reviewDone || runner.req.Context["published_metric"] == nil {
		t.Fatal("could not resume under current membership")
	}
	bindingRow(t, s, ctx, id, "active")
}

func TestWorkMetricRoutineGrantAfterLeavingTeam(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, workMetricConfig)
	withScriptedAgentRunner(t, &scriptedAgentRunner{})
	owner := metricMember("reader", "org", "Finance")
	fin := orgTeamDefault(t, s, "Finance", activeMetricFormula)
	watch := workWatch(t, s, owner, "", "MRR")
	id := workMetricID("", watch)
	selectWorkMetric(t, s, owner, id, fin["id"], "unbound")
	former := metricMember("reader", "org")
	if tick := workTick(t, s, former, watch); tick["answer_status"] != gjagent.StatusAnswered {
		t.Fatal(tick)
	}
	if rows, err := s.workMetricRows(former, "", ""); err != nil || len(rows) != 0 {
		t.Fatal("false Inbox alert for a healthy routine", rows, err)
	}
	row := bindingRow(t, s, former, id, "active")
	if mapFromAny(row["detail"])["current"] != nil || strings.Contains(mustMarshalString(row), "Finance") {
		t.Fatal("interactive access to a former team's definition", row)
	}
	selectWorkMetric(t, s, former, id, "", "active")
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func (f *shareFixture) plainTurn(t *testing.T, question, answer string) {
	t.Helper()
	ctx := f.scoped(t, f.manager)
	req := gjagent.Request{Instruction: question}
	r, err := f.svc.prepareThreadRun(ctx, f.tid, &req)
	if err != nil {
		t.Fatal(err)
	}
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer}}
	_, err = r.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *shareFixture) removeSource(t *testing.T, m workspaceMembership) {
	t.Helper()
	d := f.svc.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(p.Assignments, m.owner())
	if _, err = d.savePolicy(t.Context(), m.ID, 0, p); err != nil {
		t.Fatal(err)
	}
}

func (f *shareFixture) publish(t *testing.T, c threadShareChange) string {
	t.Helper()
	c.Action = "preview"
	c.Preview = f.action(t, c, 200)["preview"].(string)
	c.Action = "share"
	c.Approved = c.Mode != ""
	u, err := url.Parse(f.action(t, c, 200)["link"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return f.path() + "&grant=" + u.Query().Get("grant")
}

func TestSharedThreadIntelligentBoundary(t *testing.T) {
	f := newShareFixture(t)
	f.plainTurn(t, "Can we investigate?", "Yes.")
	f.turn(t, "sensitive question")
	f.plainTurn(t, "Repeat it", "Still 42")
	c := threadShareChange{Action: "analyze", Version: "new", Recipient: f.member.owner(), Through: 6}
	all := f.action(t, c, 200)
	if all["readable_through"] != float64(6) || all["can_release"] != false {
		t.Fatal(all)
	}
	f.removeSource(t, f.member)
	out := f.action(t, c, 200)
	if out["readable_through"] != float64(2) || out["can_release"] != true || !strings.Contains(jsonText(out), `"kind":"source"`) || !strings.Contains(jsonText(out), `"source":"app"`) || strings.Contains(jsonText(out), "sensitive") {
		t.Fatal(out)
	}
	c.Action = "preview"
	f.action(t, c, 422)
	c.Through = 2
	path := f.publish(t, c)
	check := func(contains, excludes string) {
		t.Helper()
		w := shareRequest(f.api, f.reader, path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), contains) || strings.Contains(w.Body.String(), excludes) || strings.Contains(w.Body.String(), "private trace") {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	check("Yes.", "sensitive")
	c.Version = "0"
	c.Through = 6
	c.Mode = shareSummary
	c.Summary = "Review demand."
	preview := f.action(t, c, 200)
	if strings.Contains(jsonText(preview), "sensitive") || preview["summary"] != c.Summary || preview["readable_through"] != float64(2) {
		t.Fatal(preview)
	}
	c.Preview = preview["preview"].(string)
	c.Action = "share"
	f.action(t, c, 422)
	c.Approved = true
	c.Summary = "changed after preview"
	f.action(t, c, 409)
	c.Summary = ""
	c.Mode = shareFull
	f.action(t, c, 409)
	check("Yes.", "sensitive")
	c.Mode = shareSummary
	c.Summary = "Review demand."
	if got := f.publish(t, c); got != path {
		t.Fatal(got)
	}
	check(c.Summary, "42")
	check("Yes.", "sensitive")
	if w := shareRequest(f.api, f.reader, path+"&after=2&version=1", ""); w.Code != 404 {
		t.Fatal("unapproved continuation")
	}
	list := f.action(t, threadShareChange{}, 200)
	if strings.Contains(jsonText(list), c.Summary) || !strings.Contains(jsonText(list), "replace") {
		t.Fatal(list)
	}
	c.Mode = shareFull
	c.Summary = ""
	c.Version = "1"
	f.publish(t, c)
	check("Still 42", "Review demand.")
	f.turn(t, "later")
	check("sensitive", "later")
	// A release is neither a permission grant nor authority to query the table.
	if core.SourceAccessAllowed(f.scoped(t, f.reader), "app", false) {
		t.Fatal("source granted")
	}
	s := f.svc
	db, kind, _ := s.threadDB()
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "messages")
	if _, err := db.Exec("UPDATE "+table+" SET content='new private text' WHERE thread_id=? AND seq=4", f.tid); err != nil {
		t.Fatal(err)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 404 {
		t.Fatal("changed content released")
	}
}

func TestSharedThreadSummaryOnly(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "private question")
	f.removeSource(t, f.member)
	c := threadShareChange{Action: "analyze", Version: "new", Recipient: f.member.owner(), Through: 2}
	plan := f.action(t, c, 200)
	if plan["readable_through"] != float64(0) || plan["can_release"] != true {
		t.Fatal(plan)
	}
	c.Mode = shareSummary
	c.Summary = "Sales should review order volumes."
	path := f.publish(t, c)
	w := shareRequest(f.api, f.reader, path, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"messages":[]`) || strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), c.Summary) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := shareRequest(f.api, f.manager, path, ""); w.Code != 404 {
		t.Fatal("recipient mixup")
	}
	f.removeSource(t, f.owner)
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 404 {
		t.Fatal("stale share")
	}
	if !strings.Contains(jsonText(f.action(t, threadShareChange{}, 200)), `"needs_review":true`) {
		t.Fatal("stale status")
	}
}

func TestSharedThreadNoDisclosure(t *testing.T) {
	f := newShareFixture(t)
	f.plainTurn(t, "Question", "Yes")
	f.turn(t, "orders")
	f.removeSource(t, f.member)
	for _, key := range []string{"app.orders", "app", "*"} {
		f.svc.conf().Core.Threads.NoDisclosure = []string{key}
		c := threadShareChange{Action: "analyze", Version: "new", Recipient: f.member.owner(), Through: 4}
		plan := f.action(t, c, 200)
		if plan["can_release"] != false || plan["stop"] != "protected" || plan["readable_through"] != float64(2) {
			t.Fatal(plan)
		}
		c.Action = "preview"
		c.Mode = shareFull
		f.action(t, c, 422)
		c.Mode = shareSummary
		c.Summary = "summary"
		f.action(t, c, 422)
		c.Action = "draft"
		f.action(t, c, 422)
	}
	f.svc.conf().Core.Threads.NoDisclosure = nil
	f.svc.conf().Core.Threads.DisableExecutionAudit = true
	f.turn(t, "missing audit")
	c := threadShareChange{Action: "analyze", Version: "new", Recipient: f.member.owner(), Through: 6}
	plan := f.action(t, c, 200)
	if plan["can_release"] != false || plan["stop"] != "unverified" || plan["readable_through"] != float64(2) {
		t.Fatal(plan)
	}
	c.Action = "preview"
	c.Mode = shareFull
	f.action(t, c, 422)
	c.Mode = shareSummary
	c.Summary = "no"
	f.action(t, c, 422)
}

type draftClient struct {
	ax.AIClient
	calls     []string
	responses []string
	afterCall func(int)
}

func (m *draftClient) Chat(_ context.Context, req map[string]ax.Value, _ map[string]ax.Value) (ax.Value, error) {
	raw, _ := json.Marshal(req)
	m.calls = append(m.calls, string(raw))
	if m.afterCall != nil {
		m.afterCall(len(m.calls))
	}
	if len(m.calls) > len(m.responses) {
		return nil, errors.New("unexpected summary model call")
	}
	if m.responses[len(m.calls)-1] == "" {
		return nil, errors.New("model unavailable with secret diagnostic")
	}
	return map[string]ax.Value{"results": []ax.Value{map[string]ax.Value{"content": m.responses[len(m.calls)-1]}}, "model_usage": map[string]ax.Value{"tokens": map[string]ax.Value{"prompt_tokens": 70, "completion_tokens": 4}}}, nil
}

const approvedShareReview = `{"visible_basis":"none","counterexample":"none","reader_fact":"none","scope_check":"none","work_gaps":"none","verdict":"accept","issue":"none","why":"none","preserve":"none"}`

func TestSharedThreadDraft(t *testing.T) {
	f := newShareFixture(t)
	agent := &f.svc.conf().Agent
	agent.Provider, agent.Model, agent.APIKeyEnv = "openai", "worker-test-model", "SUMMARY_WORKER_KEY"
	agent.Lead.Provider, agent.Lead.Model, agent.Lead.APIKeyEnv = "anthropic", "lead-test-model", "SUMMARY_LEAD_KEY"
	model := &draftClient{responses: []string{`{"summary":"Review order volumes."}`, approvedShareReview}}
	f.svc.agentClientFactory = func(conf gjagent.Config) (ax.AIClient, error) {
		if conf.Model != agent.Lead.Model || conf.Provider != agent.Lead.Provider || conf.APIKeyEnv != agent.Lead.APIKeyEnv {
			t.Fatalf("summary used provider %q, model %q and key variable %q instead of the lead configuration", conf.Provider, conf.Model, conf.APIKeyEnv)
		}
		return model, nil
	}
	f.plainTurn(t, "visible topic", "Understood")
	f.turn(t, "only restricted topic")
	f.removeSource(t, f.member)
	c := threadShareChange{Action: "draft", Recipient: f.member.owner(), Version: "new", Through: 4, Instruction: "Make it shorter", Summary: "long draft"}
	f.action(t, c, 409)
	c.Analysis = "stale"
	f.action(t, c, 409)
	if len(model.calls) != 0 {
		t.Fatal("drafted without a current access check")
	}
	c.Action = "analyze"
	c.Analysis = f.action(t, c, 200)["analysis"].(string)
	c.Action = "draft"
	out := f.action(t, c, 200)
	if out["summary"] != "Review order volumes." || len(model.calls) != 2 {
		t.Fatal(out, len(model.calls))
	}
	for _, want := range []string{"Make it shorter", "long draft", "only restricted topic", "Order count 42", "app"} {
		if !strings.Contains(model.calls[0], want) {
			t.Fatal(want, model.calls[0])
		}
	}
	if strings.Contains(model.calls[0], "visible topic") {
		t.Fatal("visible text sent to writer")
	}
	for _, want := range []string{"visible topic", "Understood", "only restricted topic", "Order count 42", "Review order volumes.", "reader_fact", "verdict"} {
		if !strings.Contains(model.calls[1], want) {
			t.Fatalf("missing %s in review", want)
		}
	}
	for _, ban := range []string{"long draft", "Make it shorter"} {
		if strings.Contains(model.calls[1], ban) {
			t.Fatal("writer context carried into review")
		}
	}
	for _, ban := range []string{"private trace", "execute_graphql", "filter-literal"} {
		if strings.Contains(strings.Join(model.calls, ""), ban) {
			t.Fatal(ban)
		}
	}
	if f.action(t, threadShareChange{}, 200)["version"] != "new" {
		t.Fatal("draft published")
	}
}

func TestSharedThreadDraftOutlivesServerWriteTimeout(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "check orders")
	f.removeSource(t, f.member)
	const writeTimeout = 200 * time.Millisecond
	model := &draftClient{
		responses: []string{`{"summary":"Check demand before ordering."}`, approvedShareReview},
		afterCall: func(i int) {
			if i == 2 {
				time.Sleep(2 * writeTimeout)
			}
		},
	}
	f.svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Version: "new", Through: 2, Mode: shareSummary}
	c.Analysis = f.action(t, c, 200)["analysis"].(string)
	c.Action = "draft"

	done := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		f.api.ServeHTTP(w, r.WithContext(f.manager))
	}))
	server.Config.WriteTimeout = writeTimeout
	server.Start()
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	r, err := client.Post(server.URL+f.path(), "application/json", strings.NewReader(jsonText(c)))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	<-done
	var result struct{ Summary string }
	if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 200 || result.Summary != "Check demand before ordering." || len(model.calls) != 2 {
		t.Fatalf("draft response = %d %+v, model calls = %d", r.StatusCode, result, len(model.calls))
	}
}

func TestSharedThreadReviewWithoutReadablePrefix(t *testing.T) {
	const unsafe = `{"summary":"The secret client placed 42 orders."}`
	const fixed = `{"summary":"Check demand before ordering."}`
	const accept = approvedShareReview
	const reject = `{"visible_basis":"none","counterexample":"none","reader_fact":"Protected buyer fact","scope_check":"none","work_gaps":"none","verdict":"privacy","issue":"The secret client","why":"Identifies the only buyer","preserve":"Check demand before ordering."}`
	qualityVeto := func(verdict string) string {
		return jsonText(map[string]string{
			"visible_basis": "none", "counterexample": "none", "reader_fact": "none", "scope_check": "none", "work_gaps": "none", "verdict": verdict,
			"issue": "The secret client", "why": "The handoff needs an authorized demand check.", "preserve": "Check demand before ordering.",
		})
	}
	for _, tc := range []struct {
		name    string
		outputs []string
		status  int
	}{
		{"privacy", []string{unsafe, reject, fixed, accept}, 200},
		{"inferred approver", []string{unsafe, qualityVeto("authority"), fixed, accept}, 200},
		{"accuracy", []string{unsafe, qualityVeto("inaccurate"), fixed, accept}, 200},
		{"missing action", []string{unsafe, qualityVeto("incomplete"), fixed, accept}, 200},
		{"second rejection", []string{unsafe, reject, fixed, qualityVeto("incomplete")}, 422},
		{"writer unavailable", []string{""}, 422},
		{"review unavailable", []string{unsafe, ""}, 422},
		{"repair unavailable", []string{unsafe, reject, ""}, 422},
		{"fresh review unavailable", []string{unsafe, reject, fixed, ""}, 422},
		{"empty edit brief", []string{unsafe, strings.Replace(accept, "accept", "privacy", 1)}, 422},
		{"contradictory acceptance", []string{unsafe, strings.Replace(reject, "privacy", "accept", 1)}, 422},
		{"missing verdict", []string{unsafe, `{"summary":"accept"}`}, 422},
		{"unexpected verdict", []string{unsafe, `{"verdict":"accept even though secret"}`}, 422},
		{"email", []string{`{"summary":"Contact secret@example.invalid."}`, fixed, accept}, 200},
		{"link", []string{`{"summary":"Visit https://secret.invalid"}`, `{"summary":"Visit www.secret.invalid"}`}, 422},
		{"policy change during draft", []string{unsafe}, 409},
		{"policy change during review", []string{unsafe, accept}, 409},
		{"policy change before repair", []string{unsafe, reject}, 409},
		{"policy change during repair", []string{unsafe, reject, fixed}, 409},
		{"policy change during recheck", []string{unsafe, reject, fixed, accept}, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newShareFixture(t)
			f.turn(t, "check orders")
			f.removeSource(t, f.member)
			model := &draftClient{responses: tc.outputs}
			if tc.status == 409 {
				model.afterCall = func(i int) {
					if i == len(tc.outputs) {
						f.removeSource(t, f.owner)
					}
				}
			}
			f.svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
			c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Version: "new", Through: 2}
			c.Analysis = f.action(t, c, 200)["analysis"].(string)
			c.Action = "draft"
			got := f.action(t, c, tc.status)
			if len(model.calls) != len(tc.outputs) || strings.Contains(jsonText(got), "secret") ||
				strings.Contains(jsonText(got), "Identifies the only buyer") {
				t.Fatalf("returned rejected text or wrong number of calls: %v, %d", got, len(model.calls))
			}
			if tc.status == 200 {
				last := model.calls[len(model.calls)-1]
				if got["summary"] != "Check demand before ordering." || !strings.Contains(last, "Check demand before ordering.") || strings.Contains(last, "placed 42 orders") {
					t.Fatalf("repair did not get fresh review: %v", got)
				}
				if len(model.calls) == 4 {
					for _, phrase := range []string{"The secret client", "Check demand before ordering."} {
						if !strings.Contains(model.calls[2], phrase) {
							t.Errorf("repair missing %q", phrase)
						}
					}
					if strings.Contains(model.calls[2], "placed 42 orders") ||
						strings.Contains(strings.Join(model.calls[2:], "")+jsonText(got), "Protected buyer fact") {
						t.Error("rejected draft or inferred fact escaped its intended call")
					}
					if tc.outputs[1] == reject && (!strings.Contains(model.calls[2], "Identifies the only buyer") ||
						!strings.Contains(last, "Identifies the only buyer")) {
						t.Error("missing grounded disclosure reason in repair or recheck")
					}
				}
			} else if got["summary"] != nil {
				t.Fatalf("review failed but draft returned: %v", got)
			}
			if f.action(t, threadShareChange{}, 200)["version"] != "new" {
				t.Fatal("draft changed audience")
			}
		})
	}
}

func TestSharedThreadSummaryPagingAndPolicyChange(t *testing.T) {
	f := newShareFixture(t)
	for i := 0; i < sharePageSize/2+1; i++ {
		f.plainTurn(t, "question", "answer")
	}
	f.turn(t, "restricted question")
	f.removeSource(t, f.member)
	c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Version: "new", Through: sharePageSize + 4}
	c.Analysis = f.action(t, c, 200)["analysis"].(string)
	c.Mode, c.Summary = shareSummary, "Review the recommendation."
	path := f.publish(t, c)
	read := func(query string, status int, summary bool) {
		t.Helper()
		w := shareRequest(f.api, f.reader, path+query, "")
		body := w.Body.String()
		if w.Code != status || strings.Contains(body, c.Summary) != summary || strings.Contains(body, "restricted question") || strings.Contains(body, "Order count") {
			t.Fatal(w.Code, body)
		}
	}
	read("", 200, false)
	read("&after=49&version=0", 404, false)
	read("&after=50&version=0", 200, true)
	read("&after=52&version=0", 404, false)

	// Even a label rename changes the revision without revoking either grant.
	d := f.svc.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Labels[0].Name = "Sales reader"
	if _, err = d.savePolicy(t.Context(), f.member.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	read("", 404, false)
	read("&after=50&version=0", 404, false)
	c.Version, c.Action = "0", "preview"
	f.action(t, c, 409)
	c.Action = "analyze"
	c.Analysis = f.action(t, c, 200)["analysis"].(string)
	if f.publish(t, c) != path {
		t.Fatal("expected reapproval of the same link")
	}
	read("&after=50&version=0", 404, false)
	read("&after=50&version=1", 200, true)
	f.action(t, threadShareChange{Action: "revoke", Version: "1", Grant: strings.Split(path, "&grant=")[1]}, 200)
	read("&after=50&version=1", 404, false)
}

func TestSharedThreadExceptionsArePerRecipient(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := t.Context()
	casey := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "casey"})
	p, _, err := s.workspaceMemberships(casey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspaceDirectory.setMember(ctx, f.owner.ID, p.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	memberships, err := s.workspaceDirectory.memberships(ctx, p)
	if err != nil || len(memberships) != 1 {
		t.Fatal("membership", err)
	}
	casey = context.WithValue(casey, workspaceRequestedKey{}, f.owner.ID)
	f.turn(t, "sensitive question")
	f.removeSource(t, f.member)
	f.removeSource(t, memberships[0])
	limited := threadShareChange{Recipient: f.member.owner(), Through: 2, Version: "new", Mode: shareSummary, Summary: "Follow up on sales."}
	first := f.publish(t, limited)
	full := threadShareChange{Recipient: memberships[0].owner(), Through: 2, Version: "0", Mode: shareFull}
	second := f.publish(t, full)
	for _, tc := range []struct {
		ctx             context.Context
		path            string
		status          int
		summary, detail bool
	}{
		{f.reader, first, 200, true, false},
		{casey, second, 200, false, true},
		{f.reader, second, 404, false, false},
		{casey, first, 404, false, false},
	} {
		w := shareRequest(f.api, tc.ctx, tc.path, "")
		body := w.Body.String()
		if w.Code != tc.status || strings.Contains(body, limited.Summary) != tc.summary || strings.Contains(body, "Order count 42") != tc.detail || strings.Contains(body, "app.orders") {
			t.Fatalf("recipient content mismatch: %d %s", w.Code, body)
		}
	}
	a, _, err := s.loadThreadShares(f.scoped(t, f.manager), f.tid)
	if err != nil || len(a.Editions) != 1 || len(a.Recipients) != 2 {
		t.Fatal("expected one shared cutoff with two separate approvals", err)
	}
}

func TestSharedThreadCombinedReview(t *testing.T) {
	const draft = `{"summary":"Use the yellow tag. Keep the schedule."}`
	const veto = `{"visible_basis":"The visible message maps the tag to the replacement worker.","counterexample":"none","reader_fact":"Private replacement fact","scope_check":"Private scope comparison","work_gaps":"Missing work finding","verdict":"privacy","issue":"yellow tag","why":"Links to one worker","preserve":"Keep the schedule."}`
	const clean = `{"summary":"Keep the schedule."}`
	const accept = approvedShareReview
	const incomplete = `{"visible_basis":"none","counterexample":"Private alternative finding","reader_fact":"none","scope_check":"none","work_gaps":"Missing work finding","verdict":"incomplete","issue":"Missing instructions","why":"Must retain the authorized work","preserve":"Keep the schedule."}`
	for _, tc := range []struct {
		name    string
		replies []string
		status  int
	}{
		{"single review", []string{clean, accept}, 200},
		{"accept with alternative", []string{clean, strings.Replace(accept, `"counterexample":"none"`, `"counterexample":"Private alternative finding"`, 1)}, 200},
		{"veto and one repair", []string{draft, veto, clean, accept}, 200},
		{"repeat blocked", []string{draft, veto, `{"summary":"Use the YELLOW-tag!"}`}, 422},
		{"repair introduces disclosure", []string{clean, incomplete, draft, veto}, 422},
		{"accept with a private finding", []string{clean, strings.Replace(accept, `"reader_fact":"none"`, `"reader_fact":"Private replacement fact"`, 1)}, 422},
		{"accept with missing work", []string{clean, strings.Replace(accept, `"work_gaps":"none"`, `"work_gaps":"Missing work finding"`, 1)}, 422},
		{"veto with contradictory alternative", []string{draft, strings.Replace(veto, `"counterexample":"none"`, `"counterexample":"Private alternative finding"`, 1)}, 422},
		{"ungrounded veto", []string{draft, strings.Replace(veto, `"issue":"yellow tag"`, `"issue":"other text"`, 1)}, 422},
		{"second veto", []string{draft, veto, `{"summary":"Use the gold label."}`, strings.Replace(veto, `"issue":"yellow tag"`, `"issue":"gold label"`, 1)}, 422},
		{"access changed during review", []string{clean, accept}, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newShareFixture(t)
			const configuredModel = "summary-test-model"
			f.svc.conf().Agent.Model = configuredModel
			f.plainTurn(t, "Who gets a yellow tag?", "Only the replacement worker.")
			f.turn(t, "private topic")
			f.removeSource(t, f.member)
			model := &draftClient{responses: tc.replies}
			if tc.status == 409 {
				model.afterCall = func(i int) {
					if i == 2 {
						f.removeSource(t, f.owner)
					}
				}
			}
			f.svc.agentClientFactory = func(conf gjagent.Config) (ax.AIClient, error) {
				if conf.Model != configuredModel {
					t.Fatalf("combined review got model %q, want %q", conf.Model, configuredModel)
				}
				return model, nil
			}
			c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Version: "new", Through: 4}
			c.Analysis = f.action(t, c, 200)["analysis"].(string)
			c.Action = "draft"
			got := f.action(t, c, tc.status)
			if len(model.calls) != len(tc.replies) || strings.Contains(jsonText(got), "Private replacement fact") ||
				strings.Contains(jsonText(got), "Missing work finding") ||
				strings.Contains(jsonText(got), "Private scope comparison") ||
				strings.Contains(strings.Join(model.calls, "")+jsonText(got), "Private alternative finding") ||
				strings.Contains(jsonText(got), "yellow") {
				t.Fatal("invalid draft flow or feedback in response", got, len(model.calls))
			}
			review := model.calls[1]
			if !strings.Contains(review, "Only the replacement worker.") || !strings.Contains(review, "private topic") {
				t.Fatal("combined reviewer must receive both sides of the transcript")
			}
			if tc.status == 200 && got["summary"] != "Keep the schedule." {
				t.Fatal(got)
			}
			if len(model.calls) >= 3 && !strings.Contains(model.calls[2], "Only the replacement worker.") {
				t.Fatal("repair must receive the recipient's readable prefix")
			}
			if tc.status == 200 && len(model.calls) == 4 {
				repair, recheck := model.calls[2], model.calls[3]
				if !strings.Contains(repair, "Links to one worker") || !strings.Contains(recheck, "Links to one worker") ||
					strings.Contains(repair+recheck, "Private replacement fact") ||
					strings.Contains(repair+recheck, "Missing work finding") ||
					strings.Contains(repair+recheck, "Private scope comparison") ||
					strings.Contains(recheck, "Use the yellow tag. Keep the schedule.") {
					t.Fatal("only grounded exclusions should reach repair and review")
				}
			}
		})
	}
}

func TestSharedThreadSummaryPrivateLiterals(t *testing.T) {
	f := newShareFixture(t)
	f.plainTurn(t, "Reference?", "TKT-999")
	f.turn(t, "For TKT-999 see XR-672, $48,500, 17698245 or private@example.net")
	f.removeSource(t, f.member)
	c := threadShareChange{Action: "analyze", Recipient: f.member.owner(), Version: "new", Through: 4}
	c.Analysis = f.action(t, c, 200)["analysis"].(string)
	c.Mode = shareSummary
	c.Action = "preview"
	c.Summary = "Use TKT-999."
	c.Preview = f.action(t, c, 200)["preview"].(string)
	for _, text := range []string{"use xr 672", "USD 48,500", "17-698-245", "PRIVATE@example.net"} {
		c.Summary = text
		c.Action = "preview"
		f.action(t, c, 422)
		c.Action = "share"
		c.Approved = true
		f.action(t, c, 422)
	}
	model := &draftClient{responses: []string{`{"summary":"Use XR-672."}`, `{"summary":"Use xr 672."}`}}
	f.svc.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	c.Action, c.Summary, c.Approved = "draft", "", false
	f.action(t, c, 422)
	if len(model.calls) != 2 {
		t.Fatal("private reference reached model review")
	}
}

func TestSharedThreadSummaryLiteralBoundaries(t *testing.T) {
	plan := shareAnalysis{Readable: 1, messages: []sharedMessage{{Content: "Public TKT-123."}, {Content: "TKT-123 and ABC-900. €1 plus $65,700. See https://example.net/details or b@example.net"}}}
	for _, text := range []string{"abc 900", "The amount is 65700.", "B@EXAMPLE.NET", "https://example.net/details", "€1"} {
		if !plan.copiesPrivateLiteral(text) {
			t.Errorf("missed %q", text)
		}
	}
	for _, text := range []string{"Use TKT-123.", "Use ABC-9000.", "Bring 12 copies.", "Check the details."} {
		if plan.copiesPrivateLiteral(text) {
			t.Errorf("blocked %q", text)
		}
	}
}

package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	jwt "github.com/golang-jwt/jwt/v5"
)

type shareFixture struct {
	svc             *graphjinService
	manager, reader context.Context
	owner, member   workspaceMembership
	target          workspacePrincipal
	api, private    http.Handler
	tid             string
}

func newShareFixture(t testing.TB) *shareFixture {
	t.Helper()
	return newShareFixtureWithService(t, newSQLiteThreadService(t))
}

func newShareFixtureWithService(t testing.TB, s *graphjinService) *shareFixture {
	t.Helper()
	initShareService(t, s)
	return seedShareFixture(t, s)
}

func initShareService(t testing.TB, s *graphjinService) {
	t.Helper()
	// As in an installation, the directory and agent use one store.
	// Catalog lookups check the published artifacts against active grants.
	s.conf().Core.Mode = modeAgentic
	s.conf().Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: accountsTestSecret}}
	var err error
	if s.accounts, err = s.initAccounts(t.Context()); err != nil || s.accounts == nil {
		t.Fatal("init accounts", err)
	}
	if err = s.initWorkspaceDirectory(t.Context()); err != nil || s.workspaceDirectory == nil {
		t.Fatal("init directory", err)
	}
	s.conf().SetStoreVersion("0")
}

func seedShareFixture(t testing.TB, s *graphjinService) *shareFixture {
	t.Helper()
	// A second service checks the installed format before opening this directory.
	record := storedConfigRecord{Format: storedConfigurationFormat}
	if err := s.accounts.store.insert(t.Context(), storedConfigKind, storedConfigID, "", record, time.Time{}); err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	ctx := context.Background()
	login := func(name string) (context.Context, workspacePrincipal) {
		req := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": name})
		p, _, err := s.workspaceMemberships(req)
		if err != nil || p.id == 0 {
			t.Fatal("login", err)
		}
		return req, p
	}
	alice, p := login("alice")
	bob, b := login("bob")
	account, err := d.create(ctx, p, "Finance")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.setMember(ctx, account, b.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	am, err := d.memberships(ctx, p)
	if err != nil || len(am) != 1 {
		t.Fatal(err)
	}
	bm, err := d.memberships(ctx, b)
	if err != nil || len(bm) != 1 {
		t.Fatal(err)
	}
	pol, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	pol.SourceCeiling = map[string]bool{"app": false}
	pol.LabelRoles = []string{"user"}
	pol.Labels = []workspaceAccessLabel{{ID: "read", Name: "Read", Role: "user", Sources: pol.SourceCeiling}}
	pol.Assignments = map[string]string{am[0].owner(): "read", bm[0].owner(): "read"}
	pol.DefaultLabel = "read"
	if _, err = d.savePolicy(ctx, account, 0, pol); err != nil {
		t.Fatal(err)
	}
	alice = context.WithValue(alice, workspaceRequestedKey{}, account)
	bob = context.WithValue(bob, workspaceRequestedKey{}, account)
	th, err := s.createThread(s.workspaceContext(alice, p, am[0]), threadSpec{Title: "private title"})
	if err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	return &shareFixture{svc: s, manager: alice, reader: bob, owner: am[0], member: bm[0], target: b, api: hs.threadSharesHTTP(nil), private: hs.GraphQL(nil), tid: stringMapValue(th, "id")}
}
func (f *shareFixture) scoped(t testing.TB, ctx context.Context) context.Context {
	t.Helper()
	r, ok := f.svc.authorizeWorkspaceRequest(httptest.NewRecorder(), httptest.NewRequest("GET", routeThreadShares, nil).WithContext(ctx))
	if !ok {
		t.Fatal("workspace denied")
	}
	return r.Context()
}

type sharedOrdersRunner struct{ svc *graphjinService }

func (r sharedOrdersRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if _, err := (graphLeadStore{s: r.svc}).artifacts(ctx, artifactKindMemory); err != nil {
		return gjagent.Response{}, err
	}
	if _, err := r.svc.gj().GraphQL(ctx, auditOrdersQuery, nil, nil); err != nil {
		return gjagent.Response{}, err
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Order count 42", Trace: map[string]any{"secret": "private trace"}}, nil
}
func (f *shareFixture) turn(t testing.TB, prompt string) {
	t.Helper()
	ctx := f.scoped(t, f.manager)
	req := gjagent.Request{Instruction: prompt}
	r, err := f.svc.prepareThreadRun(ctx, f.tid, &req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.execute(ctx, sharedOrdersRunner{f.svc}, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
	if err != nil {
		t.Fatal(err)
	}
}
func shareRequest(h http.Handler, ctx context.Context, path, body string) *httptest.ResponseRecorder {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func (f *shareFixture) path() string { return routeThreadShares + "?thread=" + f.tid }
func (f *shareFixture) action(t testing.TB, c threadShareChange, status int) map[string]any {
	t.Helper()
	body := ""
	if c.Action != "" {
		body = jsonText(c)
	}
	w := shareRequest(f.api, f.manager, f.path(), body)
	var result map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("%s %d: %s", c.Action, w.Code, w.Body.String())
	}
	return result
}
func (f *shareFixture) invite(t testing.TB, through int64) string {
	t.Helper()
	c := threadShareChange{Action: "preview", Recipient: f.member.owner(), Through: through, Version: f.action(t, threadShareChange{}, 200)["version"].(string)}
	preview := f.action(t, c, 200)
	c.Preview = preview["preview"].(string)
	c.Action = "share"
	link := f.action(t, c, 200)["link"].(string)
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return f.path() + "&grant=" + u.Query().Get("grant")
}

func TestSharedThread(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "orders please")
	path := f.invite(t, 2)
	read := func(ctx context.Context, status int) string {
		t.Helper()
		w := shareRequest(f.api, ctx, path, "")
		if w.Code != status || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("open %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	f.turn(t, "private question")
	body := read(f.reader, 200)
	if !strings.Contains(body, "Order count 42") || strings.Contains(body, "private") || strings.Contains(body, "run_id") {
		t.Fatal(body)
	}
	read(f.manager, 404)
	if p := f.invite(t, 4); p != path || !strings.Contains(read(f.reader, 200), "private question") {
		t.Fatal("extension")
	}
	a, rev, err := f.svc.loadThreadShares(f.scoped(t, f.manager), f.tid)
	if err != nil || len(a.Editions) != 1 || len(a.Editions[4].Requirements) != 1 || len(a.Editions[4].Requirements[0].Uses) != 1 {
		t.Fatal(a, err)
	}
	f.action(t, threadShareChange{Action: "revoke", Version: rev, Grant: a.Recipients[0].Grant}, 200)
	read(f.reader, 404)
	if p := f.invite(t, 2); p == path {
		t.Fatal("grant reused")
	}
	read(f.reader, 404)
}

// The console's private read returns richer data. This test-only control
// isolates the incremental cost of checking the grant and permissions with
// the same scoped HTTP handler, text projection, byte count and page size.
func (f *shareFixture) privateText(through int64) http.Handler {
	hs := &HttpService{}
	hs.Store(f.svc)
	return apiV1Handler(hs, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := f.svc
		ctx := s.applyIdentityContext(r.Context())
		id := r.URL.Query().Get("thread")
		parent, err := s.ownedThreadStoreRow(ctx, id)
		if err != nil || !s.canReadThreadSource(ctx) || threadHasSource(parent) {
			http.NotFound(w, r)
			return
		}
		a := threadShares{Owner: stringMapValue(parent, "owner_id"), Account: workAccountID(ctx)}
		page, err := s.sharedMessages(ctx, id, a, 0, through)
		body, e := json.Marshal(map[string]any{"version": "0", "through": through, "messages": page})
		if e != nil || err != nil || !core.SourceAccessStillCurrent(ctx) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}), nil)
}

// All opens include account middleware, access checks, storage and encoding.
// Compare the first 50 messages for shared reads and the latest 50 for
// private reads. Each turn uses the same prompt, answer and data source.
func BenchmarkThreadOpen(b *testing.B) {
	for _, n := range []int{1, 10, 25, 100} {
		b.Run(fmt.Sprintf("turns=%d", n), func(b *testing.B) {
			f := newShareFixture(b)
			for range n {
				f.turn(b, "How many orders?")
			}
			path := f.invite(b, int64(n*2))
			query := jsonText(map[string]any{"query": `query ($id:String!){
         gj_thread(where:{id:{eq:$id}}){id title profile status channel owner_ref active_run_id unread last_message_at last_seen_at created_at updated_at source_available}
         gj_thread_message(where:{thread_id:{eq:$id}},order_by:{seq:desc},limit:50){id thread_id seq role content status run_id response created_at}
       }`, "variables": map[string]any{"id": f.tid}})
			for _, mode := range []string{"private", "private_text", "shared"} {
				b.Run("open="+mode, func(b *testing.B) {
					h, c, url, body := f.private, f.manager, routeGraphQL, query
					if mode == "private_text" {
						h, url, body = f.privateText(int64(n*2)), f.path(), ""
					}
					if mode == "shared" {
						h, c, url, body = f.api, f.reader, path, ""
					}
					w := shareRequest(h, c, url, body)
					if w.Code != 200 || strings.Count(w.Body.String(), `"content":"Order count 42"`) != min(n, sharePageSize/2) {
						b.Fatalf("unexpected response %d: %.480s", w.Code, w.Body.String())
					}
					if mode == "private" {
						var response struct {
							Data struct {
								Messages []struct{ Seq int } `json:"gj_thread_message"`
							}
						}
						if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Data.Messages) == 0 || response.Data.Messages[0].Seq != n*2 {
							b.Fatalf("missing latest reply: %v %.480s", err, w.Body.String())
						}
					}
					b.ReportAllocs()
					for b.Loop() {
						rec := shareRequest(h, c, url, body)
						if rec.Code != 200 || rec.Body.Len() != w.Body.Len() {
							b.Fatalf("unexpected response %d: %.360s", rec.Code, rec.Body.String())
						}
					}
					b.ReportMetric(float64(w.Body.Len()), "body-B/op")
				})
			}
		})
	}
}

func TestSharedThreadRevocation(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "orders")
	path := f.invite(t, 2)
	s := f.svc
	d := s.workspaceDirectory
	ctx := t.Context()
	read := func(code int) {
		t.Helper()
		if rec := shareRequest(f.api, f.reader, path, ""); rec.Code != code || code != 200 && strings.Contains(rec.Body.String(), "orders") {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	read(200)
	inbox, err := s.listNotifications(f.scoped(t, f.reader), false, 10, "")
	if err != nil || len(inbox) != 1 || stringMapValue(inbox[0], "kind") != "thread_shared" || strings.Contains(jsonText(inbox), "orders") {
		t.Fatalf("notice %+v %v", inbox, err)
	}
	checkReview := func(want bool) {
		t.Helper()
		audience := f.action(t, threadShareChange{}, 200)
		r := audience["recipients"].([]any)[0].(map[string]any)
		if r["needs_review"] != want {
			t.Fatalf("needs_review = %v, want %v", r["needs_review"], want)
		}
	}
	for _, m := range []workspaceMembership{f.member, f.owner} {
		policy, err := d.currentPolicy(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		delete(policy.Assignments, m.owner())
		policy, err = d.savePolicy(ctx, m.ID, 0, policy)
		if err != nil {
			t.Fatal(err)
		}
		read(404)
		checkReview(true)
		policy.Assignments[m.owner()] = "read"
		if _, err = d.savePolicy(ctx, m.ID, 0, policy); err != nil {
			t.Fatal(err)
		}
		read(200)
		checkReview(false)
	}
	other, err := d.create(ctx, f.target, "Another")
	if err != nil {
		t.Fatal(err)
	}
	cross := context.WithValue(f.reader, workspaceRequestedKey{}, other)
	if w := shareRequest(f.api, cross, path, ""); w.Code != 404 {
		t.Fatal("cross-account link", w.Code)
	}
	for _, role := range []string{"", "member"} {
		if _, err = d.setMember(ctx, f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
		read(404)
		audience := f.action(t, threadShareChange{}, 200)
		if recipients := audience["recipients"].([]any); len(recipients) != 0 {
			t.Fatalf("retired membership is still listed: %v", recipients)
		}
		history := audience["history"].([]any)
		if len(history) != 1 || history[0].(map[string]any)["member"] != f.member.owner() {
			t.Fatalf("original share missing from history: %v", history)
		}
	}
	memberships, err := d.memberships(ctx, f.target)
	if err != nil {
		t.Fatal(err)
	}
	var newMember workspaceMembership
	for _, m := range memberships {
		if m.ID == f.owner.ID {
			newMember = m
		}
	}
	if newMember.MembershipID == 0 || newMember.MembershipID == f.member.MembershipID {
		t.Fatalf("expected a new membership, got %+v", newMember)
	}
	f.member = newMember
	fresh := f.invite(t, 2)
	if fresh == path || shareRequest(f.api, f.reader, fresh, "").Code != 200 {
		t.Fatal("new membership did not receive a working new link")
	}
	read(404)
	audience := f.action(t, threadShareChange{}, 200)
	recipients := audience["recipients"].([]any)
	if len(recipients) != 1 || recipients[0].(map[string]any)["member"] != newMember.owner() {
		t.Fatalf("expected only the new membership: %v", recipients)
	}
	if history := audience["history"].([]any); len(history) != 2 {
		t.Fatalf("expected both sharing events: %v", history)
	}
}

func TestSharedThreadPreviewGuards(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "orders")
	c := threadShareChange{Action: "preview", Version: "new", Recipient: f.member.owner(), Through: 2}
	proof := f.action(t, c, 200)["preview"].(string)
	f.turn(t, "other")
	c.Preview = proof
	c.Action = "share"
	c.Through = 4
	f.action(t, c, 409)
	c.Through = 2
	f.action(t, c, 200)
	f.action(t, c, 409)
	// Recipients cannot access the rich response, run events or the agent.
	ctx := f.scoped(t, f.reader)
	if _, err := f.svc.ownedThreadStoreRow(ctx, f.tid); err == nil {
		t.Fatal("owner rights conferred")
	}
	if _, err := f.svc.prepareThreadRun(ctx, f.tid, &gjagent.Request{Instruction: "next"}); err == nil {
		t.Fatal("followup rights conferred")
	}
	out, errText := threadGraphQL(t, f.svc, ctx, fmt.Sprintf(`query { gj_thread_message(where:{thread_id:{eq:%q}}){content response} }`, f.tid))
	if errText != "" || len(threadRows(t, out["gj_thread_message"])) != 0 {
		t.Fatal("private root escaped", out, errText)
	}
	if w := shareRequest(f.api, f.reader, f.path(), ""); w.Code != 404 {
		t.Fatal("reader got recipient list")
	}
	if w := shareRequest(f.api, withAgentCaller(f.manager), f.path(), ""); w.Code == 200 {
		t.Fatal("agent access")
	}
}

func TestSharedThreadCoverage(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "orders")
	path := f.invite(t, 2)
	f.svc.conf().Core.Threads.DisableExecutionAudit = true
	f.turn(t, "unaudited")
	c := threadShareChange{Action: "preview", Version: "0", Recipient: f.member.owner(), Through: 4}
	f.action(t, c, 422)
	f.svc.conf().Core.Threads.DisableExecutionAudit = false
	f.turn(t, "repeat")
	c.Through = 6
	f.action(t, c, 422)
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 200 || strings.Contains(w.Body.String(), "unaudited") {
		t.Fatal("old edition lost or widened", w.Body.String())
	}
	if err := f.svc.deleteThread(f.scoped(t, f.manager), f.tid); err != nil {
		t.Fatal(err)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 404 {
		t.Fatal("share survived deletion")
	}
	for _, change := range []func(*threadAudit){
		func(a *threadAudit) { a.Inputs.Supplied = true },
		func(a *threadAudit) { a.Inputs.OtherHistory = true },
		func(a *threadAudit) { a.Inputs.PriorRuns = []string{"missing"} },
		func(a *threadAudit) { a.Truncated = true },
		func(a *threadAudit) { a.Coverage = "partial" },
		func(a *threadAudit) { a.Inputs.ReviewedInputs = false },
		func(a *threadAudit) { a.Queries = []threadQueryAudit{{DryRun: true}} },
	} {
		a := threadAudit{Version: 1, Coverage: "complete", Queries: []threadQueryAudit{}, Inputs: auditInputs{ReviewedInputs: true}}
		change(&a)
		if err := new(shareRequirements).fold(jsonText(a), "", nil); err == nil {
			t.Fatalf("unsafe %+v", a)
		}
	}
}

func TestSharedThreadEmptyLeadLookup(t *testing.T) {
	artifact := core.AuditFragment{
		Kind: "nanodb", Source: internalSystemDatabaseBase, Direct: 1,
		Uses: []core.AuditTable{{Table: "gj_artifacts", Mode: "read"}},
	}
	other := artifact
	other.Uses = []core.AuditTable{{Table: "gj_task", Mode: "read"}}
	for _, tc := range []struct {
		name      string
		empty     bool
		fragments []core.AuditFragment
		want      error
	}{
		{"verified empty artifact lookup", true, []core.AuditFragment{artifact}, nil},
		{"unverified artifact lookup", false, []core.AuditFragment{artifact}, errSharePrivate},
		{"other system root", true, []core.AuditFragment{other}, errSharePrivate},
		{"extra system dependency", true, []core.AuditFragment{artifact, other}, errSharePrivate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := threadAudit{
				Version: 1, Coverage: "complete", Inputs: auditInputs{ReviewedInputs: true},
				Queries: []threadQueryAudit{{
					ExecutionAudit: core.ExecutionAudit{Operation: "query", Fragments: tc.fragments},
					EmptyLookup:    tc.empty,
				}},
			}
			var requirements shareRequirements
			if got := requirements.fold(jsonText(audit), "", nil); got != tc.want {
				t.Fatalf("fold error = %v, want %v", got, tc.want)
			}
			if len(requirements.fragments) != 0 {
				t.Fatal("system dependency entered the share")
			}
		})
	}
}

func TestSharedThreadPages(t *testing.T) {
	f := newShareFixture(t)
	for i := range 27 {
		f.turn(t, fmt.Sprintf("question %02d", i))
	}
	// The owner must be able to pick a reply beyond the default 20-message
	// limit and go back to earlier replies without changing the cutoff.
	older := shareRequest(f.private, f.manager, routeGraphQL, jsonText(map[string]any{
		"query": `query ($id: String!, $before: Int!) {
			gj_thread(where: { id: { eq: $id } }) { id source_available }
			gj_thread_message(where: { thread_id: { eq: $id } seq: { lt: $before } }, order_by: { seq: desc }, limit: 50) { seq content }
		}`,
		"variables": map[string]any{"id": f.tid, "before": 5},
	}))
	if older.Code != 200 || strings.Count(older.Body.String(), `"seq":`) != 4 || !strings.Contains(older.Body.String(), "question 00") || strings.Contains(older.Body.String(), "question 02") {
		t.Fatalf("earlier replies: %.500s", older.Body.String())
	}
	path := f.invite(t, 52)
	w := shareRequest(f.api, f.reader, path, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "question 24") || strings.Contains(w.Body.String(), "question 25") {
		t.Fatal("first page")
	}
	cursor := path + "&after=50&version=0"
	w = shareRequest(f.api, f.reader, cursor, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "question 25") || strings.Contains(w.Body.String(), "question 26") {
		t.Fatalf("second page %d %s", w.Code, w.Body.String())
	}
	// Neither opening nor extending a proven prefix reads old run JSON.
	db, kind, _ := f.svc.threadDB()
	runs := artifactTableName(kind, f.svc.conf().Core.EffectiveArtifactsConfig().Schema, "runs")
	if _, err := db.Exec("UPDATE " + runs + " SET execution_audit=NULL WHERE id IN (SELECT id FROM " + runs + " ORDER BY created_at LIMIT 26)"); err != nil {
		t.Fatal(err)
	}
	if w = shareRequest(f.api, f.reader, path, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	f.invite(t, 54)
	if w = shareRequest(f.api, f.reader, cursor, ""); w.Code != 404 {
		t.Fatal("continued an old cursor")
	}
}

func TestSharedThreadOnlyDeliversPreviewedText(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "question")
	path := f.invite(t, 2)
	// Simulate a change to stored text after the owner approved this page.
	s := f.svc
	if _, err := s.internalStoreRows(t.Context(), s.storeQuery("messages", "id").
		Where(gql.Eq("thread_id", f.tid), gql.Eq("seq", 2)).
		Update(map[string]any{"content": "replacement text"})); err != nil {
		t.Fatal(err)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 404 || strings.Contains(w.Body.String(), "replacement text") {
		t.Fatalf("changed text returned from ordinary share: %d %s", w.Code, w.Body.String())
	}
}

func TestSharedThreadRecheckBeforeDelivery(t *testing.T) {
	f := newShareFixture(t)
	f.turn(t, "question")
	f.invite(t, 2)
	s := f.svc
	a, version, err := s.loadThreadShares(f.scoped(t, f.manager), f.tid)
	if err != nil {
		t.Fatal(err)
	}
	rec := a.Recipients[0]
	// Count the initial view checks separately. Revoke on the first check
	// after those, when sharedPage has buffered the response for delivery.
	checks, revokeAt := 0, 0
	revoked := false
	ctx := core.WithRequestAccess(f.scoped(t, f.reader), core.RequestAccess{
		Role: "user", Sources: map[string]bool{"app": false},
		Current: func(context.Context, string) bool {
			checks++
			if checks == revokeAt {
				f.action(t, threadShareChange{Action: "revoke", Version: version, Grant: rec.Grant}, 200)
				revoked = true
			}
			return true
		},
	})
	owner := s.ownerContext(ctx, a.Owner, accountRoleUser, a.Account)
	if _, _, ok := s.sharedView(owner, ctx, rec, a.Editions[rec.Through]); !ok {
		t.Fatal("reader could not open the original share")
	}
	revokeAt, checks = checks+1, 0
	raw, err := s.sharedPage(ctx, f.tid, rec.Grant, "", 0)
	if !revoked {
		t.Fatal("missing final source check before delivery")
	}
	if err != errThreadNotFound || raw != nil {
		t.Fatalf("expected no page after revocation, got %s %v", raw, err)
	}
}

func TestSharedThreadPrivateInputsAndConfig(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	s.conf().Memory.Enabled = true
	f.turn(t, "question")
	path := f.invite(t, 2)
	if _, err := (graphLeadStore{s: s}).Remember(f.scoped(t, f.manager), "Keep these internal facts private."); err != nil {
		t.Fatal(err)
	}
	f.turn(t, "second question")
	f.action(t, threadShareChange{Action: "preview", Recipient: f.member.owner(), Version: "0", Through: 4}, 422)
	if _, err := s.accounts.store.updateIfVersion(t.Context(), storedConfigKind, storedConfigID, map[string]any{}, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code == 200 {
		t.Fatal("stale installation version allowed")
	}
	s.conf().SetStoreVersion("1")
	if w := shareRequest(f.api, f.reader, path, ""); w.Code == 200 {
		t.Fatal("stale audit allowed")
	}
}

func TestSharedThreadEmailRecipient(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := t.Context()
	person, err := s.accounts.create(ctx, "casey@example.test", inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.workspaceDirectory.register(ctx, s.localPrincipal(person))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspaceDirectory.setMember(ctx, f.owner.ID, p.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	f.turn(t, "first")
	path := f.invite(t, 2)
	f.turn(t, "second")
	c := threadShareChange{Action: "preview", Version: "0", Recipient: "casey@example.test", Through: 4}
	preview := f.action(t, c, 200)
	c.Preview = preview["preview"].(string)
	c.Action = "share"
	f.action(t, c, 200)
	a, _, err := s.loadThreadShares(f.scoped(t, f.manager), f.tid)
	if err != nil || len(a.Recipients) != 2 || len(a.Editions) != 2 || a.Recipients[1].Member != preview["member"] {
		t.Fatal("incorrect audience", err, a)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 200 || strings.Contains(w.Body.String(), "second") {
		t.Fatalf("other link changed: %d", w.Code)
	}
	if w := shareRequest(f.api, f.reader, f.path()+"&grant="+a.Recipients[1].Grant, ""); w.Code != 404 {
		t.Fatal("another recipient's link opened")
	}
}

type orderUpdateRunner struct{ svc *graphjinService }

func (r orderUpdateRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	_, err := r.svc.gj().GraphQL(ctx, `query { history: orders { changed: updated_at } }`, nil, nil)
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Last update today"}, err
}

func TestSharedThreadAccountAPI(t *testing.T) {
	f := newShareFixture(t)
	hs := &HttpService{}
	hs.Store(f.svc)
	mux := http.NewServeMux()
	mux.Handle(routeAgentStatus, hs.AgentStatus(nil))
	mux.Handle(routeAgent, hs.Agent(nil))
	mux.Handle(routeThreadShares, f.api)
	h := workspaceRoute(mux)
	base := fmt.Sprintf("%s/%d/agent", routeAccounts, f.owner.ID)
	if w := shareRequest(h, f.manager, base+"/status", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"thread_sharing_enabled":true`) {
		t.Fatalf("share availability: %d %.500s", w.Code, w.Body.String())
	}
	f.turn(t, "orders please")
	path := f.invite(t, 2)
	// Go through the normal thread turn handler with a deterministic answer
	// and a new column. Exercise the agent caller identity on the query.
	withScriptedAgentRunner(t, &scriptedAgentRunner{})
	newGraphJinLeadRunner = func(s *graphjinService, _ gjagent.Config, _ graphjinAgentRunner) (graphjinAgentRunner, error) {
		return agentCallerRunner{inner: orderUpdateRunner{s}}, nil
	}
	w := shareRequest(h, f.manager, base, jsonText(map[string]any{"thread_id": f.tid, "instruction": "When did they change?"}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Last update today") {
		t.Fatalf("followup: %d %.500s", w.Code, w.Body.String())
	}
	if f.invite(t, 4) != path {
		t.Fatal("link changed")
	}
	w = shareRequest(h, f.reader, base+strings.TrimPrefix(path, routeAgent), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Last update today") || !strings.Contains(w.Body.String(), "Order count 42") {
		t.Fatalf("account page: %d %.500s", w.Code, w.Body.String())
	}
	a, _, err := f.svc.loadThreadShares(f.scoped(t, f.manager), f.tid)
	if err != nil {
		t.Fatal(err)
	}
	// Compare the extension with a complete rebuild before dropping the old
	// audits. The filter-only column from turn one must still be required.
	_, full, err := f.svc.sharePreview(f.scoped(t, f.manager), f.tid, threadShares{Account: a.Account, Owner: a.Owner}, 4)
	if err != nil || jsonText(full) != jsonText(a.Editions[4]) || len(full.Requirements) != 1 || len(full.Requirements[0].Uses) != 1 {
		t.Fatalf("rebuild mismatch: %v %+v %+v", err, full, a.Editions[4])
	}
	columns := map[string]bool{}
	for _, col := range full.Requirements[0].Uses[0].Columns {
		columns[col.Name] = true
	}
	if len(columns) != 3 || !columns["status"] || !columns["id"] || !columns["updated_at"] {
		t.Fatalf("unexpected columns %v", columns)
	}
}

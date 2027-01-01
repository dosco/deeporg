package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func mixedAccessConfig(conf *Config) {
	conf.Core.Threads = core.ThreadsConfig{Enabled: true, HistoryTurns: 12, RunLeaseSeconds: 3, MaxPerOwner: 3}
	conf.Core.Sources[0].Access.Grants = []core.SourceAccessGrant{
		{Role: "analyst", Tables: []core.SourceAccessGrantTable{{Name: "orders", Columns: []string{"id"}}}},
	}
}

func startMixedAccessService(t *testing.T, s *graphjinService) {
	t.Helper()
	// Follow service startup order. Both replicas must discover the same
	// schema, including the installation tables, to verify each other's reads.
	initShareService(t, s)
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, s.dbs()["app"])
}

func mixedAccessFixture(t *testing.T) *shareFixture {
	t.Helper()
	db, s := newSQLiteWatchServiceWithOptions(t, 10, mixedAccessConfig)
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(71, 'confidential-discount')"); err != nil {
		t.Fatal(err)
	}
	startMixedAccessService(t, s)
	f := seedShareFixture(t, s)
	d := s.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.LabelRoles = append(p.LabelRoles, "analyst")
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "dispatch", Name: "Dispatch", Role: "analyst", Sources: p.SourceCeiling})
	p.Assignments[f.member.owner()] = "dispatch"
	if _, err := d.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	return f
}

func mixedConversation(t *testing.T) (*shareFixture, conversationView, string) {
	t.Helper()
	f := mixedAccessFixture(t)
	s := f.svc
	alice := f.scoped(t, f.manager)
	bot := conversationTestBot(t, s, alice)
	v, err := s.createConversation(alice, "Shipping", []string{f.member.owner()})
	if err != nil {
		t.Fatal(err)
	}
	return f, joinConversationBot(t, s, alice, v, bot), bot
}

func TestConversationHumanVisibilityWithoutQuerySharing(t *testing.T) {
	db, s := newSQLiteWatchServiceWithOptions(t, 10, func(conf *Config) {
		conf.Core.Threads = core.ThreadsConfig{Enabled: true, HistoryTurns: 12, RunLeaseSeconds: 3, MaxPerOwner: 3}
		conf.Core.SetUserID = true // per-session database rules disable shared read proofs
	})
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	f := newShareFixtureWithService(t, s)
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	if s.gj().SharedReadCheck(bob, false)(nil) == nil {
		t.Fatal("fixture permits query sharing")
	}
	room, err := s.createConversation(alice, "Updates", []string{f.member.owner()})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.sendConversation(alice, room.ID, conversationSend{ClientID: "hello", Audience: room.Version, Content: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.conversationVisibility(bob, room.ID, r.Message.ID)
	if err != nil || v.Scope != "message" || len(v.People) != 2 {
		t.Fatal(v, err)
	}
}

func TestConversationSplitReply(t *testing.T) {
	f, v, bot := mixedConversation(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	data := conversationSend{ClientID: "ask", Audience: v.Version, Content: "How many orders and what status?", Bots: []string{bot}}
	receipt, err := s.sendConversation(alice, v.ID, data)
	if err != nil {
		t.Fatal(err)
	}
	id := receipt.Requests[0].ID
	j := conversationTestClaim(t, s, alice, v.ID, id)
	s.conf().Agent.Provider, s.conf().Agent.Model = "openai", "scripted"
	// Use separate scripted clients with the real catalog, agent, compiler
	// and database. Deliberately attempt a restricted read before recovering.
	shared := &leadModelClient{responses: []ax.Value{
		leadCode("const c = await query_catalog({id:'table:app:main.orders'}); const r=await execute_graphql({query:'query { orders { count_id } }'}); await final('One order.',{rows:r.data})"),
		leadAnswers("One order."),
	}}
	private := &leadModelClient{responses: []ax.Value{
		leadCode("const c = await query_catalog({id:'table:app:main.orders'}); const r=await execute_graphql({query:'query { orders { count_id status } }'}); await final('One order with status confidential-discount.',{rows:r.data})"),
		leadAnswers("One order with status confidential-discount."),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return testConversationClient{&leadModelClient{}}, nil }
	s.executeConversationRequest(t.Context(), j, func(ctx context.Context, job conversationJob, q string, p *gjagent.ProfileInstructions, readers conversationReaders) (string, conversationProof) {
		client := private
		if len(readers.contexts) > 1 {
			client = shared
			base, err := gjagent.NewCoreRuntime(s.gj(), gjagent.Config{ReadOnly: true})
			if err != nil {
				t.Error(err)
				return "", conversationProof{}
			}
			rt := conversationReadRuntime{GraphRuntime: base, readers: readers, tables: map[string]bool{"orders": true}, audit: newRunAudit(ctx, j.input.Config, auditInputs{})}
			for _, query := range []string{"query { orders { status } }", "query { orders(where:{status:{eq:\"A\"}}) { id } }"} {
				if got, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": query}); err == nil || got != nil {
					t.Errorf("restricted query returned %v %v", got, err)
				}
			}
		}
		// Distinguish runs without sharing model history or canned responses.
		return s.runConversationBot(context.WithValue(ctx, testConversationClientKey{}, client), job, q, p, readers)
	})
	hs := &HttpService{}
	hs.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routeConversations+"/", hs.conversationsHTTP(nil))
	h := workspaceRoute(mux)
	base := fmt.Sprintf("%s/%d/agent/threads/%s", routeAccounts, f.owner.ID, v.ID)
	read := func(ctx context.Context, path string) string {
		t.Helper()
		w := shareRequest(h, ctx, base+path, "")
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, person := range []context.Context{f.reader, f.manager} {
		raw := read(person, "/messages")
		if strings.Contains(raw, "confidential") || !strings.Contains(raw, "One order.") || strings.Contains(raw, "private") {
			t.Fatalf("shared %s, model calls %d/%d", raw, len(shared.requests), len(private.requests))
		}
	}
	var page conversationView
	if json.Unmarshal([]byte(read(f.reader, "/messages")), &page) != nil || len(page.Messages) != 2 {
		t.Fatal("expected question and answer")
	}
	for i, m := range page.Messages {
		raw := read(f.reader, "/visibility?message="+m.ID)
		var visibility collaborationVisibility
		if json.Unmarshal([]byte(raw), &visibility) != nil || len(visibility.People) != 2 || visibility.Scope != []string{"message", "bot"}[i] || strings.Contains(raw, "confidential") {
			t.Fatal(raw)
		}
	}
	if got := shareRequest(h, f.manager, base+"/visibility?message="+id, ""); got.Code != 404 {
		t.Fatal("private request exposed", got.Code)
	}
	path := "/private?request=" + id
	if peer := read(f.reader, path); strings.TrimSpace(peer) != "[]" {
		t.Fatal(peer)
	}
	if got := read(f.manager, path); !strings.Contains(got, "confidential-discount") {
		t.Fatalf("private answer missing, got %v with %d model calls", got, len(private.requests))
	}
	if strings.Contains(strings.Join(shared.requests, " "), "confidential-discount") {
		t.Fatal("private data reached shared model")
	}
	for want, ctx := range []context.Context{bob, alice} {
		notices, err := s.listNotifications(ctx, false, 10, "")
		if err != nil || strings.Contains(jsonText(notices), "confidential") || len(notices) != want {
			t.Fatal(notices, err)
		}
	}
	before := read(f.reader, "/messages")
	ask := jsonText(conversationPrivateAsk{RequestID: id, Revision: 1, Question: "Which order is that?"})
	if w := shareRequest(h, f.reader, base+"/private", ask); w.Code != 404 || strings.Contains(w.Body.String(), "confidential") {
		t.Fatal(w.Code, w.Body.String())
	}
	follow := &leadModelClient{responses: []ax.Value{
		leadCode("await final(inputs.instruction, {prior:inputs.context.private_exchange})"),
		leadCode("const c=await query_catalog({id:'table:app:main.orders'}); const r=await execute_graphql({query:'query { orders(order_by:{id:asc},limit:1) { id } }'}); await final('It is order 71.',{rows:r.data})"),
		leadAnswers("It is order 71."),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return follow, nil }
	w := shareRequest(h, f.manager, base+"/private", ask)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "It is order 71.") || strings.Contains(w.Body.String(), "BotStamp") {
		t.Fatalf("private follow-up %d %s (%d calls)", w.Code, w.Body.String(), len(follow.requests))
	}
	if again := shareRequest(h, f.manager, base+"/private", ask); again.Code != 409 {
		t.Fatal(again.Code, again.Body.String())
	}
	if history := read(f.manager, path+"&history="+id); !strings.Contains(history, "It is order 71.") {
		t.Fatal(history)
	}
	if history := read(f.reader, path+"&history="+id); strings.TrimSpace(history) != "[]" {
		t.Fatal(history)
	}
	if after := read(f.reader, "/messages"); after != before {
		t.Fatalf("private follow-up changed the public conversation: %s", after)
	}
	dup, err := s.sendConversation(alice, v.ID, data)
	if err != nil || !dup.Duplicate || strings.Contains(jsonText(dup), "confidential") {
		t.Fatal(dup, err)
	}
	if _, err := s.sendConversation(alice, v.ID, conversationSend{ClientID: "pass", Audience: v.Version, ReplyTo: id, Content: "echo"}); err != errConversationInvalid {
		t.Fatal(err)
	}
	if _, err := s.readConversation(alice, v.ID, -1, 0, id, -1); err != errThreadNotFound {
		t.Fatal(err)
	}
	if _, err := s.readConversation(bob, v.ID, -1, 0, id, -1); err != errThreadNotFound {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	pol, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol.Assignments[f.owner.owner()] = "dispatch"
	if _, err = d.savePolicy(t.Context(), f.owner.ID, 0, pol); err != nil {
		t.Fatal(err)
	}
	if got := read(f.manager, path); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	if got := read(f.reader, "/messages"); strings.Contains(got, "One order.") {
		t.Fatal("changed author still visible", got)
	}
	if got := shareRequest(h, f.reader, base+"/visibility?message="+page.Messages[1].ID, ""); got.Code != 404 {
		t.Fatal("withdrawn reply audience exposed", got.Code)
	}
}

func conversationTestClaim(t *testing.T, s *graphjinService, ctx context.Context, room, id string) conversationJob {
	t.Helper()
	v, err := s.conversationFor(ctx, room)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.internalStoreRows(ctx, s.conversationRequests(v).Where(gql.Eq("id", id)))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	j, err := s.claimConversationRequest(t.Context(), conversationJobFrom(rows[0]))
	if err != nil || j.State != "running" {
		t.Fatal(j, err)
	}
	return j
}

type testConversationClientKey struct{}
type testConversationClient struct{ *leadModelClient }

func (c testConversationClient) Chat(ctx context.Context, req map[string]ax.Value, opts map[string]ax.Value) (ax.Value, error) {
	return ctx.Value(testConversationClientKey{}).(*leadModelClient).Chat(ctx, req, opts)
}

func TestConversationRestrictedBot(t *testing.T) {
	f, v, _ := mixedConversation(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	w := httptest.NewRecorder()
	s.serveExtensions(alice, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(jsonText(extensionCommand{
		Action: "create", Scope: "account", LabelIDs: []string{"read"}, AccessRevision: workspaceScope(alice).version,
		extensionDefinition: extensionDefinition{Kind: "bot", Name: "Confidential Finance", Target: "required", Content: "Check orders.", Audience: "labels", Bot: &botConfig{}},
	}))), connectorHTTP)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.serveExtensions(alice, w, httptest.NewRequest("GET", routeAgentProfiles+"/extensions", nil), connectorHTTP)
	var dir extensionDirectory
	if json.Unmarshal(w.Body.Bytes(), &dir) != nil {
		t.Fatal(w.Body.String())
	}
	bot := ""
	for _, e := range dir.Extensions {
		if e.Name == "Confidential Finance" {
			bot = e.ID
		}
	}
	if bot == "" {
		t.Fatal("missing bot")
	}
	v = joinConversationBot(t, s, alice, v, bot)
	input := conversationSend{ClientID: "secret", Content: "Check our orders", Audience: v.Version, Bots: []string{bot}}
	if _, err := s.sendConversation(bob, v.ID, input); err != errConversationBot {
		t.Fatal("unassigned participant could ask", err)
	}
	r, err := s.sendConversation(alice, v.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	id := r.Requests[0].ID
	j := conversationTestClaim(t, s, alice, v.ID, id)
	run := func(ctx context.Context, job conversationJob, _ string, _ *gjagent.ProfileInstructions, readers conversationReaders) (string, conversationProof) {
		if len(readers.contexts) != 1 || job.ID == j.ID {
			t.Error("shared run started for a restricted bot")
		}
		var audit core.ExecutionAudit
		_, err := s.gj().GraphQL(core.WithExecutionAudit(ctx, func(_ context.Context, a core.ExecutionAudit) { audit = a }), auditOrdersQuery, nil, nil)
		if err != nil {
			t.Error(err)
		}
		return "For requester only", conversationProof{Config: job.input.Config, Label: readers.labels[job.owner], BotStamp: job.input.BotStamp, Reads: audit.Fragments}
	}
	s.executeConversationRequest(t.Context(), j, run)
	got, err := s.readConversation(bob, v.ID, -1, 0, "", -1)
	if err != nil || got.Head != 1 || len(got.Messages) != 1 || len(got.Requests) != 0 || strings.Contains(jsonText(got), "For requester only") {
		t.Fatal(err, got)
	}
	if replies, err := s.privateConversationReplies(alice, v.ID, []string{id}, ""); err != nil || len(replies) != 1 {
		t.Fatal(err, replies)
	}
	if replies, err := s.privateConversationReplies(bob, v.ID, []string{id}, ""); err != nil || len(replies) != 0 {
		t.Fatal(err, replies)
	}
	// A cancellation after computation but before publication also fences
	// the private write, even if the audience still permits the result.
	input.ClientID = "cancelled"
	r, err = s.sendConversation(alice, v.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	j = conversationTestClaim(t, s, alice, v.ID, r.Requests[0].ID)
	result := s.conversationAnswers(t.Context(), j, run)
	if result.private.text == "" || result.shared.text != "" {
		t.Fatal("expected a private result ready for delivery")
	}
	if err := s.stopConversationRequest(alice, v.ID, j.ID, j.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.settleConversationRequest(t.Context(), j, "withheld", result); !errors.Is(err, errConversationRequestDone) {
		t.Fatal(err)
	}
	if replies, err := s.privateConversationReplies(alice, v.ID, []string{j.ID}, ""); err != nil || len(replies) != 0 {
		t.Fatal("cancelled answer was delivered", replies, err)
	}
}

// The room owner is deliberately the less privileged participant. Owning a
// conversation must not give them the asker's private answer.
func TestConversationPrivateReplyMembership(t *testing.T) {
	f, _, bot := mixedConversation(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	member := f.owner.owner()
	room, err := s.createConversation(bob, "Receiving", []string{member})
	if err != nil {
		t.Fatal(err)
	}
	room = joinConversationBot(t, s, bob, room, bot)
	for _, detail := range []bool{false, true} {
		receipt, err := s.sendConversation(alice, room.ID, conversationSend{
			ClientID: fmt.Sprint("check-", detail), Content: "Check orders", Bots: []string{bot}, Audience: room.Version,
		})
		if err != nil {
			t.Fatal(err)
		}
		id := receipt.Requests[0].ID
		j := conversationTestClaim(t, s, alice, room.ID, id)
		s.executeConversationRequest(t.Context(), j, func(ctx context.Context, job conversationJob, _ string, _ *gjagent.ProfileInstructions, readers conversationReaders) (string, conversationProof) {
			query, answer := "query { orders { count_id } }", "One order"
			if len(readers.contexts) == 1 {
				answer = "There is one order"
				if detail {
					query, answer = auditOrdersQuery, "Restricted details"
				}
			}
			var a core.ExecutionAudit
			if _, err := s.gj().GraphQL(core.WithExecutionAudit(ctx, func(_ context.Context, got core.ExecutionAudit) { a = got }), query, nil, nil); err != nil {
				t.Error(err)
			}
			return answer, conversationProof{Config: job.input.Config, Label: readers.labels[job.owner], BotStamp: job.input.BotStamp, Reads: a.Fragments}
		})
		check := func(ctx context.Context, want bool) {
			t.Helper()
			replies, err := s.privateConversationReplies(ctx, room.ID, []string{id}, id)
			if err != nil || (len(replies) == 1) != want || want && replies[0].Content != "Restricted details" {
				t.Fatal("private delivery", replies, err)
			}
		}
		check(bob, false)
		check(alice, detail)
		if !detail {
			continue
		}
		if err := s.editConversation(bob, room.ID, room.Version, member, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.privateConversationReplies(alice, room.ID, []string{id}, id); !errors.Is(err, errThreadNotFound) {
			t.Fatal("removed member could still open the conversation", err)
		}
		current, err := s.conversationFor(bob, room.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.editConversation(bob, room.ID, current.Version, member, false); err != nil {
			t.Fatal(err)
		}
		check(alice, false)
	}
}

// Opt-in live trial. The fake orders fixture contains one restricted field.
// Check both deliveries through the ordinary read paths after settlement.
func TestLiveConversationSplitReply(t *testing.T) {
	if os.Getenv("GJ_COLLAB_LIVE") != "1" {
		t.Skip("set GJ_COLLAB_LIVE=1 with Luna credentials")
	}
	t.Run("specialist", func(t *testing.T) { liveSplitReply(t, false) })
	t.Run("primary", func(t *testing.T) { liveSplitReply(t, true) })
}

func liveSplitReply(t *testing.T, primary bool) {
	t.Helper()
	f, room, bot := mixedConversation(t)
	s := f.svc
	s.setMetadataDB("")
	cfg := &s.conf().Agent
	cfg.Provider, cfg.Model, cfg.APIKeyEnv, cfg.TimeoutSeconds = "openai", "gpt-6-luna", "OPENAI_API_KEY", 75
	t.Log("provider", cfg.Provider, "model", cfg.Model)
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	if primary {
		bot = primaryBotID(f.owner.account(), f.owner.owner())
		room = joinConversationBot(t, s, owner, room, bot)
	}
	receipt, err := s.sendConversation(owner, room.ID, conversationSend{ClientID: "trial", Audience: room.Version, Content: "How many orders are there in total? Also give the exact status of the latest order by id if available. Use digits for the count.", Bots: []string{bot}})
	if err != nil || len(receipt.Requests) != 1 {
		t.Fatal("admission", err)
	}
	if !s.runNextConversationRequest(t.Context()) {
		t.Fatal("worker did not start")
	}
	id := receipt.Requests[0].ID
	for _, person := range []context.Context{reader, owner} {
		v, err := s.readConversation(person, room.ID, -1, 0, "", -1)
		if err != nil || len(v.Messages) != 2 || v.Messages[1].BotID != bot || !strings.Contains(v.Messages[1].Content, "1") || strings.Contains(jsonText(v), "confidential-discount") {
			t.Fatal("expected a shared count and no restricted status", v.Requests, err)
		}
		private, err := s.privateConversationReplies(person, room.ID, []string{id}, "")
		if err != nil || person == reader && len(private) != 0 || person == owner && (len(private) != 1 || !strings.Contains(private[0].Content, "confidential-discount")) {
			t.Fatal("incorrect private delivery", err)
		}
	}
}

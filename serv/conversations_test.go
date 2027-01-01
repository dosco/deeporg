package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestConversationConcurrentMessagesAndAccess(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	v, err := s.createConversation(alice, "Dispatch", []string{f.member.owner()})
	if err != nil {
		t.Fatal(err)
	}
	const count = 8
	errs := make(chan error, count)
	for i := range count {
		go func() {
			ctx := alice
			if i%2 == 0 {
				ctx = bob
			}
			_, err := s.sendConversation(ctx, v.ID, conversationSend{ClientID: string(rune('a' + i)), Audience: v.Version, Content: "On it"})
			errs <- err
		}()
	}
	for range count {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	read := func(ctx context.Context, after int64) conversationView {
		t.Helper()
		r, err := s.readConversation(ctx, v.ID, after, 0, "", -1)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	before := read(bob, -1)
	if len(before.Messages) != count || before.Head != count {
		t.Fatal(before)
	}
	for i, m := range before.Messages {
		if m.Seq != int64(i+1) {
			t.Fatal(m)
		}
	}
	send := conversationSend{ClientID: "retry", Audience: v.Version, Content: "Done", ReplyTo: before.Messages[0].ID}
	result, err := s.sendConversation(alice, v.ID, send)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.sendConversation(alice, v.ID, send)
	if err != nil || !replay.Duplicate || replay.Message.ID != result.Message.ID {
		t.Fatal(replay, err)
	}
	if got := read(bob, count); len(got.Messages) != 1 || got.Messages[0].ClientID != "" {
		t.Fatal(got)
	}
	if err := s.editConversation(alice, v.ID, v.Version, f.member.owner(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conversationFor(bob, v.ID); !errors.Is(err, errThreadNotFound) {
		t.Fatal(err)
	}
	now := read(alice, -1)
	if err := s.editConversation(alice, v.ID, now.Version, f.member.owner(), false); err != nil {
		t.Fatal(err)
	}
	after := read(bob, -1)
	if len(after.Messages) != 0 || after.generation == before.generation {
		t.Fatal(after)
	}
}

func TestConversationDurableBotRequest(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	bot := conversationTestBot(t, s, alice)
	v, err := s.createConversation(alice, "Order discussion", []string{f.member.owner()})
	if err != nil {
		t.Fatal(err)
	}
	v = joinConversationBot(t, s, alice, v, bot)
	send := func(ctx context.Context, key string, bots ...string) conversationReceipt {
		t.Helper()
		r, err := s.sendConversation(ctx, v.ID, conversationSend{ClientID: key, Audience: v.Version, Content: "Check our orders", Bots: bots})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ctx, cancel := context.WithCancel(alice)
	first := send(ctx, "check", bot)
	cancel()
	if len(first.Requests) != 1 || first.Requests[0].State != "queued" {
		t.Fatal(first)
	}
	rows, err := s.internalStoreRows(alice, s.storeQuery("conversation_requests", conversationRequestFields))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	j, err := s.claimConversationRequest(t.Context(), conversationJobFrom(rows[0]))
	if err != nil {
		t.Fatal(err)
	}
	start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	go func() {
		defer close(done)
		s.executeConversationRequest(t.Context(), j, func(ctx context.Context, j conversationJob, _ string, _ *gjagent.ProfileInstructions, _ conversationReaders) (string, conversationProof) {
			close(start)
			<-release
			label, _ := activeLabel(ctx)
			rec := newRunAudit(ctx, j.input.Config, auditInputs{ReviewedInputs: true, LabelKey: label.key})
			_, err := s.gj().GraphQL(core.WithExecutionAudit(ctx, rec.record), auditOrdersQuery, nil, nil)
			req := shareRequirements{}
			if err != nil || req.fold(rec.snapshot(), j.input.Config, nil) != nil {
				return "", conversationProof{}
			}
			return "Checked the order count.", conversationProof{BotStamp: j.input.BotStamp, Config: j.input.Config, Label: label.key, Reads: req.fragments}
		})
	}()
	select {
	case <-start:
	case <-done:
		t.Fatal("job unavailable")
	case <-time.After(4 * time.Second):
		t.Fatal("job did not start")
	}
	send(bob, "More context")
	close(release)
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("job did not finish")
	}
	view, err := s.readConversation(bob, v.ID, -1, 0, "", -1)
	if err != nil || len(view.Messages) != 3 || view.Messages[2].ReplyTo != first.Message.ID || view.Messages[2].BotID != bot ||
		len(view.Requests) != 1 || view.Requests[0].State != "answered" {
		t.Fatal(view, err)
	}
	if dup := send(alice, "check", bot); !dup.Duplicate || len(dup.Requests) != 1 || dup.Requests[0].State != "answered" {
		t.Fatal(dup)
	}
	s.conf().Agent.Provider, s.conf().Agent.Model = "openai", "scripted"
	model := &leadModelClient{responses: []ax.Value{
		leadCode("const catalog = await query_catalog({id:'table:app:main.orders'}); const r = await execute_graphql({query:'query { orders { count_id } }'}); await final('The warehouse count is zero.', {rows:r.data})"),
		leadAnswers("The warehouse count is zero."),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	trial := send(alice, "scripted worker check", bot)
	if !s.runNextConversationRequest(t.Context()) {
		t.Fatal("no durable job was dispatched")
	}
	data, err := s.readConversation(bob, v.ID, -1, 0, "", -1)
	if err != nil || !strings.Contains(jsonText(data), "The warehouse count is zero.") || len(model.requests) == 0 {
		t.Fatalf("scripted runtime did not publish %s %v %v", jsonText(data), err, trial.Requests)
	}

	second := send(alice, "second", bot)
	v, err = s.conversationFor(alice, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := second.Requests[0]
	rows, err = s.internalStoreRows(alice, s.conversationRequests(v).Where(gql.Eq("id", r.ID)))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	stopped, err := s.claimConversationRequest(t.Context(), conversationJobFrom(rows[0]))
	if err != nil || stopped.State != "running" {
		t.Fatal(stopped, err)
	}
	if _, err = s.internalStoreRows(alice, s.conversationRequests(v).Where(gql.Eq("id", r.ID)).
		Update(map[string]any{"due_at": time.Now().Add(-time.Second).UnixMilli()})); err != nil {
		t.Fatal(err)
	}
	recovery, err := s.claimConversationRequest(t.Context(), stopped)
	if err != nil || recovery.Version <= stopped.Version {
		t.Fatal(recovery, err)
	}
	if err := s.settleConversationRequest(t.Context(), stopped, "failed", conversationResult{}); !errors.Is(err, errConversationRequestDone) {
		t.Fatal(err)
	}
	if err := s.stopConversationRequest(alice, v.ID, recovery.ID, recovery.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.settleConversationRequest(t.Context(), recovery, "failed", conversationResult{}); !errors.Is(err, errConversationRequestDone) {
		t.Fatal(err)
	}

}

func TestConversationAccountAPI(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	hs := &HttpService{}
	hs.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routeConversations, hs.conversationsHTTP(nil))
	mux.Handle(routeConversations+"/", hs.conversationsHTTP(nil))
	h := workspaceRoute(mux)
	base := fmt.Sprintf("%s/%d/agent/threads", routeAccounts, f.owner.ID)
	w := shareRequest(h, f.manager, base, jsonText(map[string]any{"title": "Dispatch", "recipients": []string{f.member.owner()}}))
	var room conversationView
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &room) != nil || room.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	q := base + "/" + room.ID + "/messages"
	body := jsonText(conversationSend{ClientID: "first", Audience: room.Version, Content: "Ready to load"})
	w = shareRequest(h, f.manager, q, body)
	if w.Code != 201 || !strings.Contains(w.Body.String(), "Ready to load") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = shareRequest(h, f.manager, q, body)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"duplicate":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = shareRequest(h, f.reader, q+"?after=0", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Ready to load") ||
		strings.Contains(w.Body.String(), "client_id") || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = shareRequest(h, f.reader, fmt.Sprintf("%s/%d/agent/threads/%s/messages", routeAccounts, f.owner.ID+1, room.ID), "")
	if w.Code == 200 || strings.Contains(w.Body.String(), "Ready to load") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func conversationTestBot(t *testing.T, s *graphjinService, alice context.Context) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.serveExtensions(alice, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(jsonText(extensionCommand{
		Action: "create", Scope: "account", extensionDefinition: extensionDefinition{Kind: "bot", Name: "Dispatch", Target: "required", Content: "Check orders.", Bot: &botConfig{}},
	}))), connectorHTTP)
	if w.Code != http.StatusCreated {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.serveExtensions(alice, w, httptest.NewRequest("GET", routeAgentProfiles+"/extensions", nil), connectorHTTP)
	var d extensionDirectory
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || len(d.Extensions) == 0 {
		t.Fatal(w.Body.String(), err)
	}
	return d.Extensions[0].ID
}

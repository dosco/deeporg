package serv

import (
	"context"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func joinConversationBot(t *testing.T, s *graphjinService, ctx context.Context, v conversationView, bot string) conversationView {
	t.Helper()
	if err := s.changeConversationBot(ctx, v.ID, conversationBotChange{Version: v.Version, Bot: bot, Action: "join"}); err != nil {
		t.Fatal(err)
	}
	current, err := s.conversationFor(ctx, v.ID)
	if err != nil || !current.activeBot(bot) {
		t.Fatal(current, err)
	}
	return current
}

func TestConversationPrimaryParticipant(t *testing.T) {
	f := newShareFixture(t)
	s, alice, bob := f.svc, f.scoped(t, f.manager), f.scoped(t, f.reader)
	v, err := s.createConversation(alice, "Shipping", []string{f.member.owner()})
	if err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context) conversationView {
		t.Helper()
		view, err := s.readConversation(ctx, v.ID, -1, 0, "", -1)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	primary := read(bob).PrimaryBot
	ask := func(ctx context.Context, key string, want bool) conversationReceipt {
		t.Helper()
		r, err := s.sendConversation(ctx, v.ID, conversationSend{ClientID: key, Audience: v.Version, Bots: []string{primary}, Content: "Check orders"})
		if (want && (err != nil || len(r.Requests) != 1)) || (!want && err != errConversationBot) {
			t.Fatal(key, r, err)
		}
		return r
	}
	ask(bob, "before", false)
	if err := s.changeConversationBot(alice, v.ID, conversationBotChange{Version: v.Version, Bot: primary, Action: "join"}); err != errConversationBot {
		t.Fatal("joined for another member", err)
	}
	v = joinConversationBot(t, s, bob, v, primary)
	ask(alice, "impersonate", false)
	change := func(action string) {
		t.Helper()
		if err := s.changeConversationBot(bob, v.ID, conversationBotChange{Version: v.Version, Bot: primary, Action: action}); err != nil {
			t.Fatal(action, err)
		}
		v = read(bob)
	}
	first := ask(bob, "first", true)
	job := conversationTestClaim(t, s, bob, v.ID, first.Requests[0].ID)
	run := func(ctx context.Context, j conversationJob, q string, p *gjagent.ProfileInstructions, r conversationReaders) (string, conversationProof) {
		if p.Name != "Primary bot" || p.Instructions != "" || len(p.ExtensionIDs) > 0 || len(r.contexts) != 2 {
			t.Error("unexpected primary context", p)
		}
		var a core.ExecutionAudit
		if _, err := gql.From("orders").Select("count_id").Run(core.WithExecutionAudit(ctx, func(_ context.Context, u core.ExecutionAudit) { a = u }), s.gj(), nil); err != nil {
			t.Error(err)
		}
		return "One order", conversationProof{Config: j.input.Config, Label: r.labels[j.owner], BotStamp: j.input.BotStamp, Reads: a.Fragments}
	}
	result := s.conversationAnswers(t.Context(), job, run)
	if result.shared.text == "" {
		t.Fatal("primary did not compute shared answer")
	}
	change("pause")
	ask(bob, "paused", false)
	change("resume")
	if err := s.settleConversationRequest(t.Context(), job, "answered", result); err != nil {
		t.Fatal(err)
	}
	if read(alice).Head != 1 {
		t.Fatal("published after pause")
	}
	second := ask(bob, "second", true)
	job = conversationTestClaim(t, s, bob, v.ID, second.Requests[0].ID)
	s.executeConversationRequest(t.Context(), job, run)
	view := read(alice)
	if len(view.Messages) != 3 || view.Messages[2].BotID != primary || view.Messages[2].AuthorID != f.member.owner() {
		t.Fatalf("speaker %v", view.Messages)
	}
	change("leave")
	ask(bob, "after", false)
	v = joinConversationBot(t, s, bob, v, primary)
	if err := s.editConversation(alice, v.ID, v.Version, f.member.owner(), true); err != nil {
		t.Fatal(err)
	}
	if read(alice).activeBot(primary) {
		t.Error("left bot behind")
	}
}

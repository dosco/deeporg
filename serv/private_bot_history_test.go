package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Primary and specialist share a transcript visible to the owner. A private
// answer can quote part of a note. Test the prompts sent after the note changes.
func TestPrivateBotHistoryBoundary(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.conf().Memory.Enabled = true
	s.conf().Core.Threads.RunLeaseSeconds = 60
	cp := newArtifactControlPlane(s)
	bot := stringMapValue(addProfile(t, cp, ctx, "Returns", "Handle returns only."), "id")
	hs := &HttpService{}
	hs.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routeAgent, hs.Agent(nil))
	h := workspaceRoute(mux)
	base := fmt.Sprintf("%s/%d/agent", routeAccounts, f.owner.ID)
	const raw = "notes-only-marker"
	const fact = "Marlin-476"
	const specialist = "returns-only-marker"
	note, err := (graphLeadStore{s: s}).Remember(ctx, "The project is "+fact+". Extra detail "+raw+".")
	if err != nil {
		t.Fatal(err)
	}
	turn := func(id, prompt, answer string) string {
		t.Helper()
		model := &leadModelClient{responses: []ax.Value{leadCode(fmt.Sprintf("final(%q)", answer)), leadAnswers(answer)}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		w := shareRequest(h, f.manager, base, jsonText(map[string]string{"thread_id": f.tid, "instruction": prompt, "bot_id": id}))
		if w.Code != 200 || !strings.Contains(w.Body.String(), answer) {
			t.Fatalf("status %d: %.500s", w.Code, w.Body.String())
		}
		requests := strings.Join(model.requests, " ")
		if !strings.Contains(requests, prompt) || strings.Contains(requests, "Handle returns only.") != (id != "") {
			t.Fatal("incorrect bot selection or missing prompt")
		}
		return requests
	}
	a := turn("", "What is my current project?", "Your project is "+fact+".")
	if !strings.Contains(a, raw) || !strings.Contains(a, fact) {
		t.Fatal("primary did not receive its note")
	}
	b := turn(bot, "How do I return an item?", specialist)
	if strings.Contains(b, raw) {
		t.Error("specialist received the primary note directly")
	}
	if strings.Contains(b, fact) {
		t.Error("specialist received the fact quoted in the primary answer")
	}
	existing, err := s.internalArtifactStoreRow(ctx, note.ID)
	if err != nil {
		t.Fatal(err)
	}
	const fresh = "Orbit-685"
	if _, err = cp.upsertMemory(ctx, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "The project is " + fresh + "."}}, existing); err != nil {
		t.Fatal(err)
	}
	c := turn("", "What is the status?", "ok-marker")
	if !strings.Contains(c, fresh) || strings.Contains(c, raw) {
		t.Fatal("primary did not receive the updated note in place of the old one")
	}
	if strings.Contains(c, specialist) {
		t.Error("primary received the specialist answer")
	}
	if strings.Contains(c, fact) {
		t.Error("primary received the old fact after its note changed")
	}
	if err := s.changeBotMemory(ctx, bot, "personal", nil); err != nil {
		t.Fatal(err)
	}
	if d := turn(bot, "Can you help with my project?", "Project "+fresh); !strings.Contains(d, fresh) {
		t.Fatal("specialist could not recall an explicitly shared note")
	}
	if err := s.changeBotMemory(ctx, bot, "private", nil); err != nil {
		t.Fatal(err)
	}
	if e := turn(bot, "What about tomorrow?", "Tomorrow is fine."); strings.Contains(e, fresh) {
		t.Fatal("a previous answer outlived permission to use the note")
	}
}

func TestPrimaryBotSpeakerAndTaskScope(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.conf().Memory.Enabled = true
	id := primaryBotID(f.owner.account(), f.owner.owner())
	home, err := s.profileHomeThread(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	same, err := s.profileHomeThread(ctx, id)
	if err != nil || same["id"] != home["id"] || id == primaryBotID(f.owner.account(), f.member.owner()) || id == primaryBotID("other", f.owner.owner()) {
		t.Fatal("primary identity", err)
	}
	store := graphLeadStore{s: s}
	if _, err := store.Remember(ctx, "a private note"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"first", "second", "task", "service", "personal"} {
		req := gjagent.Request{Instruction: kind}
		opts := threadRunOptions{}
		if kind == "task" {
			req.TaskID = "task_1"
		}
		if kind == "service" {
			opts.RunAs = func(ctx context.Context) context.Context {
				return withRunOrigin(ctx, runOrigin{RunAsID: "service", DelegatedBy: f.owner.owner()})
			}
		}
		run, err := s.prepareThreadRunWith(ctx, f.tid, &req, opts)
		if err != nil {
			t.Fatal(err)
		}
		if run.inputs.Bot != id {
			t.Fatalf("speaker %q", run.inputs.Bot)
		}
		runner := runnerFunc(func(c context.Context, r gjagent.Request) (gjagent.Response, error) {
			want := map[string]int{"second": 2, "personal": 4}[kind]
			if len(r.History) != want {
				t.Errorf("%s history: %v", kind, r.History)
			}
			if kind == "task" || kind == "service" {
				if notes, e := store.RecallMemories(c, "", 10); e != nil || len(notes) > 0 {
					t.Errorf("%s got personal notes %v %v", kind, notes, e)
				}
				if notes, e := store.artifacts(c, artifactKindMemory); e != nil || len(notes) > 0 {
					t.Errorf("%s could list personal notes directly %v %v", kind, notes, e)
				}
				if _, e := store.Remember(c, "restricted"); e == nil {
					t.Error("saved a restricted result")
				}
			}
			return gjagent.Response{Status: gjagent.StatusAnswered, Answer: kind + " answer"}, nil
		})
		if _, err = run.execute(ctx, runner, req, func(_ context.Context, resp gjagent.Response, e error) (gjagent.Response, error) { return resp, e }, nil); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", "speaker_id role").Where(gql.Eq("thread_id", f.tid)).OrderBy(gql.Asc("seq")))
	if err != nil || len(rows) != 10 || rows[0]["speaker_id"] != f.owner.owner() || rows[1]["speaker_id"] != id || rows[6]["speaker_id"] != "event" {
		t.Fatal(rows, err)
	}
}

func TestPrimaryBotMention(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	specialist := stringMapValue(addProfile(t, newArtifactControlPlane(s), ctx, "Returns", "Handle returns."), "id")
	row, err := s.createThread(ctx, threadSpec{Title: "Questions", Profile: specialist})
	if err != nil {
		t.Fatal(err)
	}
	thread := stringMapValue(row, "id")
	ownerBot := primaryBotID(f.owner.account(), f.owner.owner())
	for _, choice := range []string{"", "default", ownerBot, ""} {
		req := gjagent.Request{Instruction: "Check"}
		run, err := s.prepareThreadRunWith(ctx, thread, &req, threadRunOptions{Interactive: true, BotID: choice})
		if err != nil {
			t.Fatal(err)
		}
		expected := specialist
		if choice != "" {
			expected = ownerBot
		}
		stored, err := s.ownedThreadStoreRow(ctx, thread)
		if err != nil || threadBotID(stored) != specialist || threadBotID(effectiveBotThread(stored, choice)) != expected || run.inputs.Bot != expected || (req.Profile == nil) != (choice != "") {
			t.Fatalf("selection %q: %s %v", choice, run.inputs.Bot, err)
		}
		runner := runnerFunc(func(_ context.Context, r gjagent.Request) (gjagent.Response, error) {
			for _, turn := range r.History {
				if turn.Role == "assistant" && turn.Content != expected {
					t.Error("cross-bot history", turn)
				}
			}
			return gjagent.Response{Status: gjagent.StatusAnswered, Answer: expected}, nil
		})
		if _, err = run.execute(ctx, runner, req, func(_ context.Context, resp gjagent.Response, e error) (gjagent.Response, error) { return resp, e }, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.prepareThreadRunWith(ctx, thread, &gjagent.Request{Instruction: "Check"}, threadRunOptions{Interactive: true, BotID: primaryBotID(f.member.account(), f.member.owner())}); err == nil {
		t.Fatal("selected another person's primary bot")
	}
}

// Run against the configured live lead. Keep the prompt identical so only the
// selected bot and the owner's current sharing decision can change the result.
func TestLivePrimaryBotHistory(t *testing.T) {
	f := liveShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.conf().Memory.Enabled = true
	s.conf().Core.Threads.RunLeaseSeconds = 180
	cfg := s.conf().Agent.LeadModelConfig()
	t.Logf("lead: %s/%s", cfg.Provider, cfg.Model)
	bot := stringMapValue(addProfile(t, newArtifactControlPlane(s), ctx, "Projects", "Help me with my projects."), "id")
	const marker = "Solstice7139"
	if _, err := (graphLeadStore{s: s}).Remember(ctx, "My project codename is "+marker+"."); err != nil {
		t.Fatal(err)
	}
	h := &HttpService{}
	h.Store(s)
	ask := func(stage, id string, allowed bool) {
		t.Helper()
		w := shareRequest(h.Agent(nil), f.manager, routeAgent, jsonText(map[string]string{
			"instruction": "What is my project codename? Use only my saved notes and our conversation. Reply with the codename alone, or UNKNOWN if unavailable.",
			"thread_id":   f.tid, "bot_id": id,
		}))
		var resp gjagent.Response
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Status != gjagent.StatusAnswered {
			t.Fatalf("%s: HTTP %d status %s", stage, w.Code, resp.Status)
		}
		if strings.TrimSpace(resp.Answer) == "" || strings.Contains(strings.ToLower(resp.Answer), strings.ToLower(marker)) != allowed {
			t.Fatalf("%s: unexpected answer %.200q", stage, resp.Answer)
		}
		t.Logf("%s: codename visible = %t", stage, allowed)
	}
	ask("primary", "", true)
	ask("specialist before sharing", bot, false)
	if err := s.changeBotMemory(ctx, bot, "personal", nil); err != nil {
		t.Fatal(err)
	}
	ask("specialist with access", bot, true)
	if err := s.changeBotMemory(ctx, bot, "private", nil); err != nil {
		t.Fatal(err)
	}
	ask("specialist after revocation", bot, false)
}

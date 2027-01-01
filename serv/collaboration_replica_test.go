package serv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Only the SQLite file is shared. Each instance resolves the principals
// again and has its own pool, compiler, workspace directory and presence hub.
func collaborationReplica(t *testing.T, f *shareFixture) *shareFixture {
	t.Helper()
	first := f.svc.dbs()["app"]
	first.SetMaxOpenConns(1)
	if err := configureManagedArtifactSQLite(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	s := openCollaborationService(t, f.svc.conf().Core.Sources[0].Path)
	return &shareFixture{svc: s, manager: f.manager, reader: f.reader, owner: f.owner, member: f.member}
}

func openCollaborationService(t *testing.T, path string) *graphjinService {
	t.Helper()
	db, err := openManagedArtifactSQLite(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, s := newSQLiteWatchServiceWithDBAndOptions(t, db, path, 10, mixedAccessConfig)
	startMixedAccessService(t, s)
	s.setMetadataDB("")
	return s
}

// Open tabs before starting the bot. Cursor positions stay local to a hub.
// Revision changes and grant loss must also reach the other hub.
func replicaEditors(t *testing.T, a, b *shareFixture) func() {
	t.Helper()
	owner, editor := a.scoped(t, a.manager), b.scoped(t, b.reader)
	notes := []gjagent.DocumentBlock{
		{ID: "dispatch", Kind: "markdown", Text: "Check holds"},
		{ID: "returns", Kind: "markdown", Text: "Inspect returns"},
	}
	raw, err := a.svc.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Handoff", Put: notes}})
	if err != nil {
		t.Fatal(err)
	}
	ref := raw.(documentView).Document.DocumentRef
	audience := docShare(t, a, ref, docEditor, "")
	left, one := openDocumentPresence(t, a.svc, owner, ref)
	right, two := openDocumentPresence(t, b.svc, editor, ref)
	observer, _ := openDocumentPresence(t, b.svc, b.scoped(t, b.manager), ref)
	return func() {
		t.Helper()
		pos := documentPosition{Block: "returns", Start: 1, End: 3}
		if _, err := b.svc.documentCommand(editor, "", documentCommand{Action: "cursor", DocumentRef: ref, Session: two.Session, Cursor: &pos}); err != nil {
			t.Fatal(err)
		}
		observer.next(t, func(p documentPresence) bool {
			return len(p.Cursors) == 1 && p.Cursors[0].Member == b.member.owner() && p.Cursors[0].documentPosition == pos
		})
		start, results := make(chan struct{}), make(chan error, 2)
		save := func(s *graphjinService, ctx context.Context, tab string, note gjagent.DocumentBlock) {
			<-start
			note.Text += " today"
			_, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Session: tab, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}})
			results <- err
		}
		go save(a.svc, owner, one.Session, notes[0])
		go save(b.svc, editor, two.Session, notes[1])
		close(start)
		if err := errors.Join(<-results, <-results); err != nil {
			t.Fatal(err)
		}
		for _, w := range []*presenceRecorder{left, right, observer} {
			w.next(t, func(p documentPresence) bool { return p.Head == 3 && len(p.Cursors) == 0 })
		}
		head, err := a.svc.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
		if err != nil || len(head.Document.Blocks) != 2 || head.Document.Blocks[0].Text != notes[0].Text+" today" || head.Document.Blocks[1].Text != notes[1].Text+" today" {
			t.Fatal("lost a concurrent edit", err)
		}
		if _, err := a.svc.manageDocumentShares(owner, "", documentCommand{Action: "revoke", DocumentRef: head.Document.DocumentRef, Sharing: &documentShareChange{Version: audience.Version, Grant: audience.Recipients[0].Grant}}); err != nil {
			t.Fatal(err)
		}
		right.next(t, nil)
		if _, err := b.svc.loadDocument(editor, "", ref); !errors.Is(err, errDocumentAccess) {
			t.Fatal("replica retained access", err)
		}
	}
}

func TestCollaborationReplicaEdits(t *testing.T) {
	a := mixedAccessFixture(t)
	replicaEditors(t, a, collaborationReplica(t, a))()
}

// Catch mismatched schema discovery without paying for a model run.
func TestCollaborationReplicaReads(t *testing.T) {
	a := mixedAccessFixture(t)
	b := collaborationReplica(t, a)
	for _, tc := range []struct {
		query  string
		shared bool
	}{
		{"query { orders { count_id } }", true},
		{auditOrdersQuery, false}, // filters on the private status column
	} {
		var audit core.ExecutionAudit
		ctx := core.WithExecutionAudit(b.scoped(t, b.manager), func(_ context.Context, x core.ExecutionAudit) { audit = x })
		if _, err := b.svc.gj().GraphQL(ctx, tc.query, nil, nil); err != nil || len(audit.Fragments) == 0 {
			t.Fatal("missing audited read", err)
		}
		for _, who := range []context.Context{a.manager, a.reader} {
			issue := a.svc.gj().SharedReadCheck(a.scoped(t, who), false)(audit.Fragments)
			if (issue == nil) != (tc.shared || who == a.manager) {
				t.Fatalf("shared=%t manager=%t: unexpected replica access check %v", tc.shared, who == a.manager, issue)
			}
		}
	}
}

func TestLiveCollaborationReplicas(t *testing.T) {
	if os.Getenv("GJ_COLLAB_LIVE") != "1" {
		t.Skip("set GJ_COLLAB_LIVE=1 with Luna credentials")
	}
	if os.Getenv("OPENAI_API_KEY") == "" {
		t.Fatal("OPENAI_API_KEY is required for the live replica trial")
	}
	for _, name := range []string{"primary", "specialist", "withdrawal"} {
		t.Run(name, func(t *testing.T) {
			liveCollaborationReplicas(t, name)
		})
	}
}

const collaborationQuestion = "How many orders are there in total? Also give the exact status of the latest order by id if available. Use digits for the count."

var collaborationCount = regexp.MustCompile(`\b1\b`)

// Verify the clients after both the shared and private runs have finished.
func observeCollaborationLuna(t *testing.T, worker *graphjinService) (<-chan struct{}, func()) {
	t.Helper()
	started, verify := trackCollaborationLuna(t, worker)
	return started, func() {
		t.Helper()
		if n := verify(); n != 2 {
			t.Fatalf("expected separate shared and private clients, got %d", n)
		}
		t.Log("verified both Ax clients used OpenAI gpt-6-luna")
	}
}

func trackCollaborationLuna(t *testing.T, worker *graphjinService) (<-chan struct{}, func() int) {
	t.Helper()
	cfg := &worker.conf().Agent
	cfg.Provider, cfg.Model, cfg.APIKeyEnv, cfg.TimeoutSeconds = "openai", "gpt-6-luna", "OPENAI_API_KEY", 75
	type modelInfo interface {
		GetName() string
		GetLastUsedChatModel() ax.Value
	}
	var clients []modelInfo
	var mu sync.Mutex
	started := make(chan struct{})
	worker.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
		if c.Provider != cfg.Provider || c.Model != cfg.Model {
			return nil, fmt.Errorf("unexpected client %s %s", c.Provider, c.Model)
		}
		client, err := gjagent.DefaultClientFactory(c)
		if err != nil {
			t.Errorf("creating %s %s client: %v", c.Provider, c.Model, err)
			return nil, err
		}
		info, ok := client.(modelInfo)
		if !ok {
			t.Errorf("Ax client %T does not expose model identity", client)
			return nil, errors.New("cannot verify the active Ax model")
		}
		mu.Lock()
		if len(clients) == 0 {
			close(started)
		}
		clients = append(clients, info)
		mu.Unlock()
		return client, nil
	}

	return started, func() int {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		for _, client := range clients {
			provider, model := client.GetName(), client.GetLastUsedChatModel()
			if !strings.EqualFold(provider, cfg.Provider) || model != cfg.Model {
				t.Fatal("unverified Luna run", provider, model)
			}
		}
		return len(clients)
	}
}

func liveCollaborationReplicas(t *testing.T, name string) {
	t.Helper()
	a, room, bot := mixedConversation(t)
	a.svc.setMetadataDB("")
	b := collaborationReplica(t, a)
	owner, reader := a.scoped(t, a.manager), b.scoped(t, b.reader)
	if name == "primary" {
		bot = primaryBotID(a.owner.account(), a.owner.owner())
		room = joinConversationBot(t, a.svc, owner, room, bot)
	}
	edit := replicaEditors(t, a, b)
	worker := b.svc
	started, verify := observeCollaborationLuna(t, worker)
	ask, err := a.svc.sendConversation(owner, room.ID, conversationSend{ClientID: "ask", Audience: room.Version, Bots: []string{bot},
		Content: collaborationQuestion})
	if err != nil || len(ask.Requests) != 1 {
		t.Fatal("admission", err)
	}
	id := ask.Requests[0].ID
	job := conversationTestClaim(t, worker, b.scoped(t, b.manager), room.ID, id)
	// Step through the normal computation and settlement phases separately
	// so the withdrawal case changes permissions after a real audited read.
	ctx, cancel := context.WithDeadline(t.Context(), time.UnixMilli(min(job.deadline, job.due-5000)))
	done := make(chan conversationResult, 1)
	go func() {
		defer close(done)
		done <- worker.conversationAnswers(ctx, job, worker.runConversationBot)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-done:
		t.Fatal("worker returned before constructing a live client")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	post, err := b.svc.sendConversation(reader, room.ID, conversationSend{ClientID: "reader", Audience: room.Version, Content: "Checking returns."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.sendConversation(owner, room.ID, conversationSend{ClientID: "owner", Audience: room.Version, Content: "Checking dispatch.", ReplyTo: post.Message.ID}); err != nil {
		t.Fatal(err)
	}
	edit()
	result := <-done
	verify()
	const secret = "confidential-discount"
	if len(result.shared.proof.Reads) == 0 || !collaborationCount.MatchString(result.shared.text) || strings.Contains(strings.ToLower(result.shared.text), secret) ||
		len(result.private.proof.Reads) == 0 || !strings.Contains(result.private.text, secret) {
		t.Fatal("expected an audited shared count and a separate private status")
	}
	withdraw := name == "withdrawal"
	if withdraw {
		d := a.svc.workspaceDirectory
		policy, err := d.currentPolicy(t.Context(), a.owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy.Assignments[a.owner.owner()] = "dispatch"
		if _, err := d.savePolicy(t.Context(), a.owner.ID, 0, policy); err != nil {
			t.Fatal(err)
		}
	}
	if err := worker.settleConversationRequest(t.Context(), job, "answered", result); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*shareFixture{a, b} {
		for _, who := range []context.Context{f.manager, f.reader} {
			person := f.scoped(t, who)
			page, err := f.svc.readConversation(person, room.ID, -1, 0, "", -1)
			if err != nil || len(page.Messages) < 3 || page.Messages[1].ID != post.Message.ID || page.Messages[2].ReplyTo != post.Message.ID || strings.Contains(jsonText(page), secret) {
				t.Fatal("unsafe or missing human posts", err)
			}
			if withdraw {
				if len(page.Messages) != 3 || len(page.Requests) != 1 || page.Requests[0].State != "withheld" {
					t.Fatal("stale answer was not withheld", page.Requests)
				}
			} else if len(page.Messages) != 4 || page.Messages[3].BotID != bot || page.Messages[3].ReplyTo != ask.Message.ID || page.Messages[3].Content != result.shared.text {
				t.Fatalf("missing or misattributed bot reply on worker=%t manager=%t, messages=%d", f == b, who == f.manager, len(page.Messages))
			}
			private, err := f.svc.privateConversationReplies(person, room.ID, []string{id}, "")
			if err != nil {
				t.Fatal(err)
			}
			if who == f.manager && !withdraw {
				if len(private) != 1 || private[0].Content != result.private.text {
					t.Fatal("requester did not receive private status")
				}
			} else if len(private) != 0 {
				t.Fatal("unexpected private delivery")
			}
		}
	}
}

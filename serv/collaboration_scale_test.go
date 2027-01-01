package serv

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

// Use distinct membership grants, real SQLite revisions and live event
// streams. Only the two author drafts are scripted. No model keys required.
func TestCollaborationScale(t *testing.T) {
	runCollaborationScale(t, false)
}

// A reconnect burst has one first-frame deadline for the entire room.
func TestCollaborationSimultaneous(t *testing.T) {
	runCollaborationScale(t, true)
}

func runCollaborationScale(t *testing.T, simultaneous bool) {
	if os.Getenv("GJ_COLLAB_SCALE") != "1" {
		t.Skip("set GJ_COLLAB_SCALE=1 to run the concurrent collaboration trial")
	}
	const humans, bots = 24, 2
	const writers = humans + bots
	f := newShareFixture(t)
	s := f.svc
	db := s.workspaceDirectory.db
	db.SetMaxOpenConns(1)
	if err := configureManagedArtifactSQLite(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var raw []context.Context
	var members []string
	var notes []gjagent.DocumentBlock
	for i := range maxCollaborators - 1 {
		login := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": fmt.Sprintf("collaborator-%d", i)})
		p, _, err := s.workspaceMemberships(login)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.workspaceDirectory.setMember(t.Context(), f.owner.ID, p.id, "member", 0); err != nil {
			t.Fatal(err)
		}
		m, err := s.workspaceDirectory.memberships(t.Context(), p)
		if err != nil || len(m) != 1 {
			t.Fatal(err)
		}
		raw = append(raw, login)
		members = append(members, m[0].owner())
		if i <= writers {
			notes = append(notes, gjagent.DocumentBlock{Kind: "markdown", ID: fmt.Sprintf("part%d", i), Text: "Pending"})
		}
	}
	owner := f.scoped(t, f.manager)
	out, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Shift", Put: notes}})
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	bot := conversationTestBot(t, s, owner)
	room, err := s.createConversation(owner, "Shift", members)
	if err != nil {
		t.Fatal(err)
	}
	var audience documentAudience
	var people []context.Context
	var views []documentView
	for i, login := range raw {
		person := f.scoped(t, login)
		people = append(people, person)
		audience, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Version: audience.Version, Recipient: members[i], Mode: docEditor, Sections: []string{notes[i%len(notes)].ID}}})
		if err != nil {
			t.Fatal(i, err)
		}
	}
	if len(audience.Recipients) != maxCollaborators-1 {
		t.Fatal("incomplete recipient list")
	}
	if _, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Version: audience.Version, Recipient: f.member.owner(), Mode: docEditor}}); err != errShareSize {
		t.Fatal("document limit", err)
	}
	if err = s.editConversation(owner, room.ID, room.Version, f.member.owner(), false); err == nil {
		t.Fatal("thread limit")
	}
	for i, person := range people {
		v, err := s.loadDocument(person, "", ref)
		if err != nil || !v.Access.Limited || len(v.Document.Blocks) != 1 || v.Document.Blocks[0].ID != notes[i%len(notes)].ID {
			t.Fatal(i, err)
		}
		views = append(views, v)
	}
	type stream struct {
		*presenceRecorder
		session string
		stop    func()
	}
	gate := make(chan struct{})
	launch := func(i int) stream {
		t.Helper()
		c, cancel := context.WithCancel(people[i])
		w := &presenceRecorder{httptest.NewRecorder(), make(chan string, 256)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			select {
			case <-c.Done():
				return
			case <-gate:
			}
			_ = s.collaborateDocument(c, "", w, documentCommand{Action: "collaborate", DocumentRef: ref})
		}()
		stop := func() {
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("stream stuck", i)
			}
		}
		t.Cleanup(stop)
		return stream{presenceRecorder: w, stop: stop}
	}
	firstFrame := func(st stream) stream {
		t.Helper()
		st.session = st.next(t, func(p documentPresence) bool { return p.Head >= 1 }).Session
		return st
	}
	streams := make([]stream, len(people))
	if simultaneous {
		for i := range streams {
			streams[i] = launch(i)
		}
	}
	joining := time.Now()
	close(gate)
	var slowest time.Duration
	for i := range streams {
		before := time.Now()
		if !simultaneous {
			streams[i] = launch(i)
		}
		streams[i] = firstFrame(streams[i])
		slowest = max(slowest, time.Since(before))
	}
	elapsed := time.Since(joining)
	if simultaneous {
		slowest = elapsed
		if elapsed > 5*time.Second {
			t.Fatalf("all %d simultaneous first frames took %v, want at most 5s", len(streams), elapsed)
		}
	}
	t.Logf("opened %d streams in %v, slowest first frame %v", len(streams), elapsed, slowest)
	// Remove an active editor, rejoin the conversation with a fresh
	// membership generation, and try to use the old document session.
	first, err := s.sendConversation(owner, room.ID, conversationSend{ClientID: "before", Audience: room.Version, Content: "Before removal"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.editConversation(owner, room.ID, room.Version, members[writers], true); err != nil {
		t.Fatal(err)
	}
	room, err = s.conversationFor(owner, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.editConversation(owner, room.ID, room.Version, members[writers], false); err != nil {
		t.Fatal(err)
	}
	room, err = s.conversationFor(owner, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.conversationVisibility(people[writers], room.ID, first.Message.ID); err == nil {
		t.Fatal("old message visible after rejoin")
	}
	// Hold a real, claimed thread job while the humans continue to post.
	// Determine the answer through an audited read under the room audience.
	room = joinConversationBot(t, s, owner, room, bot)
	asked, err := s.sendConversation(people[0], room.ID, conversationSend{ClientID: "ask", Audience: room.Version, Content: "Order count?", Bots: []string{bot}})
	if err != nil || len(asked.Requests) != 1 {
		t.Fatal("ask", err)
	}
	j := conversationTestClaim(t, s, people[0], room.ID, asked.Requests[0].ID)
	ready, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		s.executeConversationRequest(t.Context(), j, func(ctx context.Context, job conversationJob, _ string, _ *gjagent.ProfileInstructions, readers conversationReaders) (string, conversationProof) {
			if len(readers.contexts) != len(members)+1 {
				return "", conversationProof{}
			}
			close(ready)
			select {
			case <-finish:
			case <-ctx.Done():
				return "", conversationProof{}
			}
			var audit core.ExecutionAudit
			scoped := core.WithExecutionAudit(core.WithSharedReadAudience(ctx, readers.contexts...), func(_ context.Context, a core.ExecutionAudit) { audit = a })
			if _, err := s.gj().GraphQL(scoped, auditOrdersQuery, nil, nil); err != nil {
				return "", conversationProof{}
			}
			return "Count checked", conversationProof{BotStamp: job.input.BotStamp, Config: job.input.Config, Label: readers.labels[job.owner], Reads: audit.Fragments}
		})
	}()
	select {
	case <-ready:
	case <-done:
		t.Fatal("thread bot unavailable")
	case <-time.After(10 * time.Second):
		t.Fatal("bot did not start")
	}
	// The bot waits for the room's messages. Waiting for unrelated
	// spreadsheet or note saves here would manufacture a lease timeout on
	// race-instrumented SQLite and mask the independent workers.
	var posts sync.WaitGroup
	posts.Add(humans)
	results := make(chan error, writers+humans)
	start := make(chan struct{})
	latencies := make([]time.Duration, writers)
	for i := range writers {
		go func() {
			<-start
			before := time.Now()
			next := notes[i]
			next.Text = "Saved " + next.ID
			var err error
			if i >= humans {
				_, err = sectionAgentEdit(people[i], s, views[i], gjagent.DocumentSelection{DocumentRef: ref, Block: next.ID}, func(d *documentDraft) { d.Document.Blocks[0] = next })
			} else {
				var saved any
				saved, err = s.documentCommand(people[i], "", documentCommand{Action: "edit", DocumentRef: ref, Session: streams[i].session, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{next}}})
				if err == nil && (len(saved.(documentView).Document.Blocks) != 1 || saved.(documentView).Document.Blocks[0].ID != next.ID) {
					err = fmt.Errorf("wrong section")
				}
			}
			latencies[i] = time.Since(before)
			if err != nil {
				err = fmt.Errorf("edit %d: %w", i, err)
			}
			results <- err
		}()
		if i < humans {
			go func() {
				defer posts.Done()
				<-start
				_, err := s.sendConversation(people[i], room.ID, conversationSend{ClientID: notes[i].ID, Audience: room.Version, Content: "Checking " + notes[i].ID})
				if err != nil {
					err = fmt.Errorf("message %d: %w", i, err)
				}
				results <- err
			}()
		}
	}
	close(start)
	_, err = s.manageDocumentShares(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: audience.Version, Grant: views[writers].Access.Grant}})
	if err != nil {
		t.Error("revocation", err)
	}
	posts.Wait()
	close(finish)
	for range writers + humans {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("thread bot did not finish")
	}
	slices.Sort(latencies)
	t.Logf("%d editors + %d scripted bot drafts, %d concurrent messages, %d streams, edit median %v, p95 %v, max %v", humans, bots, humans, len(streams), latencies[writers/2], latencies[writers*95/100], latencies[writers-1])
	streams[writers].next(t, nil)
	if _, err = s.documentCommand(people[writers], "", documentCommand{Action: "edit", Session: streams[writers].session, DocumentRef: ref, Patch: &gjagent.DocumentPatch{Rename: map[string]string{notes[writers].ID: "stale"}}}); err == nil {
		t.Fatal("revoked save")
	}
	if err = s.collaborateDocument(people[writers], "", httptest.NewRecorder(), documentCommand{Action: "collaborate", DocumentRef: ref}); err == nil {
		t.Fatal("revoked reconnect")
	}
	head, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
	if err != nil || head.Head != writers+1 {
		t.Fatalf("got head %d, want %d: %v", head.Head, writers+1, err)
	}
	for i := range writers {
		if head.Document.Blocks[i].Text != "Saved "+notes[i].ID {
			t.Fatal("lost edit", i)
		}
		streams[i].next(t, func(p documentPresence) bool { return p.Head == head.Head })
	}
	for i := range 6 {
		streams[i].stop()
		fresh := firstFrame(launch(i))
		if fresh.session == streams[i].session {
			t.Fatal("session was reused")
		}
		fresh.stop()
	}
	page, err := s.readConversation(people[writers], room.ID, -1, 0, "", -1)
	if err != nil || len(page.Messages) != humans+2 || page.Messages[0].Seq != 2 || page.Messages[humans+1].Content != "Count checked" {
		t.Fatal("missing or out of order posts after rejoin", len(page.Messages), page.Requests, err)
	}
	for i, m := range page.Messages {
		if m.Seq != int64(i+2) {
			t.Fatal("sequence gap", i, m.Seq)
		}
	}
}

// The installation database may also hold the account directory. Resolving
// an email or label inside a send must reuse its sole connection.
func TestCollaborationSingleConnection(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	d := s.workspaceDirectory
	d.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	person, err := s.accounts.create(ctx, "collaborator@example.com", "a long enough password", accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	login, err := d.register(ctx, s.localPrincipal(person))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.setMember(ctx, f.owner.ID, login.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	owner, cancelOwner := context.WithTimeout(f.scoped(t, f.manager), 10*time.Second)
	defer cancelOwner()
	bot := conversationTestBot(t, s, owner)
	v, err := s.createConversation(owner, "Local", []string{person.Email})
	if err != nil {
		t.Fatal("invite by email", err)
	}
	// Simulate a new HTTP request with its own unresolved label.
	fresh, cancelSend := context.WithTimeout(f.scoped(t, f.manager), 10*time.Second)
	defer cancelSend()
	v = joinConversationBot(t, s, owner, v, bot)
	r, err := s.sendConversation(fresh, v.ID, conversationSend{ClientID: "one", Audience: v.Version, Content: "Orders?", Bots: []string{bot}})
	if err != nil || len(r.Requests) != 1 {
		t.Fatal("mention", err)
	}
}

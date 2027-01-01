package serv

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

// Each child owns its HTTP listener, authentication, Core runtime and single
// managed SQLite connection. Only the second child runs the live bot queue.
func TestCollaborationProcessServer(t *testing.T) {
	path := os.Getenv("GJ_TEST_COLLAB_DB")
	if path == "" {
		t.Skip("child of TestCollaborationProcesses")
	}
	s := openCollaborationService(t, path)
	if os.Getenv("GJ_TEST_COLLAB_ROLE") == "worker" {
		_, verify := observeCollaborationLuna(t, s)
		ctx, stop := context.WithCancel(t.Context())
		s.startConversationWorkers(ctx)
		defer func() {
			stop()
			s.revisionConsumerWG.Wait()
			verify()
		}()
	}
	server := httptest.NewServer(collaborationHandler(t, s))
	defer server.Close()
	fmt.Println("listening", server.URL)
	// EOF from the parent also shuts down a child after an interrupted trial.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func collaborationHandler(t *testing.T, s *graphjinService) http.Handler {
	t.Helper()
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routeAgentDocuments, hs.AgentDocuments(ah, nil))
	mux.Handle(routeConversations+"/", hs.conversationsHTTP(ah))
	return workspaceRoute(mux)
}

func collaborationServer(t *testing.T, path string, live bool) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCollaborationProcessServer$", "-test.v")
	role := "web"
	if live {
		role = "worker"
	}
	cmd.Env = append(os.Environ(), "GJ_TEST_COLLAB_DB="+path, "GJ_TEST_COLLAB_ROLE="+role)
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	t.Cleanup(func() {
		pipe.Close()
		for sc.Scan() {
			t.Log(sc.Text())
		}
		if err := cmd.Wait(); err != nil {
			t.Error("server", err)
		}
	})
	for sc.Scan() {
		if url, ok := strings.CutPrefix(sc.Text(), "listening "); ok {
			t.Logf("server PID %d, live worker=%t", cmd.Process.Pid, live)
			return url
		}
	}
	t.Fatal("server stopped before startup", sc.Err())
	return ""
}

type collaborationTab struct {
	base, token, member, session string
	frames                       chan documentPresence
}

func (p collaborationTab) request(ctx context.Context, path string, body any, stream bool) (*http.Response, error) {
	method := http.MethodGet
	var data io.Reader
	if body != nil {
		method, data = http.MethodPost, strings.NewReader(jsonText(body))
	}
	r, err := http.NewRequestWithContext(ctx, method, p.base+path, data)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+p.token)
	r.Header.Set("Content-Type", "application/json")
	if stream {
		r.Header.Set("Accept", "text/event-stream")
	}
	return http.DefaultClient.Do(r)
}

func (p collaborationTab) call(ctx context.Context, path string, body, result any) error {
	res, err := p.request(ctx, path, body, false)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return fmt.Errorf("%s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(result)
}

func (p collaborationTab) follow(ctx context.Context, ref gjagent.DocumentRef) error {
	defer close(p.frames)
	res, err := p.request(ctx, "documents", documentCommand{Action: "collaborate", DocumentRef: ref}, true)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("open: %s", res.Status)
	}
	sc := bufio.NewScanner(res.Body)
	var last documentPresence
	for sc.Scan() {
		line := sc.Text()
		var frame documentPresence
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(data), &frame); err != nil || frame.Session == "" {
				return fmt.Errorf("invalid presence event")
			}
		} else if line != "event: access" {
			continue
		}
		if frame.Session != "" && (frame.Head < last.Head || last.Session != "" && frame.Session != last.Session) {
			return fmt.Errorf("presence moved backwards or changed session")
		}
		last = frame
		// Drain the socket continuously. Only the latest revision matters to a
		// tab, so a long trial never accumulates a backlog of notifications.
		select {
		case <-p.frames:
		default:
		}
		p.frames <- frame
		if frame.Session == "" {
			return nil
		}
	}
	return fmt.Errorf("premature disconnect: %v", sc.Err())
}

// A zero head means an explicit access event, never a silent disconnect.
func waitCollaborationHead(t *testing.T, tabs []collaborationTab, head int64) {
	t.Helper()
	limit := time.After(5 * time.Second)
	for i := range tabs {
		p := &tabs[i]
		for {
			select {
			case f, ok := <-p.frames:
				if !ok || head != 0 && (f.Head > head || f.Session == "") {
					t.Fatalf("stream %s closed or unexpected head %d, want %d", p.member, f.Head, head)
				}
				if f.Head != head {
					continue
				}
				p.session = f.Session
			case <-limit:
				t.Fatalf("stream %s missed head %d", p.member, head)
			}
			break
		}
	}
}

func TestCollaborationProcesses(t *testing.T) {
	if os.Getenv("GJ_COLLAB_PROCESSES") != "1" {
		t.Skip("set GJ_COLLAB_PROCESSES=1 for the HTTP collaboration trial")
	}
	for _, size := range []int{12, maxCollaborators} {
		t.Run(fmt.Sprintf("room%d", size), func(t *testing.T) {
			runCollaborationProcesses(t, size, size == maxCollaborators && os.Getenv("GJ_COLLAB_LIVE") == "1")
		})
	}
}

func runCollaborationProcesses(t *testing.T, size int, live bool) {
	rounds := 8
	if raw := os.Getenv("GJ_COLLAB_ROUNDS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			t.Fatal("GJ_COLLAB_ROUNDS must be a positive integer")
		}
		rounds = n
	}
	if live && os.Getenv("OPENAI_API_KEY") == "" {
		t.Fatal("OPENAI_API_KEY required with GJ_COLLAB_LIVE=1")
	}
	f := mixedAccessFixture(t)
	tabs, members := collaborationRoster(t, f, size)
	s := f.svc
	s.setMetadataDB("")

	// Enrolling each person advances the account policy. Resolve the owner
	// against the completed roster before creating or sharing the document.
	owner := f.scoped(t, f.manager)
	writers := min(32, size*2/3)
	notes := make([]gjagent.DocumentBlock, writers)
	for i := range notes {
		notes[i] = gjagent.DocumentBlock{ID: fmt.Sprintf("part%d", i), Kind: "markdown", Text: "Pending"}
	}
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Shift", Put: notes}})
	if err != nil {
		t.Fatal(err)
	}
	ref := raw.(documentView).Document.DocumentRef
	var audience documentAudience
	for i := 1; i < len(tabs); i++ {
		change := &documentShareChange{Version: audience.Version, Recipient: tabs[i].member, Mode: docViewer}
		if i >= 2 && i < writers+2 {
			change.Mode, change.Sections = docEditor, []string{notes[i-2].ID}
		}
		audience, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: change})
		if err != nil {
			t.Fatal("share", i, err)
		}
	}
	room, err := s.createConversation(owner, "Shift", members)
	if err != nil {
		t.Fatal(err)
	}
	bot := primaryBotID(f.owner.account(), f.owner.owner())
	if live {
		room = joinConversationBot(t, s, owner, room, bot)
	}
	path := s.conf().Core.Sources[0].Path
	servers := []string{collaborationServer(t, path, false), collaborationServer(t, path, live)}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	var streams sync.WaitGroup
	defer func() { cancel(); streams.Wait() }()
	start := make(chan struct{})
	for i := range tabs {
		tabs[i].base = fmt.Sprintf("%s%s/%d/agent/", servers[i%2], routeAccounts, f.owner.ID)
		tab := tabs[i]
		streams.Go(func() {
			<-start
			if err := tab.follow(ctx, ref); err != nil && ctx.Err() == nil {
				t.Errorf("stream %s: %v", tab.member, err)
			}
		})
	}
	begin := time.Now()
	close(start)
	waitCollaborationHead(t, tabs, ref.Revision)
	t.Logf("opened %d streams in %v", size, time.Since(begin))
	messages := "threads/" + room.ID + "/messages"
	var ask conversationReceipt
	if live {
		if err := tabs[0].call(ctx, messages, conversationSend{ClientID: "ask", Audience: room.Version, Content: collaborationQuestion, Bots: []string{bot}}, &ask); err != nil || len(ask.Requests) != 1 {
			t.Fatal("bot admission", err)
		}
		// Observe the worker's claim on the other server before posting.
		waitCollaborationRequest(t, ctx, tabs[0], messages, ask.Requests[0].ID, "running")
	}
	ref, receipts := editCollaborationRoom(t, ctx, tabs, notes, ref, rounds, messages, room.Version)
	waitCollaborationHead(t, tabs, ref.Revision)
	checkCollaborationRoom(t, ctx, tabs, notes, ref, receipts, messages, ask, bot)
	var grant string
	for _, r := range audience.Recipients {
		if r.Member == tabs[3].member {
			grant = r.Grant
		}
	}
	revoke := documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Grant: grant, Version: audience.Version}}
	if err := tabs[0].call(ctx, "documents", revoke, &audience); err != nil {
		t.Fatal("revoke", err)
	}
	waitCollaborationHead(t, tabs[3:4], 0)
	res, err := tabs[3].request(ctx, "documents", documentCommand{Action: "collaborate", DocumentRef: ref}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("revoked reconnect", res.Status)
	}
}

func waitCollaborationRequest(t *testing.T, ctx context.Context, tab collaborationTab, messages, id, want string) {
	t.Helper()
	for {
		var v conversationView
		if err := tab.call(ctx, messages, nil, &v); err != nil || len(v.Requests) != 1 || v.Requests[0].ID != id {
			t.Fatal("bot request missing", err)
		}
		state := v.Requests[0].State
		if state == want {
			return
		}
		if state != "running" && state != "queued" {
			t.Fatalf("bot request %s, want %s", state, want)
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func checkCollaborationRoom(t *testing.T, ctx context.Context, tabs []collaborationTab, notes []gjagent.DocumentBlock, ref gjagent.DocumentRef, receipts []conversationReceipt, messages string, ask conversationReceipt, bot string) {
	t.Helper()
	live := len(ask.Requests) > 0
	if live {
		waitCollaborationRequest(t, ctx, tabs[0], messages, ask.Requests[0].ID, "answered")
	}
	const secret = "confidential-discount"
	for _, tab := range tabs[:2] {
		var saved documentView
		read := documentCommand{Action: "live", DocumentRef: gjagent.DocumentRef{ID: ref.ID}}
		if err := tab.call(ctx, "documents", read, &saved); err != nil || saved.Head != ref.Revision || len(saved.Document.Blocks) != len(notes) {
			t.Fatal("wrong final document", saved.Head, err)
		}
		for i, b := range saved.Document.Blocks {
			if b.ID != notes[i].ID || b.Text != notes[i].Text {
				t.Fatal("lost edit", i)
			}
		}
		var view conversationView
		if err := tab.call(ctx, messages, nil, &view); err != nil {
			t.Fatal(err)
		}
		want := len(receipts)
		if live {
			want += 2
		}
		if len(view.Messages) != want || view.Head != int64(want) || strings.Contains(strings.ToLower(jsonText(view)), secret) {
			t.Fatalf("unsafe or incomplete conversation, got %d messages, want %d", len(view.Messages), want)
		}
		seen := map[string]conversationMessage{}
		for i, m := range view.Messages {
			if m.Seq != int64(i+1) {
				t.Fatal("sequence gap", m.Seq)
			}
			seen[m.ID] = m
		}
		for _, r := range receipts {
			got := seen[r.Message.ID]
			if got.Content != r.Message.Content || got.AuthorID != r.Message.AuthorID || got.Seq != r.Message.Seq {
				t.Fatal("lost or misattributed post", r.Message.Seq)
			}
		}
		if live {
			id := ask.Requests[0].ID
			ok := false
			for _, m := range view.Messages {
				if m.Seq > 2 && m.ReplyTo == ask.Message.ID && m.BotID == bot && m.AuthorID == tabs[0].member && m.RequestID == id && collaborationCount.MatchString(m.Content) {
					ok = true
				}
			}
			if !ok {
				t.Fatal("missing public count")
			}
			var private []conversationPrivateReply
			path := strings.TrimSuffix(messages, "messages") + "private?request=" + id
			if err := tab.call(ctx, path, nil, &private); err != nil {
				t.Fatal(err)
			}
			if tab.member == tabs[0].member {
				if len(private) != 1 || !strings.Contains(private[0].Content, secret) {
					t.Fatal("missing private status")
				}
			} else if len(private) != 0 {
				t.Fatal("private status reached reader")
			}
		}
	}
}

func collaborationRoster(t *testing.T, f *shareFixture, size int) ([]collaborationTab, []string) {
	t.Helper()
	s := f.svc
	tabs := make([]collaborationTab, size)
	var members []string
	for i := range tabs {
		sub := fmt.Sprintf("editor%d", i)
		member := f.owner.owner()
		if i == 0 {
			sub = "alice"
		} else if i == 1 {
			sub, member = "bob", f.member.owner()
		} else {
			ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": sub})
			p, _, err := s.workspaceMemberships(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.workspaceDirectory.setMember(t.Context(), f.owner.ID, p.id, "member", 0); err != nil {
				t.Fatal(err)
			}
			m, err := s.workspaceDirectory.memberships(t.Context(), p)
			if err != nil || len(m) != 1 {
				t.Fatal("member", err)
			}
			member = m[0].owner()
		}
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": sub}).SignedString([]byte(accountsTestSecret))
		if err != nil {
			t.Fatal(err)
		}
		tabs[i] = collaborationTab{member: member, token: token, frames: make(chan documentPresence, 1)}
		if i > 0 {
			members = append(members, member)
		}
	}
	return tabs, members
}

func editCollaborationRoom(t *testing.T, ctx context.Context, tabs []collaborationTab, notes []gjagent.DocumentBlock, ref gjagent.DocumentRef, rounds int, messages, version string) (gjagent.DocumentRef, []conversationReceipt) {
	t.Helper()
	writers := len(notes)
	// All writers start each burst from the same version. New bursts start
	// immediately after every write in the previous one has been acknowledged.
	receipts := make([]conversationReceipt, writers)
	var times []time.Duration
	begin := time.Now()
	for round := 1; round <= rounds; round++ {
		var wg sync.WaitGroup
		revisions := make([]int64, writers)
		latencies := make([]time.Duration, writers)
		for i := range writers {
			tab := tabs[i+2]
			notes[i].Text = fmt.Sprintf("Saved %s version %d", notes[i].ID, round)
			if round == 1 {
				wg.Go(func() {
					post := conversationSend{ClientID: notes[i].ID, Audience: version, Content: "Checking " + notes[i].ID}
					if err := tab.call(ctx, messages, post, &receipts[i]); err != nil || receipts[i].Message.Content != post.Content || receipts[i].Message.AuthorID != tab.member {
						t.Errorf("post %d: %v", i, err)
					}
				})
			}
			wg.Go(func() {
				edit := documentCommand{Action: "edit", DocumentRef: ref, Session: tab.session, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{notes[i]}}}
				var saved documentView
				at := time.Now()
				err := tab.call(ctx, "documents", edit, &saved)
				latencies[i] = time.Since(at)
				if err != nil || len(saved.Document.Blocks) != 1 || saved.Document.Blocks[0].ID != notes[i].ID || saved.Document.Blocks[0].Text != notes[i].Text {
					t.Errorf("round %d edit %d: %v", round, i, err)
					return
				}
				revisions[i] = saved.Document.Revision
			})
		}
		wg.Wait()
		if t.Failed() {
			t.FailNow()
		}
		slices.Sort(revisions)
		for _, rev := range revisions {
			ref.Revision++
			if rev != ref.Revision {
				t.Fatalf("got revision %d, want %d", rev, ref.Revision)
			}
		}
		times = append(times, latencies...)
		if rounds >= 16 && round%(rounds/4) == 0 {
			sample := times[len(times)-writers*(rounds/4):]
			slices.Sort(sample)
			t.Logf("through round %d, last %d edits p95 %v", round, len(sample), sample[(95*len(sample)-1)/100])
		}
	}
	elapsed := time.Since(begin)
	slices.Sort(times)
	n := len(times)
	t.Logf("%d writers, %d edits in %v (%.1f/s), median %v, p95 %v, max %v", writers, n, elapsed, float64(n)/elapsed.Seconds(), times[(n-1)/2], times[(95*n-1)/100], times[n-1])
	return ref, receipts
}

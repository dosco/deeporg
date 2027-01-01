package serv

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
)

// The native server and the Linux guest use different addresses for the
// same disposable PostgreSQL instance. Never accept an installation DSN.
func postgresCollaborationService(t *testing.T, server testStoreServer, db *sql.DB) *graphjinService {
	t.Helper()
	// Pin one logical source on both hosts. The native pool is already open
	// through Docker's forwarded port. Only the guest uses internal DNS.
	server.addr = "store:5432"
	dsn := server.dsn("collaboration", false)
	if db == nil {
		db = server.open(t, dsn)
	}
	_, s := newSQLiteWatchServiceWithDBAndOptions(t, db, dsn, 10, func(c *Config) {
		c.Core.Sources[0] = (crashDatabases{testStoreServer: server}).source("app", dsn)
		c.Core.Sources[0].Default = true
		mixedAccessConfig(c)
		// Measure real takeover time instead of the shared fixture's short lease.
		c.Core.Threads.RunLeaseSeconds = 0
	})
	startMixedAccessService(t, s)
	s.setMetadataDB("")
	return s
}

type collaborationCrashInput struct {
	Account int64
	Ref     gjagent.DocumentRef
	Key     string
}

// Pause a successful edit after commit, before sending its HTTP acknowledgement.
func holdCollaborationResponse(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.Query().Has("hold") {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			fmt.Println("human save status", rec.Code)
			http.Error(w, "edit failed", rec.Code)
			return
		}
		fmt.Println("held human")
		<-r.Context().Done()
	})
}

func TestCollaborationPostgresGuest(t *testing.T) {
	if os.Getenv("GJ_TEST_COLLAB_GUEST") != "1" {
		t.Skip("Linux child of TestCollaborationPostgresFailover")
	}
	// The live key travels over stdin, never through Docker arguments,
	// container metadata, images or a mounted project directory.
	dec := json.NewDecoder(os.Stdin)
	var in collaborationCrashInput
	if err := dec.Decode(&in); err != nil {
		t.Fatal("guest input", err)
	}
	s := postgresCollaborationService(t, testStoreServer{kind: "postgres"}, nil)
	var verify func() int
	if in.Key != "" {
		t.Setenv("OPENAI_API_KEY", in.Key)
		_, verify = trackCollaborationLuna(t, s)
	}
	ln, err := net.Listen("tcp4", ":8080")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: holdCollaborationResponse(collaborationHandler(t, s)), ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(ln)
	fmt.Println("ready", runtime.GOOS)
	var start bool
	if err := dec.Decode(&start); err != nil || !start {
		t.Fatal("guest not started", err)
	}
	if verify != nil {
		startInterruptedBotEdits(t, s, in, verify)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

type collaborationGuest struct {
	url, name string
	input     *json.Encoder
	events    <-chan string
	cmd       *exec.Cmd
}

func (g *collaborationGuest) next(t *testing.T, ctx context.Context) string {
	t.Helper()
	select {
	case line, ok := <-g.events:
		if !ok {
			t.Fatal("guest stopped unexpectedly")
		}
		return line
	case <-ctx.Done():
		t.Fatal("waiting for guest", ctx.Err())
		return ""
	}
}

func (g *collaborationGuest) kill(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("docker", "kill", "--signal=KILL", g.name).CombinedOutput(); err != nil {
		t.Fatalf("kill guest: %v %s", err, out)
	}
	if err := g.cmd.Wait(); err == nil || g.cmd.ProcessState.ExitCode() != 137 {
		t.Fatal("expected SIGKILL", err)
	}
}

func startCollaborationGuest(t *testing.T, ctx context.Context, pg testStoreServer, in collaborationCrashInput) *collaborationGuest {
	t.Helper()
	bin := os.Args[0]
	if runtime.GOOS != "linux" {
		bin = filepath.Join(t.TempDir(), "collaboration.test")
		build := exec.CommandContext(ctx, "go", "test", "-c", "-ldflags=-w", "-o", bin, ".")
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build Linux guest: %v %s", err, out)
		}
	}
	name := "gj-collab-" + taskRandomHex()
	network := name + "-net"
	if out, err := exec.CommandContext(ctx, "docker", "network", "create", network).CombinedOutput(); err != nil {
		t.Fatalf("network: %v %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "network", "rm", network).CombinedOutput(); err != nil {
			t.Errorf("network cleanup: %v %s", err, out)
		}
	})
	if out, err := exec.CommandContext(ctx, "docker", "network", "connect", "--alias", "store", network, pg.container).CombinedOutput(); err != nil {
		t.Fatalf("connect: %v %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "network", "disconnect", network, pg.container).CombinedOutput(); err != nil {
			t.Errorf("disconnect: %v %s", err, out)
		}
	})
	args := []string{"run", "--rm", "-i", "--name", name, "--network", network, "-p", "127.0.0.1::8080",
		"--read-only", "--tmpfs", "/tmp", "--user", "65534:65534", "--cap-drop=ALL",
		"-v", bin + ":/guest:ro", "-e", "GJ_TEST_COLLAB_GUEST=1"}
	if in.Key != "" {
		certs := "/etc/ssl/certs/ca-certificates.crt"
		if runtime.GOOS == "darwin" {
			certs = "/etc/ssl/cert.pem"
		}
		args = append(args, "-v", certs+":/etc/ssl/certs/ca-certificates.crt:ro")
	}
	args = append(args, "--entrypoint", "/guest", "postgres:15", "-test.run=^TestCollaborationPostgresGuest$", "-test.v")
	cmd := exec.Command("docker", args...)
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
	events := make(chan string, 32)
	g := &collaborationGuest{name: name, cmd: cmd, events: events, input: json.NewEncoder(pipe)}
	t.Cleanup(func() {
		pipe.Close()
		if cmd.ProcessState == nil {
			_ = exec.Command("docker", "rm", "-f", name).Run()
			_ = cmd.Wait()
		}
	})
	go func() {
		defer close(events)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			select {
			case events <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	if err = g.input.Encode(in); err != nil {
		t.Fatal(err)
	}
	for {
		line := g.next(t, ctx)
		if line == "ready linux" {
			break
		}
		t.Log(line)
	}
	address, err := exec.CommandContext(ctx, "docker", "port", name, "8080/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	g.url = "http://" + strings.TrimSpace(string(address))
	t.Logf("servers %s/%s and linux/%s, database PostgreSQL", runtime.GOOS, runtime.GOARCH, runtime.GOARCH)
	return g
}

// The survivor runs the ordinary lease sweeper and Redis workers. It never
// receives run IDs or a replay instruction from the test driver.
func startCollaborationRecovery(t *testing.T, s *graphjinService) {
	t.Helper()
	rc := testredis.StartTCP(t, true)
	t.Setenv("DEEPORG_TASK_QUEUE", "collab")
	t.Setenv("DEEPORG_TASK_QUEUE_URL", "redis://:"+rc.Options().Password+"@"+rc.Options().Addr)
	t.Setenv("DEEPORG_TASK_QUEUE_TARGET", "")
	t.Setenv("DEEPORG_TASK_QUEUE_HTTP_KEY", "")
	t.Setenv("DEEPORG_TASK_QUEUE_WORKERS", "2")
	t.Setenv("DEEPORG_REDIS_CLUSTER", "false")
	var err error
	s.dispatch, err = configuredTaskDispatch(s.conf())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	s.startThreadSweeper(ctx)
	t.Cleanup(func() {
		stop()
		s.revisionConsumerWG.Wait()
		s.dispatch.close()
	})
}

func TestCollaborationPostgresFailover(t *testing.T) {
	if os.Getenv("GJ_COLLAB_POSTGRES") != "1" {
		t.Skip("set GJ_COLLAB_POSTGRES=1 for a disposable PostgreSQL failover test")
	}
	live := os.Getenv("GJ_COLLAB_LIVE") == "1"
	key := ""
	if live {
		key = os.Getenv("OPENAI_API_KEY")
		if key == "" {
			t.Fatal("OPENAI_API_KEY required for live collaboration")
		}
	}
	pg := startTestStoreServerFor(t, "postgres")
	s := postgresCollaborationService(t, pg, pg.create(t, "collaboration"))
	f := seedShareFixture(t, s)
	tabs, members := collaborationRoster(t, f, 12)
	owner := f.scoped(t, f.manager)
	notes := make([]gjagent.DocumentBlock, len(tabs))
	for i := range notes {
		notes[i] = gjagent.DocumentBlock{ID: fmt.Sprintf("part%d", i), Kind: "markdown", Text: "Pending"}
	}
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Handoff", Put: notes}})
	if err != nil {
		t.Fatal(err)
	}
	ref := raw.(documentView).Document.DocumentRef
	var audience documentAudience
	for i := 1; i < len(tabs); i++ {
		change := &documentShareChange{Version: audience.Version, Mode: docEditor, Recipient: tabs[i].member, Sections: []string{notes[i].ID}}
		audience, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: change})
		if err != nil {
			t.Fatal("share", i, err)
		}
	}
	room, err := s.createConversation(owner, "Shift", members)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(owner, 6*time.Minute)
	defer cancel()
	guest := startCollaborationGuest(t, ctx, pg, collaborationCrashInput{Account: f.owner.ID, Ref: ref, Key: key})
	if live {
		t.Log("run lease in seconds", s.conf().Core.EffectiveThreadsConfig().RunLeaseSeconds)
		_, verify := trackCollaborationLuna(t, s)
		t.Cleanup(func() { t.Logf("recovery used %d verified OpenAI gpt-6-luna clients", verify()) })
		startCollaborationRecovery(t, s)
	}
	server := httptest.NewServer(collaborationHandler(t, s))
	defer server.Close()
	session, stop := context.WithCancel(ctx)
	defer stop()
	prefix := fmt.Sprintf("%s/%d/agent/", routeAccounts, f.owner.ID)
	open := func(i int, base string) {
		tab := &tabs[i]
		tab.base = base + prefix
		tab.frames = make(chan documentPresence, 1)
		go func(p collaborationTab) {
			if err := p.follow(session, ref); err != nil && session.Err() == nil && strings.HasPrefix(err.Error(), "open:") {
				t.Errorf("open tab %d: %v", i, err)
			}
		}(*tab)
	}
	for i := range tabs {
		host := server.URL
		if i%2 == 0 {
			host = guest.url
		}
		open(i, host)
	}
	waitCollaborationHead(t, tabs, ref.Revision)
	// Every writer starts from the same snapshot and can only edit their
	// own section. A dropped response must never lead to a blind resubmit.
	edit := func(i int) documentCommand {
		n := notes[i]
		n.Text = "Saved " + n.ID
		return documentCommand{Action: "edit", DocumentRef: ref, Session: tabs[i].session, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{n}}}
	}
	save := func(i int) error {
		var v documentView
		c := edit(i)
		if err := tabs[i].call(ctx, "documents", c, &v); err != nil {
			return fmt.Errorf("save %d: %w", i, err)
		}
		if len(v.Document.Blocks) != 1 || v.Document.Blocks[0].ID != notes[i].ID || v.Document.Blocks[0].Text != c.Patch.Put[0].Text {
			return fmt.Errorf("incorrect section %d", i)
		}
		return nil
	}
	messages := "threads/" + room.ID + "/messages"
	post := conversationSend{ClientID: "handoff", Audience: room.Version, Content: "Checking returns."}
	var receipt conversationReceipt
	if err := tabs[4].call(ctx, messages, post, &receipt); err != nil || receipt.Duplicate {
		t.Fatal("post", err)
	}
	results := make(chan error, 2)
	// The second bot pauses with its local edit lock held. Put the
	// unacknowledged human commit on that host first.
	for _, i := range []int{4, 6} {
		if err := save(i); err != nil {
			t.Fatal(err)
		}
	}
	pending := make(chan error, 1)
	go func() {
		res, err := tabs[8].request(ctx, "documents?hold", edit(8), false)
		if res != nil {
			res.Body.Close()
		}
		pending <- err
	}()
	select {
	case line := <-guest.events:
		if line != "held human" {
			t.Fatal("human save", line)
		}
	case err := <-pending:
		t.Fatal("response returned before crash", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no human commit")
	}
	if err := guest.input.Encode(true); err != nil {
		t.Fatal(err)
	}
	if live {
		if line := guest.next(t, ctx); line != "editing" {
			t.Fatal("starting editors", line)
		}
	}
	for _, i := range []int{5, 7} {
		go func() { results <- save(i) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	runs := map[int]string{}
	leases := map[int]string{}
	if live {
		for len(runs) < 2 {
			line := guest.next(t, ctx)
			var i int
			var id string
			if _, err := fmt.Sscanf(line, "held bot %d %s", &i, &id); err != nil || (i != 2 && i != 3) || runs[i] != "" {
				t.Fatal("bot checkpoint", line)
			}
			runs[i] = id
			row, err := s.runStoreRow(ctx, id)
			if err != nil || row["status"] != runStatusRunning || stringMapValue(row, "replica") == "" {
				t.Fatal("missing live lease", i, err)
			}
			leases[i] = stringMapValue(row, "replica")
			t.Log("paused verified OpenAI gpt-6-luna editor", i)
		}
	}
	pre, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
	want := int64(6)
	if live {
		want++
	}
	if err != nil || pre.Head != want || pre.Document.Blocks[8].Text != "Saved part8" ||
		live && (pre.Document.Blocks[2].Text != "Pending" || pre.Document.Blocks[3].Text != failoverBotText(3)) {
		t.Fatal("incorrect pre-crash state", pre.Head, err)
	}
	go func() { results <- save(9) }()
	lost := time.Now()
	reconnect := time.After(5 * time.Second)
	guest.kill(t)
	select {
	case err := <-pending:
		if err == nil || ctx.Err() != nil {
			t.Fatal("expected lost acknowledgement", err)
		}
	case <-reconnect:
		t.Fatal("human request remained open after SIGKILL")
	}
	if err := <-results; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(tabs); i += 2 {
		for connected := true; connected; {
			select {
			case _, connected = <-tabs[i].frames:
			case <-reconnect:
				t.Fatal("stream did not close", i)
			}
		}
		open(i, server.URL)
	}
	var retry conversationReceipt
	if err := tabs[4].call(ctx, messages, post, &retry); err != nil || !retry.Duplicate || retry.Message.ID != receipt.Message.ID {
		t.Fatal("message retry", err)
	}
	for i := 0; i < len(tabs); i += 2 {
		select {
		case frame := <-tabs[i].frames:
			if frame.Head < pre.Head || frame.Session == "" || frame.Session == tabs[i].session {
				t.Fatal("stale reconnect", i)
			}
			tabs[i].session = frame.Session
		case <-reconnect:
			t.Fatal("reconnect", i)
		}
	}
	t.Log("guest killed, returning tabs connected to survivor after", time.Since(lost))
	for _, i := range []int{10, 11} {
		if err := save(i); err != nil {
			t.Fatal(err)
		}
	}
	if live {
		verifyRecoveredBots(t, ctx, s, tabs, runs, leases)
		t.Log("recovered both bots after", time.Since(lost))
	}
	want = 9 + int64(len(runs))
	waitCollaborationHead(t, tabs, want)
	var page conversationView
	if err = tabs[4].call(ctx, messages, nil, &page); err != nil || len(page.Messages) != 1 || page.Messages[0].ID != receipt.Message.ID {
		t.Fatal("duplicate or lost post", err)
	}
	final, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
	if err != nil || final.Head != want || len(final.Document.Blocks) != len(notes) {
		t.Fatal("unexpected final revision", final.Head, err)
	}
	for i, b := range final.Document.Blocks {
		text := "Pending"
		if i >= 4 {
			text = "Saved " + notes[i].ID
		} else if runs[i] != "" {
			text = failoverBotText(i)
		}
		if b.ID != notes[i].ID || b.Text != text {
			t.Fatalf("lost section %d", i)
		}
		if i != 0 {
			var v documentView
			read := documentCommand{Action: "live", DocumentRef: gjagent.DocumentRef{ID: ref.ID}}
			if err := tabs[i].call(ctx, "documents", read, &v); err != nil || v.Head != want || len(v.Document.Blocks) != 1 ||
				v.Document.Blocks[0].ID != b.ID || v.Document.Blocks[0].Text != text {
				t.Fatal("incorrect section access after recovery", i, err)
			}
		}
	}
	verifyFailoverRevisions(t, ctx, s, ref.ID, tabs, runs)
	t.Log("verified final revision", final.Head)
}

func verifyFailoverRevisions(t *testing.T, ctx context.Context, s *graphjinService, id string, tabs []collaborationTab, runs map[int]string) {
	t.Helper()
	// The owner creates revision 1. Every editor contributes once, with a
	// run ID only for the two bot edits.
	expected := map[string]string{tabs[0].member: ""}
	for i := range tabs {
		if i >= 4 || runs[i] != "" {
			expected[tabs[i].member] = runs[i]
		}
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_revisions", "revision author_id run_id").
		Where(gql.Eq("document_id", id)).OrderBy(gql.Asc("revision")).Limit(len(tabs)))
	if err != nil || len(rows) != len(expected) {
		t.Fatal("unexpected revision count", len(rows), err)
	}
	for i, row := range rows {
		author := stringMapValue(row, "author_id")
		run, ok := expected[author]
		if !ok || int64MapValue(row, "revision") != int64(i+1) || stringMapValue(row, "run_id") != run {
			t.Fatal("unexpected revision or author", i+1)
		}
		delete(expected, author)
	}
}

package serv

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4/internal/testredis"
	jwt "github.com/golang-jwt/jwt/v5"
)

func TestConsoleStreamScopedHints(t *testing.T) {
	s := newNotificationService(t)
	ctx := metricMember("user_1", "account-a")
	a, err := s.consoleAudience(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.consoleAudience(ctx, "other"); err == nil {
		t.Fatal("accepted a client-supplied account without a grant")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.streamConsole(r.Context(), w, w.(http.Flusher), a)
	}))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 5 * time.Second
	res, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	expect := func(want string) {
		t.Helper()
		var frame []string
		for scanner.Scan() && scanner.Text() != "" {
			frame = append(frame, scanner.Text())
		}
		if got := strings.Join(frame, "\n"); got != want {
			t.Fatalf("got frame %q (%v), want %q", got, scanner.Err(), want)
		}
	}
	expect("event: ready\ndata: true")
	s.consoleChanged(ctx, "tasks", "account-a", "user_2")
	s.consoleChanged(ctx, "watches", "account-b", "user_1")
	s.notify(ctx, notification{OwnerID: "user_1", AccountID: "account-a", Kind: notificationRunFailed, Title: "private", DedupeKey: "console:1"})
	expect("event: invalidate\ndata: [\"notifications\"]")
	s.consoleChanged(ctx, "extensions", "account-a", "user_2")
	s.consoleChanged(ctx, "extensions", "account-b", "")
	s.consoleChanged(ctx, "extension-reviews", "account-a", "")
	s.extensionsChanged(ctx, "personal")
	expect("event: invalidate\ndata: [\"extensions\"]")
	if err := s.bumpArtifactRevision(ctx, "tasks"); err != nil {
		t.Fatal(err)
	}
	expect("event: invalidate\ndata: [\"tasks\"]")
	s.revisions.runtimeChanged()
	expect("event: access\ndata: null")
	if scanner.Scan() {
		t.Fatal("stream remained open across runtime change")
	}
}

func TestConsoleMembershipReplacement(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "viewer"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	first, err := d.create(ctx, p, "First")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.create(ctx, p, "Second"); err != nil {
		t.Fatal(err)
	}
	_, members, err := s.workspaceMemberships(ctx)
	if err != nil || len(members) != 2 {
		t.Fatalf("members %v %v", members, err)
	}
	one, two := members[0], members[1]
	if one.ID != first {
		one, two = two, one
	}
	if _, err := s.consoleAudience(ctx, "9007199254740993"); err == nil {
		t.Fatal("accepted an ungranted account")
	}
	a, err := s.consoleAudience(ctx, one.account())
	if err != nil || !s.consoleCurrent(ctx, a) {
		t.Fatalf("initial audience %v %v", a, err)
	}
	if a.keys[consoleRevision("tasks", one.account(), one.owner())] != "tasks" || a.keys[consoleRevision("tasks", two.account(), two.owner())] != "" {
		t.Fatal("work hints crossed accounts")
	}
	if a.keys[consoleRevision("extension-reviews", one.account(), "")] != "extensions" || a.keys[consoleRevision("extension-reviews", two.account(), "")] != "" || a.keys[consoleRevision("extensions", one.account(), two.owner())] != "" {
		t.Fatal("wrong audience for extension hints")
	}
	for _, role := range []string{"", "admin"} {
		if ok, err := d.setMember(ctx, first, p.id, role, 0); err != nil || !ok {
			t.Fatalf("role %q: %v", role, err)
		}
		if s.consoleCurrent(ctx, a) {
			t.Fatalf("old stream accepted after role changed to %q", role)
		}
	}
	fresh, err := s.consoleAudience(ctx, one.account())
	if err != nil || !s.consoleCurrent(ctx, fresh) || fresh.keys[consoleRevision("tasks", one.account(), one.owner())] != "" {
		t.Fatal("replacement grant inherited old subscription", err)
	}
}

func TestConsoleReplicaRecovery(t *testing.T) {
	testRevisionReplicas(t, false)
}

func TestConsoleRedisWake(t *testing.T) {
	testRevisionReplicas(t, true)
}

func testRevisionReplicas(t *testing.T, useRedis bool) {
	_, services := newScheduleWatchReplicas(t, 2)
	deadline := 5 * time.Second
	if useRedis {
		client := testredis.Start(t)
		for _, svc := range services {
			svc.watchCoord = &redisWatchCoordinator{client: client, prefix: "test:revision"}
		}
		deadline = time.Second // Must arrive before either recovery ticker fires.
	}
	s := services[0]
	ctx := metricMember("member", "account")
	key := consoleRevision("tasks", "account", "member")
	l := s.listenRevisions(map[string]string{key: "tasks"})
	defer s.revisionSignalWG.Wait()
	defer s.revisions.remove(l)
	for i := int64(0); i < 2; i++ {
		if i == 1 {
			services[1].consoleChanged(ctx, "tasks", "account", "member")
		}
		select {
		case <-l.ready:
			if value, ok := s.revisions.drain(l)["tasks"]; !ok || value != i {
				t.Fatalf("replica revision %d, want %d", value, i)
			}
		case <-time.After(deadline):
			t.Fatalf("no revision %d", i)
		}
	}
}

func TestRunWakeAfterCommit(t *testing.T) {
	s := newSQLiteThreadService(t)
	wake, unsubscribe := s.revisions.followRun("run-a")
	defer unsubscribe()
	other, cancel := s.revisions.followRun("run-b")
	defer cancel()
	finish := s.revisions.executing("run-a")
	if !s.revisions.executingHere("run-a") || s.revisions.executingHere("run-b") {
		t.Fatal("wrong run ownership")
	}
	if err := s.appendRunEvent(context.Background(), "run-a", 1, "action", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("local write did not wake follower")
	}
	finish()
	if s.revisions.executingHere("run-a") {
		t.Fatal("finished run still local")
	}
	select {
	case <-wake:
	default:
		t.Fatal("reader missed ownership change")
	}
	select {
	case <-other:
		t.Fatal("woke unrelated reader")
	default:
	}
}

package serv

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInboxSync(t *testing.T) {
	s := newNotificationService(t)
	ctx := metricMember("one", "a")
	owner := inboxScope{account: "a", owner: "one", name: "First"}
	a := consoleAudience{principal: workspacePrincipal{id: 1}, notices: []inboxScope{owner, {account: "b", owner: "two", name: "Second"}}}
	put := func(account, owner, key string) {
		t.Helper()
		if err := s.storeNotification(ctx, notification{AccountID: account, OwnerID: owner, DedupeKey: "private" + key, Title: key, Kind: notificationRunFailed}, time.Unix(100, 0)); err != nil {
			t.Fatal(err)
		}
	}
	put("a", "one", "alpha")
	put("a", "two", "wrong grant")
	put("b", "one", "wrong account")
	put("b", "two", "beta")
	initial, prev, err := s.syncInbox(ctx, a, nil)
	if err != nil || !initial.Reset || len(initial.Upserted) != 2 || initial.Unseen != 2 {
		t.Fatalf("initial %s %v", mustMarshalString(initial), err)
	}
	raw := mustMarshalString(initial)
	for _, bad := range []string{"private", "owner_id", "account_id", "wrong"} {
		if strings.Contains(raw, bad) {
			t.Fatal(raw)
		}
	}
	if !strings.Contains(raw, "First") || !strings.Contains(raw, "Second") {
		t.Fatal(raw)
	}
	if n, err := s.setNotificationsSeen(ctx, "one", "a", nil, true); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	update, prev, err := s.syncInbox(ctx, a, prev)
	if err != nil || update.Reset || len(update.Upserted) != 1 || update.Unseen != 1 || len(update.Order) != 2 {
		t.Fatal(mustMarshalString(update), err)
	}
	a.notices = []inboxScope{owner}
	reset, _, err := s.syncInbox(ctx, a, prev)
	if err != nil || !reset.Reset || len(reset.Order) != 1 || reset.Unseen != 0 {
		t.Fatal(mustMarshalString(reset), err)
	}
}

func TestInboxSyncStream(t *testing.T) {
	s := newNotificationService(t)
	ctx := metricMember("one", "a")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stream, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(r.Context(), cancel)
		defer stop()
		s.streamInboxList(stream, w)
	}))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 10 * time.Second
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	next := func() inboxDelta {
		t.Helper()
		for scanner.Scan() {
			if raw, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var delta inboxDelta
				if err := json.Unmarshal([]byte(raw), &delta); err != nil || delta.Order == nil {
					t.Fatal(raw, err)
				}
				return delta
			}
		}
		t.Fatal("stream ended", scanner.Err())
		return inboxDelta{}
	}
	if d := next(); !d.Reset || len(d.Order) != 0 {
		t.Fatal(mustMarshalString(d))
	}
	if err := s.storeNotification(ctx, notification{AccountID: "a", OwnerID: "one", Title: "Hello", Kind: notificationRunFailed, DedupeKey: "secret"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	d := next()
	if d.Reset || len(d.Upserted) != 1 || d.Unseen != 1 || !strings.Contains(mustMarshalString(d), "Hello") || strings.Contains(mustMarshalString(d), "secret") {
		t.Fatal(mustMarshalString(d))
	}
	if _, err := s.setNotificationsSeen(ctx, "one", "a", nil, true); err != nil {
		t.Fatal(err)
	}
	if d = next(); d.Reset || len(d.Upserted) != 1 || d.Unseen != 0 {
		t.Fatal(mustMarshalString(d))
	}
}

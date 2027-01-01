package core_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dosco/graphjin/core/v4"
	_ "github.com/mattn/go-sqlite3"
)

func TestReproSubHang(t *testing.T) {
	// This test uses only in-memory SQLite. Advance the subscription's
	// real polling loop with virtual time between deliveries.
	synctest.Test(t, testSubscriptionCursor)
}

func testSubscriptionCursor(t *testing.T) {
	connStr := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := sql.Open("sqlite3", connStr)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck

	_, err = db.Exec(`
		CREATE TABLE chats (
			id INTEGER PRIMARY KEY,
			body TEXT
		);
		INSERT INTO chats (id, body) VALUES (1, 'msg 1'), (2, 'msg 2'), (3, 'msg 3'), (4, 'msg 4'), (5, 'msg 5');
	`)
	if err != nil {
		t.Fatal(err)
	}

	gql := `subscription {
		chats(first: 1, after: $cursor) {
			id
			body
		}
	}`

	conf := &core.Config{
		Sources:          []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		SubsPollDuration: 1 * time.Second,
		SecretKey:        "not_a_real_secret",
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}

	defer gj.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	m, err := gj.Subscribe(ctx, gql, json.RawMessage(`{"cursor": null}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
	cursorVars := m.CursorVariableNames()
	if len(cursorVars) != 1 || cursorVars[0] != "cursor" {
		t.Fatalf("cursor variable names = %v, want [cursor]", cursorVars)
	}

	// Drain all five seeded rows and check that the cursor advances to
	// messages added while the subscription is running.
	const seeded, total = 5, 9
	for id := 1; id <= total; id++ {
		if id > seeded {
			// Let the poller reach the end of the table before the next write.
			time.Sleep(2 * conf.SubsPollDuration)
			synctest.Wait() // Finish any read due at this instant before writing.
			if _, err := db.Exec("INSERT INTO chats (id, body) VALUES (?, ?)", id, fmt.Sprintf("msg %d", id)); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case res := <-m.Result:
			var page struct{ Chats []struct{ ID int } }
			if err := json.Unmarshal(res.Data, &page); err != nil {
				t.Fatal(err)
			}
			if len(page.Chats) != 1 || page.Chats[0].ID != id {
				t.Fatalf("want message %d, got %s", id, res.Data)
			}
			cursors := res.SubscriptionCursors()
			if cursors["cursor"] == "" {
				t.Fatalf("result subscription cursors = %v, want cursor checkpoint", cursors)
			}
		case <-ctx.Done():
			t.Fatalf("Timed out waiting for message %d", id)
		}
	}
}

func TestSubscriptionRoleQueryWithNilRequestConfig(t *testing.T) {
	db, err := sql.Open("sqlite3", t.TempDir()+"/roles.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck

	_, err = db.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT,
			disabled INTEGER
		);
		INSERT INTO users (id, email, disabled) VALUES (1, 'disabled@test.com', 1);
	`)
	if err != nil {
		t.Fatal(err)
	}

	conf := &core.Config{
		Sources:  []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		Identity: core.IdentityConfig{Query: "SELECT * FROM users WHERE id = $user_id"},
		Roles: []core.Role{
			{Name: "disabled_user", Match: "disabled = 1"},
		},
	}

	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	gql := `subscription {
		users(id: 1) {
			id
			email
		}
	}`

	ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
	m, err := gj.Subscribe(ctx, gql, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
}

func TestSubscriptionWhereVariableRejected(t *testing.T) {
	db, err := sql.Open("sqlite3", t.TempDir()+"/where-var.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck

	_, err = db.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT
		);
		INSERT INTO users (id, email) VALUES (1, 'user@test.com');
	`)
	if err != nil {
		t.Fatal(err)
	}

	conf := &core.Config{
		Sources: []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
	}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	gql := `subscription($where: UsersWhereInput) {
		users(where: $where) {
			id
			email
		}
	}`

	_, err = gj.Subscribe(context.Background(), gql, json.RawMessage(`{"where":{"id":{"eq":1}}}`), nil)
	if err == nil {
		t.Fatal("expected where variable to be rejected")
	}
	if !strings.Contains(err.Error(), "where must be an inline object; use variables only inside filter values") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSubscriptionMemberDone(t *testing.T) {
	var nilMember *core.Member
	select {
	case <-nilMember.Done():
	default:
		t.Fatal("nil member Done channel must be immediately ready")
	}

	db, err := sql.Open("sqlite3", t.TempDir()+"/member-done.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	if _, err := db.Exec(`
		CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT);
		INSERT INTO users (id, email) VALUES (1, 'user@test.com');
	`); err != nil {
		t.Fatal(err)
	}
	gj, err := core.NewGraphJin(&core.Config{
		Sources:          []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		SubsPollDuration: 200 * time.Millisecond,
	}, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	member, err := gj.Subscribe(context.Background(), `subscription member_done {
		users(where: { id: { eq: 1 } }) {
			id
			email
		}
	}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	member.Unsubscribe()
	select {
	case <-member.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("member Done did not fire after the last member unsubscribed")
	}
}

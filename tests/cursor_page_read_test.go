package tests_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v3"
)

// TestCursorPageAndCursorAreReadTogether pins that a cursor page and the
// cursor it hands out come from the same read. MSSQL's default READ COMMITTED
// does not give one statement one snapshot, and the root's rows and cursor
// used to be separate subqueries: a row committed between the two reads came
// back as an empty page carrying that row's cursor, so a subscription stepped
// past a row it never delivered (Example_subscriptionWithCursor lost message
// 16 that way). The query here is the subscription's, run as the poller runs
// it while rows are inserted; before the fix it mismatched every few polls.
func TestCursorPageAndCursorAreReadTogether(t *testing.T) {
	if dbType != "mssql" {
		t.Skip("only MSSQL reads a statement's subqueries without one snapshot")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, SecretKey: "not_a_real_secret"})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	res, err := gj.GraphQL(context.Background(),
		`query { chats(first: 1, after: $cursor) { id body } }`, json.RawMessage(`{"cursor": null}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	pageSQL := res.SQL()

	const first, count = 1000, 400
	defer db.Exec(`DELETE FROM chats WHERE id >= 1000`) //nolint:errcheck
	inserted := make(chan error, 1)
	go func() {
		for id := first; id < first+count; id++ {
			if _, err := db.Exec(fmt.Sprintf(`INSERT INTO chats (id, body) VALUES (%d, 'race %d')`, id, id)); err != nil {
				inserted <- err
				return
			}
			time.Sleep(time.Duration(id%4) * time.Millisecond)
		}
		inserted <- nil
	}()

	last, mismatches := first-1, 0
	deadline := time.Now().Add(2 * time.Minute)
	for last < first+count-1 && time.Now().Before(deadline) {
		var raw []byte
		// The poller passes the decrypted cursor: "<selection>:<id>".
		if err := db.QueryRow(pageSQL, fmt.Sprintf("0:%d", last)).Scan(&raw); err != nil {
			t.Fatalf("page query: %v", err)
		}
		var page struct {
			Chats  []struct{ ID int } `json:"chats"`
			Cursor string             `json:"chats_cursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		cursorID := page.Cursor[strings.LastIndex(page.Cursor, ":")+1:]
		switch {
		case len(page.Chats) == 0 && cursorID != "":
			mismatches++
			t.Errorf("empty page after id %d hands out cursor %s: %s", last, cursorID, raw)
			fmt.Sscanf(cursorID, "%d", &last) //nolint:errcheck
		case len(page.Chats) != 0 && fmt.Sprint(page.Chats[0].ID) != cursorID:
			mismatches++
			t.Errorf("row %d hands out cursor %s", page.Chats[0].ID, cursorID)
			last = page.Chats[0].ID
		case len(page.Chats) != 0:
			last = page.Chats[0].ID
		}
		if mismatches >= 3 {
			break
		}
	}
	if err := <-inserted; err != nil {
		t.Fatal(err)
	}
	if mismatches == 0 && last != first+count-1 {
		t.Fatalf("reader stopped at id %d of %d", last, first+count-1)
	}
}

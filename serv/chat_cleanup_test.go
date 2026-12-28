package serv

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestChatReceiptCleanupRequiresExactMatch(t *testing.T) {
	ctx := t.Context()
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	db := s.dbs()["app"]
	// Existing source tables can have case-insensitive defaults.
	if _, err := db.ExecContext(ctx, `CREATE TABLE _graphjin_chat_receipts (
		id TEXT PRIMARY KEY COLLATE NOCASE, proof TEXT COLLATE NOCASE, created_at TEXT);
		INSERT INTO _graphjin_chat_receipts VALUES ('Ab', 'Cd', 'today')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, proof string
		want      int
	}{
		{"ab", "Cd", 1},
		{"Ab", "cd", 1},
		{"Ab", "Cd", 0},
	} {
		if err := s.deleteChatReceipt(ctx, chatReceiptRef{tc.id, tc.proof, "app", "sqlite"}); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM _graphjin_chat_receipts").Scan(&n); err != nil || n != tc.want {
			t.Fatalf("delete %q, %q left %d receipts, want %d: %v", tc.id, tc.proof, n, tc.want, err)
		}
	}
}

func TestChatReceiptCleanupSettlementAndRetry(t *testing.T) {
	ctx := t.Context()
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	db := s.dbs()["app"]
	if ok, err := s.ensureChatReceiptTable(ctx, db, "app", "sqlite"); err != nil || !ok.writable {
		t.Fatalf("provision: %v, %v", ok, err)
	}
	j := s.chatJournal(chatRunPrefix + taskRandomHex())
	user := threadUserCtx("owner")
	row, err := s.createThread(user, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	r := &threadRun{s: s, thread: row, threadID: stringMapValue(row, "id"), runID: j.id}
	if err := j.start(user, r, chatInput{}, "Write once", ""); err != nil {
		t.Fatal(err)
	}

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"verified", "changed", "unrelated"} {
		exec("INSERT INTO _graphjin_chat_receipts VALUES (?, 'original', 'today')", id)
	}
	save := func(tx *sql.Tx) error {
		for _, id := range []string{"verified", "changed"} {
			if err := j.recordReceipt(ctx, tx, chatReceiptRef{id, "original", "app", "sqlite"}); err != nil {
				return err
			}
		}
		return nil
	}
	rollback := errors.New("simulate failed checkpoint")
	if err := j.txn(ctx, func(tx *sql.Tx) error {
		if err := save(tx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	// Same IDs must still be available after rolling back GraphQLTx.
	if err := j.txn(ctx, save); err != nil {
		t.Fatal(err)
	}
	sweep := func(c context.Context, want int, fail bool) {
		t.Helper()
		n, err := s.sweepChatReceipts(c)
		if n != want || (err != nil) != fail {
			t.Fatalf("swept %d, err %v, wanted %d (failure %v)", n, err, want, fail)
		}
	}
	sweep(ctx, 0, false)
	exec("UPDATE _graphjin_chat_receipts SET proof='other' WHERE id='changed'")
	exec("CREATE TRIGGER deny_delete BEFORE DELETE ON _graphjin_chat_receipts BEGIN SELECT RAISE(ABORT, 'no DELETE'); END")
	exec("CREATE TRIGGER fail_settlement BEFORE UPDATE ON _graphjin_chat_receipt_cleanup BEGIN SELECT RAISE(ABORT, 'stop'); END")
	finish := func() error {
		_, err := j.finish(user, r, runStatusDone, "", gjagent.Response{Status: "answered", Answer: "Done"}, "")
		return err
	}
	if finish() == nil {
		t.Fatal("settlement did not roll back")
	}
	if state, err := j.runStatus(ctx); err != nil || state != runStatusRunning {
		t.Fatalf("run state %s, %v", state, err)
	}
	sweep(ctx, 0, false)
	exec("DROP TRIGGER fail_settlement")
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	sweep(context.WithValue(ctx, reviewNamespaceKey{}, "other"), 0, false)
	sweep(ctx, 2, true)
	// A denied delete backs off. Removing the restriction permits retry
	// without another chat or any change to the settled run.
	exec("DROP TRIGGER deny_delete")
	sweep(ctx, 0, false)
	exec("UPDATE _graphjin_chat_receipt_cleanup SET retry_at=0")
	sweep(ctx, 1, false)
	sweep(ctx, 0, false)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM _graphjin_chat_receipt_cleanup").Scan(&count); err != nil || count != 0 {
		t.Fatalf("pending: %d %v", count, err)
	}
	var ids string
	if err := db.QueryRow("SELECT group_concat(id) FROM (SELECT id FROM _graphjin_chat_receipts ORDER BY id)").Scan(&ids); err != nil || ids != "changed,unrelated" {
		t.Fatalf("retained %q: %v", ids, err)
	}
}

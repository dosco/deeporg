package serv

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A writer reserved on a separate connection lets requests read the old
// version and forces their first write to contend.
func withSQLiteWriter(t *testing.T, db *sql.DB, write func() error) {
	t.Helper()
	release := lockConnectorStore(t, db)
	done := make(chan error, 1)
	go func() { done <- write() }()
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestApprovalDecisionContention(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	original, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	release := lockConnectorStore(t, db)
	results := make(chan error, 2)
	for _, op := range []string{"approve", "reject"} {
		go func() { _, err := s.decideApproval(ctx, a.ID, op, a.Hash); results <- err }()
	}
	release()
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || isInternalStoreSQLiteBusyError(first) || isInternalStoreSQLiteBusyError(second) {
		t.Fatalf("expected one winner, got %v and %v", first, second)
	}
	// Force the losing decisions to use their original pending snapshot
	// even if the concurrent operations above happened to run in sequence.
	for _, status := range []string{approvalStatusRejected, approvalStatusExpired, approvalStatusFailed} {
		if _, err := s.transitionApproval(ctx, original, approvalChange{from: approvalStatusPending, status: status}); !errors.Is(err, errApprovalDecided) {
			t.Fatalf("late %s: %v", status, err)
		}
	}
	stored, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{approvalStatusExecuted: "closed", approvalStatusRejected: "open"}
	if got := orderStatus(t, db, 1); got != want[stringMapValue(stored, "status")] {
		t.Fatalf("order %s, approval %v", got, stored["status"])
	}
}

func TestApprovalExpiresWhileClaiming(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	s.conf().Agent.WriteApprovalTTL = "40ms"
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	// The deadline passes while the writer holds the lock.
	release := lockConnectorStore(t, db)
	done := make(chan error, 1)
	go func() { _, err := s.decideApproval(ctx, a.ID, "approve", a.Hash); done <- err }()
	release()
	if err := <-done; err == nil {
		t.Fatal("expired claim accepted")
	}
	stored, err := s.approvalRow(ctx, a.ID)
	if err != nil || stored["status"] != approvalStatusExpired || orderStatus(t, db, 1) != "open" {
		t.Fatalf("status %v, error %v", stored["status"], err)
	}
}

// A reader lets the guarded claim UPDATE run but blocks COMMIT. With the
// reader still checked out, the next borrower must use the writer's slot.
func TestApprovalClaimBusyCommitReleasesConnection(t *testing.T) {
	db, s, rt := newApprovalService(t)
	db.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(approvalUserCtx("user_1"), 10*time.Second)
	defer cancel()
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	row, err := s.approvalRow(withStoreTx(ctx, reader), a.ID)
	if err != nil || row["status"] != approvalStatusPending {
		t.Fatalf("initial approval %v: %v", row["status"], err)
	}
	_, err = s.decideApproval(ctx, a.ID, "approve", a.Hash)
	if !isInternalStoreSQLiteBusyError(err) {
		t.Errorf("expected busy claim commit, got %v", err)
	}
	row, err = s.approvalRow(ctx, a.ID)
	if err != nil || row["status"] != approvalStatusPending {
		t.Errorf("next borrower saw approval %v: %v", row["status"], err)
	}
	next, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("new transaction after failed claim: %v", err)
	}
	if err := next.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := orderStatus(t, db, 1); got != "open" {
		t.Fatalf("failed claim changed order to %q", got)
	}
	row, err = s.decideApproval(ctx, a.ID, "approve", a.Hash)
	if err != nil || row["status"] != approvalStatusExecuted || orderStatus(t, db, 1) != "closed" {
		t.Fatalf("decision after releasing reader %v: %v", row["status"], err)
	}
	if _, err := s.decideApproval(ctx, a.ID, "approve", a.Hash); err == nil {
		t.Fatal("approval executed twice")
	}
}

func TestApprovalBusyCommitReleasesConnection(t *testing.T) {
	db, s, rt := newApprovalService(t)
	db.SetMaxOpenConns(2)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	var state string
	if err = reader.QueryRowContext(ctx, "SELECT status FROM orders WHERE id=1").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if _, err = s.executeApprovalData(withAgentCaller(ctx), row); !isInternalStoreSQLiteBusyError(err) {
		t.Fatalf("expected busy commit, got %v", err)
	}
	if got := orderStatus(t, db, 1); got != "open" {
		t.Fatalf("borrower saw uncommitted %q", got)
	}
	// The only other connection is still in use by reader.
	next, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = next.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalSingleConnection(t *testing.T) {
	db, s, rt := newApprovalService(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(approvalUserCtx("user_1"), 3*time.Second)
	defer cancel()
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || a == nil {
		t.Fatalf("preview: %v", err)
	}
	if orderStatus(t, db, 1) != "open" {
		t.Fatal("preview committed")
	}
	result, err := s.decideApproval(ctx, a.ID, "approve", a.Hash)
	if err != nil || result["status"] != approvalStatusExecuted || orderStatus(t, db, 1) != "closed" {
		t.Fatalf("execution %v, error %v", result["status"], err)
	}
}

func TestSQLiteStoreContention(t *testing.T) {
	s, db, ctx := newMetricService(t)
	f := newShareFixtureWithService(t, s)
	author := f.scoped(t, f.manager)
	label, err := activeLabel(author)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.definitionBook(author, label.key, -1)
	if err != nil {
		t.Fatal(err)
	}
	withSQLiteWriter(t, db, func() error { return s.saveDefinitionBook(author, label.key, b) })
	if err = s.saveDefinitionBook(author, label.key, b); !errors.Is(err, errOperatingConflict) {
		t.Fatalf("stale definitions: %v", err)
	}
	layer := operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{"zone": "Europe/Paris"}}}
	withSQLiteWriter(t, db, func() error { return s.saveOperating(ctx, "personal", layer) })
	if err = s.saveOperating(ctx, "personal", layer); !errors.Is(err, errOperatingConflict) {
		t.Fatalf("stale settings: %v", err)
	}
	for _, version := range []string{"new", "0"} {
		withSQLiteWriter(t, db, func() error { return s.saveThreadShares(author, "shared", threadShares{}, version) })
	}
	if err = s.saveThreadShares(author, "shared", threadShares{}, "0"); !errors.Is(err, errShareChanged) {
		t.Fatalf("stale share update: %v", err)
	}
}

func TestSQLiteSessionContention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	_, blocker := openAuthStoreReplica(t, path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	st := newSQLAuthStore(db, "sqlite", authStoreTestSchema)
	device := &deviceSession{DeviceCode: "local", UserCode: "example", ExpiresAt: time.Now().Add(time.Hour)}
	withSQLiteWriter(t, blocker, func() error { return st.createDevice(ctx, device) })
	ref, ok, err := st.lookupUserCode(ctx, device.UserCode, time.Now())
	if err != nil || !ok {
		t.Fatal("missing session", err)
	}
	withSQLiteWriter(t, blocker, func() error { return st.bindDeviceState(ctx, ref, "state", time.Now()) })
	if id, err := st.deviceByState(ctx, "state", time.Now()); err != nil || id != ref {
		t.Fatalf("device binding %q: %v", id, err)
	}
	withSQLiteWriter(t, blocker, func() error { _, err := st.del(ctx, authKindDevice, ref); return err })
	if removed, err := st.del(ctx, authKindDevice, ref); err != nil || removed {
		t.Fatal("duplicate deletion", removed, err)
	}
}

func TestSQLiteLeaseContention(t *testing.T) {
	db, s := newSQLiteWatchServiceWithOptions(t, 10, func(c *Config) {
		c.Core.Threads.Enabled = true
		c.ReviewDelegations = []ReviewDelegation{{UserID: "owner", Role: "analyst"}}
	})
	s.dispatch = &taskDispatch{}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	row, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Show sales"}
	run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	j := run.journal
	withSQLiteWriter(t, db, func() error { _, err := j.heartbeat(owner); return err })
	if _, err = j.st.statement(privateInsertWorker).Exec(owner, db, chatWorkerKind, "worker", j.id, "working", "{}", 10); err != nil {
		t.Fatal(err)
	}
	withSQLiteWriter(t, db, func() error {
		result, err := j.st.writeExec(owner, j.st.statement(privateUpdateWorker), chatWorkerKind, "worker", "working", 20)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errChatFenced
		}
		return nil
	})
}

func TestStoreTransactionFailedCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, err := openManagedArtifactSQLite(ctx, filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// A deferred constraint fails at COMMIT even on the managed WAL connection.
	if _, err := db.ExecContext(ctx, `CREATE TABLE parent(id INTEGER PRIMARY KEY);
		CREATE TABLE child(id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	err = storeTransaction(ctx, db, "sqlite", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO child VALUES(1)")
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("expected deferred constraint failure, got %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM child").Scan(&n); err != nil || n != 0 {
		t.Fatalf("next borrower saw %d rows: %v", n, err)
	}
}

func TestSQLiteReportSnapshotReleasesConnection(t *testing.T) {
	db, err := openManagedArtifactSQLite(t.Context(), filepath.Join(t.TempDir(), "report.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// SQLite accepts writes in a ReadOnly transaction. Use a marker to
	// distinguish the snapshot's rollback from an accidental commit.
	if _, err := db.Exec("CREATE TABLE marker(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"sqlite", "sqlite3"} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelSerializable})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO marker VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		if err := finishReportSnapshot(ctx, kind, tx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM marker").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s left %d rows: %v", kind, n, err)
		}
	}
}

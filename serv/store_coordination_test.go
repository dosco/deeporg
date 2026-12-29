package serv

import (
	"database/sql"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Exercise the positional bindings and guards on the upgraded store without
// needing a running worker, a publishing endpoint or a separate source.
func testStoreCoordination(t *testing.T, db *sql.DB, kind string) {
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	st := newSQLAuthStore(db, kind, defaultStoreSchema)
	write := func(want int64, doc core.Document, args ...any) {
		t.Helper()
		result, err := st.statement(doc).Exec(ctx, tx, args...)
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		n, err := result.RowsAffected()
		if err != nil || n != want {
			t.Fatalf("%s: affected %d rows, want %d: %v", doc, n, want, err)
		}
	}
	read := func(doc core.Document, args []any, dest ...any) {
		t.Helper()
		if err := st.statement(doc).Row(ctx, tx, args...).Scan(dest...); err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
	}
	absent := func(doc core.Document, args ...any) {
		t.Helper()
		if err := st.statement(doc).Row(ctx, tx, args...).Scan(); err != sql.ErrNoRows {
			t.Fatalf("%s: expected no matching row, got %v", doc, err)
		}
	}
	var now any = storeNow()
	if kind == "postgres" {
		now = time.Now().UTC()
	}

	// Even a case-insensitive installation must match both receipt fields exactly.
	write(1, privateWriteReceipt, "Step", "Proof", storeNow())
	write(0, privateDeleteReceipt, "step", "Proof")
	write(0, privateDeleteReceipt, "Step", "proof")
	write(1, privateDeleteReceipt, "Step", "Proof")

	// Only the lease holder can renew. A takeover must match the saved input.
	write(1, testRows(t, insertColumns(colThreads.Table, colThreads.ID)), "thread")
	write(0, privateClaimThread, "stale", now, now, now, "title", "thread", "changed-bot")
	write(1, privateClaimThread, "run", now, now, now, "title", "thread", "")
	write(0, privateClaimThread, "other", now, now, now, "other", "thread", "")
	write(1, testRows(t, insertColumns(colRuns.Table, colRuns.ID, colRuns.ThreadID,
		colRuns.AccountID, colRuns.OwnerID, colRuns.Replica, colRuns.Error, colRuns.ExecutionAudit)),
		"run", "thread", "account", "owner", "first", "", "audit")
	if _, err := st.statement(privateLockRun).Exec(ctx, tx, "run"); err != nil {
		t.Fatal(err)
	}
	write(1, privateInsertStep, "input", "run", "thread", "scope", "input-data")
	write(1, privateRenewRun, 100, "run", "first")
	write(0, privateResumeRun, "next", 200, "run", "first", 100, "input", "run", "wrong")
	write(1, privateResumeRun, "next", 200, "run", "first", 100, "input", "run", "scope")
	write(0, privateRenewRun, 300, "run", "first")
	var key, state, data string
	read(privateInputData, []any{"input", "run"}, &key, &data)
	if key != "thread" || data != "input-data" {
		t.Fatalf("saved input: %q %q", key, data)
	}

	write(1, privateInsertWorker, "worker", "job", "run", "queued", "payload", 10)
	write(0, privateClaimWorker, "worker", "job", "other", "queued", "working", 20)
	write(1, privateClaimWorker, "worker", "job", "run", "queued", "working", 20)
	write(1, privateUpdateWorker, "worker", "job", "working", 30)
	var updated int64
	read(privateWorkerLease, []any{"worker", "job"}, &state, &updated)
	if state != "working" || updated != 30 {
		t.Fatalf("worker lease: %q %d", state, updated)
	}
	write(1, privateTransitionWorker, "worker", "job", "working", "done", "result")
	write(0, privateUpdateWorker, "worker", "job", "working", 40)
	read(privateWorkerState, []any{"worker", "job"}, &state)
	if state != "done" {
		t.Fatalf("worker state: %q", state)
	}

	// A pending or unverified step blocks cleanup. Clearing one run must
	// preserve another run's events.
	write(1, privateInsertStep, "step", "step-id", "run", "new", "")
	write(1, privateMarkPending, "step", "step-id")
	var count int
	read(privateCountPending, []any{"step", "run"}, &count)
	if count != 1 {
		t.Fatalf("pending steps: %d", count)
	}
	write(1, privateSetStepState, "written:x", "step", "step-id")
	write(0, privateSetStepState, "stale", "step", "step-id")
	read(privatePriorStep, []any{"step", "run", "written:x"}, &count)
	write(1, privateSaveStep, "proof:x", "proof-data", "step", "step-id")
	read(privateCountSteps, []any{"step", "run"}, &count)
	if count != 1 {
		t.Fatalf("unverified steps: %d", count)
	}
	read(privateWrittenReceipts, []any{"step", "run"}, &key, &state, &data)
	if key != "step-id" || state != "proof:x" || data != "proof-data" {
		t.Fatalf("receipt: %q %q %q", key, state, data)
	}
	write(0, privateChangeReceipt, "done", "out", "step", key, "other", state)
	write(1, privateChangeReceipt, "done", "out", "step", key, "run", state)
	read(privateStepData, []any{"step", key}, &state, &data)
	if state != "done" || data != "out" {
		t.Fatalf("stored step: %q %q", state, data)
	}
	write(1, privateInsertEvent, "event", "keep", "another-run", "")
	write(1, privateInsertEvent, "event", "remove", "run", "")
	write(4, privateDeleteRun, "input", "run", "step", "event", "run", "worker")
	read(privateStepExists, []any{"event", "keep"}, &count)
	absent(privateStepExists, "event", "remove")
	write(1, authDelete, "event", "keep")

	// Only include messages for the requested owner and account. The run
	// audit is joined only for assistant messages after the previous edition.
	write(1, testRows(t, insertColumns(colMessages.Table, colMessages.ID, colMessages.ThreadID,
		colMessages.Seq, colMessages.Role, colMessages.Content, colMessages.RunID,
		colMessages.AccountID, colMessages.OwnerID, colMessages.CatalogIds, colMessages.ResponseJSON)),
		"msg", "thread", 1, "assistant", "answer", "run", "account", "owner", "", "")
	var seq int64
	var role, content, run, status string
	var outcome, audit sql.NullString
	message := func(base int) {
		t.Helper()
		read(privateSharedMessages, []any{base, "thread", "account", "owner", 1},
			&seq, &role, &content, &run, &status, &outcome, &audit)
	}
	message(0)
	if seq != 1 || content != "answer" || audit.String != "audit" {
		t.Fatalf("shared message: %d %q %+v", seq, content, audit)
	}
	message(1)
	if audit.Valid || outcome.Valid {
		t.Fatal("previously shared message included run data")
	}
	absent(privateSharedMessages, 0, "thread", "other", "owner", 1)
	absent(privateSharedMessages, 0, "thread", "account", "other", 1)

	// Publication must match the edited revision and current access grant.
	write(1, wsRegisterUser, "publisher", "local")
	write(1, wsInsertAccount, "publication", "Publication", "")
	var user, account, member int64
	read(wsUserID, []any{"publisher"}, &user)
	read(wsAccountKey, []any{"publication"}, &account)
	write(1, wsInsertAdmin, user, account)
	read(wsMemberID, []any{user, account}, &member)
	read(privateCurrentAdmin, []any{member, account}, &count)
	write(1, wsInsertAccess, account, "v1")
	write(1, colWSLabelsSection.insert, account, "team", "Team", "", "reader")
	var target, revision int64
	var name, version, label, title string
	read(privateAllTargets, nil, &target, &name, &version, &label, &title)
	read(privateAccountTargets, []any{account}, &target, &name, &version, &label, &title)
	if target != account || label != "team" || version != "v1" {
		t.Fatalf("publication target: %d %q %q", target, label, version)
	}
	read(privateCheckLabel, []any{account, "team", "v1"}, &target)
	absent(privateCheckLabel, account, "team", "v2")
	write(1, testRows(t, insertColumns(colArtifacts.Table, colArtifacts.ID, colArtifacts.Name,
		colArtifacts.Kind, colArtifacts.OwnerID, colArtifacts.AccountID, colArtifacts.Content)),
		"skill-id", "draft", "skill", "owner", "account", "draft")
	edit := []any{"edited", "body", "{}", "hash", "user", "draft", "observed", "", "", now, "skill-id", "skill", 1}
	write(1, skillUpdate, edit...)
	write(0, skillUpdate, edit...)
	var owner, tier, metadata, targetRef, baseRevision string
	read(privateSkillOwner, []any{"skill-id", "skill", "account"}, &owner, &status, &tier, &revision, &metadata, &targetRef, &baseRevision, new(string))
	if owner != "owner" || revision != 2 {
		t.Fatalf("skill after edit: %q %d", owner, revision)
	}
	write(0, privatePublishSkill, "approved", "approved", "admin", "", now, "skill-id", 1)
	write(1, privatePublishSkill, "approved", "approved", "admin", "", now, "skill-id", revision)
	write(1, privateInsertAudience, account, "team", "skill-id", 3)
	read(privateSkillAudience, []any{"skill-id", 3}, &target, &label)
	read(privateVisibleSkills, []any{member, account, "admin", "v1", "team"}, &key, &revision, &label)
	if key != "skill-id" || revision != 3 || target != account || label != "team" {
		t.Fatalf("skill audience: %q %d %d %q", key, revision, target, label)
	}
	absent(privateVisibleSkills, member, account, "admin", "v1", "other")
	absent(privateVisibleSkills, member, account, "admin", "stale", "team")
	var visibility, origin string
	read(pinnedSkill, []any{"skill-id"}, &revision, &visibility, &origin)
	if revision != 3 || origin != "account" {
		t.Fatalf("pinned skill: %d %q", revision, origin)
	}
	write(0, privateDeleteSkill, "skill-id", "skill", "other", "account", revision)
	write(1, privateDeleteSkill, "skill-id", "skill", owner, "account", revision)
	write(1, privateRemoveAudience, "skill-id")
	absent(pinnedSkill, "skill-id")

	// A draft replaces one approved version, preserving the live bot ID.
	read(botContributorRole, []any{member, account}, &role)
	absent(botContributorRole, member, account+1)
	addBot := testRows(t, insertColumns(colArtifacts.Table, colArtifacts.ID, colArtifacts.Name,
		colArtifacts.Kind, colArtifacts.OwnerID, colArtifacts.AccountID, colArtifacts.Content,
		colArtifacts.Tier, colArtifacts.TargetRef, colArtifacts.MetadataJSON))
	write(1, addBot, "bot", "Sales", artifactKindAgentProfile, "owner", "account", "v1", "approved", "", "{}")
	write(1, addBot, "draft", "Sales", artifactKindAgentProfile, "author", "account", "v2", "observed", "bot", "{}")
	absent(publishedBot, "bot", "other", 1)
	read(publishedBot, []any{"bot", "account", 1}, &owner, &visibility)
	var author, hash string
	read(readBotDraft, []any{"draft", 1, "bot"}, &author, &name, &content, &metadata, &hash)
	if role != "admin" || owner != "owner" || author != "author" || content != "v2" {
		t.Fatalf("bot publication: %q %q %q %q", role, owner, author, content)
	}
	promote := []any{name, content, metadata, hash, "admin", storeNow(), now, "bot", 1}
	write(1, publishBotDraft, promote...)
	write(0, publishBotDraft, promote...)
	absent(publishedBot, "bot", "account", 1)
	read(publishedBot, []any{"bot", "account", 2}, &owner, &visibility)
	write(0, deleteBotDraft, "draft", 1, "other")
	write(1, deleteBotDraft, "draft", 1, "bot")

	// A shared bot must not mix the personal notes of its users.
	write(1, insertBotDefault, "key", "previous")
	write(1, updateBotDefault, "key", "bot")
	read(getBotDefault, []any{"key"}, &key)
	lock := lockBotForMemory
	if kind == "sqlite" {
		lock = checkBotForMemory
	}
	read(lock, []any{"bot"}, &targetRef)
	write(1, insertBotMemory, "account", "alice", "bot", "label-A", "note", "private", storeNow())
	absent(listBotMemories, "account", "alice", "bot", "label-B")
	absent(listBotMemories, "other", "alice", "bot", "label-A")
	absent(listBotMemories, "account", "bob", "bot", "label-A")
	write(0, deleteBotMemory, "account", "bob", "bot", "label-A", "note")
	read(countBotMemories, []any{"account", "alice", "bot", "label-A"}, &count)
	var note, memoryTime string
	read(listBotMemories, []any{"account", "alice", "bot", "label-A"}, &note, &content, &memoryTime)
	if key != "bot" || targetRef != "bot" || count != 1 || note != "note" || content != "private" {
		t.Fatalf("bot default and private memory: %q %q %d %q %q", key, targetRef, count, note, content)
	}
	write(1, deleteBotMemories, "bot")
	write(1, deleteBotDefaults, "bot")
	absent(getBotDefault, "key")
	absent(listBotMemories, "account", "alice", "bot", "label-A")
	if _, err := st.statement(privateInsertRevision).Exec(ctx, tx, now); err != nil {
		t.Fatal(err)
	}
	write(1, privateBumpRevision, now)
}

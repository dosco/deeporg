package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func newChatJournalService(t *testing.T, path string) *graphjinService {
	t.Helper()
	db, err := openManagedArtifactSQLite(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, s := newSQLiteWatchServiceWithDBAndOptions(t, db, path, 10, func(c *Config) {
		c.Core.Threads = core.ThreadsConfig{Enabled: true, RunLeaseSeconds: 3}
		c.ReviewDelegations = []ReviewDelegation{{UserID: "owner", Role: "analyst"}}
	})
	s.dispatch = &taskDispatch{}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	return s
}

// Two deliveries race for an abandoned run while the old process is paused.
// Releasing the paused process after settlement must never admit its late write.
func TestChatTakeoverFencesLateWritesAndSettlement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "installation.db")
	s := newChatJournalService(t, path)
	other := newChatJournalService(t, path)
	st := s.chatJournal("setup").st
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
	// Complete one tool, then pause before the next reservation.
	ctx := j.lane(owner, "test-worker")
	var effects atomic.Int32
	write := func() (int64, error) { effects.Add(1); return 9007199254740993, nil }
	if _, err := gjagent.Checkpoint(ctx, "write", "first", true, write); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(st.q("UPDATE "+j.table("runs")+" SET lease_until_ms=1 WHERE id=?"), j.id); err != nil {
		t.Fatal(err)
	}
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: "answered", Answer: "Complete."}}
	withScriptedAgentRunner(t, runner)
	ref := workRef{chatJob, j.id, j.token + ".1"}
	var wg sync.WaitGroup
	for _, replica := range []*graphjinService{s, other} {
		wg.Go(func() {
			if out := replica.executeChatDelivery(context.Background(), ref); out.Err != nil {
				t.Errorf("takeover: %v", out.Err)
			}
		})
	}
	wg.Wait()
	if _, err := gjagent.Checkpoint(ctx, "write", "late", true, write); !errors.Is(err, errChatFenced) {
		t.Fatalf("late write: %v", err)
	}
	if _, err := j.finish(owner, run, runStatusDone, "", gjagent.Response{Status: "answered", Answer: "Late."}, ""); !errors.Is(err, errChatFenced) {
		t.Fatalf("late settlement: %v", err)
	}
	var total int
	var answer string
	if err := st.db.QueryRow(st.q("SELECT count(*),max(CASE WHEN role='assistant' THEN content END) FROM "+j.table("messages")+" WHERE run_id=?"), run.runID).Scan(&total, &answer); err != nil || total != 2 || answer != "Complete." || effects.Load() != 1 {
		t.Fatalf("messages %d answer %q effects %d err %v", total, answer, effects.Load(), err)
	}
	var count int
	if err = st.db.QueryRow(st.q("SELECT count(*) FROM {t} WHERE (kind=? AND id=?) OR (kind IN (?,?) AND lookup_key=?)"), chatInputKind, j.id, chatStepKind, chatEventKind, j.id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retained checkpoints: %d, %v", count, err)
	}
}

func TestChatConfirmedWriteKeepsItsReceipt(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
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
	var calls int
	write := func() (any, error) { calls++; return int64(9007199254740993), nil }
	call := func(lane string) (any, error) {
		return gjagent.Checkpoint(j.lane(user, lane), "mutation", "same input", true, write)
	}
	if _, err = call("worker.1"); err != nil {
		t.Fatal(err)
	}
	j.authorized = func() bool { return true }
	got, err := call("worker.1")
	if err != nil || got != json.Number("9007199254740993") {
		t.Fatalf("saved result %v, %v", got, err)
	}
	if _, err = call("worker.2"); !errors.Is(err, errChatChanged) || calls != 1 {
		t.Fatalf("diverging replay executed write %d times, err %v", calls, err)
	}
	if out := s.executeChatDelivery(user, workRef{chatJob, j.id, j.token + "." + strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)}); out.Err == nil || out.RetryAfter <= 0 {
		t.Fatal("acknowledged an unexpired lease")
	}
}

func TestChatReceiptProvisioning(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "sales.db")
	open := func() *sql.DB {
		db, err := openManagedArtifactSQLite(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	first, second := open(), open()
	s := &graphjinService{dispatch: &taskDispatch{}}
	if _, err := first.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ensureChatReceiptTable(ctx, first, "sales", "sqlite"); err != nil || ok.writable {
		t.Fatalf("CREATE denied: ready=%v err=%v", ok, err)
	}
	if a, err := inspectChatReceiptTable(ctx, second, "sqlite"); err != nil || a.exists {
		t.Fatalf("unexpected table after denied CREATE: %+v, %v", a, err)
	}
	if _, err := first.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	// Different replicas may receive the first eligible writes together.
	var wg sync.WaitGroup
	for _, db := range []*sql.DB{first, second} {
		wg.Go(func() {
			replica := &graphjinService{dispatch: &taskDispatch{}}
			if ok, err := replica.ensureChatReceiptTable(ctx, db, "sales", "sqlite"); err != nil || !ok.writable {
				t.Errorf("concurrent CREATE: ready=%v err=%v", ok, err)
			}
		})
	}
	wg.Wait()
	if _, err := second.Exec("INSERT INTO _graphjin_chat_receipts VALUES ('step', 'digest', 'time')"); err != nil {
		t.Fatal(err)
	}
	// The replica that saw a denial must pick up the new table immediately.
	if ok, err := s.ensureChatReceiptTable(ctx, first, "sales", "sqlite"); err != nil || !ok.writable {
		t.Fatalf("existing table: ready=%v err=%v", ok, err)
	}
	var proof string
	if err := first.QueryRow("SELECT proof FROM _graphjin_chat_receipts WHERE id='step'").Scan(&proof); err != nil || proof != "digest" {
		t.Fatalf("existing proof %q, %v", proof, err)
	}
}

func TestChatReceiptRecoveryRequiresExactID(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	s.conf().MCP.AllowMutations = true
	ctx := s.ownerContext(t.Context(), "owner", "analyst", "")
	row, err := s.createThread(ctx, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.prepareThreadRunFor(ctx, row, &gjagent.Request{Instruction: "Book one order"}, threadRunOptions{Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	j := run.journal
	m := chatMutation{j: j, step: j.id + ".effect", sig: "order"}
	p := chatPreparedResult{Source: "app", Kind: "sqlite", Result: json.RawMessage(`{"orders":[{"id":1}]}`)}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.st.db.Exec(`INSERT INTO _graphjin_auth_sessions(kind,id,lookup_key,state_key,data) VALUES(?,?,?,?,?)`,
		chatStepKind, m.step, j.id, "proof:"+m.sig, string(data)); err != nil {
		t.Fatal(err)
	}
	db := s.dbs()[p.Source]
	if _, err := db.Exec(`CREATE TABLE _graphjin_chat_receipts (id TEXT PRIMARY KEY COLLATE NOCASE, proof TEXT, created_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	id, proof := m.proof(p)
	if _, err := db.Exec(`INSERT INTO _graphjin_chat_receipts VALUES (?, ?, 'today')`, strings.ToUpper(id), proof); err != nil {
		t.Fatal(err)
	}
	if err := j.verifyReceipts(ctx); !errors.Is(err, errChatUncertain) {
		t.Fatalf("wrong ID accepted: %v", err)
	}
	if _, err := db.Exec(`UPDATE _graphjin_chat_receipts SET id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := j.verifyReceipts(ctx); err != nil {
		t.Fatalf("correct receipt: %v", err)
	}
}

func TestChatReceiptRequiresAuthorizedMutation(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	ctx := core.WithRequestAccess(owner, core.RequestAccess{Sources: map[string]bool{"app": false}})
	// Treat the target as a separate source so any call to the mutation
	// journal would attempt to provision it.
	m := chatMutation{j: &chatJournal{s: s, st: &sqlAuthStore{}}}
	for _, query := range []string{`query { orders { id } }`, `mutation { orders(insert:{status:"booked"}) { id } }`} {
		res, err := s.gj().GraphQL(core.WithOperationJournal(ctx, query, nil, m.execute), query, nil, nil)
		rejected := err != nil || len(res.Errors) != 0
		if rejected != strings.HasPrefix(query, "mutation") {
			t.Fatalf("unexpected access result for %s: %v, %v", query, res, err)
		}
	}
	if a, err := inspectChatReceiptTable(ctx, s.dbs()["app"], "sqlite"); err != nil || a.exists {
		t.Fatalf("receipt table after read or denied mutation: %+v, %v", a, err)
	}
}

// A rejected journal write must roll back both the application row and
// the destination marker, even if the marker was inserted successfully.
func TestChatMutationReceiptFailureRollsBack(t *testing.T) {
	for _, layout := range []string{"same-store", "same-file", "separate-source"} {
		t.Run(layout, func(t *testing.T) {
			separate := layout == "separate-source"
			dir := t.TempDir()
			s := newChatJournalService(t, filepath.Join(dir, "installation.db"))
			owner := s.ownerContext(t.Context(), "owner", "analyst", "")
			row, err := s.createThread(owner, threadSpec{})
			if err != nil {
				t.Fatal(err)
			}
			req := gjagent.Request{Instruction: "Book one order"}
			run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Chat: &chatInput{}})
			if err != nil {
				t.Fatal(err)
			}
			j := run.journal
			db := j.st.db
			source := "app"
			if layout != "same-store" {
				path := filepath.Join(dir, "installation.db")
				if separate {
					path = filepath.Join(dir, "sales.db")
				}
				db, err = openManagedArtifactSQLite(t.Context(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				source = "sales"
				s.dbs()[source] = db
				if _, err = db.Exec("CREATE TABLE IF NOT EXISTS orders(id INTEGER PRIMARY KEY, status TEXT)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = j.st.db.Exec("CREATE TRIGGER reject_result BEFORE UPDATE OF data ON _graphjin_auth_sessions WHEN OLD.kind='chat_step_v1' BEGIN SELECT RAISE(ABORT,'no room for result'); END"); err != nil {
				t.Fatal(err)
			}
			step := j.id + ".effect"
			if _, err = j.st.db.Exec(j.st.q("INSERT INTO {t}(kind,id,lookup_key,state_key,data) VALUES(?,?,?,'pending','')"), chatStepKind, step, j.id); err != nil {
				t.Fatal(err)
			}
			m := chatMutation{j: j, step: step, sig: "test", expected: "pending"}
			handled, err := m.execute(owner, source, "sqlite", func(_ *sql.DB, tx *sql.Tx) (*core.Result, error) {
				if _, err := tx.Exec("INSERT INTO orders(status) VALUES('booked')"); err != nil {
					return nil, err
				}
				return &core.Result{Data: json.RawMessage(`{"orders":[{"id":1}]}`)}, nil
			})
			if !handled || err == nil || !strings.Contains(err.Error(), "no room for result") {
				t.Fatalf("receipt failure: handled %v, err %v", handled, err)
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM orders").Scan(&count); err != nil || count != 0 {
				t.Fatalf("orders after rollback = %d (%v)", count, err)
			}
			if separate {
				if err := db.QueryRow("SELECT count(*) FROM _graphjin_chat_receipts").Scan(&count); err != nil || count != 0 {
					t.Fatalf("receipts after rollback = %d (%v)", count, err)
				}
			} else if a, err := inspectChatReceiptTable(owner, db, "sqlite"); err != nil || a.exists {
				t.Fatalf("unexpected receipt table in installation: %+v, %v", a, err)
			}
		})
	}
}

func TestChatUsageCheckpointCommitsWithLedger(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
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
	db := j.st.db
	runner := budgetedRunner{service: s, inner: &scriptedAgentRunner{resp: gjagent.Response{
		Status: gjagent.StatusAnswered, Answer: "OK", Usage: map[string]any{"prompt_tokens": 7, "llm_calls": 1},
	}}}
	record := func() error {
		attempt := s.chatJournal(j.id)
		attempt.token = j.token
		_, err := runner.Run(attempt.lane(withRunThread(owner, run.threadID, j.id), "lead"), req)
		return err
	}
	// Fail after the usage insert, just before its checkpoint commits.
	crashExec(t, db, `CREATE TRIGGER fail_checkpoint BEFORE INSERT ON _graphjin_auth_sessions
        WHEN NEW.kind='chat_step_v1' AND NEW.state_key LIKE 'written:%'
        BEGIN SELECT RAISE(ABORT, 'checkpoint interrupted'); END`)
	if err := record(); err == nil || !strings.Contains(err.Error(), "checkpoint interrupted") {
		t.Fatalf("fault: %v", err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM _graphjin_agent_usage WHERE ref=?", run.threadID).Scan(&n); err != nil || n != want {
			t.Fatalf("ledger entries=%d, want %d (%v)", n, want, err)
		}
	}
	count(0)
	// A failure that rolls back the whole pruning transaction cannot
	// remove the new ledger entry or leave a checkpoint without it.
	crashExec(t, db, "DROP TRIGGER fail_checkpoint",
		"INSERT INTO _graphjin_agent_usage (id,created_at) VALUES ('expired','2000-01-01')",
		`CREATE TRIGGER fail_prune BEFORE DELETE ON _graphjin_agent_usage
            WHEN OLD.id='expired' BEGIN SELECT RAISE(ROLLBACK,'prune interrupted'); END`)
	previous := lastUsagePrune.Swap(0)
	defer lastUsagePrune.Store(previous)
	for range 2 {
		if err := record(); err != nil {
			t.Fatal(err)
		}
		count(1)
	}
}

func TestChatTakeoverRetainsTurnBot(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) { testChatTurnBot(t, false, false) })
	t.Run("edited_before_takeover", func(t *testing.T) { testChatTurnBot(t, true, false) })
	t.Run("memory_disabled", func(t *testing.T) { testChatTurnBot(t, false, true) })
}

func testChatTurnBot(t *testing.T, edit, disableMemory bool) {
	path := filepath.Join(t.TempDir(), "installation.db")
	s := newChatJournalService(t, path)
	s.conf().Memory.Enabled = true
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	cp := newArtifactControlPlane(s)
	bot := addProfile(t, cp, owner, "Sales", "Check order totals.")
	botID := stringMapValue(bot, "id")
	row, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Show sales"}
	run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Interactive: true, BotID: botID, Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	j := run.journal
	if _, err := j.st.db.Exec(j.st.q("UPDATE "+j.table("runs")+" SET lease_until_ms=1 WHERE id=?"), j.id); err != nil {
		t.Fatal(err)
	}
	if edit {
		existing, err := s.internalArtifactStoreRow(owner, botID)
		if err != nil || existing == nil {
			t.Fatalf("read bot: %v", err)
		}
		_, err = cp.upsertAgentProfile(owner, core.ManagedMutationRoot{
			Operation: "update", Input: map[string]any{"instructions": "Use a new definition of sales."},
		}, existing)
		if err != nil {
			t.Fatal(err)
		}
	}
	if disableMemory {
		if err := s.changeBotMemory(owner, botID, "off", nil); err != nil {
			t.Fatal(err)
		}
	}
	other := newChatJournalService(t, path)
	other.conf().Memory.Enabled = true
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: "answered", Answer: "Complete."}}
	withScriptedAgentRunner(t, runner)
	if out := other.executeChatDelivery(t.Context(), workRef{chatJob, j.id, j.token + ".1"}); out.Err != nil {
		t.Fatal(out.Err)
	}
	if edit || disableMemory {
		result, err := other.runStoreRow(owner, run.runID)
		if err != nil || runner.ctx != nil || stringMapValue(result, "status") != runStatusFailed || stringMapValue(result, "error") != errChatAccess.Error() {
			t.Fatalf("takeover should stop before invoking an edited bot: %v %v", result, err)
		}
	} else if runner.req.Profile == nil || runner.req.Profile.Name != "Sales" || runner.ctx.Value(botMemoryKey{}) != botID || runThreadProfile(runner.ctx) != botID {
		t.Fatalf("takeover lost the selected bot or its private memory scope: %+v", runner.req.Profile)
	}
	if !edit && !disableMemory {
		messages, err := other.internalStoreRows(owner, other.storeQuery("messages", "role speaker_id").
			Where(gql.Eq("thread_id", run.threadID), gql.Eq("role", "assistant")))
		if err != nil || len(messages) != 1 || messages[0]["speaker_id"] != botID {
			t.Fatalf("takeover lost the reply's speaker: %v %v", messages, err)
		}
	}
	after, err := other.threadStoreRow(owner, run.threadID)
	if err != nil || after == nil || stringMapValue(after, "profile") != "" || stringMapValue(after, "active_run_id") != "" {
		t.Fatalf("turn-only bot changed the saved thread: %v %v", after, err)
	}
}

// A one-time mention can wake up on another replica. The request journal
// identifies the selected bot, but the replacement must resolve its current
// skills and recall only the owner's notes for that bot.
func TestFollowUpTakeoverChecksBotSkillsAndMemory(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) { exerciseFollowUpTakeover(t, false, false) })
	t.Run("skill_edited", func(t *testing.T) { exerciseFollowUpTakeover(t, true, false) })
}

func exerciseFollowUpTakeover(t *testing.T, changed, live bool) {
	t.Helper()
	newReplica := func(path string) *graphjinService {
		s := newChatJournalService(t, path)
		if live {
			liveReviewConfig(s.conf())
			s.conf().Agent.WriteApproval = gjagent.WriteApprovalOff
		}
		s.conf().Memory.Enabled = true
		return s
	}
	path := filepath.Join(t.TempDir(), "installation.db")
	s := newReplica(path)
	ctx := s.ownerContext(t.Context(), "owner", "analyst", "")
	for scope, values := range map[string]map[string]string{
		"account":      {"zone": "America/Vancouver"},
		"organization": {"name": "Alpine"},
	} {
		if err := s.saveOperating(ctx, scope, operatingLayer{operatingSettings: operatingSettings{Values: values}}); err != nil {
			t.Fatal(err)
		}
	}
	cp := newArtifactControlPlane(s)
	skill, err := cp.upsertSkill(ctx, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{
		"name": "Dispatch desk", "description": "Where to route open orders.", "content": "The dispatch reference is Kestrel. Use the duty desk from your saved notes.",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	skillID := stringMapValue(skill, "id")
	bot, err := cp.upsertAgentProfile(ctx, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{
		"name": "Dispatch", "instructions": "Check open orders.", "skill_ids": []string{skillID},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	botID := stringMapValue(bot, "id")
	if _, err := s.saveBotMemory(ctx, botID, "The duty desk is Juniper."); err != nil {
		t.Fatal(err)
	}
	thread, err := s.createThread(ctx, threadSpec{Title: "Orders"})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(thread, "id")
	turn := withRunThreadProfile(withRunThread(ctx, tid, "run_one"), botID)
	follow, err := (followUpScheduler{service: s}).ScheduleFollowUp(turn, time.Now().Add(time.Hour), "What is our organization name, the duty desk in your saved notes, and the dispatch reference in the Dispatch desk skill? Give all three names.")
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Truncate(time.Minute)
	setWatchNextFire(t, s.dbs()["app"], follow.ID, due)
	if sweep, err := s.sweepWatchSchedules(ctx, due.Add(time.Second)); err != nil || sweep.Fired != 1 {
		t.Fatal(sweep, err)
	}
	eid, _ := watchScheduleEventID(follow.ID, due)
	row, err := s.internalWatchEventStoreRow(ctx, eid)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	event := watchDeliveryEventFromRow(row)
	// Simulate the dispatcher's durable handoff before losing its lease.
	if _, err := s.internalStoreRows(ctx, s.storeQuery("watch_events", "id").Where(gql.Eq("id", eid), gql.Eq("delivery_status", "pending")).Update(map[string]any{"delivery_status": "sending:lost"})); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := parseWatchDeliveryConfig(event.DeliveryJSON)
	if err != nil {
		t.Fatal(err)
	}
	owner := withRunOrigin(ctx, runOrigin{Origin: approvalOriginRoutine, WatchID: follow.ID, EventID: eid, Profile: cfg.Agent.Profile})
	req := gjagent.Request{Instruction: cfg.Agent.Prompt}
	if err := s.ensureOperating(owner, &req); err != nil {
		t.Fatal(err)
	}
	applyRoutineClock(&req, event, cfg.Agent.Once)
	run, err := s.prepareThreadRunWith(owner, tid, &req, threadRunOptions{
		RunID: watchRoutineRunID(eid), BotID: cfg.Agent.Profile, FollowUp: true,
		Display: cfg.Agent.Prompt, Background: &backgroundTurn{Routine: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	j := run.journal
	if _, err := j.st.db.Exec(j.st.q("UPDATE "+j.table("runs")+" SET lease_until_ms=1 WHERE id=?"), j.id); err != nil {
		t.Fatal(err)
	}
	if changed {
		existing, err := s.internalArtifactStoreRow(ctx, skillID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cp.upsertSkill(ctx, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "Ask a supervisor first."}}, existing); err != nil {
			t.Fatal(err)
		}
	}
	other := newReplica(path)
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Checked."}}
	if !live {
		withScriptedAgentRunner(t, runner)
	}
	if out := other.executeChatDelivery(t.Context(), workRef{chatJob, j.id, j.token + ".1"}); out.Err != nil {
		t.Fatal(out.Err)
	}
	res, err := other.runStoreRow(ctx, j.id)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		if runner.ctx != nil || stringMapValue(res, "error") != errChatAccess.Error() {
			t.Fatalf("changed skill accepted: %v", res)
		}
		return
	}
	if live {
		messages, err := other.threadMessages(ctx, tid)
		if err != nil || len(messages) != 2 {
			t.Fatalf("expected one recovered turn, got %d messages: %v", len(messages), err)
		}
		answer := strings.ToLower(stringMapValue(messages[1], "content"))
		for _, want := range []string{"alpine", "juniper", "kestrel"} {
			if !strings.Contains(answer, want) {
				t.Fatalf("recovered answer missing %s: %.300s", want, answer)
			}
		}
	} else {
		if runner.ctx == nil || runner.req.Profile == nil || len(runner.req.Profile.Skills) != 1 || runner.req.Profile.Skills[0].ID != skillID || runThreadProfile(runner.ctx) != botID {
			t.Fatalf("lost bot or skill on takeover: %v", res)
		}
		if op := runner.req.Operating; op == nil || !op.AsOf.Equal(due) || op.Reporting.Zone != "America/Vancouver" || op.Organization == nil || op.Organization.Summary["name"] != "Alpine" {
			t.Fatalf("lost scheduled time or organization on takeover: %+v", op)
		}
		notes, err := (graphLeadStore{s: other}).RecallMemories(context.WithoutCancel(runner.ctx), "", 5)
		if err != nil || len(notes) != 1 || notes[0].Content != "The duty desk is Juniper." {
			t.Fatal(notes, err)
		}
	}
	after, err := other.threadStoreRow(ctx, tid)
	if err != nil || stringMapValue(after, "profile") != "" || stringMapValue(res, "status") != runStatusDone {
		t.Fatal(err, res)
	}
}

func TestChatRecoversProposalEvidence(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	owner := s.ownerContext(t.Context(), "owner", "analyst", "")
	row, err := s.createThread(owner, threadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Which orders are open?"}
	run, err := s.prepareThreadRunFor(owner, row, &req, threadRunOptions{Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	runner := runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
		calls++
		workerReads(ctx).add(proposalRead{Scope: "orders", Fields: []string{"id", "status"}, Rows: []string{documentHash(1, "open")}})
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "One order."}, nil
	})
	for attempt := 0; attempt < 2; attempt++ {
		j := s.chatJournal(run.journal.id)
		j.token = run.journal.token
		reads := new(proposalProof)
		ctx := j.lane(context.WithValue(owner, proposalReadsKey{}, reads), "lead")
		d := gjagent.DelegateRequest{Index: 1, Question: req.Instruction, ReadOnly: true}
		resp, err := checkpointWorker(ctx, d, runner, req)
		got := reads.snapshot()
		if err != nil || resp.Status != gjagent.StatusAnswered || len(got) != 1 || len(got[0].Rows) != 1 || got[0].Rows[0] != documentHash(1, "open") || calls != 1 {
			t.Fatalf("attempt %d, calls %d, reads %v: %v", attempt, calls, got, err)
		}
	}
}

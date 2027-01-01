package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Threads persist agent conversations in the control-plane store so every
// replica can serve them. A thread holds messages; each user turn starts a run
// whose streamed events are appended to run_events as they happen. Only one
// run is active per thread: threads.active_run_id is claimed with a
// compare-and-set, which also makes the active run the only writer of the
// thread's message sequence.

const (
	threadStoreFields   = `id title profile status channel channel_ref active_run_id account_id owner_id owner_role last_message_at last_seen_at created_at updated_at`
	messageStoreFields  = `id thread_id seq role speaker_id content status run_id response_json account_id owner_id created_at`
	runStoreFields      = `id thread_id label_scope status lease_until_ms replica tokens_in tokens_out total_tokens llm_calls used_skills used_memories unverified_figures error account_id owner_id delegated_by run_as_id created_at updated_at finished_at`
	runEventStoreFields = `id run_id seq kind payload created_at`

	maxThreadTitleBytes   = 200
	maxMessageBytes       = 64 * 1024
	threadSweepInterval   = 15 * time.Second
	runCancelPollInterval = time.Second
)

const (
	runStatusRunning         = "running"
	runStatusCancelRequested = "cancel_requested"
	runStatusDone            = "done"
	runStatusCancelled       = "cancelled"
	runStatusFailed          = "failed"
)

var (
	errThreadNotFound = errors.New("thread_not_found")
	errThreadBusy     = errors.New("thread_busy: a run is already active on this thread")
	errRunNotFound    = errors.New("run_not_found")
	errThreadLimit    = errors.New("thread_limit_reached")
)

// localRuns holds the cancel functions of runs executing on this replica, so a
// cancel that lands here stops the run at once instead of on the next poll.
var localRuns sync.Map // run id -> *context.CancelFunc

func (s *graphjinService) threadsEnabled() bool {
	return s != nil && configThreadsEnabled(s.conf())
}

func configThreadsEnabled(conf *Config) bool {
	return conf != nil && conf.Core.Artifacts.Enabled && conf.Core.Threads.Enabled
}

func (s *graphjinService) threadDB() (*sql.DB, string, bool) {
	if !s.threadsEnabled() {
		return nil, "", false
	}
	db, dbType, _, ok := s.artifactDB()
	return db, dbType, ok
}

func runIsTerminal(status string) bool {
	switch status {
	case runStatusDone, runStatusCancelled, runStatusFailed:
		return true
	}
	return false
}

func storeNow() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// truncateUTF8 cuts value to at most maxBytes without splitting a rune.
func truncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// --- threads -----------------------------------------------------------------

func primaryHomeThreadID(account, owner string) string {
	return "th_home_primary_" + reviewKey(account, owner)[:32]
}

func isPrimaryHome(thread map[string]any) bool {
	owner := stringMapValue(thread, "owner_id")
	return owner != "" && stringMapValue(thread, "id") == primaryHomeThreadID(stringMapValue(thread, "account_id"), owner)
}

type threadSpec struct {
	// ID is set for threads with a derived id (a profile's home thread);
	// empty means a new random id.
	ID         string
	Title      string
	Profile    string
	Channel    string
	ChannelRef string
}

func (s *graphjinService) createThread(ctx context.Context, spec threadSpec) (map[string]any, error) {
	if _, _, ok := s.threadDB(); !ok {
		return nil, fmt.Errorf("thread store is not configured")
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("threads require a user identity")
	}
	accountID := workAccountID(ctx)
	if spec.ID != primaryHomeThreadID(accountID, ownerID) {
		if err := s.enforceThreadLimit(ctx, ownerID); err != nil {
			return nil, err
		}
	}
	channel := strings.TrimSpace(spec.Channel)
	if channel == "" {
		channel = "web"
	}
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		id = "th_" + taskRandomHex()
	}
	now := storeNow()
	input := map[string]any{
		"id":    id,
		"title": truncateUTF8(strings.TrimSpace(spec.Title), maxThreadTitleBytes),
		// profile names an agent_profile artifact; empty means a conversation without a bot.
		"profile":       strings.TrimSpace(spec.Profile),
		"status":        "open",
		"channel":       channel,
		"channel_ref":   strings.TrimSpace(spec.ChannelRef),
		"active_run_id": "",
		"account_id":    accountID,
		"owner_id":      ownerID,
		"owner_role":    runtimeRoleClass(ctx),
		// A new thread has nothing unread; only a stored-null last_seen_at
		// marks a thread from before the column existed.
		"last_seen_at": now,
		"created_at":   now,
		"updated_at":   now,
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("threads", threadStoreFields).Insert(input))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return s.threadForCaller(ctx, stringMapValue(input, "id"))
	}
	return threadAPIRow(rows[0]), nil
}

func (s *graphjinService) enforceThreadLimit(ctx context.Context, ownerID string) error {
	limit := s.conf().Core.EffectiveThreadsConfig().MaxPerOwner
	if limit <= 0 {
		return nil
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("threads", "id").
		Where(workOwnerScope(ctx, ownerID), gql.Eq("status", "open"), gql.Neq("id", primaryHomeThreadID(workAccountID(ctx), ownerID))).
		Limit(limit))
	if err != nil {
		return err
	}
	if len(rows) >= limit {
		return fmt.Errorf("%w: archive a thread before starting another (limit %d)", errThreadLimit, limit)
	}
	return nil
}

// threadStoreRow reads one raw thread row with no owner check.
func (s *graphjinService) threadStoreRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("threads", threadStoreFields).Where(gql.Eq("id", id)))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// Thread IDs are global, but the same user ID can exist in multiple accounts.
// Check both keys for the thread and its stored messages, runs and feedback.
func matchesThreadOwner(row map[string]any, ownerID, accountID string) bool {
	return ownerID != "" && stringMapValue(row, "owner_id") == ownerID && stringMapValue(row, "account_id") == accountID
}

// threadForCaller returns visible metadata. The transcript can require
// additional access to the thread's source.
func (s *graphjinService) threadForCaller(ctx context.Context, id string) (map[string]any, error) {
	row, err := s.ownedThreadStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	return threadAPIRow(row), nil
}

func (s *graphjinService) ownedThreadStoreRow(ctx context.Context, id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errThreadNotFound
	}
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, errThreadNotFound
	}
	row, err := s.threadStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.threadMetadataAllowed(ctx, row, ownerID, workAccountID(ctx)) {
		return nil, errThreadNotFound
	}
	return row, nil
}

func (s *graphjinService) threadMetadataAllowed(ctx context.Context, thread map[string]any, owner, account string) bool {
	if threadHasSource(thread) {
		return matchesThreadOwner(thread, owner, account) &&
			stringMapValue(thread, "id") == notificationThreadID(ctx, owner, account, stringMapValue(thread, "owner_role"), stringMapValue(thread, "channel_ref"))
	}
	return s.workOwnerAllowed(ctx, thread, owner)
}

func (s *graphjinService) updateThread(ctx context.Context, id string, input map[string]any) (map[string]any, error) {
	thread, err := s.ownedThreadStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	update := map[string]any{"updated_at": storeNow()}
	home := isPrimaryHome(thread)
	for field := range input {
		if home && field != "seen" {
			return nil, fmt.Errorf("Home has a fixed title and primary agent and stays open")
		}
		switch field {
		case "title", "profile":
			if threadHasSource(thread) {
				return nil, fmt.Errorf("the source sets this conversation’s %s", field)
			}
		case "status", "seen":
		default:
			return nil, fmt.Errorf("thread %s is not editable", field)
		}
	}
	if v, ok := input["title"].(string); ok {
		update["title"] = truncateUTF8(strings.TrimSpace(v), maxThreadTitleBytes)
	}
	if v, ok := input["profile"].(string); ok && strings.TrimSpace(v) != stringMapValue(thread, "profile") {
		if stringMapValue(thread, "active_run_id") != "" {
			return nil, errThreadBusy
		}
		if strings.HasPrefix(id, "th_home_") || stringMapValue(thread, "channel") != "web" {
			return nil, fmt.Errorf("this conversation has a fixed bot")
		}
		profile := strings.TrimSpace(v)
		if profile != "" {
			if err := s.selectableProfile(ctx, profile); err != nil {
				return nil, err
			}
		}
		update["profile"] = profile
	}
	if seen, ok := input["seen"].(bool); ok && seen {
		update["last_seen_at"] = storeNow()
	}
	if v, ok := input["status"].(string); ok {
		switch v {
		case "open", "archived":
			update["status"] = v
		default:
			return nil, fmt.Errorf("thread status must be open or archived")
		}
	}
	query := s.storeQuery("threads", "id").Where(gql.Eq("id", id))
	_, changesBot := update["profile"]
	if changesBot {
		query = query.Require(gql.Eq("active_run_id", ""))
	}
	_, err = s.internalStoreRows(ctx, query.Update(update))
	if changesBot && errors.Is(err, core.ErrMatchCount) {
		return nil, errThreadBusy
	}
	if err != nil {
		return nil, err
	}
	return s.threadForCaller(ctx, id)
}

// deleteThread removes a thread with its messages, runs and run events. A
// thread with an active run is refused; cancel the run first.
func (s *graphjinService) deleteThread(ctx context.Context, id string) error {
	thread, err := s.ownedThreadStoreRow(ctx, id)
	if err != nil {
		return err
	}
	if isPrimaryHome(thread) {
		return fmt.Errorf("Home cannot be deleted")
	}
	if stringMapValue(thread, "active_run_id") != "" {
		return errThreadBusy
	}
	db, kind, ok := s.threadDB()
	if !ok {
		return errThreadNotFound
	}
	id = stringMapValue(thread, "id")
	var shares *sqlAuthStore
	if s.accounts != nil && s.accounts.store != nil && s.workspaceDirectory != nil {
		shares = s.accounts.store
		if shares.db != db {
			// A separately configured identity store cannot join this transaction.
			// Revoke the share before removing the thread, as on older installs.
			if _, err := shares.del(ctx, threadShareKind, id); err != nil {
				return err
			}
			shares = nil
		}
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	remove := storeStatement(kind, schema, privateDeleteIdleThread)
	outer, _, _ := s.internalStoreRoot("run_events")
	events, err := privateDeleteThreadEvents(outer)
	if err != nil {
		return err
	}
	removeEvents := storeStatement(kind, schema, events)
	write := func(tx *sql.Tx) error {
		// Claim the idle thread first. A concurrent run can no longer start
		// while its history is being removed. All child writes join this tx.
		res, err := remove.Exec(ctx, tx, id, thread["account_id"], thread["owner_id"])
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return errThreadBusy
		}
		if shares != nil {
			writer := *shares
			writer.tx = tx
			if _, err := writer.del(ctx, threadShareKind, id); err != nil {
				return err
			}
		}
		if _, err := removeEvents.Exec(ctx, tx, id); err != nil {
			return err
		}
		local := withStoreTx(ctx, tx)
		for _, table := range []string{"human_reviews", "runs", "messages"} {
			if _, err := s.internalStoreRows(local, s.storeQuery(table, "id").Where(gql.Eq("thread_id", id)).Delete()); err != nil {
				return err
			}
		}
		return nil
	}
	_, err = storeWithBusyRetry(ctx, kind, func() (struct{}, error) {
		return struct{}{}, storeTransaction(ctx, db, kind, write)
	})
	return err
}

func threadAPIRow(row map[string]any) map[string]any {
	return map[string]any{
		"id":              stringMapValue(row, "id"),
		"is_home":         isPrimaryHome(row),
		"title":           stringMapValue(row, "title"),
		"profile":         stringMapValue(row, "profile"),
		"status":          stringMapValue(row, "status"),
		"channel":         stringMapValue(row, "channel"),
		"active_run_id":   stringMapValue(row, "active_run_id"),
		"last_message_at": stringMapValue(row, "last_message_at"),
		"last_seen_at":    stringMapValue(row, "last_seen_at"),
		"unread":          threadUnread(row),
		"created_at":      stringMapValue(row, "created_at"),
		"updated_at":      stringMapValue(row, "updated_at"),
		"owner_ref":       safeArtifactIdentity(stringMapValue(row, "owner_id"), false),
	}
}

// threadUnread reports a message newer than the owner last saw. The owner's
// own messages mark the thread seen as they are written, so only assistant
// messages (answers, and watch posts to a home thread) can make it unread.
func threadUnread(row map[string]any) bool {
	last, ok := parseWatchTime(stringMapValue(row, "last_message_at"))
	if !ok {
		return false
	}
	seen, ok := parseWatchTime(stringMapValue(row, "last_seen_at"))
	return ok && last.After(seen)
}

// --- messages ----------------------------------------------------------------

func messageAPIRow(row map[string]any) map[string]any {
	out := map[string]any{
		"id":         stringMapValue(row, "id"),
		"thread_id":  stringMapValue(row, "thread_id"),
		"seq":        int64MapValue(row, "seq"),
		"role":       stringMapValue(row, "role"),
		"speaker_id": stringMapValue(row, "speaker_id"),
		"content":    stringMapValue(row, "content"),
		"status":     stringMapValue(row, "status"),
		"run_id":     stringMapValue(row, "run_id"),
		"created_at": stringMapValue(row, "created_at"),
	}
	// JSON held in text columns can come back already decoded, so these
	// read through jsonMapString rather than stringMapValue.
	if resp := parseJSONValue(jsonMapString(row, "response_json")); resp != nil {
		out["response"] = resp
	}
	return out
}

type threadHistoryOptions struct {
	before      int
	recurring   bool
	document    *documentChatRequest
	permissions bool
	// privateReplies is only set for an explicit, authorized follow-up.
	// Keep the contents out of the lead's ordinary history and journal inputs.
	privateReplies *[]string
}

// threadHistoryBefore loads the most recent messages preceding a turn.
// A zero boundary includes the entire conversation up to the current turn.
func (s *graphjinService) threadHistoryBefore(ctx context.Context, inputs *auditInputs, threadID string, turns int, opts threadHistoryOptions) ([]gjagent.Turn, error) {
	if turns <= 0 {
		return nil, nil
	}
	fields := "role content status run_id"
	if opts.document != nil || opts.permissions {
		fields += " response_json"
	}
	query := s.storeQuery("messages", fields).Where(gql.Eq("thread_id", threadID), visibleLabelRows(ctx))
	if opts.before > 0 {
		query = query.Where(gql.Lt("seq", opts.before))
	}
	rows, err := s.internalStoreRows(ctx, query.OrderBy(gql.Desc("seq")).Limit(turns))
	if err != nil {
		return nil, err
	}
	rows, err = s.filterBotHistory(ctx, threadID, rows, inputs)
	if err != nil {
		return nil, err
	}
	history := make([]gjagent.Turn, 0, len(rows))
	var binding string
	auditHistory := !s.conf().Core.Threads.DisableExecutionAudit
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		// Decisions resolve one case. Preserve ordinary history, but never
		// provide a prior review continuation as guidance to another firing.
		if opts.recurring && strings.HasPrefix(stringMapValue(row, "run_id"), reviewRunPrefix) {
			continue
		}
		content := stringMapValue(row, "content")
		role := stringMapValue(row, "role")
		if strings.TrimSpace(content) == "" || (role != "user" && role != "assistant") {
			continue
		}
		turn := gjagent.Turn{Role: role, Content: content}
		if role == "assistant" {
			turn.Status = stringMapValue(row, "status")
			if content == permissionChatPlaceholder {
				if !opts.permissions || opts.recurring || opts.document != nil {
					continue
				}
				if binding == "" {
					binding = s.permissionChatBinding(ctx)
				}
				var prev gjagent.Response
				if binding == "" || json.Unmarshal([]byte(jsonMapString(row, "response_json")), &prev) != nil ||
					!prev.PermissionContext || prev.PermissionBinding != binding {
					continue
				}
				turn.Content = permissionFollowUpHint
				if opts.privateReplies != nil {
					*opts.privateReplies = append(*opts.privateReplies, prev.Answer)
				}
			}
			if document := opts.document; content == documentChatPlaceholder && document != nil {
				var prev gjagent.Response
				if json.Unmarshal([]byte(jsonMapString(row, "response_json")), &prev) == nil && prev.DocumentSelection != nil && prev.DocumentSelection.Binding != "" && prev.DocumentSelection.Binding == document.Binding {
					turn.Content = prev.Answer
				}
			}
		}
		if auditHistory {
			inputs.history(stringMapValue(row, "run_id"))
		}
		history = append(history, turn)
	}
	return history, nil
}

type messageSpec struct {
	SpeakerID    string
	ThreadID     string
	Role         string
	Content      string
	Status       string
	RunID        string
	ResponseJSON string
	AccountID    string
	OwnerID      string
}

// appendMessage writes the next message of a thread. Callers hold the
// thread's active run, so they are its only writer; the seq-derived primary
// key still rejects a duplicate if that invariant is ever broken.
func (s *graphjinService) appendMessage(ctx context.Context, spec messageSpec) (map[string]any, error) {
	last, err := s.internalStoreRows(ctx, s.storeQuery("messages", "seq").
		Where(gql.Eq("thread_id", spec.ThreadID)).
		OrderBy(gql.Desc("seq")).
		Limit(1))
	if err != nil {
		return nil, err
	}
	seq := int64(1)
	if len(last) == 1 {
		seq = int64MapValue(last[0], "seq") + 1
	}
	now := storeNow()
	input := map[string]any{
		"id":          fmt.Sprintf("%s-%08d", spec.ThreadID, seq),
		"thread_id":   spec.ThreadID,
		"seq":         seq,
		"role":        spec.Role,
		"speaker_id":  spec.SpeakerID,
		"content":     truncateUTF8(spec.Content, maxMessageBytes),
		"status":      spec.Status,
		"run_id":      spec.RunID,
		"label_scope": runLabelKey(ctx),
		// Unused since the lead took over threads; still written because
		// existing MySQL stores have it NOT NULL with no default.
		"catalog_ids":   "",
		"response_json": spec.ResponseJSON,
		"account_id":    spec.AccountID,
		"owner_id":      spec.OwnerID,
		"created_at":    now,
	}
	threadUpdate := map[string]any{"last_message_at": now, "updated_at": now}
	if spec.Role == "user" {
		threadUpdate["last_seen_at"] = now
	}
	insert := s.storeQuery("messages", messageStoreFields).Insert(input)
	touch := s.storeQuery("threads", "id").Where(gql.Eq("id", spec.ThreadID)).Update(threadUpdate)
	var rows []map[string]any
	if ctx.Value(internalStoreTxKey{}) != nil {
		// The durable chat journal owns the transaction for the entire turn.
		rows, err = s.internalStoreRows(ctx, insert)
		if err == nil {
			_, err = s.internalStoreRows(ctx, touch)
		}
	} else {
		rows, err = s.internalStoreRows(ctx, gql.ChangeSet(insert, touch.RequireOne()))
	}
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return messageAPIRow(input), nil
	}
	return messageAPIRow(rows[0]), nil
}

// --- runs --------------------------------------------------------------------

// claimThreadRun makes runID the thread's active run, or reports errThreadBusy.
func (s *graphjinService) claimThreadRun(ctx context.Context, threadID, runID string) error {
	_, err := s.internalStoreRows(ctx, s.storeQuery("threads", "id").
		Where(gql.Eq("id", threadID)).Require(gql.Eq("active_run_id", "")).
		Update(map[string]any{"active_run_id": runID, "updated_at": storeNow()}))
	if !errors.Is(err, core.ErrMatchCount) {
		return err
	}
	// A retry with the same run ID may already own the thread.
	row, err := s.threadStoreRow(ctx, threadID)
	if err != nil {
		return err
	}
	if row == nil {
		return errThreadNotFound
	}
	if stringMapValue(row, "active_run_id") != runID {
		return errThreadBusy
	}
	return nil
}

// releaseThreadRun clears the thread's active run if it is still runID.
func (s *graphjinService) releaseThreadRun(ctx context.Context, threadID, runID string) error {
	_, err := s.internalStoreRows(ctx, s.storeQuery("threads", "id").
		Where(gql.Eq("id", threadID), gql.Eq("active_run_id", runID)).
		Update(map[string]any{"active_run_id": "", "updated_at": storeNow()}))
	return err
}

func (s *graphjinService) insertRun(ctx context.Context, thread map[string]any, runID string) error {
	return s.insertRunForReplica(ctx, thread, runID, defaultRuntimeNodeID())
}

func (s *graphjinService) insertRunForReplica(ctx context.Context, thread map[string]any, runID, replica string) error {
	now := storeNow()
	lease := time.Duration(s.conf().Core.EffectiveThreadsConfig().RunLeaseSeconds) * time.Second
	input := map[string]any{
		"id":             runID,
		"label_scope":    runLabelKey(ctx),
		"thread_id":      stringMapValue(thread, "id"),
		"status":         runStatusRunning,
		"lease_until_ms": time.Now().Add(lease).UnixMilli(),
		"replica":        replica,
		"tokens_in":      int64(0),
		"tokens_out":     int64(0),
		"error":          "",
		"account_id":     stringMapValue(thread, "account_id"),
		"owner_id":       stringMapValue(thread, "owner_id"),
		"created_at":     now,
		"updated_at":     now,
	}
	if origin := runOriginFrom(ctx); origin.DelegatedBy != "" {
		input["delegated_by"], input["run_as_id"] = origin.DelegatedBy, origin.RunAsID
	}
	_, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Insert(input))
	return err
}

func (s *graphjinService) runStoreRow(ctx context.Context, runID string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("runs", runStoreFields).Where(gql.Eq("id", runID)))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// runForCaller applies both the normal ownership check and the access
// requirements of the containing thread.
func (s *graphjinService) runForCaller(ctx context.Context, runID string) (map[string]any, error) {
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, errRunNotFound
	}
	row, err := s.runStoreRow(ctx, strings.TrimSpace(runID))
	if err != nil {
		return nil, err
	}
	if !s.workOwnerAllowed(ctx, row, ownerID) || !labelMatches(ctx, stringMapValue(row, "label_scope")) {
		return nil, errRunNotFound
	}
	thread, err := s.ownedThreadStoreRow(ctx, stringMapValue(row, "thread_id"))
	if err != nil {
		return nil, errRunNotFound
	}
	if _, err := s.threadSource(ctx, thread); err != nil {
		return nil, errRunNotFound
	}
	return row, nil
}

func runAPIRow(row map[string]any) map[string]any {
	return map[string]any{
		"id":           stringMapValue(row, "id"),
		"thread_id":    stringMapValue(row, "thread_id"),
		"status":       stringMapValue(row, "status"),
		"tokens_in":    int64MapValue(row, "tokens_in"),
		"tokens_out":   int64MapValue(row, "tokens_out"),
		"total_tokens": int64MapValue(row, "total_tokens"),
		"llm_calls":    int64MapValue(row, "llm_calls"),
		"error":        stringMapValue(row, "error"),
		"created_at":   stringMapValue(row, "created_at"),
		"updated_at":   stringMapValue(row, "updated_at"),
		"finished_at":  stringMapValue(row, "finished_at"),
	}
}

// heartbeatRun renews the run lease and reports its current status, so the
// executing replica notices a cancel requested through any other replica.
func (s *graphjinService) heartbeatRun(ctx context.Context, runID string) (string, error) {
	lease := time.Duration(s.conf().Core.EffectiveThreadsConfig().RunLeaseSeconds) * time.Second
	if _, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").
		Where(gql.Eq("id", runID), gql.In("status", []string{"running", "cancel_requested"})).
		Update(map[string]any{"lease_until_ms": time.Now().Add(lease).UnixMilli()})); err != nil {
		return "", err
	}
	row, err := s.runStoreRow(ctx, runID)
	if err != nil || row == nil {
		return "", err
	}
	return stringMapValue(row, "status"), nil
}

// requestRunCancel marks a run for cancellation. The executing replica sees it
// on its next status poll; a run on this replica is cancelled at once.
func (s *graphjinService) requestRunCancel(ctx context.Context, runID string) (map[string]any, error) {
	if _, err := s.runForCaller(ctx, runID); err != nil {
		return nil, err
	}
	if _, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").
		Where(gql.Eq("id", runID), gql.Eq("status", "running")).
		Update(map[string]any{"status": runStatusCancelRequested, "updated_at": storeNow()})); err != nil {
		return nil, err
	}
	if cancel, ok := localRuns.Load(runID); ok {
		(*cancel.(*context.CancelFunc))()
	}
	row, err := s.runStoreRow(ctx, runID)
	if err != nil || row == nil {
		return nil, err
	}
	return runAPIRow(row), nil
}

// finishRun records a run's final state unless another replica already
// failed it (a lost lease).
func (s *graphjinService) finishRun(ctx context.Context, runID, status, errMsg string, resp gjagent.Response) error {
	return s.finishRunWithAudit(ctx, runID, status, errMsg, resp, "")
}

func (s *graphjinService) finishRunWithAudit(ctx context.Context, runID, status, errMsg string, resp gjagent.Response, audit string) error {
	now := storeNow()
	usage := gjagent.SummarizeUsage(resp.Usage)
	input := map[string]any{
		"status": status, "error": truncateUTF8(errMsg, 2048),
		"tokens_in": usage.PromptTokens, "tokens_out": usage.CompletionTokens, "llm_calls": usage.LLMCalls,
		"updated_at": now, "finished_at": now,
	}
	if audit != "" {
		input["execution_audit"] = audit
	}
	if ids := usedSkillIDs(resp.Skills); len(ids) != 0 {
		input["used_skills"] = jsonText(ids)
	}
	if figures := resp.UnverifiedFigures(); len(figures) != 0 {
		// Figures in the answer that no source contained: the lead computed
		// them in its head or invented them. Recorded, never enforced.
		input["unverified_figures"] = jsonText(figures)
	}
	if ids := usedMemoryIDs(resp.Memories); len(ids) != 0 {
		input["used_memories"] = jsonText(ids)
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id account_id owner_id").
		Where(gql.Eq("id", runID), gql.In("status", []string{"running", "cancel_requested"})).
		Update(input))
	if err == nil && len(rows) != 0 && ctx.Value(internalStoreTxKey{}) == nil {
		s.liveService().revisions.runChanged(runID)
		s.consoleChanged(ctx, "runs", stringMapValue(rows[0], "account_id"), stringMapValue(rows[0], "owner_id"))
	}
	return err
}

func usedSkillIDs(skills []gjagent.SkillUsage) []string {
	out := make([]string, 0, len(skills))
	for _, skill := range skills {
		out = append(out, skill.ID)
	}
	return out
}

func usedMemoryIDs(memories []gjagent.MemoryUsage) []string {
	out := make([]string, 0, len(memories))
	for _, memory := range memories {
		out = append(out, memory.ID)
	}
	return out
}

func jsonText(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// --- run events --------------------------------------------------------------

func (s *graphjinService) appendRunEvent(ctx context.Context, runID string, seq int64, kind string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	input := map[string]any{
		"id":         fmt.Sprintf("%s-%06d", runID, seq),
		"run_id":     runID,
		"seq":        seq,
		"kind":       kind,
		"payload":    string(raw),
		"created_at": storeNow(),
	}
	_, err = s.internalStoreRows(ctx, s.storeQuery("run_events", "id").Insert(input))
	if err == nil && ctx.Value(internalStoreTxKey{}) == nil {
		s.liveService().revisions.runChanged(runID)
	}
	return err
}

type runEvent struct {
	Seq     int64
	Kind    string
	Payload json.RawMessage
}

func (s *graphjinService) runEventsAfter(ctx context.Context, runID string, after int64) ([]runEvent, error) {
	rows, err := s.internalStoreAllRowsOrdered(ctx, s.storeQuery("run_events", runEventStoreFields).
		Where(gql.Eq("run_id", runID), gql.Gt("seq", after)), "seq")
	if err != nil {
		return nil, err
	}
	out := make([]runEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, runEvent{
			Seq:     int64MapValue(row, "seq"),
			Kind:    stringMapValue(row, "kind"),
			Payload: json.RawMessage(jsonMapString(row, "payload")),
		})
	}
	return out, nil
}

// --- lease sweep -------------------------------------------------------------

func (s *graphjinService) startThreadSweeper(parent context.Context) {
	if s != nil && s.gj() != nil && s.queuedBackground() {
		// Also service watch-only and verification-only installations.
		ctx, cancel := context.WithCancel(parent)
		s.addCloseFn(cancel)
		s.revisionConsumerWG.Add(1)
		go s.runTaskQueue(ctx)
		return
	}
	if s == nil || s.gj() == nil || !s.threadsEnabled() {
		return
	}
	if _, _, ok := s.threadDB(); !ok {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.addCloseFn(cancel)
	s.revisionConsumerWG.Add(2)
	go s.runReviewQueue(ctx)
	go func() {
		defer s.revisionConsumerWG.Done()
		ticker := time.NewTicker(threadSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if _, err := s.sweepExpiredRuns(ctx, time.Now()); err != nil && ctx.Err() == nil && s.log != nil {
				s.log.Warnf("thread run sweep failed: %v", err)
			}
			if err := s.sweepReviews(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil && s.log != nil {
				s.log.Warnf("review sweep failed: %v", err)
			}
		}
	}()
}

// sweepExpiredRuns settles runs whose replica stopped renewing their lease.
// Durable chats are dispatched by attempt token. Legacy runs settle against their old lease.
func (s *graphjinService) sweepExpiredRuns(ctx context.Context, now time.Time, filters ...gql.Predicate) (int, error) {
	stale := s.storeQuery("runs", runStoreFields).
		Where(gql.In("status", []string{"running", "cancel_requested"}), gql.Lt("lease_until_ms", now.UnixMilli())).
		Where(filters...)
	rows, err := s.internalStoreAllRows(ctx, stale)
	if err != nil {
		return 0, err
	}
	failed := 0
	for _, row := range rows {
		runID := stringMapValue(row, "id")
		lease := int64MapValue(row, "lease_until_ms")
		threadID := stringMapValue(row, "thread_id")
		if strings.HasPrefix(runID, chatRunPrefix) || strings.HasPrefix(stringMapValue(row, "replica"), backgroundTokenPrefix) {
			if d := s.liveService().dispatch; d != nil {
				if err := d.enqueue(ctx, workRef{chatJob, runID, fmt.Sprintf("%s.%d", stringMapValue(row, "replica"), lease)}, time.Time{}); err != nil {
					return failed, err
				}
			}
			continue
		}
		status, reason := runStatusFailed, "run lost: the replica executing it stopped"
		if strings.HasPrefix(runID, reviewRunPrefix) {
			answered, err := s.hasReviewAnswer(ctx, threadID, runID)
			if err != nil {
				return failed, err
			}
			if answered {
				status, reason = runStatusDone, ""
			}
		}
		ts := storeNow()
		_, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id").Where(gql.Eq("id", runID)).
			Require(gql.Eq("lease_until_ms", lease), gql.In("status", []string{"running", "cancel_requested"})).
			Update(map[string]any{
				"status": status, "error": reason,
				"updated_at": ts, "finished_at": ts,
			}))
		if errors.Is(err, core.ErrMatchCount) {
			continue
		}
		if err != nil {
			return failed, err
		}
		current, err := s.runStoreRow(ctx, runID)
		if err != nil || current == nil || stringMapValue(current, "status") != status ||
			int64MapValue(current, "lease_until_ms") != lease {
			continue
		}
		s.liveService().revisions.runChanged(runID)
		s.consoleChanged(ctx, "runs", stringMapValue(current, "account_id"), stringMapValue(current, "owner_id"))
		if status == runStatusDone {
			if err := s.releaseThreadRun(ctx, threadID, runID); err != nil {
				return failed, err
			}
			continue
		}
		failed++
		if _, err := s.appendMessage(ctx, messageSpec{
			ThreadID: threadID, Role: "assistant", SpeakerID: "event", Status: runStatusFailed, RunID: runID,
			Content:   "This run stopped before it finished because the server handling it went away. Ask again to retry.",
			AccountID: stringMapValue(row, "account_id"), OwnerID: stringMapValue(row, "owner_id"),
		}); err != nil && s.log != nil {
			s.log.Warnf("thread %s: record lost run %s: %v", threadID, runID, err)
		}
		s.notify(ctx, notification{
			OwnerID: stringMapValue(row, "owner_id"), AccountID: stringMapValue(row, "account_id"),
			Kind: notificationRunFailed, Severity: notificationSeverityWarning,
			Title: "A run stopped before it finished", Body: "The server handling it went away. Open the thread to ask again.",
			RefKind: "thread", RefID: threadID, Link: "/user/agent?thread=" + threadID,
			DedupeKey: "run_failed:" + runID,
		})
		if err := s.releaseThreadRun(ctx, threadID, runID); err != nil {
			return failed, err
		}
	}
	return failed, nil
}

// threadGoal reads the original request for a decision, under the same
// visibility rules as history. Later turns may have unrelated instructions.
func (s *graphjinService) threadGoal(ctx context.Context, thread, run string) (map[string]any, error) {
	if thread == "" || run == "" {
		return nil, errThreadNotFound
	}
	turns, err := s.internalStoreRows(ctx, s.storeQuery("messages", "seq content").
		Where(visibleLabelRows(ctx), gql.Eq("thread_id", thread), gql.Eq("run_id", run), gql.Eq("role", "user")).
		Limit(1))
	if err != nil || len(turns) != 1 {
		return nil, errThreadNotFound
	}

	return turns[0], nil
}

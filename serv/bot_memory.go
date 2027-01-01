package serv

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Bot memories are private even when the bot is shared. Keep them outside
// the artifact projection, review payload and general memory search.
const botMemoryTable = "bot_memories"

type botMemoryKey struct{}

// Both the lead and a resumed worker must use the same memory boundary.
// A missing key selects personal notes, a profile ID selects bot notes,
// and an explicit empty value blocks both, including direct artifact reads.
func withThreadBot(ctx context.Context, thread map[string]any, profile *gjagent.ProfileInstructions, isolated bool) context.Context {
	id := stringMapValue(thread, "profile")
	origin := runOriginFrom(ctx)
	if id != "" && profile != nil && (origin.Profile == "" || origin.Profile == id) {
		ctx = withRunThreadProfile(ctx, id)
	} else if id != "" || origin.Profile != "" || profile != nil {
		isolated = true
	}
	if isolated || privateMemoryBlocked(ctx) {
		return context.WithValue(ctx, botMemoryKey{}, "")
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, botMemoryKey{}, id)
}

func privateMemoryBlocked(ctx context.Context) bool {
	origin := runOriginFrom(ctx)
	return origin.RunAsID != "" || origin.DelegatedBy != ""
}

type botMemoryScope struct {
	db                                       *sql.DB
	kind, schema, account, owner, bot, label string
}

func (s *graphjinService) botMemoryScope(ctx context.Context, bot, action string) (botMemoryScope, error) {
	db, kind, _, configured := s.artifactDB()
	owner, signedIn := artifactUserID(ctx)
	if !configured || !signedIn || !s.memoryEnabled() || bot == "" ||
		!s.nativeSystemRootAccess(ctx, artifactsRootTable, action) || !core.SourceAccessStillCurrent(ctx) {
		return botMemoryScope{}, errMemoryNotFound
	}
	if action != systemActionRead {
		if err := s.checkArtifactKindWritable(artifactKindMemory); err != nil {
			return botMemoryScope{}, err
		}
	}
	if err := s.selectableProfile(ctx, bot); err != nil {
		return botMemoryScope{}, err
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	t, err := activeLabel(ctx)
	if err != nil {
		return botMemoryScope{}, err
	}
	return botMemoryScope{db, kind, schema, workAccountID(ctx), owner, bot, t.key}, nil
}

func (s *graphjinService) botMemories(ctx context.Context, bot string) ([]map[string]any, error) {
	scope, err := s.botMemoryScope(ctx, bot, systemActionRead)
	if err != nil {
		return nil, err
	}
	rows, err := storeStatement(scope.kind, scope.schema, listBotMemories).Query(ctx, scope.db, scope.account, scope.owner, scope.bot, scope.label)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	out := []map[string]any{}
	for rows.Next() {
		var id, content, updated string
		if err := rows.Scan(&id, &content, &updated); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "content": content, "updated_at": updated})
	}
	return out, rows.Err()
}

func (s *graphjinService) saveBotMemory(ctx context.Context, bot, content string) (gjagent.MemoryDoc, error) {
	content = strings.TrimSpace(content)
	if content == "" || len(content) > maxRecalledMemoryBytes {
		return gjagent.MemoryDoc{}, errors.New("enter a bot memory of up to 2048 bytes")
	}
	scope, err := s.botMemoryScope(ctx, bot, systemActionInsert)
	if err != nil {
		return gjagent.MemoryDoc{}, err
	}
	doc := gjagent.MemoryDoc{ID: "bm_" + taskRandomHex(), Content: content}
	// Serialize the quota check with the insert. SQLite retries the entire
	// transaction on a conflicting writer instead of taking a row lock.
	_, err = storeWithBusyRetry(ctx, scope.kind, func() (struct{}, error) {
		return struct{}{}, storeTransaction(ctx, scope.db, scope.kind, func(tx *sql.Tx) error {
			st := extensionStore{db: scope.db, kind: scope.kind, schema: scope.schema}
			if err := st.lockBot(ctx, tx, bot); err != nil {
				return err
			}
			c, err := st.choice(ctx, tx, bot)
			if err != nil {
				return err
			}
			if c.Mode == "off" {
				return errMemoryNotFound
			}
			var count int
			if err := storeStatement(scope.kind, scope.schema, countBotMemories).Row(ctx, tx, scope.account, scope.owner, scope.bot, scope.label).Scan(&count); err != nil {
				return err
			}
			if count >= 100 {
				return errors.New("remove an older bot memory before adding another")
			}
			_, err = storeStatement(scope.kind, scope.schema, insertBotMemory).Exec(ctx, tx, scope.account, scope.owner, scope.bot, scope.label, doc.ID, content, storeNow())
			return err
		})
	})
	if err != nil {
		return gjagent.MemoryDoc{}, err
	}
	return doc, nil
}

func (s *graphjinService) forgetBotMemory(ctx context.Context, bot, id string) error {
	scope, err := s.botMemoryScope(ctx, bot, systemActionDelete)
	if err != nil {
		return err
	}
	_, err = s.internalStoreExec(ctx, scope.db, scope.kind, deleteBotMemory,
		scope.account, scope.owner, scope.bot, scope.label, id)
	return err
}

// Personal notes are read through the original account, membership and
// label. A selected note is bound to its revision, so editing the text
// cannot silently expand what a bot may read.
func (s *graphjinService) personalBotNotes(ctx context.Context) ([]map[string]any, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || !s.memoryEnabled() || !core.SourceAccessStillCurrent(ctx) || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		return nil, errMemoryNotFound
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("artifacts", "id content updated_at revision").Where(
		artifactLabelRows(ctx), gql.Eq("kind", artifactKindMemory), gql.Eq("account_id", workAccountID(ctx)), gql.Eq("owner_id", owner), gql.Eq("visibility", "user"), gql.Eq("tier", annotationTierObserved)))
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		r["selection"] = hashString(stringMapValue(r, "id") + "/" + stringMapValue(r, "revision"))
	}
	return rows, nil
}

func (s *graphjinService) botMemoryChoice(ctx context.Context, bot string) (botChoice, error) {
	st, err := s.extensionStore(ctx)
	if err != nil {
		return botChoice{}, err
	}
	c, err := storeWithBusyRetry(ctx, st.kind, func() (botChoice, error) { return st.choice(ctx, st.db, bot) })
	if c.Mode == "" {
		c.Mode = "private"
	}
	return c, err
}

// A replacement worker can replay a checkpoint containing recalled notes.
// Bind it to the member's consent and the revisions shared with this bot.
func (s *graphjinService) botMemoryVersion(ctx context.Context, bot string, web bool) (string, error) {
	// Check the actual inputs available to the lead, including private
	// specialist notes and skills. A saved model step may already contain them.
	key := s.historySkillKey(ctx)
	if !s.memoryEnabled() || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		return key, nil
	}
	var rows []map[string]any
	var err error
	if bot == "" {
		rows, err = (graphLeadStore{s: s}).artifacts(ctx, artifactKindMemory)
	} else {
		c, e := s.botMemoryChoice(ctx, bot)
		if e != nil {
			return "", e
		}
		key = reviewKey(key, c.version)
		if web {
			ctx = context.WithValue(ctx, connectorAccessKey{}, connectorWebChat)
		}
		rows, err = s.recallBotNotes(ctx, bot)
	}
	if err != nil {
		return "", err
	}
	return reviewKey(key, jsonText(noteKeySet(rows))), nil
}

func (s *graphjinService) changeBotMemory(ctx context.Context, bot, mode string, selected []string) error {
	if !slices.Contains([]string{"off", "private", "selected", "personal"}, mode) || (mode != "selected" && len(selected) != 0) || len(selected) > 100 {
		return errMemoryNotFound
	}
	if _, err := s.botMemoryScope(ctx, bot, systemActionUpdate); err != nil {
		return err
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return err
	}
	if mode == "selected" {
		notes, err := s.personalBotNotes(ctx)
		if err != nil {
			return err
		}
		valid := map[string]bool{}
		for _, row := range notes {
			valid[stringMapValue(row, "selection")] = true
		}
		for _, key := range selected {
			if !valid[key] {
				return errMemoryNotFound
			}
			delete(valid, key)
		}
	}
	return st.updateChoice(ctx, bot, func(c *botChoice) { c.Mode = mode; c.Selected = selected })
}

func (s *graphjinService) recallBotNotes(ctx context.Context, bot string) ([]map[string]any, error) {
	c, err := s.botMemoryChoice(ctx, bot)
	if err != nil || c.Mode == "off" {
		return nil, err
	}
	rows, err := s.botMemories(ctx, bot)
	// Background jobs may use their own bot's notes, never a person's
	// general memory. A sharing decision is limited to interactive chats.
	origin := runOriginFrom(ctx)
	if err != nil || (c.Mode != "selected" && c.Mode != "personal") || ctx.Value(connectorAccessKey{}) != connectorWebChat || origin.Origin != approvalOriginChat || origin.RunAsID != "" || origin.DelegatedBy != "" {
		return rows, err
	}
	personal, err := s.personalBotNotes(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range personal {
		if c.Mode == "personal" || slices.Contains(c.Selected, stringMapValue(r, "selection")) {
			rows = append(rows, r)
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errMemoryNotFound
	}
	return rows, nil
}

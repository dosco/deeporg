package serv

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Bot memories are private even when the bot is shared. Keep them outside
// the artifact projection, review payload and general memory search.
const botMemoryTable = "bot_memories"

type botMemoryKey struct{}

type botMemoryScope struct {
	db                               *sql.DB
	kind, table, account, owner, bot string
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
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, botMemoryTable)
	return botMemoryScope{db, kind, table, workAccountID(ctx), owner, bot}, nil
}

func (s *graphjinService) botMemories(ctx context.Context, bot string) ([]map[string]any, error) {
	scope, err := s.botMemoryScope(ctx, bot, systemActionRead)
	if err != nil {
		return nil, err
	}
	query := "SELECT id,content,updated_at FROM " + scope.table + " WHERE account_id=? AND owner_id=? AND bot_id=? ORDER BY updated_at DESC LIMIT 100"
	rows, err := scope.db.QueryContext(ctx, (&sqlAuthStore{dbType: scope.kind}).q(query), scope.account, scope.owner, scope.bot)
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
	query := "INSERT INTO " + scope.table + ` (account_id, owner_id, bot_id, id, content, updated_at)
		SELECT ?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM ` + scope.table + ` WHERE account_id=? AND owner_id=? AND bot_id=?) < 100`
	result, err := s.internalStoreExec(ctx, scope.db, scope.kind, (&sqlAuthStore{dbType: scope.kind}).q(query),
		scope.account, scope.owner, scope.bot, doc.ID, content, storeNow(), scope.account, scope.owner, scope.bot)
	if err != nil {
		return gjagent.MemoryDoc{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return gjagent.MemoryDoc{}, errors.New("remove an older bot memory before adding another")
	}
	return doc, nil
}

func (s *graphjinService) forgetBotMemory(ctx context.Context, bot, id string) error {
	scope, err := s.botMemoryScope(ctx, bot, systemActionDelete)
	if err != nil {
		return err
	}
	query := "DELETE FROM " + scope.table + " WHERE account_id=? AND owner_id=? AND bot_id=? AND id=?"
	_, err = s.internalStoreExec(ctx, scope.db, scope.kind, (&sqlAuthStore{dbType: scope.kind}).q(query),
		scope.account, scope.owner, scope.bot, id)
	return err
}

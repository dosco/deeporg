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

// Bind memory to the same effective thread as instructions, including on a
// replica. A removed bot may still have a fallback watch thread. Neither it
// nor a continuation that dropped the profile gets personal notes.
func withThreadBot(ctx context.Context, thread map[string]any, profile *gjagent.ProfileInstructions) context.Context {
	id := stringMapValue(thread, "profile")
	origin := runOriginFrom(ctx)
	if id == "" && origin.Profile == "" {
		return ctx
	}
	if profile == nil || id == "" || origin.Profile != "" && origin.Profile != id {
		return context.WithValue(ctx, botMemoryKey{}, "")
	}
	return context.WithValue(withRunThreadProfile(ctx, id), botMemoryKey{}, id)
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
			lock := lockBotForMemory
			if normalizeDBType(scope.kind) == "sqlite" {
				lock = checkBotForMemory
			}
			var id string
			if err := storeStatement(scope.kind, scope.schema, lock).Row(ctx, tx, scope.bot).Scan(&id); err != nil {
				return err
			}
			var count int
			if err := storeStatement(scope.kind, scope.schema, countBotMemories).Row(ctx, tx, scope.account, scope.owner, scope.bot, scope.label).Scan(&count); err != nil {
				return err
			}
			if count >= 100 {
				return errors.New("remove an older bot memory before adding another")
			}
			_, err := storeStatement(scope.kind, scope.schema, insertBotMemory).Exec(ctx, tx, scope.account, scope.owner, scope.bot, scope.label, doc.ID, content, storeNow())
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

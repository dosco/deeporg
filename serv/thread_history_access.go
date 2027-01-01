package serv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func (s *graphjinService) auditQueryVisible(ctx context.Context, visible func(core.AuditFragment) bool, q threadQueryAudit) bool {
	for _, f := range q.Fragments {
		if !visible(f) {
			return false
		}
		for _, u := range f.Uses {
			if strings.HasPrefix(u.Table, "gj_") && systemRootRegistered(s.conf(), u.Table) && !s.nativeSystemRootAccess(ctx, u.Table, systemActionRead) {
				return false
			}
		}
	}
	return true
}

// A primary bot belongs to one membership. A new grant gets a new bot.
// This is a speaker identifier, never an execution credential.
func primaryBotID(account, owner string) string {
	if owner == "" {
		return ""
	}
	return "primary_" + reviewKey("bot", account, owner)[:32]
}

// "default" is an owner-relative selection in a Blueprint or permission.
// Never store it as the speaker on a message or a new permission.
func participantBotID(ctx context.Context, profile string) string {
	if profile == "default" {
		owner, _ := artifactUserID(ctx)
		return primaryBotID(workAccountID(ctx), owner)
	}
	return profile
}

func threadBotID(thread map[string]any) string {
	if id := stringMapValue(thread, "profile"); id != "" {
		return id
	}
	return primaryBotID(stringMapValue(thread, "account_id"), stringMapValue(thread, "owner_id"))
}

// Resolve a one-turn selection the same way at admission and recovery.
// Only the thread owner's own primary ID can select the empty profile.
func effectiveBotThread(row map[string]any, bot string) map[string]any {
	if row == nil || bot == "" {
		return row
	}
	if bot == "default" || bot == primaryBotID(stringMapValue(row, "account_id"), stringMapValue(row, "owner_id")) {
		bot = ""
	}
	selected := cloneMap(row)
	selected["profile"] = bot
	return selected
}

func (s *graphjinService) bindThreadBot(ctx context.Context, thread map[string]any, inputs *auditInputs) (*gjagent.ProfileInstructions, error) {
	id := stringMapValue(thread, "profile")
	var profile *gjagent.ProfileInstructions
	var revision string
	if id != "" {
		if !s.profilesEnabled() {
			return nil, errProfileNotFound
		}
		row, err := s.visibleProfileRow(ctx, id)
		if err != nil {
			return nil, err
		}
		if row == nil || stringMapValue(row, "target_ref") != "" {
			return nil, errProfileNotFound
		}
		profile = s.botInstructions(ctx, row)
		if profile == nil {
			return nil, errProfileSkillUnavailable
		}
		revision = stringMapValue(row, "revision")
	}
	inputs.Bot = threadBotID(thread)
	inputs.BotKey = reviewKey(inputs.Bot, revision, jsonText(profile), chatScope(ctx), s.conf().storeVersion)
	return profile, nil
}

func (s *graphjinService) historySkillKey(ctx context.Context) string {
	if !s.skillsEnabled() || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		return ""
	}
	rows, err := (graphLeadStore{s: s}).artifacts(ctx, artifactKindSkill)
	if err != nil || len(rows) == 0 {
		return ""
	}
	return hashString(jsonText(rows))
}

func (q threadQueryAudit) artifactLookup() bool {
	if q.Failed || len(q.Fragments) != 1 {
		return false
	}
	f := q.Fragments[0]
	return (f.Kind == "managed" || f.Kind == "nanodb") && len(f.Uses) == 1 && f.Uses[0].Table == "gj_artifacts" && f.Uses[0].Mode == "read"
}

func noteKeySet(rows []map[string]any) map[string]bool {
	keys := make(map[string]bool, len(rows))
	for _, row := range rows {
		keys[reviewKey(stringMapValue(row, "id"), stringMapValue(row, "content"))] = true
	}
	return keys
}

func (s *graphjinService) historyNoteKeys(ctx context.Context, bot string) map[string]bool {
	owner, _ := artifactUserID(ctx)
	var rows []map[string]any
	var err error
	if bot == primaryBotID(workAccountID(ctx), owner) {
		rows, err = s.personalBotNotes(ctx)
	} else {
		rows, err = s.recallBotNotes(ctx, bot)
	}
	if err != nil {
		return nil
	}
	return noteKeySet(rows)
}

// A transcript is the owner's record. Reusing it as model input requires
// the same bot, current access and complete evidence. Recheck candidates
// in one scoped batch, before supplying history to a lead or a draft.
func (s *graphjinService) historyEvidence(ctx context.Context, thread string, inputs *auditInputs, ids []string) (map[string]historyDependencies, error) {
	allowed := make(map[string]historyDependencies)
	owner, ok := artifactUserID(ctx)
	if !ok || len(ids) == 0 || inputs.Isolated || inputs.BotKey == "" || privateMemoryBlocked(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return allowed, nil
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("runs", "id execution_audit delegated_by run_as_id used_memories").Where(
		workOwnerScope(ctx, owner), visibleLabelRows(ctx), gql.Eq("thread_id", thread), gql.Eq("status", runStatusDone), gql.In("id", ids)))
	if err != nil || len(rows) == 0 {
		return allowed, err
	}

	var notes map[string]bool
	var skills string
	visible := s.gj().AuditVisibility(ctx)
	for _, row := range rows {
		var a threadAudit
		if stringMapValue(row, "delegated_by") != "" || stringMapValue(row, "run_as_id") != "" ||
			json.Unmarshal([]byte(jsonMapString(row, "execution_audit")), &a) != nil ||
			a.Version != 1 || a.Inputs.BotKey != inputs.BotKey || a.Inputs.Bot != inputs.Bot || a.Policy != workspaceScope(ctx).version || a.Config != s.conf().storeVersion ||
			a.Coverage != "complete" || a.Truncated || a.ContextPartial || a.Queries == nil ||
			!a.Inputs.ReviewedInputs || a.Inputs.Isolated || !labelMatches(ctx, a.Inputs.LabelKey) {
			continue
		}
		// Fixed lead catalog reads use managed roots outside normal source
		// discovery. Re-resolve the catalog as this member before reuse.
		if a.Inputs.SkillKey != "" {
			if skills == "" {
				skills = s.historySkillKey(ctx)
			}
			if skills != a.Inputs.SkillKey {
				continue
			}
		}
		if slices.ContainsFunc(a.Queries, func(q threadQueryAudit) bool {
			if q.Partial || q.Failed {
				return true
			}
			if q.LookupKind != "" && q.artifactLookup() && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
				return !q.EmptyLookup && !(q.LookupKind == artifactKindSkill && a.Inputs.SkillKey != "" || q.LookupKind == artifactKindMemory && len(a.Inputs.NoteKeys) > 0)
			}
			return !s.auditQueryVisible(ctx, visible, q)
		}) {
			continue
		}
		if len(a.Inputs.NoteKeys) > 0 {
			if notes == nil {
				notes = s.historyNoteKeys(ctx, inputs.Bot)
			}
			if slices.ContainsFunc(a.Inputs.NoteKeys, func(key string) bool { return !notes[key] }) {
				continue
			}
		} else if jsonMapString(row, "used_memories") != "" {
			continue
		}
		allowed[stringMapValue(row, "id")] = a.Inputs.historyDependencies
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errThreadNotFound
	}
	return allowed, nil
}

func (s *graphjinService) filterBotHistory(ctx context.Context, thread string, rows []map[string]any, inputs *auditInputs) ([]map[string]any, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, stringMapValue(row, "run_id"))
	}
	allowed, err := s.historyEvidence(ctx, thread, inputs, slices.Compact(ids))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(row map[string]any) bool {
		keys, ok := allowed[stringMapValue(row, "run_id")]
		if ok {
			inputs.inherit(keys)
		}
		return !ok
	}), nil
}

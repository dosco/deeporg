package serv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func (s *graphjinService) serveBotAction(ctx context.Context, w http.ResponseWriter, r *http.Request, id, action string) {
	if !consoleSameOrigin(r) || isAgentCaller(ctx) || !core.SourceAccessStillCurrent(ctx) ||
		!s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		workspaceError(w, http.StatusForbidden, "Bot unavailable.")
		return
	}
	if r.Method == http.MethodGet && action == "memory" {
		if !s.memoryEnabled() {
			writeJSONStatus(w, http.StatusOK, map[string]bool{"enabled": false})
			return
		}
		rows, err := s.botMemories(ctx, id)
		if err != nil || !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, http.StatusNotFound, "Bot memory unavailable.")
			return
		}
		profile, err := s.visibleProfileRow(ctx, id)
		if err != nil || profile == nil {
			workspaceError(w, http.StatusNotFound, "Bot memory unavailable.")
			return
		}
		choice, err := s.botMemoryChoice(ctx, id)
		if err != nil {
			workspaceError(w, 503, "Cannot load memory settings.")
			return
		}
		var options []map[string]any
		if r.URL.Query().Get("choices") == "1" {
			options, err = s.personalBotNotes(ctx)
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, 403, "Cannot load personal notes.")
				return
			}
		}
		canSuggest := !strings.HasPrefix(id, "ext_") && s.workspaceDirectory != nil && s.workspaceRowAllowed(ctx, profile) &&
			stringMapValue(profile, "tier") == annotationTierApproved && profileRunsAs(profile) == ""
		writeJSONStatus(w, http.StatusOK, map[string]any{"enabled": true, "memories": rows, "can_suggest": canSuggest, "mode": choice.Mode, "selected": choice.Selected, "choices": options})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if action != "memory" && !s.conf().agenticSurfaceEnabled() {
		workspaceError(w, http.StatusNotFound, "The agent is disabled.")
		return
	}
	extendDeadlineForAgent(w, s.conf())
	var input struct {
		Mode     string   `json:"mode"`
		Selected []string `json:"selected"`
		Content  string   `json:"content"`
		Forget   string   `json:"forget"`
		Revision int64    `json:"revision"`
		Question string   `json:"question"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(&struct{}{}) != io.EOF {
		workspaceError(w, http.StatusBadRequest, "Invalid bot request.")
		return
	}
	switch action {
	case "draft":
		s.draftBotFromChat(ctx, w, id)
	case "test":
		s.testBot(ctx, w, id, input.Revision, strings.TrimSpace(input.Question))
	case "memory":
		var err error
		if input.Mode != "" && input.Content == "" && input.Forget == "" {
			err = s.changeBotMemory(ctx, id, input.Mode, input.Selected)
		} else if input.Mode != "" || input.Selected != nil || input.Forget != "" && input.Content != "" {
			err = errMemoryNotFound
		} else if input.Forget != "" {
			err = s.forgetBotMemory(ctx, id, input.Forget)
		} else {
			_, err = s.saveBotMemory(ctx, id, input.Content)
		}
		if err != nil {
			workspaceError(w, http.StatusBadRequest, "Could not update this private memory.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// A reviewer can try the submitted revision, using only their own access to
// data and pinned skills. The expected answer never goes into the prompt.
func (s *graphjinService) botForTest(ctx context.Context, id string, revision int64) map[string]any {
	row, err := s.visibleProfileRow(ctx, id)
	if err != nil {
		return nil
	}
	if row == nil {
		member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		if !ok || s.workspaceDirectory == nil || (member.Role != "admin" && !s.installationAdmin(ctx)) {
			return nil
		}
		row, err = s.internalArtifactStoreRow(ctx, id)
		if err != nil || stringMapValue(row, "kind") != artifactKindAgentProfile || stringMapValue(row, "status") != skillRecommended || !s.workspaceRowAllowed(ctx, row) {
			return nil
		}
		if _, err := s.workspaceDirectory.grant(ctx, stringMapValue(row, "owner_id"), member.account()); err != nil {
			return nil
		}
	}
	if revision < 1 || int64MapValue(row, "revision") != revision {
		return nil
	}
	return row
}

func (s *graphjinService) testBot(ctx context.Context, w http.ResponseWriter, id string, revision int64, question string) {
	if question == "" || len(question) > 1000 {
		workspaceError(w, http.StatusBadRequest, "Enter a question up to 1000 bytes.")
		return
	}
	row := s.botForTest(ctx, id, revision)
	if row == nil {
		workspaceError(w, http.StatusConflict, "This bot version is unavailable. Refresh and try again.")
		return
	}
	profile := s.botInstructions(ctx, row)
	if profile == nil {
		workspaceError(w, http.StatusForbidden, "You need access to the bot and all its pinned skills to run this test.")
		return
	}
	cfg := readOnlyAgentConfig(agentConfigFromService(s.conf()))
	runner, err := s.agentEntryRunner(cfg)
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "The agent is unavailable.")
		return
	}
	// Test runs have neither conversation history nor personal memory.
	// A submitted draft cannot exercise a reviewer's private connections.
	ctx = botTestContext(ctx, row)
	resp, err := runner.Run(ctx, gjagent.Request{Instruction: question, Profile: profile, Capabilities: s.agentCapabilityProfile(ctx)})
	if err != nil {
		workspaceError(w, http.StatusBadGateway, "The bot test failed.")
		return
	}
	if !core.SourceAccessStillCurrent(ctx) || s.botForTest(ctx, id, revision) == nil || s.botInstructions(ctx, row) == nil {
		workspaceError(w, http.StatusConflict, "The bot or your access changed during the test.")
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]string{"status": resp.Status, "answer": gjagent.SanitizeText(resp.Answer, configuredAgentSecret(cfg))})
}

func (s *graphjinService) draftBotFromChat(ctx context.Context, w http.ResponseWriter, threadID string) {
	owner, _ := artifactUserID(ctx)
	thread, err := s.ownedThreadStoreRow(ctx, threadID)
	if err != nil || !matchesThreadOwner(thread, owner, workAccountID(ctx)) || threadHasSource(thread) || stringMapValue(thread, "channel") != "web" ||
		!s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionRead) || !s.nativeSystemRootAccess(ctx, threadMessagesRootTable, systemActionRead) || !s.nativeSystemRootAccess(ctx, threadRunsRootTable, systemActionRead) {
		workspaceError(w, http.StatusNotFound, "Chat unavailable.")
		return
	}
	var inputs auditInputs
	if _, err = s.bindThreadBot(ctx, thread, &inputs); err != nil {
		workspaceError(w, http.StatusNotFound, "Chat unavailable.")
		return
	}
	history, err := s.threadHistoryBefore(ctx, &inputs, threadID, 24, threadHistoryOptions{})
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "Could not read this chat.")
		return
	}
	cfg := agentConfigFromService(s.conf())
	var prompts []string
	for _, turn := range history {
		if turn.Role == "user" {
			prompts = append(prompts, gjagent.SanitizeText(truncateUTF8(turn.Content, 1500), configuredAgentSecret(cfg)))
		}
	}
	if len(prompts) == 0 {
		workspaceError(w, http.StatusBadRequest, "Ask a question before saving this chat as a bot.")
		return
	}
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "The agent is unavailable.")
		return
	}
	scope := s.usageScope(ctx)
	if s.budgetsEnabled() {
		if _, over := s.checkBudget(ctx, scope); over {
			workspaceError(w, http.StatusTooManyRequests, "The daily model budget has been reached.")
			return
		}
	}
	draft, usage, err := gjagent.DraftBot(ctx, cfg, prompts, opts...)
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	if err != nil {
		workspaceError(w, http.StatusBadGateway, "Could not draft a bot from this conversation.")
		return
	}
	skills := s.chatSkillIDs(ctx, threadID, inputs.PriorRuns)
	if !core.SourceAccessStillCurrent(ctx) {
		workspaceError(w, http.StatusForbidden, "Your access changed during this request.")
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{"name": draft["name"], "description": draft["description"], "goals": draft["goals"],
		"instructions": draft["instructions"], "starters": []string{draft["starter"]}, "skill_ids": skills})
}

func (s *graphjinService) chatSkillIDs(ctx context.Context, threadID string, runs []string) []string {
	if len(runs) == 0 {
		return nil
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("runs", "used_skills").
		Where(visibleLabelRows(ctx), gql.In("id", runs), gql.Eq("thread_id", threadID), gql.Eq("status", "done")).OrderBy(gql.Desc("created_at")).Limit(12))
	ids := []string{}
	if err != nil {
		return ids
	}
	available, err := (graphLeadStore{s: s}).Skills(ctx)
	if err != nil {
		return ids
	}
	for _, row := range rows {
		var used []string
		if json.Unmarshal([]byte(jsonMapString(row, "used_skills")), &used) != nil {
			continue
		}
		for _, id := range used {
			if !slices.Contains(ids, id) && slices.ContainsFunc(available, func(skill gjagent.SkillDoc) bool { return skill.ID == id }) {
				ids = append(ids, id)
				if len(ids) == maxProfileSkills {
					return ids
				}
			}
		}
	}
	return ids
}

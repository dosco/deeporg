package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Agent profiles store the lead bot selected for a conversation.

const (
	artifactKindAgentProfile = "agent_profile"

	maxProfileNameBytes         = 80
	maxProfileIconBytes         = 64
	maxProfileInstructionsBytes = 2 * 1024
	maxProfilesPerOwner         = 50
	maxProfileSkills            = 8
)

var errProfileNotFound = errors.New("agent_profile_not_found")

// Profiles live beside threads: a profile without a home thread is no use.
func (s *graphjinService) profilesEnabled() bool {
	return s.threadsEnabled()
}

func (h artifactControlPlane) upsertAgentProfile(ctx context.Context, root core.ManagedMutationRoot, existing map[string]any) (map[string]any, error) {
	s := h.service
	if !s.profilesEnabled() {
		return nil, fmt.Errorf("agent profiles are disabled: set threads.enabled")
	}
	actorID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("agent profile write requires user identity")
	}
	if err := s.checkArtifactKindWritable(artifactKindAgentProfile); err != nil {
		return nil, err
	}
	for field := range root.Input {
		switch field {
		case "kind", "name", "instructions", "content", "icon", "tier", "id", "runs_as", "goals", "skill_ids", "extension_ids", "revision",
			"description", "knowledge", "starters", "checks", "target_ref", "catalog_revision":
		default:
			return nil, fmt.Errorf("agent profile %s is not writable", field)
		}
	}
	if existing != nil {
		if normalizeArtifactKind(stringMapValue(existing, "kind")) != artifactKindAgentProfile {
			return nil, fmt.Errorf("agent profile update target is not an agent profile")
		}
		if !s.workspaceRowAllowed(ctx, existing) || (stringMapValue(existing, "owner_id") != actorID && (s.workspaceDirectory != nil || !s.identityRoleIsAdmin(ctx))) {
			return nil, errProfileNotFound
		}
	} else if root.Operation == "update" {
		return nil, errProfileNotFound
	}

	name := stringMapValue(existing, "name")
	if _, supplied := root.Input["name"]; supplied || existing == nil {
		name = strings.Join(strings.Fields(stringInput(root.Input, "name", "")), " ")
	}
	if name == "" {
		return nil, fmt.Errorf("bot name is required")
	}
	if len(name) > maxProfileNameBytes {
		return nil, fmt.Errorf("bot name exceeds %d bytes", maxProfileNameBytes)
	}
	// instructions is the REST name; content is the gj_artifacts column.
	instructions := stringMapValue(existing, "content")
	for _, field := range []string{"content", "instructions"} {
		if _, supplied := root.Input[field]; supplied {
			instructions = strings.TrimSpace(stringInput(root.Input, field, ""))
		}
	}
	if len(instructions) > maxProfileInstructionsBytes {
		return nil, fmt.Errorf("bot instructions exceed %d bytes", maxProfileInstructionsBytes)
	}
	previous := readProfileMetadata(existing)
	meta, err := s.botMetadata(ctx, root.Input, previous)
	if err != nil {
		return nil, err
	}
	instructionsChanged := instructions != stringMapValue(existing, "content") ||
		meta.Goals != previous.Goals || meta.Knowledge != previous.Knowledge || !slices.Equal(meta.SkillIDs, previous.SkillIDs) || !slices.Equal(meta.ExtensionIDs, previous.ExtensionIDs)

	// runs_as "service" makes the agent's routines run as the configured
	// service identity. Only an admin sets it, and anyone else changing the
	// instructions turns it off, so nobody repurposes the service account.
	runsAs := meta.RunsAs
	admin := s.identityRoleIsAdmin(ctx)
	if _, supplied := root.Input["runs_as"]; supplied {
		requested := strings.TrimSpace(stringInput(root.Input, "runs_as", ""))
		if requested != "" && requested != profileRunsAsService {
			return nil, fmt.Errorf(`agent profile runs_as must be "service" or empty`)
		}
		if requested != runsAs && !admin {
			return nil, fmt.Errorf("only an admin can set an agent's runs_as")
		}
		if requested == profileRunsAsService && !s.conf().Agent.ServiceIdentity.Configured() {
			return nil, fmt.Errorf("runs_as service needs agent.service_identity configured")
		}
		runsAs = requested
	} else if existing != nil && !admin && instructionsChanged {
		runsAs = ""
	}
	meta.RunsAs = runsAs
	changed := instructionsChanged || name != stringMapValue(existing, "name") || meta.Icon != previous.Icon ||
		runsAs != previous.RunsAs || meta.Description != previous.Description ||
		!slices.Equal(meta.Starters, previous.Starters) || !slices.Equal(meta.Checks, previous.Checks)
	tier := annotationTierObserved
	if existing != nil {
		tier = normalizeAnnotationTier(stringMapValue(existing, "tier"))
	}
	if _, supplied := root.Input["tier"]; supplied {
		var err error
		if tier, err = parseAnnotationTier(stringInput(root.Input, "tier", "")); err != nil {
			return nil, err
		}
		if tier == annotationTierApproved && (s.workspaceDirectory != nil || !admin || len(meta.SkillIDs) != 0 || len(meta.ExtensionIDs) != 0) {
			return nil, fmt.Errorf("publishing requires approval through Bots")
		}
	} else if changed {
		tier = annotationTierObserved
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	ownerID := actorID
	accountID := workAccountID(ctx)
	id, createdAt, revision := "", now, int64(1)
	approvedBy, approvedAt := "", ""
	target, base := stringMapValue(existing, "target_ref"), stringMapValue(existing, "catalog_revision")
	if existing != nil {
		if _, supplied := root.Input["revision"]; supplied && int64MapValue(root.Input, "revision") != int64MapValue(existing, "revision") {
			return nil, errBotChanged
		}
		if _, supplied := root.Input["tier"]; !supplied && !changed {
			return artifactProjectionRow(existing, admin), nil
		}
		// Keep the live ID, grants and definition together until approval.
		if changed && s.workspaceDirectory != nil && stringMapValue(existing, "tier") == annotationTierApproved {
			target = stringMapValue(existing, "id")
			base = stringMapValue(existing, "revision")
			existing = nil
			tier = annotationTierObserved
		}
	} else if source := stringInput(root.Input, "target_ref", ""); source != "" {
		live, err := s.visibleProfileArtifact(ctx, source)
		if err != nil || live == nil || s.workspaceDirectory == nil || !s.workspaceRowAllowed(ctx, live) ||
			stringMapValue(live, "tier") != annotationTierApproved || profileRunsAs(live) != "" {
			return nil, errProfileNotFound
		}
		target, base = stringMapValue(live, "id"), stringMapValue(live, "revision")
		if base != stringMapValue(root.Input, "catalog_revision") {
			return nil, errBotChanged
		}
	}
	if existing != nil {
		ownerID = stringMapValue(existing, "owner_id")
		accountID = stringMapValue(existing, "account_id")
		id = stringMapValue(existing, "id")
		createdAt = stringMapValue(existing, "created_at")
		revision = int64MapValue(existing, "revision") + 1
		approvedBy = stringMapValue(existing, "approved_by")
		approvedAt = stringMapValue(existing, "approved_at")
	} else {
		if err := s.enforceProfileLimit(ctx, actorID); err != nil {
			return nil, err
		}
		id = artifactKindAgentProfile + ":" + taskRandomHex()
	}
	visibility := "user"
	if tier == annotationTierApproved {
		visibility = "account"
		if approvedBy == "" {
			approvedBy, approvedAt = actorID, now
		}
	} else {
		approvedBy, approvedAt = "", ""
	}
	metadata, _ := json.Marshal(meta)
	label, scopeErr := activeLabel(ctx)
	if scopeErr != nil {
		return nil, scopeErr
	}
	input := map[string]any{
		"label_scope": label.key,
		"id":          id, "name": name, "kind": artifactKindAgentProfile, "path": "", "source": "database",
		"visibility": visibility, "read_only": false, "account_id": accountID, "owner_id": ownerID,
		"content": instructions, "content_json": nil, "metadata_json": string(metadata),
		"content_hash": hashString(name + "\x00" + instructions + "\x00" + string(metadata)), "status": "approved", "target_ref": target, "catalog_revision": base, "tier": tier,
		"task_id": "", "approved_by": approvedBy, "approved_at": approvedAt,
		"revision": revision, "created_at": createdAt, "updated_at": now,
	}
	rows, err := s.writePublicationArtifact(ctx, existing, input, revision-1)
	if errors.Is(err, errSkillChanged) {
		return nil, errBotChanged
	}
	if err != nil {
		return nil, err
	}
	s.markArtifactChanged("agent profile mutation")
	if len(rows) != 0 {
		return artifactProjectionRow(rows[0], admin), nil
	}
	return artifactProjectionRow(input, admin), nil
}

func (s *graphjinService) enforceProfileLimit(ctx context.Context, ownerID string) error {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("artifacts", "id").
		Where(gql.Eq("kind", "agent_profile"), gql.Eq("owner_id", ownerID)).
		Limit(maxProfilesPerOwner))
	if err != nil {
		return err
	}
	if len(rows) >= maxProfilesPerOwner {
		return fmt.Errorf("bot limit reached: delete a bot or draft before adding another (limit %d)", maxProfilesPerOwner)
	}
	return nil
}

// visibleProfileArtifact checks ownership and publication before capability policy.
func (s *graphjinService) visibleProfileArtifact(ctx context.Context, id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	ownerID, ok := artifactUserID(ctx)
	if id == "" || !ok || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) || !core.SourceAccessStillCurrent(ctx) {
		return nil, nil
	}
	row, err := s.rawArtifactRow(ctx, id)
	if err != nil || row == nil || normalizeArtifactKind(stringMapValue(row, "kind")) != artifactKindAgentProfile {
		return nil, err
	}
	if stringMapValue(row, "owner_id") == ownerID && s.workspaceRowAllowed(ctx, row) && artifactLabelMatches(ctx, stringMapValue(row, "label_scope")) {
		return row, nil
	}
	visible, err := s.canReadPublishedArtifact(ctx, row)
	if visible {
		return row, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, nil
}

// requestProfile is the profile instructions a run on thread carries: none
// unless the thread names a profile the caller can see.
func (s *graphjinService) requestProfile(ctx context.Context, thread map[string]any) *gjagent.ProfileInstructions {
	profile, err := s.resolveThreadBot(ctx, thread)
	if err != nil && s.log != nil {
		s.log.Warnf("thread %s: bot skipped: %v", stringMapValue(thread, "id"), err)
	}
	return profile
}

func (s *graphjinService) resolveThreadBot(ctx context.Context, thread map[string]any) (*gjagent.ProfileInstructions, error) {
	profileID := stringMapValue(thread, "profile")
	if profileID == "" || !s.profilesEnabled() {
		return nil, nil
	}
	row, err := s.visibleProfileRow(ctx, profileID)
	if err != nil || row == nil || stringMapValue(row, "target_ref") != "" {
		return nil, err
	}
	profile := s.botInstructions(ctx, row)
	if profile == nil {
		return nil, errProfileSkillUnavailable
	}
	return profile, nil
}

func (s *graphjinService) botInstructions(ctx context.Context, row map[string]any) *gjagent.ProfileInstructions {
	meta := readProfileMetadata(row)
	skills, err := s.profileSkills(ctx, meta.SkillIDs, stringMapValue(row, "tier") == annotationTierApproved)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	return &gjagent.ProfileInstructions{
		Name: stringMapValue(row, "name"), Goals: meta.Goals, Knowledge: meta.Knowledge,
		Instructions: stringMapValue(row, "content"), Skills: skills, ExtensionIDs: meta.ExtensionIDs,
	}
}

const profileRunsAsService = "service"

type botCheck struct {
	Question string `json:"question"`
	Expected string `json:"expected"`
}

type profileMetadata struct {
	Description  string     `json:"description,omitempty"`
	Knowledge    string     `json:"knowledge,omitempty"`
	Starters     []string   `json:"starters,omitempty"`
	Checks       []botCheck `json:"checks,omitempty"`
	Icon         string     `json:"icon,omitempty"`
	RunsAs       string     `json:"runs_as,omitempty"`
	Goals        string     `json:"goals,omitempty"`
	ExtensionIDs []string   `json:"extension_ids,omitempty"`
	SkillIDs     []string   `json:"skill_ids,omitempty"`
}

func readProfileMetadata(row map[string]any) profileMetadata {
	var meta profileMetadata
	if raw := jsonMapString(row, "metadata_json"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
	}
	return meta
}

func profileRunsAs(row map[string]any) string { return readProfileMetadata(row).RunsAs }

// --- home thread -------------------------------------------------------------

// profileHomeThreadID is the id of ownerID's home thread for a profile. It is
// derived rather than random so concurrent first uses, on any replica, insert
// the same primary key and the store keeps exactly one.
func profileHomeThreadID(ownerID, profileID string) string {
	return "th_home_" + hashString(ownerID + "\x00" + profileID)[:32]
}

// profileHomeThread finds or creates the caller's home thread for a profile
// they can see. Watches that post to an agent target this thread.
func (s *graphjinService) profileHomeThread(ctx context.Context, profileID string) (map[string]any, error) {
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, errProfileNotFound
	}
	spec := threadSpec{Title: "Home", ID: primaryHomeThreadID(workAccountID(ctx), ownerID)}
	if profileID != "default" {
		profile, err := s.visibleProfileRow(ctx, profileID)
		if err != nil {
			return nil, err
		}
		if profile == nil || stringMapValue(profile, "target_ref") != "" || s.botInstructions(ctx, profile) == nil {
			return nil, errProfileNotFound
		}
		spec.Profile = stringMapValue(profile, "id")
		spec.ID = profileHomeThreadID(ownerID, spec.Profile)
		spec.Title = stringMapValue(profile, "name")
	}
	id := spec.ID
	if spec.Profile == "" {
		if !s.threadsEnabled() || !s.canReadThreadSource(ctx) {
			return nil, errThreadNotFound
		}
		if row, err := s.threadForCaller(ctx, id); !errors.Is(err, errThreadNotFound) {
			return row, err
		}
		if !s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionInsert) {
			return nil, errThreadNotFound
		}
	}
	if row, err := s.threadStoreRow(ctx, id); err != nil || row != nil {
		if err != nil {
			return nil, err
		}
		if !matchesThreadOwner(row, ownerID, workAccountID(ctx)) {
			return nil, errThreadNotFound
		}
		return threadAPIRow(row), nil
	}
	created, err := s.createThread(ctx, spec)
	if err == nil {
		return created, nil
	}
	// A concurrent caller inserted it first: the primary key rejected ours.
	if row, rerr := s.threadStoreRow(ctx, id); rerr == nil && row != nil {
		if !matchesThreadOwner(row, ownerID, workAccountID(ctx)) {
			return nil, errThreadNotFound
		}
		return threadAPIRow(row), nil
	}
	return nil, err
}

// --- REST --------------------------------------------------------------------

func (s1 *HttpService) AgentProfiles(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, s1.apiV1AgentProfiles(""), ah)
}

func (s1 *HttpService) AgentProfilesWithNS(ah auth.HandlerFunc, ns string) http.Handler {
	return apiV1Handler(s1, &ns, s1.apiV1AgentProfiles(ns), ah)
}

// Profile content stays on gj_artifacts. These actions use the caller's account.
func (s1 *HttpService) apiV1AgentProfiles(ns string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		if !s.profilesEnabled() {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "agent profiles are disabled"})
			return
		}
		if err := s.checkGraphJinInitialized(); err != nil {
			renderErr(w, err)
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		if _, ok := artifactUserID(ctx); !ok {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "agent profiles require a signed-in user"})
			return
		}
		if strings.TrimSuffix(r.URL.Path, "/") == routeAgentProfiles+"/blueprints" {
			s.serveBlueprints(ctx, ns, w, r)
			return
		}
		if strings.TrimSuffix(r.URL.Path, "/") == routeAgentProfiles+"/extensions" {
			s.serveExtensions(ctx, w, r, connectorHTTP)
			return
		}
		id, action, _ := strings.Cut(strings.Trim(strings.TrimPrefix(r.URL.Path, routeAgentProfiles), "/"), "/")
		if id != "" && action == "access" && r.Method == http.MethodGet {
			s.serveEffectiveAccess(ctx, w, r, id)
			return
		}
		if id != "" && (action == "memory" || action == "test" || action == "draft") {
			s.serveBotAction(ctx, w, r, id, action)
			return
		}
		if id == "" || action != "thread" || r.Method != http.MethodGet {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not found: agent profiles are gj_artifacts rows of kind agent_profile; use /api/v1/graphql"})
			return
		}
		row, err := s.profileHomeThread(ctx, id)
		writeProfileResult(w, http.StatusOK, row, err)
	})
}

func writeProfileResult(w http.ResponseWriter, status int, data any, err error) {
	if err != nil {
		code := threadErrorStatus(err)
		if errors.Is(err, errProfileNotFound) {
			code = http.StatusNotFound
		}
		writeJSONStatus(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSONStatus(w, status, map[string]any{"data": data})
}

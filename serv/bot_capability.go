package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A bot is assigned to a person, never attached to another bot. Target
// controls initial assignment independently of the definition's audience.
func validCapabilityTarget(kind, target string) bool {
	if kind == "bot" {
		return target == "required" || target == "default" || target == "available"
	}
	return slices.Contains(extensionTargets, target)
}

type botConfig struct {
	ExtensionIDs []string `json:"extension_ids,omitempty"`
}

// Validate every pin for every recipient, including when a personal
// recommendation is promoted or an administrator widens its audience.
func (st extensionStore) checkBotPins(ctx context.Context, tx *sql.Tx, v extensionView) error {
	if v.Bot == nil {
		return nil
	}
	ids := v.Bot.ExtensionIDs
	if v.Kind != "bot" || len(ids) > 8 {
		return errSkillAudience
	}
	account, owner := workAccountID(ctx), ""
	labels := []string{""}
	switch v.Scope {
	case "personal":
		owner = st.owner
		labels[0] = workspaceScope(ctx).label
	case "account":
		if v.Audience == "labels" {
			labels = v.LabelIDs
		}
	case "installation":
		account = ""
	}
	defs, err := st.readDefinitions(ctx, tx, account, owner)
	if err != nil {
		return err
	}
	for _, label := range labels {
		if checkExtensionPins(defs, ids, label) != nil {
			return errSkillAudience
		}
	}
	return nil
}

func validateBotCapability(in *extensionCommand, _ extensionStore) bool {
	in.Description = strings.TrimSpace(in.Description)
	in.Content = strings.TrimSpace(in.Content)
	return in.URL+in.Auth+in.ClientID+in.Scopes == "" && in.Name != "" && len(in.Name) <= maxProfileNameBytes && in.Content != "" && len(in.Content) <= maxProfileInstructionsBytes && len(in.Description) <= 300
}

// Personal choices live in a separate capability_rules scope. Neither
// publication nor the admin directory reads the member's memory selections.
type botChoice struct {
	Assigned *bool    `json:"assigned,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Selected []string `json:"selected,omitempty"`
	version  string
}

func botChoiceScope(ctx context.Context) (string, error) {
	label, err := activeLabel(ctx)
	if err != nil {
		return "", err
	}
	return "bot:" + storageKeyForLabel(label.key, capabilityMemberKey(ctx)), nil
}

var readBotChoice = mustStoreRows(rulesAtScope.Where(gql.Match(cr.CapabilityID, "eq", gql.Param("v2"))).Select(cr.Version, cr.Settings))

func (st extensionStore) choice(ctx context.Context, db accessQueryer, id string) (botChoice, error) {
	scope, err := botChoiceScope(ctx)
	if err != nil {
		return botChoice{}, err
	}
	var c botChoice
	var raw string
	err = st.stmt(readBotChoice).Row(ctx, db, scope, id).Scan(&c.version, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(raw), &c)
	return c, err
}

func (st extensionStore) updateChoice(ctx context.Context, id string, edit func(*botChoice)) error {
	scope, err := botChoiceScope(ctx)
	if err != nil {
		return err
	}
	return st.change(ctx, func(tx *sql.Tx) error {
		if err := st.lockBot(ctx, tx, id); err != nil {
			return err
		}
		c, err := st.choice(ctx, tx, id)
		if err != nil {
			return err
		}
		edit(&c)
		return st.putScopedRule(ctx, tx, scope, id, c.version, c)
	})
}

var extensionBotRow = gql.Rows(cc).Where(gql.Match(cc.ID, "eq", gql.Param("v1"))).Select(cc.ID)
var checkExtensionBot = mustStoreRows(extensionBotRow)
var lockExtensionBot = mustStoreRows(extensionBotRow.LockForUpdate())

func (st extensionStore) lockBot(ctx context.Context, tx *sql.Tx, id string) error {
	check, lock := checkBotForMemory, lockBotForMemory
	if strings.HasPrefix(id, "ext_") {
		check, lock = checkExtensionBot, lockExtensionBot
	}
	if normalizeDBType(st.kind) == "sqlite" {
		lock = check
	}
	var current string
	return st.stmt(lock).Row(ctx, tx, id).Scan(&current)
}

// Preserve the rich editor, revision checks and publication grants of
// existing profiles. Only project rows authorized by the artifact reader.
// A proposed revision is never a second assignable bot.
func (st extensionStore) botViews(ctx context.Context, defs []extensionView, rows []map[string]any) ([]extensionView, error) {
	if st.setup {
		return defs, nil
	}
	var profiles []extensionView
	for _, row := range rows {
		if stringMapValue(row, "kind") != artifactKindAgentProfile || stringMapValue(row, "target_ref") != "" {
			continue
		}
		scope := "personal"
		if stringMapValue(row, "tier") == annotationTierApproved {
			scope = "account"
		}
		meta := readProfileMetadata(row)
		v := extensionView{
			ProfileBacked: true,
			ID:            stringMapValue(row, "id"), Version: stringMapValue(row, "revision"),
			Scope: scope, Status: stringMapValue(row, "status"),
			extensionDefinition: extensionDefinition{
				Kind: "bot", Target: "default", Name: stringMapValue(row, "name"),
				Description: meta.Description, Content: stringMapValue(row, "content"),
			},
		}
		if len(meta.ExtensionIDs) != 0 {
			v.Bot = &botConfig{ExtensionIDs: meta.ExtensionIDs}
		}
		profiles = append(profiles, v)
	}
	if len(profiles) > 0 {
		if _, err := st.applyRules(ctx, accessConnection(ctx, st.db), workAccountID(ctx), profiles); err != nil {
			return nil, err
		}
		defs = append(defs, profiles...)
	}
	if !slices.ContainsFunc(defs, func(v extensionView) bool { return v.Kind == "bot" }) {
		return defs, nil
	}
	scope, err := botChoiceScope(ctx)
	if err != nil {
		return nil, err
	}
	choices := map[string]botChoice{}
	rs, err := st.stmt(listCapabilityRules).Query(ctx, accessConnection(ctx, st.db), scope)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var id, version, raw string
		var c botChoice
		if err := rs.Scan(&id, &version, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		choices[id] = c
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	// Evaluate precedence before audience and assignment, even when a higher
	// definition is suspended or the user has hidden it.
	names := map[string]string{}
	for _, v := range defs {
		if v.Kind != "bot" {
			continue
		}
		key := v.key()
		if prior := names[key]; prior == "" || slices.Index(extensionScopes, v.Scope) < slices.Index(extensionScopes, prior) {
			names[key] = v.Scope
		}
	}
	for i := range defs {
		v := &defs[i]
		if v.Kind != "bot" {
			continue
		}
		if higher := names[v.key()]; higher != "" && slices.Index(extensionScopes, higher) < slices.Index(extensionScopes, v.Scope) {
			v.Inactive = higher
		}
		if v.ProfileBacked && v.Scope == "account" && v.Rule != nil && v.Rule.Distribution != "" {
			v.Target = v.Rule.Distribution
		}
		choice := choices[v.ID].Assigned
		v.Assigned = v.Target == "required" || choice == nil && v.Target == "default" || choice != nil && *choice
	}
	return defs, nil
}

func (v extensionView) usableBot(ctx context.Context) bool {
	return v.Kind == "bot" && v.Assigned && v.Inactive == "" && v.Blocked == "" && v.allows(workspaceScope(ctx).label)
}

func (v extensionView) botRow(ctx context.Context) map[string]any {
	tier, visibility := annotationTierApproved, "account"
	owner := ""
	if v.Scope == "personal" {
		tier, visibility = annotationTierObserved, "user"
		owner, _ = artifactUserID(ctx)
	}
	meta := profileMetadata{Description: v.Description}
	if v.Bot != nil {
		meta.ExtensionIDs = v.Bot.ExtensionIDs
	}
	raw, _ := json.Marshal(meta)
	// The console sends the projected revision back for bot tests. Keep it
	// within the range that JavaScript can represent exactly.
	return map[string]any{
		"id": v.ID, "kind": artifactKindAgentProfile, "name": v.Name,
		"content": v.Content, "metadata_json": string(raw), "content_hash": hashString(v.Version),
		"tier": tier, "visibility": visibility, "owner_id": owner, "account_id": workAccountID(ctx),
		"read_only": true, "revision": v.audienceRevision() & ((1 << 53) - 1), "status": v.Status,
	}
}

// The picker and individual lookups resolve the same effective assignment.
func (s *graphjinService) projectBotCapabilities(ctx context.Context, rows []map[string]any) ([]map[string]any, error) {
	ctx = s.restoreLabelResolver(restorePublicationScope(ctx))
	st, err := s.extensionStore(ctx)
	if err != nil {
		return slices.DeleteFunc(rows, func(r map[string]any) bool { return stringMapValue(r, "kind") == artifactKindAgentProfile }), nil
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return nil, err
	}
	views, err := st.botViews(ctx, defs, rows)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, v := range views {
		if !v.usableBot(ctx) {
			continue
		}
		allowed[v.ID] = true
		if !v.ProfileBacked {
			row := artifactProjectionRow(v.botRow(ctx), false)
			if v.Scope != "personal" {
				row["bot_scope"] = "organization"
				if v.Audience == "labels" {
					row["bot_scope"] = "team"
				}
			}
			rows = append(rows, row)
		}
	}
	return slices.DeleteFunc(rows, func(r map[string]any) bool {
		return stringMapValue(r, "kind") == artifactKindAgentProfile && stringMapValue(r, "target_ref") == "" && !allowed[stringMapValue(r, "id")]
	}), nil
}

func (s *graphjinService) visibleProfileRow(ctx context.Context, id string) (map[string]any, error) {
	st, err := s.extensionStore(ctx)
	id = strings.TrimSpace(id)
	if err != nil || id == "" {
		return nil, nil
	}
	return storeWithBusyRetry(ctx, st.kind, func() (map[string]any, error) { return st.resolveBot(ctx, id) })
}

func (st extensionStore) resolveBot(ctx context.Context, id string) (map[string]any, error) {
	var err error
	var row map[string]any
	if !strings.HasPrefix(id, "ext_") {
		row, err = st.service.visibleProfileArtifact(ctx, id)
		if err != nil || row == nil || stringMapValue(row, "target_ref") != "" {
			return row, err
		}
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return nil, err
	}
	// A published profile can reserve the name of a personal definition
	// from either editor. Shared definitions only need installation rules.
	personal := row != nil && stringMapValue(row, "tier") != annotationTierApproved ||
		slices.ContainsFunc(defs, func(v extensionView) bool { return v.ID == id && v.Scope == "personal" })
	var views []extensionView
	if personal {
		views, err = st.directoryWithBots(ctx, defs)
	} else {
		views, err = st.botViews(ctx, defs, []map[string]any{row})
	}
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if v.ID == id && v.usableBot(ctx) && core.SourceAccessStillCurrent(ctx) {
			if v.ProfileBacked {
				if stringMapValue(row, "revision") != v.Version {
					return nil, errBotChanged
				}
				return row, nil
			}
			return v.botRow(ctx), nil
		}
	}
	return nil, nil
}

func (st extensionStore) directoryWithBots(ctx context.Context, defs []extensionView) ([]extensionView, error) {
	rows, err := newArtifactControlPlane(st.service).scopedArtifactRows(ctx, artifactKindAgentProfile)
	if err != nil {
		return nil, err
	}
	return st.botViews(ctx, defs, rows)
}

// A profile's publication already owns its audience and revision. Account
// rules can narrow its use locally without editing the published document.
func (st extensionStore) governProfile(ctx context.Context, v extensionView, in extensionCommand) error {
	if v.Rule == nil || v.Rule.Version != in.RuleVersion || v.Scope != "account" {
		return errSkillChanged
	}
	next := *v.Rule
	switch in.Action {
	case "suspend", "resume":
		next.Suspended = in.Action == "suspend"
	case "retarget":
		if !validCapabilityTarget("bot", in.Target) || in.Audience != "" || len(in.LabelIDs) != 0 {
			return errSkillChanged
		}
		next.Distribution = in.Target
	default:
		return errSkillChanged
	}
	return st.change(ctx, func(tx *sql.Tx) error {
		if err := st.lockBot(ctx, tx, v.ID); err != nil {
			return err
		}
		var revision int64
		if err := st.stmt(currentProfileRevision).Row(ctx, tx, v.ID).Scan(&revision); err != nil || strconv.FormatInt(revision, 10) != v.Version {
			return errSkillChanged
		}
		return st.putRule(ctx, tx, v.ID, next)
	})
}

var currentProfileRevision = mustStoreRows(gql.Rows(colArtifacts).Where(gql.Match(colArtifacts.ID, "eq", gql.Param("v1")), gql.Match(colArtifacts.Kind, "eq", artifactKindAgentProfile), gql.Match(colArtifacts.Tier, "eq", annotationTierApproved)).Select(colArtifacts.Revision))

package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const profileDefaultsTable = "agent_profile_defaults"

var errProfileSkillUnavailable = errors.New("a pinned skill is unavailable")
var errProfileSkillAudience = errors.New("publish every pinned skill to this audience before publishing the bot")

func (s *graphjinService) canReadPublishedArtifact(ctx context.Context, row map[string]any) (bool, error) {
	if normalizeAnnotationTier(stringMapValue(row, "tier")) != annotationTierApproved {
		return false, nil
	}
	if stringMapValue(row, "visibility") == "account" {
		account := workAccountID(ctx)
		return account != "" && account == stringMapValue(row, "account_id"), nil
	}
	visible, err := s.visibleArtifactPublications(ctx)
	grant, ok := visible[stringMapValue(row, "id")]
	return ok && grant.revision == int64MapValue(row, "revision"), err
}

func (s *graphjinService) profileSkills(ctx context.Context, ids []string, publishedBot bool) ([]gjagent.SkillDoc, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if !s.skillsEnabled() || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errProfileSkillUnavailable
	}
	rows, err := s.internalStoreAllRows(ctx, "artifacts",
		`where: { kind: { eq: "skill" }, id: { in: $ids } }`, artifactStoreFields, map[string]any{"ids": ids})
	if err != nil {
		return nil, err
	}
	owner, ok := artifactUserID(ctx)
	if !ok {
		return nil, errProfileSkillUnavailable
	}
	docs := make(map[string]gjagent.SkillDoc, len(rows))
	for _, row := range rows {
		// A skill's author can read their private edits, but those edits
		// must never become the instructions of an already published bot.
		if publishedBot && stringMapValue(row, "tier") != annotationTierApproved {
			return nil, errProfileSkillUnavailable
		}
		if stringMapValue(row, "owner_id") != owner || !s.workspaceRowAllowed(ctx, row) {
			visible, err := s.canReadPublishedArtifact(ctx, row)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
		}
		id := stringMapValue(row, "id")
		docs[id] = gjagent.SkillDoc{
			ID: id, Name: stringMapValue(row, "name"), Description: skillDescription(row), Content: stringMapValue(row, "content"),
		}
	}
	out := make([]gjagent.SkillDoc, 0, len(ids))
	for _, id := range ids {
		doc, ok := docs[id]
		if !ok {
			return nil, errProfileSkillUnavailable
		}
		out = append(out, doc)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errProfileSkillUnavailable
	}
	return out, nil
}

func (d *workspaceDirectory) checkProfileSkillCoverage(ctx context.Context, tx *sql.Tx, table, raw string, targets []skillAudience) error {
	var meta profileMetadata
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			return err
		}
	}
	if meta.RunsAs == profileRunsAsService {
		return errSkillPublisher
	}
	for _, id := range meta.SkillIDs {
		var revision int64
		var visibility, account string
		err := tx.QueryRowContext(ctx, d.bind(`SELECT revision,visibility,account_id FROM `+table+
			` WHERE id=? AND kind='skill' AND tier='approved'`), id).Scan(&revision, &visibility, &account)
		if errors.Is(err, sql.ErrNoRows) {
			return errProfileSkillAudience
		}
		if err != nil {
			return err
		}
		covered, err := d.skillAudiences(ctx, tx, id, revision)
		if err != nil {
			return err
		}
		for _, target := range targets {
			if visibility == "account" && account == strconv.FormatInt(target.AccountID, 10) {
				continue
			}
			if !slices.ContainsFunc(covered, func(a skillAudience) bool {
				return a.AccountID == target.AccountID && (a.LabelID == "" || a.LabelID == target.LabelID)
			}) {
				return errProfileSkillAudience
			}
		}
	}
	return nil
}

func (s *graphjinService) selectableProfile(ctx context.Context, id string) error {
	row, err := s.visibleProfileRow(ctx, id)
	if err != nil {
		return err
	}
	if row == nil || stringMapValue(row, "target_ref") != "" || !core.SourceAccessStillCurrent(ctx) {
		return errProfileNotFound
	}
	_, err = s.profileSkills(ctx, readProfileMetadata(row).SkillIDs, stringMapValue(row, "tier") == annotationTierApproved)
	return err
}

func profileDefaultKey(ctx context.Context) string {
	owner, _ := artifactUserID(ctx)
	return hashString(workAccountID(ctx) + "\x00" + owner)
}

func (s *graphjinService) profileDefault(ctx context.Context) (string, error) {
	db, kind, _, ok := s.artifactDB()
	if !s.profilesEnabled() || !ok {
		return "", nil
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, profileDefaultsTable)
	var id string
	err := db.QueryRowContext(ctx, (&sqlAuthStore{dbType: kind}).q("SELECT profile_id FROM "+table+" WHERE id=?"), profileDefaultKey(ctx)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	err = s.selectableProfile(ctx, id)
	if errors.Is(err, errProfileNotFound) || errors.Is(err, errProfileSkillUnavailable) {
		return "", nil
	}
	return id, err
}

func (s *graphjinService) storeProfileDefault(ctx context.Context, id string) error {
	if id != "" {
		if err := s.selectableProfile(ctx, id); err != nil {
			return err
		}
	}
	db, kind, _, ok := s.artifactDB()
	if !ok || !core.SourceAccessStillCurrent(ctx) {
		return errProfileNotFound
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, profileDefaultsTable)
	bind := (&sqlAuthStore{dbType: kind}).q
	if id == "" {
		_, err := s.internalStoreExec(ctx, db, kind, bind("DELETE FROM "+table+" WHERE id=?"), profileDefaultKey(ctx))
		return err
	}
	query := "INSERT INTO " + table + " (id,profile_id) VALUES (?,?) ON CONFLICT (id) DO UPDATE SET profile_id=excluded.profile_id"
	if kind == "mysql" || kind == "mariadb" {
		query = "INSERT INTO " + table + " (id,profile_id) VALUES (?,?) ON DUPLICATE KEY UPDATE profile_id=VALUES(profile_id)"
	}
	_, err := s.internalStoreExec(ctx, db, kind, bind(query), profileDefaultKey(ctx), id)
	return err
}

func (s *graphjinService) serveProfileDefault(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !consoleSameOrigin(r) || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) || isAgentCaller(ctx) {
		workspaceError(w, http.StatusForbidden, "Bot preferences are unavailable.")
		return
	}
	switch r.Method {
	case http.MethodGet:
		id, err := s.profileDefault(ctx)
		if err != nil || !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, http.StatusServiceUnavailable, "Could not load the default bot.")
			return
		}
		writeJSONStatus(w, http.StatusOK, map[string]string{"profile": id})
	case http.MethodPut:
		var input struct {
			Profile *string `json:"profile"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || input.Profile == nil || dec.Decode(&struct{}{}) != io.EOF {
			workspaceError(w, http.StatusBadRequest, "Invalid bot preference.")
			return
		}
		if err := s.storeProfileDefault(ctx, *input.Profile); err != nil {
			if errors.Is(err, errProfileNotFound) || errors.Is(err, errProfileSkillUnavailable) {
				workspaceError(w, http.StatusNotFound, "Bot is unavailable.")
			} else {
				workspaceError(w, http.StatusServiceUnavailable, "Could not save the default bot.")
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, PUT")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

var errBotChanged = errors.New("this bot changed, review the latest version before saving")

func (s *graphjinService) botMetadata(ctx context.Context, input map[string]any, meta profileMetadata) (profileMetadata, error) {
	for _, field := range []struct {
		name string
		text *string
		max  int
	}{
		{"icon", &meta.Icon, maxProfileIconBytes},
		{"description", &meta.Description, 300},
		{"goals", &meta.Goals, maxProfileInstructionsBytes},
		{"knowledge", &meta.Knowledge, 8192},
	} {
		if value, ok := input[field.name]; ok {
			content, valid := value.(string)
			if !valid || len(strings.TrimSpace(content)) > field.max {
				return meta, fmt.Errorf("bot %s must be text up to %d bytes", field.name, field.max)
			}
			*field.text = strings.TrimSpace(content)
		}
	}
	// Decoding a slice reuses its backing array. Preserve the previous
	// metadata for the edit comparison and approval check.
	if _, ok := input["skill_ids"]; ok {
		meta.SkillIDs = nil
	}
	if _, ok := input["starters"]; ok {
		meta.Starters = nil
	}
	if _, ok := input["checks"]; ok {
		meta.Checks = nil
	}
	for _, field := range []struct {
		name string
		dest any
	}{
		{"skill_ids", &meta.SkillIDs}, {"starters", &meta.Starters}, {"checks", &meta.Checks},
	} {
		if value, ok := input[field.name]; ok {
			raw, err := json.Marshal(value)
			if err != nil || json.Unmarshal(raw, field.dest) != nil {
				return meta, fmt.Errorf("invalid bot %s", field.name)
			}
		}
	}
	if len(meta.Starters) > 4 || len(meta.Checks) > 5 || len(meta.SkillIDs) > maxProfileSkills {
		return meta, errors.New("choose up to four starters, five tests and eight skills")
	}
	for i, prompt := range meta.Starters {
		meta.Starters[i] = strings.TrimSpace(prompt)
		if meta.Starters[i] == "" || len(prompt) > 300 {
			return meta, errors.New("each conversation starter needs a question up to 300 bytes")
		}
	}
	for i, check := range meta.Checks {
		check.Question = strings.TrimSpace(check.Question)
		check.Expected = strings.TrimSpace(check.Expected)
		if check.Question == "" || check.Expected == "" || len(check.Question) > 1000 || len(check.Expected) > 1000 {
			return meta, errors.New("each test needs a question and expected outcome up to 1000 bytes each")
		}
		meta.Checks[i] = check
	}
	seen := make(map[string]bool)
	for _, id := range meta.SkillIDs {
		if !strings.HasPrefix(id, "skill:") || len(id) > 64 || seen[id] {
			return meta, errors.New("choose unique, available skills")
		}
		seen[id] = true
	}
	_, err := s.profileSkills(ctx, meta.SkillIDs, false)
	return meta, err
}

// A proposed update has its own private row. Promote only the reviewed
// revision and keep existing threads and defaults bound to the live ID.
func (d *workspaceDirectory) promoteBotDraft(ctx context.Context, tx *sql.Tx, member workspaceMembership, installation bool, change skillPublicationChange, target, base string, updated any, approvedAt string) error {
	table := d.table("artifacts")
	version, err := strconv.ParseInt(base, 10, 64)
	if err != nil || version < 1 {
		return errSkillChanged
	}
	var owner, visibility, author, name, content, metadata, contentHash string
	err = tx.QueryRowContext(ctx, d.bind(`SELECT owner_id,visibility FROM `+table+` WHERE id=? AND account_id=? AND kind='agent_profile' AND
		tier='approved' AND revision=? AND target_ref=''`), target, member.account(), version).Scan(&owner, &visibility)
	if errors.Is(err, sql.ErrNoRows) {
		return errSkillChanged
	}
	if err != nil {
		return err
	}
	grants, err := d.skillAudiences(ctx, tx, target, version)
	if err != nil {
		return err
	}
	if !installation || owner != member.owner() {
		for _, audience := range append(grants, change.Audiences...) {
			if audience.AccountID != member.ID {
				return errSkillPublisher
			}
		}
	}
	err = tx.QueryRowContext(ctx, d.bind(`SELECT owner_id,name,content,metadata_json,content_hash FROM `+table+` WHERE id=? AND revision=? AND target_ref=?`),
		change.ID, change.Revision, target).Scan(&author, &name, &content, &metadata, &contentHash)
	if errors.Is(err, sql.ErrNoRows) {
		return errSkillChanged
	}
	if err != nil {
		return err
	}
	// Revalidate the contributor's grant under the same account lock used
	// for publication. A suggestion can outlive a label assignment.
	if author != owner && visibility != "account" {
		mid, valid := positiveWorkspaceID(author)
		if !valid {
			return errSkillNotFound
		}
		contributor := workspaceMembership{ID: member.ID, MembershipID: mid}
		err := tx.QueryRowContext(ctx, d.bind(`SELECT role FROM {members} WHERE id=? AND account_id=? AND active=1`),
			mid, member.ID).Scan(&contributor.Role)
		if errors.Is(err, sql.ErrNoRows) {
			return errSkillNotFound
		}
		if err != nil {
			return err
		}
		_, label, _, err := d.currentRoleLabel(ctx, tx, contributor)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(grants, func(grant skillAudience) bool {
			return grant.AccountID == member.ID && (grant.LabelID == "" || grant.LabelID == label)
		}) {
			return errSkillNotFound
		}
	}
	res, err := tx.ExecContext(ctx, d.bind(`UPDATE `+table+` SET name=?, content=?, metadata_json=?, content_hash=?,
		visibility='user', approved_by=?, approved_at=?, updated_at=?, revision=revision+1
		WHERE id=? AND revision=? AND tier='approved'`), name, content, metadata, contentHash, member.owner(), approvedAt, updated, target, version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errSkillChanged
	}
	res, err = tx.ExecContext(ctx, d.bind(`DELETE FROM `+table+` WHERE id=? AND revision=? AND target_ref=?`), change.ID, change.Revision, target)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errSkillChanged
	}
	return d.replaceAudience(ctx, tx, target, version+1, change.Audiences, updated)
}

// Expose only the kind of audience that made this bot available.
func setBotScope(row map[string]any, grant publicationGrant) {
	if stringMapValue(row, "kind") != artifactKindAgentProfile {
		return
	}
	row["bot_scope"] = "organization"
	if grant.label != "" {
		row["bot_scope"] = "team"
	}
}

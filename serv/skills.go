package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A skill is an artifact kind: a named, reusable instruction a user writes
// for the lead agent ("how we run the weekly churn review"). The lead sees
// each visible skill's name and description and loads its content when a
// request matches. Account installations use a separate publishing operation
// to approve a revision for one or more audiences.

const (
	artifactKindSkill = "skill"

	maxSkillNameBytes        = 64
	maxSkillDescriptionBytes = 200
	maxSkillContentBytes     = 8 * 1024
	maxSkillsPerOwner        = 50
)

var errSkillNotFound = errors.New("skill_not_found")
var errSkillChanged = errors.New("the skill or its audience changed; refresh and try again")

// Skills are a lead feature: only the lead reads them.
func (s *graphjinService) skillsEnabled() bool {
	return s != nil && s.conf() != nil && s.conf().Core.Artifacts.Enabled
}

func (h artifactControlPlane) upsertSkill(ctx context.Context, root core.ManagedMutationRoot, existing map[string]any) (map[string]any, error) {
	s := h.service
	input, err := h.prepareSkillRow(ctx, root, existing)
	if err != nil {
		return nil, err
	}
	if input == nil {
		return artifactProjectionRow(existing, s.identityRoleIsAdmin(ctx)), nil
	}
	revision := int64MapValue(input, "revision")
	rows, err := s.writePublicationArtifact(ctx, existing, input, revision-1)
	if err != nil {
		return nil, err
	}
	s.markArtifactChanged("skill mutation")
	admin := s.identityRoleIsAdmin(ctx)
	if len(rows) != 0 {
		return artifactProjectionRow(rows[0], admin), nil
	}
	return artifactProjectionRow(input, admin), nil
}

// prepareSkillRow applies the same owner, label, size, uniqueness and
// publication rules to a skill saved alone or with a private Blueprint.
// A nil row is an unchanged edit.
func (h artifactControlPlane) prepareSkillRow(ctx context.Context, root core.ManagedMutationRoot, existing map[string]any) (map[string]any, error) {
	s := h.service
	if !s.skillsEnabled() {
		return nil, fmt.Errorf("skills require the artifact store (artifacts.enabled)")
	}
	actorID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("skill write requires user identity")
	}
	if err := s.checkArtifactKindWritable(artifactKindSkill); err != nil {
		return nil, err
	}
	for field := range root.Input {
		switch field {
		case "kind", "name", "description", "content", "tier", "id", "revision":
		default:
			return nil, fmt.Errorf("skill %s is not writable", field)
		}
	}
	if existing != nil {
		if normalizeArtifactKind(stringMapValue(existing, "kind")) != artifactKindSkill {
			return nil, fmt.Errorf("skill update target is not a skill")
		}
		if !s.workspaceRowAllowed(ctx, existing) || (stringMapValue(existing, "owner_id") != actorID &&
			(s.workspaceDirectory != nil || !s.identityRoleIsAdmin(ctx))) {
			return nil, errSkillNotFound
		}
	} else if root.Operation == "update" {
		return nil, errSkillNotFound
	}

	name, description, content, err := skillTextFields(root, existing)
	if err != nil {
		return nil, err
	}
	tier := annotationTierObserved
	changed := name != stringMapValue(existing, "name") || description != skillDescription(existing) || content != stringMapValue(existing, "content")
	if existing != nil {
		tier = normalizeAnnotationTier(stringMapValue(existing, "tier"))
	}
	if _, supplied := root.Input["tier"]; supplied {
		var err error
		if tier, err = parseAnnotationTier(stringInput(root.Input, "tier", "")); err != nil {
			return nil, err
		}
		if tier == annotationTierApproved && s.workspaceDirectory != nil {
			return nil, fmt.Errorf("publishing requires approval through Skills")
		}
	} else if changed {
		tier = annotationTierObserved
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	ownerID := actorID
	accountID := workAccountID(ctx)
	id, createdAt, revision := "", now, int64(1)
	approvedBy, approvedAt := "", ""
	if existing != nil {
		if _, supplied := root.Input["revision"]; supplied && int64MapValue(root.Input, "revision") != int64MapValue(existing, "revision") {
			return nil, errSkillChanged
		}
		if _, supplied := root.Input["tier"]; !supplied && !changed {
			return nil, nil
		}
		ownerID = stringMapValue(existing, "owner_id")
		accountID = stringMapValue(existing, "account_id")
		id = stringMapValue(existing, "id")
		createdAt = stringMapValue(existing, "created_at")
		revision = int64MapValue(existing, "revision") + 1
		approvedBy = stringMapValue(existing, "approved_by")
		approvedAt = stringMapValue(existing, "approved_at")
	} else {
		id = newSkillID()
	}
	if err := s.checkSkillOwnerRules(ctx, ownerID, id, name, existing == nil); err != nil {
		return nil, err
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
	metadata, _ := json.Marshal(map[string]string{"description": description})
	label, scopeErr := activeLabel(ctx)
	if scopeErr != nil {
		return nil, scopeErr
	}
	input := map[string]any{
		"label_scope": label.key,
		"id":          id, "name": name, "kind": artifactKindSkill, "path": "", "source": "database",
		"visibility": visibility, "read_only": false, "account_id": accountID, "owner_id": ownerID,
		"content": content, "content_json": nil, "metadata_json": string(metadata),
		"content_hash": hashString(name + "\x00" + description + "\x00" + content), "status": "approved", "target_ref": "", "tier": tier,
		"task_id": "", "approved_by": approvedBy, "approved_at": approvedAt,
		"revision": revision, "created_at": createdAt, "updated_at": now,
	}
	return input, nil
}

func (s *graphjinService) writePublicationArtifact(ctx context.Context, existing, row map[string]any, expected int64) ([]map[string]any, error) {
	return s.writeVersionedArtifact(ctx, func(ctx context.Context, tx *sql.Tx) ([]map[string]any, error) {
		if existing == nil {
			return s.internalStoreRows(ctx, s.storeQuery("artifacts", artifactStoreFields).Insert(row))
		}
		_, kind, _, _ := s.artifactDB()
		updatedAt := row["updated_at"]
		if kind == "postgres" || kind == "" {
			updatedAt, _ = time.Parse(time.RFC3339Nano, stringMapValue(row, "updated_at"))
		}
		schema := s.conf().Core.EffectiveArtifactsConfig().Schema
		err := storeStatement(kind, schema, skillUpdate).ExecRevision(ctx, tx, row["name"], row["content"], row["metadata_json"],
			row["content_hash"], row["visibility"], row["status"], row["tier"], row["approved_by"], row["approved_at"], updatedAt, row["id"], row["kind"], expected)
		return nil, storeRevisionError(err, errSkillChanged)
	})
}

func newSkillID() string { return artifactKindSkill + ":" + taskRandomHex() }

// Normalize the same text for Skills and for rehearsals. A rehearsal for
// someone else's bot must not query that person's private skill inventory.
func skillTextFields(root core.ManagedMutationRoot, existing map[string]any) (string, string, string, error) {
	name := stringMapValue(existing, "name")
	if _, supplied := root.Input["name"]; supplied || existing == nil {
		name = strings.Join(strings.Fields(stringInput(root.Input, "name", "")), " ")
	}
	description := skillDescription(existing)
	if _, supplied := root.Input["description"]; supplied {
		description = strings.Join(strings.Fields(stringInput(root.Input, "description", "")), " ")
	}
	content := stringMapValue(existing, "content")
	if _, supplied := root.Input["content"]; supplied {
		content = strings.TrimSpace(stringInput(root.Input, "content", ""))
	}
	return name, description, content, validateSkillText(name, description, content)
}

func validateSkillText(name, description, content string) error {
	if name == "" {
		return fmt.Errorf("skill name is required")
	}
	if len(name) > maxSkillNameBytes {
		return fmt.Errorf("skill name exceeds %d bytes", maxSkillNameBytes)
	}
	if description == "" {
		return fmt.Errorf("skill description is required: one line saying when to use it")
	}
	if len(description) > maxSkillDescriptionBytes {
		return fmt.Errorf("skill description exceeds %d bytes", maxSkillDescriptionBytes)
	}
	if content == "" {
		return fmt.Errorf("skill content is required")
	}
	if len(content) > maxSkillContentBytes {
		return fmt.Errorf("skill content exceeds %d bytes", maxSkillContentBytes)
	}
	return nil
}

// checkSkillOwnerRules keeps an owner's skill names unique, since the lead
// loads a skill by name, and caps how many one owner keeps.
func (s *graphjinService) checkSkillOwnerRules(ctx context.Context, ownerID, id, name string, creating bool) error {
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("artifacts", "id name").
		Where(artifactLabelRows(ctx), gql.Eq("kind", "skill"), gql.Eq("owner_id", ownerID)))
	if err != nil {
		return err
	}
	if creating && len(rows) >= maxSkillsPerOwner {
		return fmt.Errorf("skill limit reached: delete a skill before adding another (limit %d)", maxSkillsPerOwner)
	}
	for _, row := range rows {
		if stringMapValue(row, "id") != id && strings.EqualFold(stringMapValue(row, "name"), name) {
			return fmt.Errorf("a skill named %q already exists", name)
		}
	}
	return nil
}

func skillDescription(row map[string]any) string {
	var meta struct {
		Description string `json:"description"`
	}
	if raw := jsonMapString(row, "metadata_json"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
	}
	return meta.Description
}

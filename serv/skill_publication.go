package serv

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const (
	skillRecommended  = "recommended"
	skillDeclined     = "declined"
	maxSkillAudiences = 100
	skillReadScopeVar = "_deeporg_skill_read_scope"
)

var (
	errSkillPublisher = errors.New("this skill requires an authorized administrator")
	errSkillAudience  = errors.New("choose an account or access labels you can publish to")
)

type skillAudience struct {
	AccountID int64  `json:"account_id,string"`
	LabelID   string `json:"label_id,omitempty"`
	Revision  string `json:"access_revision,omitempty"`
}

type skillTargetAccount struct {
	ID      int64              `json:"id,string"`
	Name    string             `json:"name"`
	Version string             `json:"access_revision"`
	Labels  []skillTargetLabel `json:"labels"`
}

type skillTargetLabel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type managedSkill struct {
	ID          string          `json:"id"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Content     string          `json:"content,omitempty"`
	Revision    int64           `json:"revision"`
	Audiences   []skillAudience `json:"audiences"`
}

type skillPublicationChange struct {
	Action    string          `json:"action"`
	ID        string          `json:"id"`
	Revision  int64           `json:"revision"`
	Audiences []skillAudience `json:"audiences"`
	Markdown  string          `json:"markdown"`
}

// System subscriptions preserve verified identity variables for each poll.
// Carry the immutable membership and label through that snapshot so the
// same skill read policy also applies to a buffered subscription read.
type skillReadScope struct {
	member         workspaceMembership
	version, label string
}

func withSkillReadScope(ctx context.Context, member workspaceMembership, scope workspacePolicyScope) context.Context {
	vars := identityVarsFromContext(ctx)
	vars[skillReadScopeVar] = skillReadScope{member: member, version: scope.version, label: scope.label}
	return context.WithValue(ctx, core.IdentityVarsKey, vars)
}

func restoreSkillReadScope(ctx context.Context) context.Context {
	if _, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership); scoped || !core.HasSourceAccessRestriction(ctx) {
		return ctx
	}
	vars, _ := ctx.Value(core.IdentityVarsKey).(map[string]any)
	scope, ok := vars[skillReadScopeVar].(skillReadScope)
	if !ok {
		return ctx
	}
	ctx = context.WithValue(ctx, workspaceContextKey{}, scope.member)
	return context.WithValue(ctx, workspacePolicyKey{}, workspacePolicyScope{version: scope.version, membership: scope.member.owner(), label: scope.label})
}

func (s *graphjinService) visibleSkillPublications(ctx context.Context) (map[string]int64, error) {
	d := s.workspaceDirectory
	member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if d == nil || !ok || !s.skillsEnabled() {
		return nil, nil
	}
	scope := workspaceScope(ctx)
	return storeWithBusyRetry(ctx, d.dbType, func() (map[string]int64, error) {
		rows, err := d.db.QueryContext(ctx, d.bind(`SELECT a.skill_id, a.revision FROM {skillAudiences} a
			JOIN {members} m ON m.account_id=a.account_id
			LEFT JOIN {access} p ON p.account_id=a.account_id
			WHERE m.id=? AND m.account_id=? AND m.active=1 AND m.role=? AND COALESCE(p.version,'0')=?
			AND (a.label_id='' OR a.label_id=?)`), member.MembershipID, member.ID, member.Role, scope.version, scope.label)
		if err != nil {
			return nil, err
		}
		defer rows.Close() //nolint:errcheck
		var visible map[string]int64
		for rows.Next() {
			var id string
			var revision int64
			if err := rows.Scan(&id, &revision); err != nil {
				return nil, err
			}
			if visible == nil {
				visible = make(map[string]int64)
			}
			visible[id] = revision
		}
		return visible, rows.Err()
	})
}

func (s *graphjinService) legacySkillRevisions(ctx context.Context) map[string]int64 {
	rows, err := s.internalStoreAllRows(ctx, "artifacts",
		`where: { kind: { eq: "skill" }, visibility: { eq: "account" }, account_id: { eq: $account } }`,
		"id revision", map[string]any{"account": workAccountID(ctx)})
	if err != nil {
		return nil
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[stringMapValue(row, "id")] = int64MapValue(row, "revision")
	}
	return out
}

func (s *graphjinService) appendSkillPublications(ctx context.Context, base []map[string]any) ([]map[string]any, error) {
	visible, err := s.visibleSkillPublications(ctx)
	if err != nil || len(visible) == 0 {
		return base, err
	}
	for _, row := range base {
		delete(visible, stringMapValue(row, "id"))
	}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(visible)), internalStorePageSize) {
		rows, err := s.internalStoreAllRows(ctx, "artifacts",
			`where: { kind: { eq: "skill" }, tier: { eq: "approved" }, id: { in: $ids } }`,
			artifactStoreFields, map[string]any{"ids": ids})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if visible[stringMapValue(row, "id")] == int64MapValue(row, "revision") {
				// The stored owner and account stay on the source skill. The
				// reader gets an account-scoped projection of the approved revision.
				projected := artifactProjectionRow(row, false)
				account := safeArtifactIdentity(workAccountID(ctx), false)
				projected["visibility"], projected["account_id"], projected["account_ref"] = "account", account, account
				base = append(base, projected)
			}
		}
	}
	return base, nil
}

func (d *workspaceDirectory) skillAudiences(ctx context.Context, db accessQueryer, id string, revision int64) ([]skillAudience, error) {
	return accessRows(ctx, db, d.bind(`SELECT account_id, label_id FROM {skillAudiences}
		WHERE skill_id=? AND revision=? ORDER BY account_id,label_id`), func(row *sql.Rows) (skillAudience, error) {
		var target skillAudience
		err := row.Scan(&target.AccountID, &target.LabelID)
		return target, err
	}, id, revision)
}

func (d *workspaceDirectory) skillTargets(ctx context.Context, account int64, installation bool) ([]skillTargetAccount, error) {
	where, args := " WHERE a.id=?", []any{account}
	if installation {
		where, args = "", nil
	}
	rows, err := d.db.QueryContext(ctx, d.bind(`SELECT a.id,a.name,COALESCE(p.version,'0'),
		COALESCE(l.label_id,''),COALESCE(l.name,'') FROM {accounts} a
		LEFT JOIN {access} p ON p.account_id=a.id
		LEFT JOIN {labels} l ON l.account_id=a.id`+where+` ORDER BY a.name,a.id,l.name,l.label_id`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	targets := []skillTargetAccount{}
	for rows.Next() {
		var target skillTargetAccount
		var label skillTargetLabel
		if err := rows.Scan(&target.ID, &target.Name, &target.Version, &label.ID, &label.Name); err != nil {
			return nil, err
		}
		if len(targets) == 0 || targets[len(targets)-1].ID != target.ID {
			target.Labels = []skillTargetLabel{}
			targets = append(targets, target)
		}
		if label.ID != "" {
			last := &targets[len(targets)-1]
			last.Labels = append(last.Labels, label)
		}
	}
	return targets, rows.Err()
}

type skillManagementView struct {
	CanPublish      bool                 `json:"can_publish"`
	Targets         []skillTargetAccount `json:"targets"`
	Recommendations []managedSkill       `json:"recommendations"`
	Published       []managedSkill       `json:"published"`
}

func (s *graphjinService) skillManagement(ctx context.Context, member workspaceMembership, installation bool) (skillManagementView, error) {
	view := skillManagementView{CanPublish: installation || member.Role == "admin"}
	if !view.CanPublish {
		return view, nil
	}
	d := s.workspaceDirectory
	targets, err := d.skillTargets(ctx, member.ID, installation)
	if err != nil {
		return view, err
	}
	view.Targets = targets
	visible, err := s.visibleSkillPublications(ctx)
	if err != nil {
		return view, err
	}
	rows, err := s.internalStoreAllRows(ctx, "artifacts",
		`where: { kind: { eq: "skill" }, account_id: { eq: $account }, or: [{ status: { eq: "recommended" } }, { tier: { eq: "approved" } }] }`,
		artifactStoreFields, map[string]any{"account": member.account()})
	if err != nil {
		return view, err
	}
	view.Recommendations, view.Published = []managedSkill{}, []managedSkill{}
	for _, row := range rows {
		skill := managedSkill{
			ID: stringMapValue(row, "id"), Name: stringMapValue(row, "name"),
			Description: skillDescription(row), Content: stringMapValue(row, "content"), Revision: int64MapValue(row, "revision"),
		}
		if stringMapValue(row, "status") == skillRecommended {
			_, err := d.grant(ctx, stringMapValue(row, "owner_id"), member.account())
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return view, err
			}
			view.Recommendations = append(view.Recommendations, skill)
			continue
		}
		skill.Audiences, err = d.skillAudiences(ctx, d.db, skill.ID, skill.Revision)
		if err != nil {
			return view, err
		}
		if stringMapValue(row, "visibility") == "account" {
			skill.Audiences = []skillAudience{{AccountID: member.ID}}
		}
		if !installation && slices.ContainsFunc(skill.Audiences, func(a skillAudience) bool { return a.AccountID != member.ID }) {
			continue
		}
		// Reviewers can see a submitted draft. After publication, reviewing
		// authority only grants audience management unless they can read the skill.
		visibleRevision, inAudience := visible[skill.ID]
		if stringMapValue(row, "owner_id") != member.owner() && stringMapValue(row, "visibility") != "account" && (!inAudience || visibleRevision != skill.Revision) {
			skill.Name, skill.Description, skill.Content = "", "", ""
		}
		view.Published = append(view.Published, skill)
	}
	return view, nil
}

func (s *graphjinService) changeSkillPublication(ctx context.Context, member workspaceMembership, installation bool, change skillPublicationChange) error {
	d := s.workspaceDirectory
	if d == nil || member.ID == 0 || member.MembershipID == 0 || change.ID == "" || change.Revision < 1 {
		return errSkillNotFound
	}
	if !s.skillsEnabled() || !core.SourceAccessStillCurrent(ctx) || isAgentCaller(ctx) {
		return errSkillPublisher
	}
	if err := s.checkArtifactKindWritable(artifactKindSkill); err != nil {
		return err
	}
	publisher := installation || member.Role == "admin"
	switch change.Action {
	case "recommend", "withdraw", "unpublish":
	case "publish", "decline":
		if !publisher {
			return errSkillPublisher
		}
	default:
		return errSkillNotFound
	}
	accounts := map[int64]bool{member.ID: true}
	if change.Action == "publish" {
		if len(change.Audiences) == 0 || len(change.Audiences) > maxSkillAudiences {
			return errSkillAudience
		}
		for _, target := range change.Audiences {
			if target.AccountID <= 0 || len(target.LabelID) > 48 || !installation && target.AccountID != member.ID {
				return errSkillAudience
			}
			accounts[target.AccountID] = true
		}
	} else if len(change.Audiences) != 0 {
		return errSkillAudience
	}
	table := d.table("artifacts")
	_, err := storeWithBusyRetry(ctx, d.dbType, func() (struct{}, error) {
		return struct{}{}, storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			for _, id := range slices.Sorted(maps.Keys(accounts)) {
				if err := d.lockMembershipChange(ctx, tx, id, 0); err != nil {
					return err
				}
			}
			header, _, _, err := d.currentRoleLabel(ctx, tx, member)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errSkillPublisher
				}
				return err
			}
			if header.version != workspaceScope(ctx).version {
				return errSkillChanged
			}
			return d.setSkillPublication(ctx, tx, table, member, installation, publisher, change)
		})
	})
	if err != nil {
		return err
	}
	s.markArtifactChanged("skill publication")
	return nil
}

func (d *workspaceDirectory) setSkillPublication(ctx context.Context, tx *sql.Tx, table string, member workspaceMembership, installation, publisher bool, change skillPublicationChange) error {
	var owner, status, tier string
	var revision int64
	err := tx.QueryRowContext(ctx, d.bind(`SELECT owner_id,status,tier,revision FROM `+table+
		` WHERE id=? AND kind='skill' AND account_id=?`), change.ID, member.account()).Scan(&owner, &status, &tier, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return errSkillNotFound
	}
	if err != nil {
		return err
	}
	mine := owner == member.owner()
	if !mine && (!publisher || status != skillRecommended && tier != annotationTierApproved) {
		return errSkillNotFound
	}
	if revision != change.Revision {
		return errSkillChanged
	}
	nextStatus, nextTier, approvedBy, err := skillPublicationState(change.Action, mine, publisher, status, tier, member.owner())
	if err != nil {
		return err
	}
	targets, err := d.skillAudiences(ctx, tx, change.ID, revision)
	if err != nil {
		return err
	}
	if !installation && !mine && slices.ContainsFunc(targets, func(a skillAudience) bool { return a.AccountID != member.ID }) {
		return errSkillPublisher
	}
	if change.Action == "publish" {
		if !mine && status == skillRecommended {
			var active int
			ownerID, valid := positiveWorkspaceID(owner)
			if !valid {
				return errSkillNotFound
			}
			err := tx.QueryRowContext(ctx, d.bind(`SELECT active FROM {members} WHERE id=? AND account_id=? AND active=1`),
				ownerID, member.ID).Scan(&active)
			if errors.Is(err, sql.ErrNoRows) {
				return errSkillNotFound
			}
			if err != nil {
				return err
			}
		}
		if err := d.checkSkillAudiences(ctx, tx, change.Audiences, member.ID, mine && installation); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	approvedAt := ""
	if approvedBy != "" {
		approvedAt = now.Format(time.RFC3339Nano)
	}
	var updatedAt any = now.Format(time.RFC3339Nano)
	if d.dbType == "postgres" || d.dbType == "" {
		updatedAt = now
	}
	result, err := tx.ExecContext(ctx, d.bind(`UPDATE `+table+`
		SET visibility='user',status=?,tier=?,approved_by=?,approved_at=?,revision=revision+1,updated_at=?
		WHERE id=? AND revision=?`), nextStatus, nextTier, approvedBy, approvedAt, updatedAt, change.ID, revision)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return errSkillChanged
	}
	if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {skillAudiences} WHERE skill_id=?`), change.ID); err != nil {
		return err
	}
	for _, target := range change.Audiences {
		if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {skillAudiences} (account_id,label_id,skill_id,revision) VALUES (?,?,?,?)`),
			target.AccountID, target.LabelID, change.ID, revision+1); err != nil {
			return err
		}
	}
	return d.bumpSkillStoreRevision(ctx, tx, updatedAt)
}

func (d *workspaceDirectory) bumpSkillStoreRevision(ctx context.Context, tx *sql.Tx, updatedAt any) error {
	table := d.table("revisions")
	if err := d.insertOnce(ctx, tx, `INSERT INTO `+table+` (domain,revision,updated_at) VALUES ('artifacts',0,?)`, "domain", updatedAt); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, d.bind(`UPDATE `+table+` SET revision=revision+1,updated_at=? WHERE domain='artifacts'`), updatedAt)
	return err
}

func skillPublicationState(action string, mine, publisher bool, status, tier, actor string) (nextStatus, nextTier, approvedBy string, err error) {
	switch action {
	case "recommend":
		if mine && status != skillRecommended && tier == annotationTierObserved {
			return skillRecommended, annotationTierObserved, "", nil
		}
	case "withdraw":
		if mine && status == skillRecommended {
			return "approved", annotationTierObserved, "", nil
		}
	case "decline":
		if publisher && status == skillRecommended {
			return skillDeclined, annotationTierObserved, "", nil
		}
	case "publish":
		if publisher && (mine || status == skillRecommended || tier == annotationTierApproved) {
			return "approved", annotationTierApproved, actor, nil
		}
	case "unpublish":
		if (mine || publisher) && tier == annotationTierApproved {
			return "approved", annotationTierObserved, "", nil
		}
	}
	return "", "", "", errSkillChanged
}

func (d *workspaceDirectory) checkSkillAudiences(ctx context.Context, tx *sql.Tx, targets []skillAudience, origin int64, allowOtherAccounts bool) error {
	seen := make(map[struct {
		account int64
		label   string
	}]bool)
	allMembers := map[int64]bool{}
	for _, target := range targets {
		if target.AccountID != origin && !allowOtherAccounts {
			return errSkillAudience
		}
		key := struct {
			account int64
			label   string
		}{target.AccountID, target.LabelID}
		if seen[key] {
			return errSkillAudience
		}
		seen[key] = true
		if target.LabelID == "" {
			allMembers[target.AccountID] = true
		}
	}
	for _, target := range targets {
		var id int64
		if target.LabelID == "" {
			err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {accounts} WHERE id=?`), target.AccountID).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return errSkillAudience
			}
			if err != nil {
				return err
			}
			continue
		}
		if allMembers[target.AccountID] {
			return errSkillAudience
		}
		err := tx.QueryRowContext(ctx, d.bind(`SELECT l.account_id FROM {labels} l JOIN {access} p ON p.account_id=l.account_id
			WHERE l.account_id=? AND l.label_id=? AND p.version=?`), target.AccountID, target.LabelID, target.Revision).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return errSkillChanged
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *workspaceDirectory) deleteSkill(ctx context.Context, id, owner, account string, expected int64) error {
	_, err := storeWithBusyRetry(ctx, d.dbType, func() (struct{}, error) {
		return struct{}{}, storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, d.bind(`DELETE FROM `+d.table("artifacts")+
				` WHERE id=? AND kind='skill' AND owner_id=? AND account_id=? AND revision=?`), id, owner, account, expected)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return errSkillChanged
			}
			_, err = tx.ExecContext(ctx, d.bind(`DELETE FROM {skillAudiences} WHERE skill_id=?`), id)
			return err
		})
	})
	return err
}

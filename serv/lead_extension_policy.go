package serv

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
)

// The definition chooses a single credential owner. The caller's membership
// stays on extensionStore for permission checks and OAuth continuations.
// Never fall back to a different owner's credentials.
func (v extensionView) grantOwner(ctx context.Context, st extensionStore) string {
	switch v.CredentialScope {
	case "installation":
		if v.Scope == "installation" {
			return hashString("mcp/installation")
		}
	case "account":
		if !st.setup && v.Scope != "personal" && workAccountID(ctx) != "" {
			return hashString("mcp/account/" + workAccountID(ctx))
		}
	case "", "personal":
		if !st.setup {
			return st.owner
		}
	}
	return ""
}

func (v extensionView) canConnect(ctx context.Context, st extensionStore, editable []string) bool {
	if v.grantOwner(ctx, st) == "" {
		return false
	}
	switch v.CredentialScope {
	case "installation":
		return st.setup && slices.Contains(editable, "installation")
	case "account":
		return slices.Contains(editable, "account")
	default:
		return v.allows(workspaceScope(ctx).label)
	}
}

func (v extensionView) allows(label string) bool {
	return v.Audience == "" || v.Audience == "labels" && label != "" && slices.Contains(v.LabelIDs, label)
}

// The shared publication table removes grants when a label is deleted.
// Keep the restriction on the definition even if the last grant disappears.
func (v extensionView) audienceRevision() int64 {
	n, _ := strconv.ParseInt(hashString(v.Version)[:15], 16, 64)
	return n
}

func (st extensionStore) readAudience(ctx context.Context, db accessQueryer, account string, v *extensionView) error {
	if v.Audience == "" {
		return nil
	}
	if v.Scope != "account" || v.Audience != "labels" || st.directory == nil {
		return errSkillAudience
	}
	grants, err := st.directory.skillAudiences(ctx, db, v.ID, v.audienceRevision())
	if err != nil {
		return err
	}
	for _, g := range grants {
		if strconv.FormatInt(g.AccountID, 10) == account && g.LabelID != "" {
			v.LabelIDs = append(v.LabelIDs, g.LabelID)
		}
	}
	return nil
}

// Only an account manager chooses labels, including when accepting a
// member's recommendation. Updates that omit the audience preserve it.
func (v *extensionView) setPolicy(in extensionCommand) error {
	if in.WriteMode != "" {
		if v.Kind != "mcp" || v.Scope == "personal" || (in.WriteMode != "approval" && in.WriteMode != "read") {
			return errSkillAudience
		}
		v.WriteMode = in.WriteMode
		if v.WriteMode == "read" {
			v.WriteMode = ""
		}
	}
	if in.CredentialScope != "" {
		v.CredentialScope = in.CredentialScope
	}
	if v.CredentialScope == "personal" {
		v.CredentialScope = ""
	}
	if v.CredentialScope != "" && (v.Kind != "mcp" || v.Scope == "personal" ||
		(v.CredentialScope != "account" && !(v.CredentialScope == "installation" && v.Scope == "installation"))) {
		return errSkillAudience
	}
	switch in.Audience {
	case "labels":
		if v.Scope != "account" || len(in.LabelIDs) == 0 || len(in.LabelIDs) > maxSkillAudiences || in.AccessRevision == "" {
			return errSkillAudience
		}
		v.Audience = "labels"
		v.LabelIDs = slices.Clone(in.LabelIDs)
		slices.Sort(v.LabelIDs)
	case "all", "":
		if len(in.LabelIDs) > 0 {
			return errSkillAudience
		}
		if in.Audience == "all" {
			v.Audience = ""
			v.LabelIDs = nil
		}
	default:
		return errSkillAudience
	}
	return nil
}

func (st extensionStore) writeAudience(ctx context.Context, tx *sql.Tx, v extensionView, accessRevision string) error {
	if err := st.checkBotPins(ctx, tx, v); err != nil {
		return err
	}
	if v.Scope != "account" {
		return nil
	}
	if st.directory == nil {
		if v.Audience != "" {
			return errSkillAudience
		}
		return nil
	}
	if _, err := st.stmt(privateRemoveAudience).Exec(ctx, tx, v.ID); err != nil {
		return err
	}
	if v.Audience == "" {
		return nil
	}
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || v.Audience != "labels" || len(v.LabelIDs) == 0 || accessRevision != workspaceScope(ctx).version {
		return errSkillChanged
	}
	var targets []skillAudience
	for _, id := range v.LabelIDs {
		if id == "" || len(id) > 48 {
			return errSkillAudience
		}
		targets = append(targets, skillAudience{AccountID: m.ID, LabelID: id, Revision: accessRevision})
	}
	if err := st.directory.checkSkillAudiences(ctx, tx, targets, m.ID, false); err != nil {
		return err
	}
	for _, a := range targets {
		if _, err := st.stmt(privateInsertAudience).Exec(ctx, tx, a.AccountID, a.LabelID, v.ID, v.audienceRevision()); err != nil {
			return err
		}
	}
	return nil
}

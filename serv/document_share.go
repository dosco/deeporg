package serv

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only the owner can change the audience. Grants identify membership
// instances, never logins. A report grant pins one capture, a live grant
// starts at the reviewed revision and excludes the owner's saved reports.
const (
	docOwner  = "owner"
	docViewer = "viewer"
	docEditor = "editor"
	docReport = "report"
)

type documentAccess struct {
	Collaborative                  bool   `json:"collaborative,omitempty"`
	Role                           string `json:"role"`
	From                           int64  `json:"from_revision"`
	Grant                          string `json:"grant,omitempty"`
	owner, scope, version, capture string
}

func (a documentAccess) editable() bool { return a.Role == docOwner || a.Role == docEditor }

type documentShareChange struct {
	Version   string `json:"version"`
	Recipient string `json:"recipient,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Grant     string `json:"grant,omitempty"`
}
type documentRecipient struct {
	Member   string `json:"member"`
	Grant    string `json:"grant"`
	Mode     string `json:"mode"`
	Revision int64  `json:"revision"`
	Capture  string `json:"capture,omitempty"`
}
type documentAudience struct {
	Version    string              `json:"version"`
	Recipients []documentRecipient `json:"recipients"`
}

const documentGrantFields = "id document_id member_id grant_id owner_id account_id access_mode revision capture_id config_version"

// Load the account-bound head before resolving any content. Never use
// owner authority to execute a recipient's query, action or preview.
func (s *graphjinService) documentAccessFor(ctx context.Context, ns, id string) (documentAccess, int64, error) {
	var none documentAccess
	if !s.documentAllowed(ctx, systemActionRead) || id == "" {
		return none, 0, errDocumentAccess
	}
	account := workAccountID(ctx)
	who, _ := artifactUserID(ctx)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("documents", "id owner_id revision scope_key access_version").Where(gql.Eq("id", id), gql.Eq("account_id", account)).Limit(1))
	if err != nil || len(rows) != 1 || stringMapValue(rows[0], "id") != id {
		return none, 0, errDocumentAccess
	}
	h := rows[0]
	a := documentAccess{Role: docOwner, From: 1, owner: stringMapValue(h, "owner_id"), scope: stringMapValue(h, "scope_key"), version: stringMapValue(h, "access_version")}
	head := int64MapValue(h, "revision")
	a.Collaborative = a.version != ""
	if a.owner == who {
		if a.scope != s.documentScope(ctx, ns) {
			return none, 0, errDocumentAccess
		}
		return a, head, nil
	}
	rows, err = s.internalStoreRows(ctx, s.storeQuery("document_shares", documentGrantFields).Where(gql.Eq("id", documentHash(id, who)), gql.Eq("document_id", id), gql.Eq("account_id", account), gql.Eq("owner_id", a.owner), gql.Eq("member_id", who)).Limit(1))
	if err != nil || len(rows) != 1 {
		return none, 0, errDocumentAccess
	}
	g := rows[0]
	a.From, a.Role, a.Grant, a.capture = int64MapValue(g, "revision"), stringMapValue(g, "access_mode"), stringMapValue(g, "grant_id"), stringMapValue(g, "capture_id")
	if a.Grant == "" || a.From <= 0 || a.From > head || stringMapValue(g, "config_version") != s.conf().storeVersion {
		return none, 0, errDocumentAccess
	}
	switch a.Role {
	case docViewer, docEditor:
		if a.capture != "" {
			return none, 0, errDocumentAccess
		}
	case docReport:
		if a.capture == "" {
			return none, 0, errDocumentAccess
		}
		a.Collaborative = false
		head = a.From
	default:
		return none, 0, errDocumentAccess
	}
	return a, head, nil
}

// Evidence is cumulative across edits. Removing a table does not declassify
// notes or cells that could have been derived from the previous revision.
func documentDependenciesForSave(previous []core.AuditFragment, reads []core.AuditFragment) ([]core.AuditFragment, error) {
	var set shareRequirements
	for _, f := range slices.Concat(previous, reads) {
		if err := set.add(f); err != nil {
			return nil, err
		}
	}
	return set.fragments, nil
}

func (s *graphjinService) documentShareAllowed(owner, viewer context.Context, ns string, v documentView, publish bool) bool {
	if owner.Err() != nil || viewer.Err() != nil || !shareScopesCurrent(owner, viewer) ||
		!s.documentAllowed(owner, systemActionUpdate) || !s.documentAllowed(viewer, systemActionRead) ||
		s.documentScope(owner, ns) != v.Access.scope ||
		!s.gj().CanReadSharedAudit(owner, v.dependencies, publish) || !s.gj().CanReadSharedAudit(viewer, v.dependencies, false) {
		return false
	}
	for _, b := range v.Document.Blocks {
		if b.Form == nil {
			continue
		}
		for _, caller := range []context.Context{owner, viewer} {
			schema, err := s.gj().GetTableSchemaFor(caller, s.gj().DefaultDatabase(), b.Form.Table)
			if err != nil || schema == nil || schema.Blocked || schema.Name != b.Form.Table {
				return false
			}
			for _, f := range b.Form.Fields {
				found := false
				for _, c := range schema.Columns {
					if f.Column == c.Name {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
		}
	}
	return shareScopesCurrent(owner, viewer)
}

func (s *graphjinService) documentAudience(ctx context.Context, id, owner, version string) (documentAudience, error) {
	out := documentAudience{Version: version, Recipients: []documentRecipient{}}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_shares", documentGrantFields).Where(workOwnerScope(ctx, owner), gql.Eq("document_id", id)).OrderBy(gql.Asc("member_id")).Limit(maxRoutineRecipients+1))
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Recipients = append(out.Recipients, documentRecipient{stringMapValue(r, "member_id"), stringMapValue(r, "grant_id"), stringMapValue(r, "access_mode"), int64MapValue(r, "revision"), stringMapValue(r, "capture_id")})
	}
	return out, nil
}

var changeDocumentAccess = mustStoreDocument(gql.From(docCols).
	Where(docCols.ID.EqParam("v2"), docCols.AccountID.EqParam("v3"), docCols.OwnerID.EqParam("v4"), docCols.ScopeKey.EqParam("v5"), docCols.Revision.EqParam("v6"), docCols.AccessVersion.EqParam("v7")).
	Update(storeBindings(docCols.AccessVersion)).Returning("affected_rows"))

func (s *graphjinService) manageDocumentShares(ctx context.Context, ns string, c documentCommand) (documentAudience, error) {
	var empty documentAudience
	if isAgentCaller(ctx) || !s.documentAllowed(ctx, systemActionUpdate) || c.Patch != nil || len(c.Definitions) > 0 || c.Submission != nil || c.Page != nil || c.Inputs != nil || c.Period != nil {
		return empty, errDocumentAccess
	}
	a, head, err := s.documentAccessFor(ctx, ns, c.ID)
	if err != nil || a.Role != docOwner {
		return empty, errDocumentAccess
	}
	list, err := s.documentAudience(ctx, c.ID, a.owner, a.version)
	if err != nil || c.Action == "access" {
		return list, err
	}
	ch := c.Sharing
	if ch == nil || ch.Version != a.version {
		return empty, errDocumentConflict
	}
	var member string
	var viewer context.Context
	switch c.Action {
	case "revoke":
		for _, r := range list.Recipients {
			if r.Grant == ch.Grant {
				member = r.Member
			}
		}
		if member == "" {
			return empty, errDocumentConflict
		}
	case "share":
		if ch.Mode != docViewer && ch.Mode != docEditor && ch.Mode != docReport || (ch.Mode == docReport) != (c.Capture != "") {
			return empty, errShareRecipient
		}
		if c.Revision < 1 || ch.Mode != docReport && c.Revision != head {
			return empty, errDocumentConflict
		}
		v, err := s.loadDocument(ctx, ns, c.DocumentRef)
		if err != nil {
			return empty, errDocumentAccess
		}
		if ch.Mode == docReport {
			if _, err = s.openCapture(ctx, v, c.Capture); err != nil {
				return empty, errDocumentAccess
			}
		}
		member = strings.TrimSpace(ch.Recipient)
		if _, ok := positiveWorkspaceID(member); !ok {
			email := normalizeEmail(member)
			if !validAccountEmail(email) {
				return empty, errShareRecipient
			}
			_, member, _, err = s.localRecipient(ctx, email)
			if err != nil {
				return empty, errShareRecipient
			}
		}
		if member == a.owner || member == "" {
			return empty, errShareRecipient
		}
		if _, err = s.workspaceDirectory.grant(ctx, member, workAccountID(ctx)); err != nil {
			return empty, errShareRecipient
		}
		viewer = s.ownerContext(ctx, member, accountRoleUser, workAccountID(ctx))
		if !s.documentShareAllowed(ctx, viewer, ns, v, true) || ch.Mode == docEditor && !s.documentAllowed(viewer, systemActionUpdate) {
			return empty, errShareRecipient
		}
		if len(list.Recipients) >= maxRoutineRecipients && !slices.ContainsFunc(list.Recipients, func(r documentRecipient) bool { return r.Member == member }) {
			return empty, errShareSize
		}
	default:
		return empty, errDocumentAccess
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return empty, errDocumentAccess
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	version := taskRandomHex()
	account := workAccountID(ctx)
	id := documentHash(c.ID, member)
	if !core.SourceAccessStillCurrent(ctx) || viewer != nil && !shareScopesCurrent(ctx, viewer) {
		return empty, errDocumentAccess
	}
	err = storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
		ctx := withStoreTx(ctx, tx)
		res, err := storeStatement(kind, schema, changeDocumentAccess).Exec(ctx, tx, version, c.ID, account, a.owner, a.scope, head, a.version)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errDocumentConflict
		}
		if _, err = s.internalStoreRows(ctx, s.storeQuery("document_shares", "id").Where(gql.Eq("id", id), workOwnerScope(ctx, a.owner), gql.Eq("document_id", c.ID)).Delete()); err != nil {
			return err
		}
		if c.Action == "revoke" {
			return nil
		}
		return s.insertStoreRow(ctx, "document_shares", map[string]any{"id": id, "account_id": account, "owner_id": a.owner, "document_id": c.ID, "member_id": member, "grant_id": taskRandomHex(), "access_mode": ch.Mode, "config_version": s.conf().storeVersion, "revision": c.Revision, "capture_id": c.Capture})
	})
	if err != nil {
		return empty, err
	}
	s.documentRooms.changed(documentRoomKey{account, ns, c.ID})
	return s.documentAudience(ctx, c.ID, a.owner, version)
}

type documentStatus struct {
	Head   int64          `json:"head"`
	Access documentAccess `json:"access"`
}

// Bind each buffered HTTP response to the grant that authorized its content.
// A replacement grant for the same membership must not release an old page.
type documentReadGuardKey struct{}
type documentReadGuard map[string]documentReadGrant

type documentReadGrant struct {
	grant string
	owner context.Context
}

func (g *documentReadGuard) current(ctx context.Context, s *graphjinService, ns string) bool {
	for id, grant := range *g {
		a, _, err := s.documentAccessFor(ctx, ns, id)
		if err != nil || a.Grant != grant.grant || !shareScopesCurrent(grant.owner, ctx) {
			return false
		}
	}
	return true
}

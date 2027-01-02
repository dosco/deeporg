package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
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
	NoChatEdit                                      []string `json:"no_chat_edit,omitempty"`
	PrivateOnly                                     bool     `json:"private_only,omitempty"`
	Limited                                         bool     `json:"limited,omitempty"`
	Visibility                                      string   `json:"visibility,omitempty"`
	sections                                        *documentSectionGrant
	Collaborative                                   bool   `json:"collaborative,omitempty"`
	Role                                            string `json:"role"`
	From                                            int64  `json:"from_revision"`
	Grant                                           string `json:"grant,omitempty"`
	owner, scope, version, capture, scheduleVersion string
}

func (a documentAccess) editable() bool { return a.Role == docOwner || a.Role == docEditor }

type documentShareChange struct {
	Sections    []string `json:"sections,omitempty"`
	SharedTitle string   `json:"shared_title,omitempty"`
	Version     string   `json:"version"`
	Recipient   string   `json:"recipient,omitempty"`
	Mode        string   `json:"mode,omitempty"`
	Grant       string   `json:"grant,omitempty"`
}
type documentRecipient struct {
	Sections    []string `json:"sections,omitempty"`
	SharedTitle string   `json:"shared_title,omitempty"`
	Member      string   `json:"member"`
	Grant       string   `json:"grant"`
	Mode        string   `json:"mode"`
	Revision    int64    `json:"revision"`
	Capture     string   `json:"capture,omitempty"`
}
type documentAudience struct {
	Preview            *documentRecipient  `json:"preview,omitempty"`
	Version            string              `json:"version"`
	Recipients         []documentRecipient `json:"recipients"`
	CanPreviewSections bool                `json:"can_preview_sections,omitempty"`
}

const documentGrantFields = "id document_id member_id grant_id owner_id account_id access_mode revision capture_id config_version section_access"

// Load the account-bound head before resolving any content. Never use
// owner authority to execute a recipient's query, action or preview.
func (s *graphjinService) documentAccessFor(ctx context.Context, ns, id string) (documentAccess, int64, error) {
	var none documentAccess
	if !s.documentAllowed(ctx, systemActionRead) || id == "" {
		return none, 0, errDocumentAccess
	}
	account := workAccountID(ctx)
	who, _ := artifactUserID(ctx)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("documents", "id owner_id revision scope_key access_version schedule_version").Where(gql.Eq("id", id), gql.Eq("account_id", account)).Limit(1))
	if err != nil || len(rows) != 1 || stringMapValue(rows[0], "id") != id {
		return none, 0, errDocumentAccess
	}
	h := rows[0]
	a := documentAccess{Role: docOwner, From: 1, owner: stringMapValue(h, "owner_id"), scope: stringMapValue(h, "scope_key"), version: stringMapValue(h, "access_version"), scheduleVersion: stringMapValue(h, "schedule_version")}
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
	// An older server must reject a section grant, even when the reader
	// could otherwise open the entire document.
	if strings.HasPrefix(a.Role, "sections_") {
		a.Role = strings.TrimPrefix(a.Role, "sections_")
		if (a.Role != docViewer && a.Role != docEditor) || json.Unmarshal([]byte(stringMapValue(g, "section_access")), &a.sections) != nil || a.sections == nil || len(a.sections.Blocks) == 0 {
			return none, 0, errDocumentAccess
		}
	} else if stringMapValue(g, "section_access") != "" {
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

// Validate the owner's complete evidence before considering a narrower
// projection. The returned check belongs to this reader and request only.
// An invalid owner is different from a reader who can see just a subset.
func (s *graphjinService) documentReader(owner, viewer context.Context, ns string, v documentView, publish bool) (collaborationAccess, bool) {
	if v.Access.PrivateOnly || !s.documentAllowed(owner, systemActionUpdate) ||
		!s.documentAllowed(viewer, systemActionRead) || s.documentScope(owner, ns) != v.Access.scope ||
		!s.collaborationSnapshot(owner, owner, publish).allows(v.dependencies) {
		return collaborationAccess{}, false
	}
	reader := s.collaborationSnapshot(owner, viewer, false)
	if !reader.allows(nil) {
		return collaborationAccess{}, false
	}
	whole := reader.allows(v.dependencies)
	for _, b := range v.Document.Blocks {
		if b.Plan != nil && whole {
			whole = s.documentPlanVisible(owner, ns, b.Plan) && s.documentPlanVisible(viewer, ns, b.Plan)
		}
		if b.Form == nil {
			continue
		}
		if !s.documentFormVisible(owner, b) {
			return collaborationAccess{}, false
		}
		whole = whole && s.documentFormVisible(viewer, b)
	}
	return reader, whole
}

func (s *graphjinService) documentShareAllowed(owner, viewer context.Context, ns string, v documentView, publish bool) bool {
	reader, whole := s.documentReader(owner, viewer, ns, v, publish)
	return whole && reader.current()
}

func (s *graphjinService) documentFormVisible(ctx context.Context, b gjagent.DocumentBlock) bool {
	schema, err := s.gj().GetTableSchemaFor(ctx, s.gj().DefaultDatabase(), b.Form.Table)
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
	return true
}

func (s *graphjinService) documentAudience(ctx context.Context, id, owner, version string) (documentAudience, error) {
	out := documentAudience{Version: version, Recipients: []documentRecipient{}, CanPreviewSections: s.conf().PermissionWorkflows.ReportSections}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_shares", documentGrantFields).Where(workOwnerScope(ctx, owner), gql.Eq("document_id", id)).OrderBy(gql.Asc("member_id")).Limit(maxCollaborators))
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		item := documentRecipient{Member: stringMapValue(r, "member_id"), Grant: stringMapValue(r, "grant_id"), Mode: stringMapValue(r, "access_mode"), Revision: int64MapValue(r, "revision"), Capture: stringMapValue(r, "capture_id")}
		if strings.HasPrefix(item.Mode, "sections_") {
			var policy documentSectionGrant
			if json.Unmarshal([]byte(stringMapValue(r, "section_access")), &policy) != nil {
				return out, errDocumentAccess
			}
			item.Mode = strings.TrimPrefix(item.Mode, "sections_")
			item.SharedTitle = policy.Title
			for id := range policy.Blocks {
				item.Sections = append(item.Sections, id)
			}
			slices.Sort(item.Sections)
		}
		out.Recipients = append(out.Recipients, item)
	}
	return out, nil
}

var changeDocumentAccess = mustStoreDocument(gql.From(docCols).
	Where(docCols.ID.EqParam("v2"), docCols.AccountID.EqParam("v3"), docCols.OwnerID.EqParam("v4"), docCols.ScopeKey.EqParam("v5"), docCols.Revision.EqParam("v6"), docCols.AccessVersion.EqParam("v7"), docCols.Archived.EqParam("v8")).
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
	mode, sectionAccess := ch.Mode, ""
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
	case "share", "preview_share":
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
		if v.Access.PrivateOnly {
			return empty, errDocumentPrivate
		}
		if ch.Mode == docReport {
			if _, err = s.openCapture(ctx, v, c.Capture); err != nil {
				return empty, errDocumentAccess
			}
		}
		member, viewer, err = s.documentRecipient(ctx, ch.Recipient, a.owner)
		if err != nil {
			return empty, err
		}
		if ch.Mode == docEditor && !s.documentAllowed(viewer, systemActionUpdate) {
			return empty, errShareRecipient
		}
		if ch.Mode == docReport {
			if c.Action == "preview_share" || ch.Sections != nil || ch.SharedTitle != "" || !s.documentShareAllowed(ctx, viewer, ns, v, true) {
				return empty, errShareRecipient
			}
		} else {
			policy, err := reviewedDocumentSections(v, ch)
			if err != nil {
				return empty, err
			}
			v.Access.sections = policy
			visible, err := s.visibleDocument(ctx, viewer, ns, v, true)
			if err != nil {
				return empty, errShareRecipient
			}
			if c.Action == "preview_share" {
				preview := &documentRecipient{Member: member, Mode: mode, Revision: head, SharedTitle: visible.Document.Title}
				for _, b := range visible.Document.Blocks {
					preview.Sections = append(preview.Sections, b.ID)
				}
				list.Preview = preview
				return list, nil
			}
			if policy != nil {
				mode, sectionAccess = "sections_"+mode, jsonText(policy)
			}
		}
		if len(list.Recipients) >= maxCollaborators-1 && !slices.ContainsFunc(list.Recipients, func(r documentRecipient) bool { return r.Member == member }) {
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
		ctx := withAccessTx(withStoreTx(ctx, tx), db, tx)
		if !core.SourceAccessStillCurrent(ctx) || viewer != nil && !shareScopesCurrent(ctx, withAccessTx(viewer, db, tx)) {
			return errDocumentAccess
		}
		err := storeStatement(kind, schema, changeDocumentAccess).ExecRevision(ctx, tx,
			version, c.ID, account, a.owner, a.scope, head, a.version, false)
		if errors.Is(err, core.ErrRevisionConflict) {
			return errDocumentConflict
		}
		if err != nil {
			return err
		}
		if _, err = s.internalStoreRows(ctx, s.storeQuery("document_shares", "id").Where(gql.Eq("id", id), workOwnerScope(ctx, a.owner), gql.Eq("document_id", c.ID)).Delete()); err != nil {
			return err
		}
		if c.Action == "revoke" {
			return nil
		}
		return s.insertStoreRow(ctx, "document_shares", map[string]any{"id": id, "account_id": account, "owner_id": a.owner, "document_id": c.ID, "member_id": member, "grant_id": taskRandomHex(), "access_mode": mode, "section_access": sectionAccess, "config_version": s.conf().storeVersion, "revision": c.Revision, "capture_id": c.Capture})
	})
	if err != nil {
		return empty, err
	}
	s.documentRooms.audienceChanged(documentRoomKey{account, ns, c.ID})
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
	grant      string
	owner      context.Context
	ownerGrant workspaceGrant
}

func (g documentReadGrant) current(ctx context.Context, a documentAccess) bool {
	if a.Role == docOwner {
		return g.grant == "" && core.SourceAccessStillCurrent(ctx)
	}
	return g.owner != nil && g.grant == a.Grant && shareScopesCurrent(g.owner, ctx)
}

func (g *documentReadGuard) current(ctx context.Context, s *graphjinService, ns string) bool {
	for id, grant := range *g {
		a, _, err := s.documentAccessFor(ctx, ns, id)
		if err != nil || !grant.current(ctx, a) {
			return false
		}
	}
	return true
}

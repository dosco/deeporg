package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var docCols = storecols.Documents
var advanceDocument = mustStoreDocument(gql.From(docCols).
	Where(docCols.ID.EqParam("v3"), docCols.Revision.EqParam("v4"), docCols.AccountID.EqParam("v5"), docCols.OwnerID.EqParam("v6"), docCols.ScopeKey.EqParam("v7"), docCols.AccessVersion.EqParam("v8"), docCols.Archived.EqParam("v9")).
	Update(storeBindings(docCols.Revision, docCols.UpdatedAt)).Returning("affected_rows"))

type documentSummary struct {
	gjagent.DocumentRef
	Title      string `json:"title"`
	Updated    string `json:"updated_at,omitempty"`
	Blocks     int    `json:"blocks,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Maintained bool   `json:"maintained,omitempty"`
	Role       string `json:"role,omitempty"`
	Capture    string `json:"capture,omitempty"`
}

func summarizeDocument(v documentView, role string) documentSummary {
	item := documentSummary{DocumentRef: v.Document.DocumentRef, Title: v.Document.Title, Role: role, Capture: v.Access.capture, Kind: "document", Blocks: len(v.Document.Blocks), Maintained: role == docOwner && v.maintenance != nil}
	for _, b := range v.Document.Blocks {
		switch b.Kind {
		case "form", "spreadsheet", "records":
			item.Kind = b.Kind
			return item
		case "metric", "chart", "table":
			item.Kind = "report"
		}
	}
	return item
}
func (s *graphjinService) documentHeads(ctx context.Context, ns string) ([]map[string]any, error) {
	if !s.documentAllowed(ctx, systemActionRead) {
		return nil, errDocumentAccess
	}
	owner, _ := artifactUserID(ctx)
	pred := []gql.Predicate{workOwnerScope(ctx, owner), gql.Eq("scope_key", s.documentScope(ctx, ns))}
	return s.internalStoreRows(ctx, s.storeQuery("documents", "id revision updated_at").Where(pred...).OrderBy(gql.Desc("updated_at"), gql.Desc("id")).Limit(50))
}

func documentRevisionKey(id string, rev int64) string { return fmt.Sprintf("%s-%d", id, rev) }

func (s *graphjinService) listDocuments(ctx context.Context, ns string) ([]documentSummary, error) {
	heads, err := s.documentHeads(ctx, ns)
	if err != nil {
		return nil, err
	}
	out, err := s.summarizeHeads(ctx, heads)
	if err != nil {
		return nil, err
	}
	return s.appendSharedDocuments(ctx, ns, out)
}

func (s *graphjinService) summarizeHeads(ctx context.Context, heads []map[string]any) ([]documentSummary, error) {
	out := []documentSummary{}
	if len(heads) == 0 {
		return out, nil
	}
	// Resolve the page in one batch. Never put private titles on the head.
	keys := make([]string, len(heads))
	for i, row := range heads {
		keys[i] = documentRevisionKey(stringMapValue(row, "id"), int64MapValue(row, "revision"))
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_revisions", "id body evidence dependencies").Where(gql.In("id", keys)).Limit(len(keys)))
	if err != nil {
		return nil, err
	}
	byID := make(map[string]documentSummary, len(rows))
	for _, row := range rows {
		v, err := s.decodeDocumentRevision(ctx, row)
		if err == nil {
			byID[stringMapValue(row, "id")] = summarizeDocument(v, docOwner)
		}
	}
	for i, key := range keys {
		if summary, ok := byID[key]; ok {
			summary.Updated = stringMapValue(heads[i], "updated_at")
			out = append(out, summary)
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errDocumentAccess
	}
	return out, nil
}

func (s *graphjinService) appendSharedDocuments(ctx context.Context, ns string, out []documentSummary) ([]documentSummary, error) {
	who, _ := artifactUserID(ctx)
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_shares", "document_id grant_id").Where(gql.Eq("account_id", workAccountID(ctx)), gql.Eq("member_id", who)).OrderBy(gql.Desc("created_at"), gql.Desc("id")).Limit(50))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		v, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: stringMapValue(row, "document_id")})
		if err != nil || v.Access.Grant != stringMapValue(row, "grant_id") {
			continue
		}
		out = append(out, summarizeDocument(v, v.Access.Role))
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errDocumentAccess
	}
	return out, nil
}

// Only called after resolving an authorized head. A revision's title and prose
// require the same current grants as its frozen rows.
func (s *graphjinService) decodeDocumentBody(ctx context.Context, row map[string]any) (documentView, error) {
	var stored storedDocumentRevision
	if json.Unmarshal([]byte(stringMapValue(row, "body")), &stored) != nil {
		return documentView{}, errDocumentAccess
	}
	v := documentView{Document: stored.WorkDocument, Access: documentAccess{PrivateOnly: !stored.SharingVerified}, sections: stored.Sections, maintenance: stored.Maintenance, checkpoint: stored.Checkpoint}
	for _, block := range v.Document.Blocks {
		if m := v.sections[block.ID]; m.Since < 1 || m.Since > v.Document.Revision {
			v.Access.PrivateOnly = true
			break
		}
	}
	if documentRevisionKey(v.Document.ID, v.Document.Revision) != stringMapValue(row, "id") ||
		json.Unmarshal([]byte(stringMapValue(row, "evidence")), &v.evidence) != nil ||
		!s.checkDocumentEvidence(ctx, v.Document, v.evidence) {
		return documentView{}, errDocumentAccess
	}
	return v, nil
}

// Revisions from before sharing kept evidence only for their own definitions.
// Fold that history in bounded pages. A missing or unreadable ancestor must
// never turn a derived note into a document with no source requirements.
func (s *graphjinService) legacyDocumentDependencies(ctx context.Context, v documentView) ([]core.AuditFragment, error) {
	var deps shareRequirements
	id := v.Document.ID
	for next := int64(1); next < v.Document.Revision; {
		rows, err := s.internalStoreRows(ctx, s.storeQuery("document_revisions", "id body evidence").
			Where(gql.Eq("document_id", id), gql.Gte("revision", next), gql.Lt("revision", v.Document.Revision)).
			OrderBy(gql.Asc("revision")).Limit(16))
		if err != nil || len(rows) == 0 {
			return nil, errDocumentAccess
		}
		for _, row := range rows {
			prev, err := s.decodeDocumentBody(ctx, row)
			if err != nil || prev.Document.ID != id || prev.Document.Revision != next {
				return nil, errDocumentAccess
			}
			for _, f := range prev.evidence {
				if err := deps.add(f); err != nil {
					return nil, errDocumentAccess
				}
			}
			next++
		}
	}
	return documentDependenciesForSave(deps.fragments, v.evidence)
}

func (s *graphjinService) decodeDocumentRevision(ctx context.Context, row map[string]any) (documentView, error) {
	v, err := s.decodeDocumentBody(ctx, row)
	if err != nil {
		return documentView{}, err
	}
	if raw := stringMapValue(row, "dependencies"); raw != "" {
		err = json.Unmarshal([]byte(raw), &v.dependencies)
	} else {
		// Reconstruct enough evidence to check the owner's access. Historical
		// definitions alone cannot account for reads used only in bot prose.
		v.Access.PrivateOnly = true
		v.dependencies, err = s.legacyDocumentDependencies(ctx, v)
	}
	if err != nil || len(v.dependencies) == 0 && len(v.evidence) != 0 ||
		len(v.dependencies) > 0 && !s.gj().CanReadSharedAudit(ctx, v.dependencies, false) {
		return documentView{}, errDocumentAccess
	}
	return v, nil
}

func (s *graphjinService) documentRevision(ctx context.Context, id string, rev int64) (documentView, error) {
	return s.documentRevisionFor(ctx, id, rev, ctx)
}

func (s *graphjinService) documentRevisionFor(ctx context.Context, id string, rev int64, reader context.Context) (documentView, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_revisions", "id body evidence dependencies author_id thread_id run_id created_at").
		Where(gql.Eq("document_id", id), gql.Eq("revision", rev)).Limit(1))
	if err != nil {
		return documentView{}, err
	}
	if len(rows) != 1 {
		return documentView{}, errDocumentAccess
	}
	v, err := s.decodeDocumentRevision(ctx, rows[0])
	if err != nil || v.Document.ID != id || v.Document.Revision != rev {
		return documentView{}, errDocumentAccess
	}
	author := stringMapValue(rows[0], "author_id")
	v.Origin = &documentOrigin{Author: author, CreatedAt: stringMapValue(rows[0], "created_at")}
	if who, _ := artifactUserID(reader); who == author {
		v.Origin.Thread = stringMapValue(rows[0], "thread_id")
		v.Origin.Run = stringMapValue(rows[0], "run_id")
	}
	return v, nil
}

func (s *graphjinService) loadDocument(ctx context.Context, ns string, ref gjagent.DocumentRef) (documentView, error) {
	var empty documentView
	a, head, err := s.documentAccessFor(ctx, ns, ref.ID)
	if err != nil {
		return empty, err
	}
	if ref.Revision == 0 {
		ref.Revision = head
	}
	if ref.Revision < a.From || ref.Revision > head {
		return empty, errDocumentAccess
	}
	// Read immutable storage and its complete history under the grant of
	// the owner. Business queries always run as the actual reader. Only
	// the authorized subset leaves this function.
	owner := ctx
	var ownerGrant workspaceGrant
	if a.Role != docOwner {
		owner, ownerGrant = s.runOwnerContextWithGrant(ctx, a.owner, accountRoleUser, workAccountID(ctx), "")
		if !shareScopesCurrent(owner, ctx) || !s.documentAllowed(owner, systemActionUpdate) || s.documentScope(owner, ns) != a.scope {
			return empty, errDocumentAccess
		}
	}
	v, err := s.documentRevisionFor(owner, ref.ID, ref.Revision, ctx)
	if err != nil {
		return empty, err
	}
	a.PrivateOnly = v.Access.PrivateOnly
	v.Access, v.Head = a, head
	if v.Origin.Author == "" {
		v.Origin.Author = a.owner
	}
	if a.Role == docOwner {
		v.Origin.Checkpoint, v.Origin.Maintenance = v.checkpoint, v.maintenance
	}
	if a.Role != docOwner {
		if a.Role == docReport {
			if !s.documentShareAllowed(owner, ctx, ns, v, false) || !s.checkDocumentEvidence(ctx, v.Document, v.evidence) {
				return empty, errDocumentAccess
			}
		} else if v, err = s.visibleDocument(owner, ctx, ns, v, false); err != nil {
			return empty, errDocumentAccess
		}
		if guard, _ := ctx.Value(documentReadGuardKey{}).(*documentReadGuard); guard != nil {
			if *guard == nil {
				*guard = make(documentReadGuard)
			}
			if old, ok := (*guard)[ref.ID]; ok && old.grant != a.Grant {
				return empty, errDocumentAccess
			}
			(*guard)[ref.ID] = documentReadGrant{grant: a.Grant, owner: owner, ownerGrant: ownerGrant}
		}
		if a.Role == docReport {
			v.Origin = nil
		}
	}
	if v.Access.editable() && v.maintenance != nil {
		for _, b := range v.Document.Blocks {
			if s.checkAgentEdit(ctx, v, b.ID) != nil {
				v.Access.NoChatEdit = append(v.Access.NoChatEdit, b.ID)
			}
		}
	}
	return v, nil
}

func (s *graphjinService) commitDocument(ctx context.Context, ns string, v documentView) error {
	d := v.Document
	author, _ := artifactUserID(ctx)
	owner := author
	account := workAccountID(ctx)
	action := systemActionUpdate
	if d.Revision == 1 {
		action = systemActionInsert
	}
	if d.ID == "" || d.Revision < 1 || !s.documentAllowed(ctx, action) || !s.checkDocumentEvidence(ctx, d, v.evidence) {
		return errDocumentAccess
	}
	scope := s.documentScope(ctx, ns)
	if d.Revision > 1 {
		if !v.Access.editable() {
			return errDocumentConflict
		}
		owner, scope = v.Access.owner, v.Access.scope
	}
	var prior documentView
	storage := ctx
	limited := v.Access.Limited
	if limited {
		if d.Revision <= 1 || v.Access.Role != docEditor {
			return errDocumentAccess
		}
		storage = s.ownerContext(ctx, owner, accountRoleUser, account)
		if !shareScopesCurrent(storage, ctx) || s.documentScope(storage, ns) != scope {
			return errDocumentAccess
		}
	}
	if d.Revision > 1 {
		var err error
		prior, err = s.documentRevision(storage, d.ID, d.Revision-1)
		if err != nil {
			return err
		}
		if limited {
			v, err = s.mergeSectionEdit(ctx, storage, ns, prior, v)
			if err != nil {
				return err
			}
			d = v.Document
		}
	}
	if err := s.checkDocumentFiles(storage, v); err != nil {
		if limited {
			return errDocumentConflict
		}
		return err
	}
	deps, err := documentDependenciesForSave(v.dependencies, v.evidence)
	if err != nil {
		return errDocumentAccess
	}
	encodedDeps := jsonText(deps)
	if v.checkpoint == nil {
		v.checkpoint = definitionCheckpoint(gjagent.WorkDocument{}, d, "manual")
	}
	// A rename, maintenance update or subsequent checked draft cannot
	// certify earlier private content. Restore copies a complete revision
	// and uses that revision's verification status.
	verified := !v.Access.PrivateOnly && (v.restored || !prior.Access.PrivateOnly)
	body, err := json.Marshal(storedDocumentRevision{WorkDocument: d, SharingVerified: verified, Maintenance: v.maintenance, Checkpoint: v.checkpoint, Sections: documentSectionsForSave(prior, v)})
	if err != nil {
		return err
	}
	proof, err := json.Marshal(v.evidence)
	if err != nil {
		return err
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return errDocumentAccess
	}
	run := runThreadFrom(ctx)
	write := func(tx *sql.Tx) error {
		ctx := withAccessTx(withStoreTx(ctx, tx), db, tx)
		if !core.SourceAccessStillCurrent(ctx) || limited && !shareScopesCurrent(withAccessTx(storage, db, tx), ctx) {
			return errDocumentAccess
		}
		if d.Revision == 1 {
			if err := s.insertStoreRow(ctx, "documents", map[string]any{"id": d.ID, "account_id": account, "owner_id": owner, "scope_key": scope, "revision": d.Revision}); err != nil {
				return err
			}
		} else {
			schema := s.conf().Core.EffectiveArtifactsConfig().Schema
			err := storeStatement(kind, schema, advanceDocument).ExecRevision(ctx, tx,
				d.Revision, time.Now().UTC(), d.ID, d.Revision-1, account, owner, scope, v.Access.version, false)
			if errors.Is(err, core.ErrRevisionConflict) {
				return errDocumentConflict
			}
			if err != nil {
				return err
			}
		}
		for id, data := range v.uploads {
			if err := s.insertStoreRow(ctx, "document_files", map[string]any{
				"id": d.ID + "-" + id, "document_id": d.ID, "owner_id": owner, "account_id": account, "payload": data,
			}); err != nil {
				return err
			}
		}
		return s.insertStoreRow(ctx, "document_revisions", map[string]any{"id": documentRevisionKey(d.ID, d.Revision), "document_id": d.ID, "revision": d.Revision, "author_id": author, "dependencies": encodedDeps, "thread_id": run.threadID, "run_id": run.runID, "body": string(body), "evidence": string(proof)})
	}
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		return write(tx)
	}
	_, err = storeWithBusyRetry(ctx, kind, func() (struct{}, error) { return struct{}{}, storeTransaction(ctx, db, kind, write) })
	if err == nil && d.Revision > 1 {
		s.documentRooms.changed(documentRoomKey{account, ns, d.ID})
	}
	return err
}

func (s *graphjinService) captureDocument(ctx context.Context, v documentView, digest string) (documentView, error) {
	if v.Access.Role != docOwner {
		return documentView{}, errDocumentAccess
	}
	if digest == "" || digest != v.Snapshot.Digest {
		return documentView{}, errDocumentConflict
	}
	return s.storeDocumentCapture(ctx, v, taskRandomHex())
}

func (s *graphjinService) storeDocumentCapture(ctx context.Context, v documentView, id string) (documentView, error) {
	if v.Access.Role != docOwner || !s.documentAllowed(ctx, systemActionInsert) || !s.checkDocumentEvidence(ctx, v.Document, v.evidence) {
		return documentView{}, errDocumentAccess
	}
	v.Capture = id
	v.Snapshot.Mode = "frozen"
	if v.Snapshot.Checkpoint == nil {
		v.Snapshot.Checkpoint = dataCheckpoint("manual", v)
	}
	body, err := json.Marshal(v.Snapshot)
	if err != nil {
		return documentView{}, err
	}
	// A transaction timestamp can be identical for both periods. Use the
	// store's fixed-width UTC format so rapid saves sort chronologically.
	err = s.insertStoreRow(ctx, "document_captures", map[string]any{
		"id": v.Capture, "document_id": v.Document.ID, "revision": v.Document.Revision,
		"snapshot": string(body), "created_at": formatWorkflowTime(time.Now()),
	})
	return v, err
}

func (s *graphjinService) openCapture(ctx context.Context, v documentView, id string) (documentView, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_captures", "snapshot").Where(gql.Eq("id", id), gql.Eq("document_id", v.Document.ID), gql.Eq("revision", v.Document.Revision)).Limit(1))
	if err != nil {
		return documentView{}, err
	}
	// Never merge omitted metadata, controls or rows from a previous view.
	v.Snapshot = documentSnapshot{}
	if len(rows) != 1 || json.Unmarshal([]byte(stringMapValue(rows[0], "snapshot")), &v.Snapshot) != nil || v.Snapshot.Digest != v.Snapshot.digest(v.Document) {
		return documentView{}, errDocumentAccess
	}
	v.Capture = id
	if review := v.Snapshot.Review; review != nil && review.Rule.Live {
		if v.Access.Role != docOwner || review.Binding != s.reportFindingBinding(ctx, v) || !core.SourceAccessStillCurrent(ctx) {
			review.Finding = ""
		}
		review.Binding = ""
	}
	if v.Access.Role == docReport {
		v.Document.Definitions = nil
		v.Snapshot.Digest = ""
		v.Snapshot.Review = nil
		v.Snapshot.Window = nil
		v.Snapshot.Checkpoint = nil
	}
	return v, nil
}

const documentHistorySize = 100

// The owner has already opened this document. Resolve each anchor by primary
// key within it. Seek on the existing document/time index, breaking timestamp
// ties by ID. No snapshots, counts or growing offsets enter the timeline.
func (s *graphjinService) documentHistoryPage(ctx context.Context, id, before, after string) ([]map[string]any, bool, bool, error) {
	return s.documentHistoryLimit(ctx, id, before, after, documentHistorySize)
}
func (s *graphjinService) documentHistoryLimit(ctx context.Context, id, before, after string, limit int) ([]map[string]any, bool, bool, error) {
	q := s.storeQuery("document_captures", "id revision created_at").Where(gql.Eq("document_id", id))
	order := gql.Desc
	if before != "" || after != "" {
		anchor := before
		cmp, bound := gql.Lt, gql.Lte
		if after != "" {
			anchor, order, cmp, bound = after, gql.Asc, gql.Gt, gql.Gte
		}
		row, err := s.internalStoreRows(ctx, q.Where(gql.Eq("id", anchor)).Limit(1))
		if err != nil || len(row) != 1 {
			return nil, false, false, errDocumentAccess
		}
		stamp := stringMapValue(row[0], "created_at")
		q = q.Where(bound("created_at", stamp), gql.Or(cmp("created_at", stamp), cmp("id", anchor)))
	}
	rows, err := s.internalStoreRows(ctx, q.OrderBy(order("created_at"), order("id")).Limit(limit+1))
	if err != nil {
		return nil, false, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	if after != "" {
		slices.Reverse(rows)
		return rows, true, more, nil
	}
	return rows, more, before != "", nil
}

package serv

import (
	"context"
	"errors"
	"fmt"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// After a competing commit, continue from the last checked revision. The
// original revision still bounds the entire save, including all retries.
type documentEdit struct {
	base            documentView
	draft           gjagent.WorkDocument
	original        int64
	audienceRetries int
}

const maxDocumentRebase = 32

// Recheck each intervening revision, including edits that were later undone.
// Preview runs outside the transaction. The commit compares both the content
// revision and the audience version, including for journaled turns.
func (s *graphjinService) prepareDocumentDraft(ctx context.Context, ns string, edit *documentEdit, agentEdit bool, isolatedBlock string) (documentView, error) {
	var empty documentView
	base, draft := edit.base, edit.draft
	if base.Document.Revision < 1 || !base.Access.editable() || draft.ID != base.Document.ID || draft.Revision != base.Document.Revision+1 || !s.documentAllowed(ctx, systemActionUpdate) {
		return empty, errDocumentAccess
	}
	head, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: base.Document.ID})
	if err != nil || head.Access.Grant != base.Access.Grant || !head.Access.editable() {
		return empty, errDocumentAccess
	}
	if edit.original == 0 {
		edit.original = base.Document.Revision
	} else if head.Head == base.Document.Revision {
		// A concurrent share can change the audience without advancing the
		// document. Keep the existing two retries for this case only.
		if head.Access.version == base.Access.version || edit.audienceRetries >= 2 {
			return empty, errDocumentConflict
		}
		edit.audienceRetries++
	}
	if head.Head-edit.original > maxDocumentRebase || head.Head < base.Document.Revision {
		return empty, errDocumentConflict
	}
	if agentEdit && (documentHash(base.maintenance) != documentHash(head.maintenance) ||
		base.maintenance != nil && base.maintenance.Edits == "review" && (base.Document.Revision != head.Head || base.Access.version != head.Access.version)) {
		return empty, errDocumentConflict
	}
	if head.Head > base.Document.Revision {
		draft, err = s.rebaseDocumentEdit(ctx, ns, base, head, draft, agentEdit)
		if err != nil {
			return empty, err
		}
	}
	if agentEdit {
		if err := head.maintenance.CheckEdit(head.Document, draft); err != nil {
			return empty, errDocumentAccess
		}
	}
	if base.Access.Limited != head.Access.Limited || base.Access.Visibility != head.Access.Visibility {
		return empty, errDocumentConflict
	}
	if head.Access.Limited || isolatedBlock != "" {
		if agentEdit && isolatedBlock == "" {
			return empty, errDocumentAccess
		}
		patch, err := sectionEdits(head.Document, draft)
		if err != nil {
			return empty, err
		}
		if isolatedBlock != "" && (!agentEdit || len(patch.Put) != 1 || patch.Put[0].ID != isolatedBlock || s.checkAgentEdit(ctx, head, isolatedBlock) != nil) {
			return empty, errDocumentAccess
		}
	}
	if err := s.checkDocumentPlanChanges(ctx, ns, head.Document, draft); err != nil {
		return empty, err
	}
	v, err := s.previewDocument(ctx, ns, draft, nil)
	if err != nil {
		return empty, err
	}
	v.Access, v.dependencies = head.Access, head.dependencies
	v.maintenance = head.maintenance
	v.checkpoint = definitionCheckpoint(head.Document, draft, "manual")
	if agentEdit {
		v.checkpoint.Source = "agent"
		v.isolatedBlock = isolatedBlock
	}
	if v.Access.Role == docEditor {
		// An editor cannot bind an owner to data the owner cannot access.
		owner := s.ownerContext(ctx, v.Access.owner, accountRoleUser, workAccountID(ctx))
		if !s.documentShareAllowed(owner, ctx, ns, v, false) || !s.checkDocumentEvidence(owner, draft, v.evidence) {
			return empty, errDocumentAccess
		}
	}
	edit.base, edit.draft = head, draft
	return v, nil
}

// The authorized head pins the grant, owner and revision range. Fetch
// immutable history in small batches instead of looking up the same member,
// owner and grant again for every intervening keystroke. Decode and project
// each revision separately. The final save still compares the audience and
// head in the transaction, so a replacement grant cannot inherit the edit.
func (s *graphjinService) rebaseDocumentEdit(ctx context.Context, ns string, base, head documentView, draft gjagent.WorkDocument, agentEdit bool) (gjagent.WorkDocument, error) {
	var empty gjagent.WorkDocument
	prev := base.Document
	if prev.Revision < head.Access.From || head.Access.owner != base.Access.owner || head.Access.scope != base.Access.scope {
		return empty, errDocumentAccess
	}
	owner := ctx
	if head.Access.Role == docEditor && prev.Revision+1 < head.Head {
		owner = s.ownerContext(ctx, head.Access.owner, accountRoleUser, workAccountID(ctx))
		if !shareScopesCurrent(owner, ctx) {
			return empty, errDocumentAccess
		}
	}
	for prev.Revision+1 < head.Head {
		size := min(8, int(head.Head-prev.Revision-1))
		rows, err := s.internalStoreRows(owner, s.storeQuery("document_revisions", "id body evidence dependencies").
			Where(gql.Eq("document_id", prev.ID), gql.Gt("revision", prev.Revision), gql.Lt("revision", head.Head)).
			OrderBy(gql.Asc("revision")).Limit(size))
		if err != nil || len(rows) != size {
			return empty, errDocumentAccess
		}
		for _, row := range rows {
			next, err := s.decodeDocumentRevision(owner, row)
			if err != nil || next.Document.ID != prev.ID || next.Document.Revision != prev.Revision+1 {
				return empty, errDocumentAccess
			}
			if head.Access.Role == docEditor {
				if next.Access.PrivateOnly {
					return empty, errDocumentAccess
				}
				next.Access = head.Access
				next.Access.Limited, next.Access.Visibility = false, ""
				next, err = s.visibleDocument(owner, ctx, ns, next, false)
				if err != nil {
					return empty, errDocumentAccess
				}
			}
			if agentEdit && documentHash(base.maintenance) != documentHash(next.maintenance) {
				return empty, errDocumentConflict
			}
			draft, err = gjagent.RebaseDocument(prev, draft, next.Document)
			if err != nil {
				return empty, errDocumentConflict
			}
			prev = next.Document
		}
	}
	merged, err := gjagent.RebaseDocument(prev, draft, head.Document)
	if err != nil {
		return empty, errDocumentConflict
	}
	return merged, nil
}

func (s *graphjinService) saveDocumentEdit(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument) (documentView, error) {
	release, err := s.liveService().documentRooms.beginEdit(ctx, documentRoomKey{workAccountID(ctx), ns, base.Document.ID})
	if err != nil {
		return documentView{}, err
	}
	defer release()
	edit := documentEdit{base: base, draft: draft}
	for {
		v, err := s.prepareDocumentDraft(ctx, ns, &edit, false, "")
		if err != nil {
			return documentView{}, err
		}
		v.uploads = base.uploads
		if err = s.commitDocument(ctx, ns, v); !errors.Is(err, errDocumentConflict) {
			return v, err
		}
	}
}

// Restore is a whole-document change. Never rebase it over another editor's
// work. Revalidate the historical blocks and run a fresh preview under the
// owner's current grants. Only the definition is copied, never a result or
// a previously approved action.
func (s *graphjinService) restoreDocument(ctx context.Context, ns string, head documentView, c documentCommand) (documentView, error) {
	var empty documentView
	if head.Access.Role != docOwner || isAgentCaller(ctx) || !s.documentAllowed(ctx, systemActionUpdate) ||
		c.RestoreRevision < 1 || c.RestoreRevision >= c.Revision || c.Capture != "" || c.Patch != nil || len(c.Definitions) > 0 {
		return empty, errDocumentAccess
	}
	if head.Head != c.Revision {
		return empty, errDocumentConflict
	}
	source, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: c.ID, Revision: c.RestoreRevision})
	if err != nil || source.Access.Role != docOwner {
		return empty, errDocumentAccess
	}
	if source.Head != head.Head || source.Access.version != head.Access.version {
		return empty, errDocumentConflict
	}
	base := gjagent.WorkDocument{DocumentRef: head.Document.DocumentRef}
	old := source.Document
	draft, err := base.Apply(gjagent.DocumentPatch{Title: old.Title, Period: old.Period, Put: old.Blocks}, old.Definitions)
	if err != nil {
		return empty, err
	}
	restored, err := s.previewDocument(ctx, ns, draft, nil)
	if err != nil {
		return empty, err
	}
	restored.restored = true
	restored.Access, restored.dependencies = head.Access, head.dependencies
	restored.Access.PrivateOnly = source.Access.PrivateOnly
	if restored.Access.PrivateOnly && head.Access.Collaborative {
		return empty, errDocumentPrivate
	}
	restored.maintenance = head.maintenance
	restored.checkpoint = definitionCheckpoint(head.Document, restored.Document, "restore")
	restored.checkpoint.Label = fmt.Sprintf("Restored revision %d", c.RestoreRevision)
	if err := s.commitDocument(ctx, ns, restored); err != nil {
		return empty, err
	}
	return restored, nil
}

// Serialize the short rebase and commit phase of competing edits in this
// process. Never queue model calls behind a document save. The database
// revision and access version still arbitrate changes across replicas.
type documentWriter struct {
	token   chan struct{}
	users   int
	changed bool
}

func (h *documentHub) beginEdit(ctx context.Context, key documentRoomKey) (func(), error) {
	h.mu.Lock()
	if h.writers == nil {
		h.writers = make(map[documentRoomKey]*documentWriter)
	}
	w := h.writers[key]
	if w == nil {
		w = &documentWriter{token: make(chan struct{}, 1)}
		h.writers[key] = w
	}
	w.users++
	h.mu.Unlock()
	drop := func() {
		h.mu.Lock()
		w.users--
		if w.users == 0 {
			delete(h.writers, key)
			if w.changed {
				notifyDocumentPeers(h.rooms[key], "")
			}
		}
		h.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case w.token <- struct{}{}:
		return func() { <-w.token; drop() }, nil
	}
}

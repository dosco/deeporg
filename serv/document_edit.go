package serv

import (
	"context"
	"errors"
	"fmt"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Recheck each intervening revision, including edits that were later undone.
// A changed grant, incompatible graph or large gap requires an explicit reload.
// Preview runs outside the store transaction. The commit compares both the
// content revision and the audience version, including for journaled turns.
func (s *graphjinService) prepareDocumentEdit(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument) (documentView, error) {
	return s.prepareDocumentChange(ctx, ns, base, draft, false)
}

func (s *graphjinService) prepareDocumentChange(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument, agentEdit bool) (documentView, error) {
	var empty documentView
	if !base.Access.editable() || draft.ID != base.Document.ID || draft.Revision != base.Document.Revision+1 || !s.documentAllowed(ctx, systemActionUpdate) {
		return empty, errDocumentAccess
	}
	head, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: base.Document.ID})
	if err != nil || head.Access.Grant != base.Access.Grant || !head.Access.editable() {
		return empty, errDocumentAccess
	}
	if head.Head-base.Document.Revision > 32 || head.Head < base.Document.Revision {
		return empty, errDocumentConflict
	}
	if agentEdit && (documentHash(base.maintenance) != documentHash(head.maintenance) ||
		base.maintenance != nil && base.maintenance.Edits == "review" && (base.Document.Revision != head.Head || base.Access.version != head.Access.version)) {
		return empty, errDocumentConflict
	}
	prev := base.Document
	for n := prev.Revision + 1; n <= head.Head; n++ {
		next := head
		if n < head.Head {
			next, err = s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: prev.ID, Revision: n})
			if err != nil || next.Access.Grant != head.Access.Grant {
				return empty, errDocumentAccess
			}
		}
		draft, err = gjagent.RebaseDocument(prev, draft, next.Document)
		if err != nil {
			return empty, errDocumentConflict
		}
		prev = next.Document
	}
	if agentEdit {
		if err := head.maintenance.CheckEdit(head.Document, draft); err != nil {
			return empty, errDocumentAccess
		}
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
	}
	if v.Access.Role == docEditor {
		// An editor cannot bind an owner to data the owner cannot access.
		owner := s.ownerContext(ctx, v.Access.owner, accountRoleUser, workAccountID(ctx))
		if !s.documentShareAllowed(owner, ctx, ns, v, false) || !s.checkDocumentEvidence(owner, draft, v.evidence) {
			return empty, errDocumentAccess
		}
	}
	return v, nil
}

func (s *graphjinService) saveDocumentEdit(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument) (documentView, error) {
	for range 3 {
		v, err := s.prepareDocumentEdit(ctx, ns, base, draft)
		if err != nil {
			return documentView{}, err
		}
		v.uploads = base.uploads
		if err = s.commitDocument(ctx, ns, v); !errors.Is(err, errDocumentConflict) {
			return v, err
		}
	}
	return documentView{}, errDocumentConflict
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
	restored.maintenance = head.maintenance
	restored.checkpoint = definitionCheckpoint(head.Document, restored.Document, "restore")
	restored.checkpoint.Label = fmt.Sprintf("Restored revision %d", c.RestoreRevision)
	if err := s.commitDocument(ctx, ns, restored); err != nil {
		return empty, err
	}
	return restored, nil
}

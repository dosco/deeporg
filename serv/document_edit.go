package serv

import (
	"context"
	"errors"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Recheck each intervening revision, including edits that were later undone.
// A changed grant, incompatible graph or large gap requires an explicit reload.
// Preview runs outside the store transaction. The commit compares both the
// content revision and the audience version, including for journaled turns.
func (s *graphjinService) prepareDocumentEdit(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument) (documentView, error) {
	var empty documentView
	if !base.Access.editable() || !s.documentAllowed(ctx, systemActionUpdate) {
		return empty, errDocumentAccess
	}
	head, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: base.Document.ID})
	if err != nil || head.Access.Grant != base.Access.Grant || !head.Access.editable() {
		return empty, errDocumentAccess
	}
	if head.Head-base.Document.Revision > 32 || head.Head < base.Document.Revision {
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
	v, err := s.previewDocument(ctx, ns, draft, nil)
	if err != nil {
		return empty, err
	}
	v.Access, v.dependencies = head.Access, head.dependencies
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
		if err = s.commitDocument(ctx, ns, v); !errors.Is(err, errDocumentConflict) {
			return v, err
		}
	}
	return documentView{}, errDocumentConflict
}

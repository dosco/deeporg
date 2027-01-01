package serv

import (
	"context"
	"errors"
	"fmt"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func (s *graphjinService) prepareDocumentEdit(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument) (documentView, error) {
	return s.prepareDocumentChange(ctx, ns, base, draft, false)
}

func (s *graphjinService) prepareDocumentChange(ctx context.Context, ns string, base documentView, draft gjagent.WorkDocument, agentEdit bool) (documentView, error) {
	return s.prepareDocumentDraft(ctx, ns, &documentEdit{base: base, draft: draft}, agentEdit, "")
}

// Force a second writer to win between preview and commit. The losing
// editor may merge disjoint changes, but cannot reset the 32-revision limit.
func TestDocumentEditRetryBoundaries(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, editor := f.scoped(t, f.manager), f.scoped(t, f.reader)
	first, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{
		Title: "Shift", Put: []gjagent.DocumentBlock{{ID: "note", Kind: "markdown", Text: "Draft"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ref := first.(documentView).Document.DocumentRef
	docShare(t, f, ref, docEditor, "")
	base, err := s.loadDocument(editor, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	note := base.Document.Blocks[0]
	note.Text = "Ready"
	draft, err := base.Document.Apply(gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := documentEdit{base: base, draft: draft}
	for i := 0; i <= 32; i++ {
		staged, err := s.prepareDocumentDraft(editor, "", &edit, false, "")
		if err != nil || staged.Document.Revision != ref.Revision+1 || staged.Document.Blocks[0].Text != "Ready" {
			t.Fatal("disjoint edit", i, err)
		}
		update, err := s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: fmt.Sprintf("Shift %d", i)}})
		if err != nil {
			t.Fatal(err)
		}
		ref = update.(documentView).Document.DocumentRef
		if err := s.commitDocument(editor, "", staged); !errors.Is(err, errDocumentConflict) {
			t.Fatal("stale preview committed", err)
		}
	}
	if _, err := s.prepareDocumentDraft(editor, "", &edit, false, ""); !errors.Is(err, errDocumentConflict) {
		t.Fatal("accepted a draft 33 revisions behind", err)
	}

	base, err = s.loadDocument(editor, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	draft, err = base.Document.Apply(gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit = documentEdit{base: base, draft: draft}
	if _, err = s.prepareDocumentDraft(editor, "", &edit, false, ""); err != nil {
		t.Fatal(err)
	}
	replaced := edit
	note.Text = "Canceled"
	update, err := s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.prepareDocumentDraft(editor, "", &edit, false, ""); !errors.Is(err, errDocumentConflict) {
		t.Fatal("overlapping edit survived retry", err)
	}
	docShare(t, f, update.(documentView).Document.DocumentRef, docEditor, "")
	if _, err = s.prepareDocumentDraft(editor, "", &replaced, false, ""); !errors.Is(err, errDocumentAccess) {
		t.Fatal("retry inherited a replacement grant", err)
	}
}

package serv

import (
	"errors"
	"testing"
)

func TestDocumentArchive(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, other := f.scoped(t, f.manager), f.scoped(t, f.reader)
	out, err := s.documentCommand(owner, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	v := out.(documentView)
	ref := v.Document.DocumentRef
	cmd := documentCommand{Action: "archive", DocumentRef: ref}
	if _, err = s.documentCommand(other, "", cmd); err == nil {
		t.Fatal("other owner archived")
	}
	access, head, err := s.documentAccessFor(owner, "", ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.documentCommand(owner, "", cmd); err != nil {
		t.Fatal(err)
	}
	v.Access, v.Head = access, head
	input := map[string]any{"id": "delayed", "name": "delayed", "account_id": workAccountID(owner), "owner_id": access.owner, "description": "", "query": "", "last_error": "", "condition_js": ""}
	if _, err := s.saveReportSchedule(owner, nil, input, &v); !errors.Is(err, errScheduleChanged) {
		t.Fatalf("archive should invalidate a pending schedule: %v", err)
	}
	if row, err := s.internalWatchStoreRow(owner, "delayed"); err != nil || row != nil {
		t.Fatalf("archive left a scheduled watch: %v %v", row, err)
	}
	if _, err = s.loadDocument(owner, "", ref); err == nil {
		t.Fatal("archived document visible")
	}
	if rows, err := s.listDocuments(owner, ""); err != nil || len(rows) != 0 {
		t.Fatalf("active %v %v", rows, err)
	}
	archived, err := s.documentCommand(owner, "", documentCommand{Action: "archived"})
	if err != nil || len(archived.(map[string]any)["documents"].([]documentSummary)) != 1 {
		t.Fatalf("archive list: %v %v", archived, err)
	}
	cmd.Action = "unarchive"
	if _, err = s.documentCommand(other, "", cmd); err == nil {
		t.Fatal("cross owner restore")
	}
	if _, err = s.documentCommand(owner, "other", cmd); err == nil {
		t.Fatal("cross scope restore")
	}
	if _, err = s.documentCommand(owner, "", cmd); err != nil {
		t.Fatal(err)
	}
	if got, err := s.loadDocument(owner, "", ref); err != nil || got.Document.Title != v.Document.Title {
		t.Fatalf("restore %v %v", got, err)
	}
	docShare(t, f, ref, docViewer, "")
	cmd.Action = "archive"
	if _, err = s.documentCommand(owner, "", cmd); !errors.Is(err, errDocumentInUse) {
		t.Fatalf("shared archive: %v", err)
	}
}

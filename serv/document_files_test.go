package serv

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestDocumentFileAccess(t *testing.T) {
	f := newShareFixture(t)
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	run := func(ctx context.Context, c documentCommand, ok bool) any {
		t.Helper()
		result, err := f.svc.documentCommand(ctx, "", c)
		if (err == nil) != ok {
			t.Fatalf("%s, expected success %t, got %v", c.Action, ok, err)
		}
		return result
	}
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZsAAAAASUVORK5CYII="
	raw, _ := base64.StdEncoding.DecodeString(png)
	file := gjagent.DocumentFile{ID: strings.Repeat("1", 32), Name: "counter.png", Type: "image/png", Size: len(raw)}
	photo := gjagent.DocumentBlock{ID: "photo", Kind: "image", Title: "Ticket counter", Image: &file}
	note := gjagent.DocumentBlock{ID: "text", Kind: "markdown", Text: "Handoff"}
	create := documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Tickets", Put: []gjagent.DocumentBlock{note, photo}}}
	run(owner, create, false)
	create.Uploads = map[string]string{file.ID: base64.StdEncoding.EncodeToString(make([]byte, file.Size))}
	run(owner, create, false)
	create.Uploads[file.ID] = png
	v := run(owner, create, true).(documentView)
	ref := v.Document.DocumentRef
	read := documentCommand{Action: "file", File: file.ID, DocumentRef: ref}
	if data := run(owner, read, true).(map[string]string)["data"]; data != png {
		t.Fatal("bad bytes")
	}
	run(reader, read, false)
	// The same membership can read the note without gaining the image,
	// even with a known file ID and the exact revision.
	run(owner, documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{
		Recipient: f.member.owner(), Mode: docViewer, Sections: []string{note.ID},
	}}, true)
	limited := run(reader, documentCommand{Action: "live", DocumentRef: ref}, true).(documentView)
	if !limited.Access.Limited || strings.Contains(jsonText(limited), file.ID) || strings.Contains(jsonText(limited), file.Name) {
		t.Fatal("file metadata in note grant")
	}
	run(reader, read, false)
	other := selectionDoc(t, f)
	run(owner, documentCommand{Action: "file", File: file.ID, DocumentRef: other}, false)
	run(owner, documentCommand{Action: "edit", DocumentRef: other, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{photo}}}, false)
	cap := run(owner, documentCommand{Action: "capture", DocumentRef: ref, Digest: v.Snapshot.Digest}, true).(documentView)
	docShare(t, f, ref, docReport, cap.Capture)
	run(reader, read, false)
	read.Capture = "unknown"
	run(reader, read, false)
	read.Capture = cap.Capture
	run(reader, read, true)
	read.Capture = ""
	a := docShare(t, f, ref, docViewer, "")
	run(reader, read, true)
	run(owner, documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}, true)
	run(reader, read, false)
	v = run(owner, documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Remove: []string{"photo"}}}, true).(documentView)
	run(owner, read, true)
	read.DocumentRef = v.Document.DocumentRef
	run(owner, read, false)
	docShare(t, f, read.DocumentRef, docEditor, "")
	run(reader, documentCommand{Action: "edit", DocumentRef: read.DocumentRef, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{photo}}}, false)
	v = run(owner, documentCommand{Action: "restore", DocumentRef: read.DocumentRef, RestoreRevision: 1}, true).(documentView)
	read.DocumentRef = v.Document.DocumentRef
	run(owner, read, true)
}

func TestDocumentWholeReference(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.reader)
	ref := selectionDoc(t, f)
	a := docShare(t, f, ref, docViewer, "")
	p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Whole: true}, Grant: a.Recipients[0].Grant}
	for _, change := range []func(*documentChatRequest){
		func(p *documentChatRequest) { p.Whole = false },
		func(p *documentChatRequest) { p.Edit = true },
		func(p *documentChatRequest) { p.Block = "brief" },
		func(p *documentChatRequest) { p.Cell = "A1" },
		func(p *documentChatRequest) { p.Grant = "wrong" },
	} {
		bad := p
		change(&bad)
		if _, err := f.svc.chatDocument(ctx, "", &bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	p.Binding = f.svc.documentChatBinding(ctx, "", p.DocumentSelection, p.Grant)
	var request gjagent.Request
	if err := f.svc.attachDocumentChat(ctx, &request, &p); err != nil {
		t.Fatal(err)
	}
	body := jsonText(request.Context)
	if !strings.Contains(body, "Verify seals") || !strings.Contains(body, "Morning") || !strings.Contains(body, "48") {
		t.Fatal(body)
	}
	docShare(t, f, ref, docEditor, "")
	if err := f.svc.attachDocumentChat(ctx, &request, &p); err == nil {
		t.Fatal("accepted previous grant")
	}
}

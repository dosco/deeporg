package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestDocumentPrivateDraftCannotBecomeShared(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	b := gjagent.DocumentBlock{ID: "brief", Kind: "markdown", Text: "From a private chat"}
	d, err := (gjagent.WorkDocument{DocumentRef: gjagent.DocumentRef{ID: taskRandomHex()}}).Apply(gjagent.DocumentPatch{Title: "Private", Put: []gjagent.DocumentBlock{b}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the actual draft recovery and commit paths, with no model call.
	j := gjagent.WithStepJournal(withRunThread(withAgentCaller(ctx), f.tid, "create"), func(ctx context.Context, step string, _ any, _ bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
		if step == "document_draft" {
			return json.Marshal(documentDraft{Document: d, Checked: false})
		}
		return call(ctx)
	})
	tools := documentTools{s: s}
	reply, err := tools.DocumentTool(j, gjagent.DocumentRequest{Tool: "create_document", Instruction: "Save my note"})
	if err != nil || reply.Ref == nil {
		t.Fatal(err, reply)
	}
	ref := *reply.Ref
	for i := range 2 {
		if i == 1 {
			out, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Renamed"}})
			if err != nil {
				t.Fatal(err)
			}
			ref = out.(documentView).Document.DocumentRef
		}
		v, err := s.loadDocument(ctx, "", ref)
		if err != nil || v.Document.Blocks[0].Text != b.Text {
			t.Fatal("owner lost private work", err)
		}
		live, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref})
		if err != nil || !live.(documentView).Access.PrivateOnly {
			t.Fatal("private state missing in the owner's console", err)
		}
		cap, err := s.documentCommand(ctx, "", documentCommand{Action: "capture", DocumentRef: ref, Digest: live.(documentView).Snapshot.Digest})
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{docViewer, docEditor, docReport} {
			change := &documentShareChange{Mode: mode, Recipient: f.member.owner()}
			c := documentCommand{Action: "share", DocumentRef: ref, Sharing: change}
			if mode == docReport {
				c.Capture = cap.(documentView).Capture
			} else if mode == docEditor {
				change.Sections = []string{b.ID}
			}
			if _, err := s.manageDocumentShares(ctx, "", c); !errors.Is(err, errDocumentPrivate) {
				t.Fatal("unverified private draft became shareable", ref.Revision, mode, err)
			}
		}
	}
}

func TestDocumentAgentSelectionDoesNotClearPrivateInputs(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	rec := newRunAudit(ctx, s.conf().storeVersion, auditInputs{ReviewedInputs: true})
	rec.documentBinding = "the selected note"
	ctx = context.WithValue(ctx, contextInspectorKey{}, rec)
	for _, binding := range []string{"", "another note", rec.documentBinding} {
		if _, ok := s.documentAuthorReads(ctx, binding, 0); ok != (binding == rec.documentBinding) {
			t.Fatal("draft did not match the supplied selection", binding)
		}
	}
	var deps shareRequirements
	if err := deps.fold(rec.snapshot(), s.conf().storeVersion, nil); !errors.Is(err, errSharePrivate) {
		t.Fatal("a document selection became public in thread history", err)
	}
	private := newRunAudit(ctx, s.conf().storeVersion, auditInputs{ReviewedInputs: true, Supplied: true})
	private.documentBinding = rec.documentBinding
	if _, ok := s.documentAuthorReads(context.WithValue(ctx, contextInspectorKey{}, private), rec.documentBinding, 0); ok {
		t.Fatal("selecting a note overrode another private input")
	}
}

func TestDocumentPrivateDraftApprovalAndRestore(t *testing.T) {
	f, owner := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	base := maintenanceFixture(t, f, owner, "review", "chat")
	d, err := base.Document.Apply(gjagent.DocumentPatch{Title: "Private agent title"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.prepareDocumentChange(owner, "", base, d, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.bindDocumentAuthor(owner, &next, documentDraft{}); err != nil {
		t.Fatal(err)
	}
	a, err := s.proposeDocumentEdit(withRunThread(owner, f.tid, "private"), "", base, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(owner, a.ID, "approve", a.Hash); err != nil {
		t.Fatal(err)
	}
	v, err := s.loadDocument(owner, "", d.DocumentRef)
	if err != nil || !v.Access.PrivateOnly {
		t.Fatal("approval cleared the restriction", err)
	}
	c := documentCommand{Action: "preview_share", DocumentRef: d.DocumentRef, Sharing: &documentShareChange{Mode: docViewer, Recipient: f.member.owner()}}
	if _, err := s.documentCommand(owner, "", c); !errors.Is(err, errDocumentPrivate) {
		t.Fatal("allowed preview", err)
	}
	restored, err := s.restoreDocument(owner, "", v, documentCommand{DocumentRef: d.DocumentRef, RestoreRevision: base.Document.Revision})
	if err != nil {
		t.Fatal(err)
	}
	docShare(t, f, restored.Document.DocumentRef, docViewer, "")
	reader := f.scoped(t, f.reader)
	if _, err := s.loadDocument(reader, "", restored.Document.DocumentRef); err != nil {
		t.Fatal("verified restore could not be opened", err)
	}
	if _, err := s.loadDocument(reader, "", d.DocumentRef); !errors.Is(err, errDocumentAccess) {
		t.Fatal("private history became available", err)
	}
}

func TestDocumentAgentFollowUpChecksPriorRead(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	f.turn(t, "Check orders")
	f.turn(t, "Check again")
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	inputs := auditInputs{ReviewedInputs: true}
	thread, err := s.ownedThreadStoreRow(owner, f.tid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.bindThreadBot(owner, thread, &inputs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.threadHistoryBefore(owner, &inputs, f.tid, 12, threadHistoryOptions{}); err != nil || len(inputs.PriorRuns) != 2 {
		t.Fatal(inputs, err)
	}
	ctx := context.WithValue(owner, contextInspectorKey{}, newRunAudit(owner, s.conf().storeVersion, inputs))
	reads, checked := s.documentAuthorReads(withRunThread(ctx, f.tid, "followup"), "", 0)
	if !checked || len(reads) == 0 || s.gj().CanReadSharedAudit(reader, reads, false) {
		t.Fatal("lost the earlier restricted filter", checked, reads)
	}
	if _, ok := s.documentAuthorReads(withRunThread(ctx, "another", "followup"), "", 0); ok {
		t.Fatal("accepted history from a different thread")
	}
}

func TestDocumentAgentProseChecksUnsavedRead(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	note := gjagent.DocumentBlock{ID: "note", Kind: "markdown", Text: "Packing"}
	out, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Dispatch", Put: []gjagent.DocumentBlock{note}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	docShare(t, f, ref, docEditor, "")
	base, err := s.loadDocument(owner, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	// The bot saw a restricted column. Its draft contains only text.
	rec := newRunAudit(owner, s.conf().storeVersion, auditInputs{ReviewedInputs: true})
	ctx := context.WithValue(core.WithExecutionAudit(owner, rec.record), contextInspectorKey{}, rec)
	result, err := s.gj().ExecuteReport(ctx, s.gj().DefaultDatabase(), "query { orders(order_by:{id:asc},limit:1) { status } }", nil, &core.RequestConfig{})
	if err != nil || !strings.Contains(string(result.Data), "confidential-discount") {
		t.Fatal(result, err)
	}
	prose := gjagent.DocumentBlock{ID: "summary", Kind: "markdown", Text: "confidential-discount"}
	d, err := base.Document.Apply(gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{prose}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.prepareDocumentChange(owner, "", base, d, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.bindDocumentAuthor(owner, &v, documentDraft{}); err == nil {
		t.Fatal("allowed a shared edit with no author proof")
	}
	draft := documentDraft{Document: d}
	draft.AuthorReads, draft.Checked = s.documentAuthorReads(ctx, "", 1)
	if !draft.Checked || len(draft.AuthorReads) != 1 {
		t.Fatal(draft, rec.snapshot())
	}
	if err = s.bindDocumentAuthor(owner, &v, draft); err != nil {
		t.Fatal(err)
	}
	if err = s.commitDocument(owner, "", v); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"live", "edit"} {
		c := documentCommand{Action: action, DocumentRef: d.DocumentRef}
		if action == "edit" {
			note.Text = "Packed"
			c.Patch = &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}
		}
		out, err = s.documentCommand(reader, "", c)
		if err != nil || strings.Contains(jsonText(out), "confidential") || len(out.(documentView).Document.Blocks) != 1 {
			t.Fatal(action, jsonText(out), err)
		}
	}
	full, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
	if err != nil || full.Document.Blocks[0].Text != "Packed" || full.Document.Blocks[1].Text != prose.Text || len(full.dependencies) == 0 {
		t.Fatal(err, jsonText(full))
	}
}

func TestDocumentMixedSections(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	run := func(ctx context.Context, cmd documentCommand) documentView {
		t.Helper()
		out, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatal(cmd.Action, err)
		}
		return out.(documentView)
	}
	note := gjagent.DocumentBlock{ID: "handoff", Kind: "markdown", Text: "Truck ready"}
	first := run(alice, documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Confidential discount review", Put: []gjagent.DocumentBlock{note}}})
	// A source added later cannot taint an independent existing note. A
	// new explanation written alongside that data requires full evidence.
	next := run(alice, documentCommand{Action: "edit", DocumentRef: first.Document.DocumentRef,
		Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{
			{ID: "count", Kind: "metric", Source: "total", Field: "count_id"},
			{ID: "price", Kind: "table", Title: "Secret prices", Source: "pricing", Fields: []string{"id", "status"}},
			{ID: "summary", Kind: "markdown", Text: "Private explanation"},
		}}, Definitions: []gjagent.DocumentDefinition{
			{ID: "pricing", Query: "query { orders(order_by:{id:asc},limit:10) { id status } }"},
			{ID: "total", Query: "query { orders { count_id } }"},
		}})
	ref := next.Document.DocumentRef
	a := docShare(t, f, ref, docEditor, "")
	live := documentCommand{Action: "live", DocumentRef: ref}
	view := run(bob, live)
	safe := func(raw string) {
		t.Helper()
		for _, secret := range []string{"confidential", "pricing", "status", "secret prices", "private explanation", "summary", "price"} {
			if strings.Contains(strings.ToLower(raw), secret) {
				t.Fatalf("%s leaked into %s", secret, raw)
			}
		}
	}
	if !view.Access.Limited || view.Access.Visibility == "" || view.Access.Role != docEditor || len(view.Document.Blocks) != 2 ||
		len(view.Document.Definitions) != 0 || len(view.Snapshot.Results) != 1 || len(view.Snapshot.Results["total"].Rows) != 1 || view.Origin != nil {
		t.Fatal(jsonText(view))
	}
	safe(jsonText(view))
	hs := &HttpService{}
	hs.Store(s)
	for _, body := range []string{"", jsonText(live)} {
		w := shareRequest(hs.AgentDocuments(nil, nil), f.reader, routeAgentDocuments, body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), ref.ID) {
			t.Fatal(w.Code, w.Body.String())
		}
		safe(w.Body.String())
	}
	p := documentChatRequest{Grant: view.Access.Grant, DocumentSelection: gjagent.DocumentSelection{DocumentRef: ref, Whole: true}}
	p.Binding = s.documentChatBinding(bob, "", p.DocumentSelection, view.Access.Grant)
	if _, err := s.chatDocument(bob, "", &p); err == nil {
		t.Fatal("limited attachment accepted an unfiltered binding")
	}
	p.Binding = s.visibleDocumentBinding(bob, "", p.DocumentSelection, view.Access)
	req := &gjagent.Request{}
	if err := s.attachDocumentChat(bob, req, &p); err != nil {
		t.Fatal(err)
	}
	safe(jsonText(req.Context))
	if !strings.Contains(jsonText(req.Context), "Truck ready") {
		t.Fatal(req.Context)
	}
	p.Whole, p.Block, p.Binding = false, "summary", ""
	if _, err := s.chatDocument(bob, "", &p); err == nil {
		t.Fatal("hidden selection entered chat")
	}
	for _, patch := range []gjagent.DocumentPatch{
		{Title: "rename"}, {Remove: []string{"count"}}, {Put: []gjagent.DocumentBlock{{ID: "price", Kind: "markdown", Text: "overwrite"}}},
		{Put: []gjagent.DocumentBlock{{ID: "count", Kind: "markdown", Text: "replace"}}},
	} {
		if _, err := s.documentCommand(bob, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &patch}); err == nil {
			t.Fatal("accepted unauthorized edit", patch)
		}
	}
	// Interleave an edit to a hidden section between the reader's load and save.
	run(alice, documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{{ID: "summary", Kind: "markdown", Text: "Private explanation updated"}}}})
	note.Text = "Dispatched"
	edited := run(bob, documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{note}}})
	safe(jsonText(edited))
	if edited.Document.Revision != 4 || len(edited.Document.Blocks) != 2 {
		t.Fatal(jsonText(edited))
	}
	live.Revision = 0
	full := run(alice, live)
	if len(full.Document.Blocks) != 4 || full.Document.Blocks[0].Text != "Dispatched" || full.Document.Blocks[3].Text != "Private explanation updated" || !strings.Contains(jsonText(full.Snapshot), "confidential-discount") {
		t.Fatal(jsonText(full))
	}
	if _, err := s.documentCommand(alice, "", documentCommand{Action: "share", DocumentRef: full.Document.DocumentRef, Sharing: &documentShareChange{Version: a.Version, Recipient: f.member.owner(), Mode: docViewer, Sections: []string{"price"}}}); err == nil {
		t.Fatal("a selection overrode data permissions")
	}
	safe(jsonText(run(bob, live)))
	if _, err := s.loadDocument(bob, "", first.Document.DocumentRef); err == nil {
		t.Fatal("read before grant")
	}
}

func TestDocumentSelectedSections(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	alice, bob := f.scoped(t, f.manager), f.scoped(t, f.reader)
	open := gjagent.DocumentBlock{ID: "meeting", Kind: "markdown", Text: "Planning"}
	private := gjagent.DocumentBlock{ID: "payroll", Kind: "markdown", Text: "Private salaries"}
	out, err := s.documentCommand(alice, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Confidential", Put: []gjagent.DocumentBlock{open, private}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	change := &documentShareChange{Recipient: f.member.owner(), Mode: docEditor, Sections: []string{open.ID}, SharedTitle: "Weekly plan"}
	a, err := s.manageDocumentShares(alice, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: change})
	if err != nil || len(a.Recipients) != 1 || len(a.Recipients[0].Sections) != 1 {
		t.Fatal(err, a)
	}
	v, err := s.loadDocument(bob, "", ref)
	if err != nil || v.Document.Title != "Weekly plan" || len(v.Document.Blocks) != 1 || v.Document.Blocks[0].ID != open.ID || strings.Contains(jsonText(v), private.ID) {
		t.Fatal(err, jsonText(v))
	}
	// A peer cursor carries an ID, member and text offsets. All three must be filtered.
	key := documentRoomKey{workAccountID(bob), "", ref.ID}
	h := documentHub{rooms: map[documentRoomKey]map[string]*documentPeer{key: {
		"b": {}, "a": {member: "1", audience: a.Version, position: documentPosition{Block: private.ID}, revision: 1, until: time.Now().Add(time.Minute)},
	}}}
	if len(h.snapshot(key, "b", v, time.Now()).Cursors) != 0 {
		t.Fatal("private cursor disclosed")
	}
	h.rooms[key]["a"].position.Block = open.ID
	if len(h.snapshot(key, "b", v, time.Now()).Cursors) != 1 {
		t.Fatal("shared cursor missing")
	}
	for _, patch := range []gjagent.DocumentPatch{{Remove: []string{open.ID}}, {Put: []gjagent.DocumentBlock{{ID: open.ID, Kind: "markdown", Text: "Reused secret"}}}} {
		out, err := s.documentCommand(alice, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &patch})
		if err != nil {
			t.Fatal(err)
		}
		ref = out.(documentView).Document.DocumentRef
		if _, err := s.loadDocument(bob, "", ref); !errors.Is(err, errDocumentAccess) {
			t.Fatal("selection followed a removed or reused ID", err)
		}
	}
}

func TestDocumentSectionPreviewFilters(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	out, err := s.documentCommand(owner, "", filteredOrders())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	digest := out.(documentView).Snapshot.Digest
	preview := documentCommand{Action: "preview_share", DocumentRef: ref, Sharing: &documentShareChange{Mode: docViewer, Recipient: f.member.owner()}}
	a, err := s.manageDocumentShares(owner, "", preview)
	if err != nil || a.Preview == nil || len(a.Preview.Sections) != 1 || a.Preview.Sections[0] != "total" || a.Preview.SharedTitle != "Shared document" {
		t.Fatal(err, a)
	}
	if _, err := s.loadDocument(reader, "", ref); !errors.Is(err, errDocumentAccess) {
		t.Fatal("preview created a grant", err)
	}
	for _, ids := range [][]string{{}, {"total", "total"}, {"missing"}, {"matching"}, {"state", "low", "matching"}} {
		preview.Sharing.Sections = ids
		if _, err := s.manageDocumentShares(owner, "", preview); !errors.Is(err, errShareRecipient) {
			t.Fatal("invalid selection or restricted filter allowed", ids, err)
		}
	}
	docShare(t, f, ref, docViewer, "")
	live := documentCommand{Action: "live", DocumentRef: ref}
	out, err = s.documentCommand(reader, "", live)
	if err != nil || strings.Contains(jsonText(out), "filter_") || strings.Contains(jsonText(out), "open") || strings.Contains(jsonText(out), "matching") {
		t.Fatal(err, jsonText(out))
	}
	live.Inputs = map[string]any{"filter_status": "closed"}
	if _, err := s.documentCommand(reader, "", live); err == nil {
		t.Fatal("hidden filter could still be supplied")
	}
	// A frozen report must never inherit the live projection fallback.
	cap, err := s.documentCommand(owner, "", documentCommand{Action: "capture", DocumentRef: ref, Digest: digest})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.manageDocumentShares(owner, "", documentCommand{Action: "access", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Capture: cap.(documentView).Capture, Sharing: &documentShareChange{Version: list.Version, Mode: docReport, Recipient: f.member.owner()}})
	if !errors.Is(err, errShareRecipient) {
		t.Fatal("live filtering released a full capture", err)
	}
}

func TestDocumentSectionSharedQuery(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(1,'restricted'),(2,'restricted'),(3,'restricted')"); err != nil {
		t.Fatal(err)
	}
	cmd := documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Dispatch", Put: []gjagent.DocumentBlock{
		{ID: "ids", Kind: "table", Source: "orders", Fields: []string{"id"}, PageSize: 2},
		{ID: "states", Kind: "table", Source: "orders", Fields: []string{"status"}, PageSize: 2},
	}}, Definitions: []gjagent.DocumentDefinition{{ID: "orders", Query: "query { orders(order_by:{id:asc}) { id status } }"}}}
	o, err := s.documentCommand(owner, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	ref := o.(documentView).Document.DocumentRef
	_, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Recipient: f.member.owner(), Mode: docViewer, Sections: []string{"ids"}}})
	if err != nil {
		t.Fatal(err)
	}
	live, err := s.documentCommand(reader, "", documentCommand{Action: "live", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	v := live.(documentView)
	next, err := s.documentCommand(reader, "", documentCommand{Action: "page", DocumentRef: ref, Page: &documentPage{Source: "orders", Cursor: v.Cursors["orders"]}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{jsonText(live), jsonText(next)} {
		if strings.Contains(raw, "status") || strings.Contains(raw, "restricted") || strings.Contains(raw, "states") || !strings.Contains(raw, "\"id\"") {
			t.Fatal(raw)
		}
	}
	if len(next.(documentPageResult).Result.Rows) != 1 {
		t.Fatal(next)
	}
	// Keeping a block ID and query while switching to a different column
	// must not expand a previous selection.
	rebound := cmd.Patch.Put[0]
	rebound.Fields = []string{"status"}
	_, err = s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{rebound}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.loadDocument(reader, "", gjagent.DocumentRef{ID: ref.ID}); !errors.Is(err, errDocumentAccess) {
		t.Fatal("selection followed a different column", err)
	}
}

func TestDocumentMixedLegacyAndAgentViews(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	out, err := s.documentCommand(owner, "", filteredOrders())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	full, err := s.loadDocument(owner, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	full.Document.Blocks[len(full.Document.Blocks)-1].Title = "Private summary"
	full.checkpoint = &documentCheckpointInfo{Source: "agent"}
	full.sections = documentSectionsForSave(documentView{}, full)
	filtered, err := s.visibleDocument(owner, reader, "", full, true)
	if err != nil || len(filtered.Document.Blocks) != 1 || filtered.Document.Blocks[0].ID != "total" || filtered.Document.Blocks[0].Title != "" {
		t.Fatal(err, jsonText(filtered))
	}
	// A pre-release revision has no author verification. A grant from
	// before the upgrade must not reactivate even for a readable metric.
	docShare(t, f, ref, docViewer, "")
	for _, body := range []string{jsonText(full.Document), jsonText(storedDocumentRevision{WorkDocument: full.Document, Sections: full.sections})} {
		_, err := s.internalStoreRows(owner, s.storeQuery("document_revisions", "id").
			Where(gql.Eq("id", documentRevisionKey(ref.ID, ref.Revision))).Update(map[string]any{"body": body}))
		if err != nil {
			t.Fatal(err)
		}
		if v, err := s.loadDocument(owner, "", ref); err != nil || !v.Access.PrivateOnly {
			t.Fatal("owner must retain the private document", err)
		}
		if _, err := s.loadDocument(reader, "", ref); !errors.Is(err, errDocumentAccess) {
			t.Fatal("legacy grant released unverified data", err)
		}
	}
}

func TestDocumentSectionsChangeWithPermissions(t *testing.T) {
	f := mixedAccessFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	out, err := s.documentCommand(owner, "", filteredOrders())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	docShare(t, f, ref, docViewer, "")
	first, err := s.loadDocument(reader, "", ref)
	if err != nil || len(first.Document.Blocks) != 1 {
		t.Fatal(first, err)
	}
	for _, label := range []string{"read", "dispatch"} {
		d := s.workspaceDirectory
		p, err := d.currentPolicy(t.Context(), f.owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		p.Assignments[f.member.owner()] = label
		if _, err = d.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.loadDocument(reader, "", ref); err == nil {
			t.Fatal("stale permission context could open the document")
		}
		reader = f.scoped(t, f.reader)
		v, err := s.loadDocument(reader, "", ref)
		if err != nil || v.Access.Grant != first.Access.Grant || v.Access.Limited != (label == "dispatch") {
			t.Fatal(label, err, jsonText(v))
		}
		if label == "dispatch" && (len(v.Document.Blocks) != 1 || strings.Contains(jsonText(v), "filter_status")) {
			t.Fatal(jsonText(v))
		}
	}
}

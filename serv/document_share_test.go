package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func docShare(t *testing.T, f *shareFixture, ref gjagent.DocumentRef, mode, capture string) documentAudience {
	t.Helper()
	ctx := f.scoped(t, f.manager)
	a, err := f.svc.manageDocumentShares(ctx, "", documentCommand{Action: "access", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	cmd := documentCommand{Action: "share", DocumentRef: ref, Capture: capture, Sharing: &documentShareChange{Version: a.Version, Mode: mode, Recipient: f.member.owner()}}
	out, err := f.svc.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal("share", mode, err)
	}
	b := out.(documentAudience)
	if b.Version == a.Version || len(b.Recipients) != 1 || b.Recipients[0].Member != f.member.owner() || b.Recipients[0].Mode != mode {
		t.Fatal(b)
	}
	if _, err = f.svc.documentCommand(ctx, "", cmd); !errors.Is(err, errDocumentConflict) {
		t.Fatal("accepted stale audience", err)
	}
	return b
}

func TestDocumentSharing(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	run := func(ctx context.Context, c documentCommand) any {
		t.Helper()
		v, err := s.documentCommand(ctx, "", c)
		if err != nil {
			t.Fatal(c.Action, err)
		}
		return v
	}
	deny := func(ctx context.Context, c documentCommand) {
		t.Helper()
		if _, err := s.documentCommand(ctx, "", c); err == nil {
			t.Fatal("unexpected access", c.Action)
		}
	}
	cmd := orderDocument()
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status,updated_at) VALUES(1,'secret','2026-05-12')"); err != nil {
		t.Fatal(err)
	}
	first := run(withRunThread(owner, f.tid, "private-run"), cmd).(documentView)
	ref := first.Document.DocumentRef
	cap := run(owner, documentCommand{Action: "capture", DocumentRef: ref, Digest: first.Snapshot.Digest}).(documentView)
	live := documentCommand{Action: "live", DocumentRef: ref}
	frozen := documentCommand{Action: "frozen", DocumentRef: ref, Capture: cap.Capture}
	edit := documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Revised"}}
	deny(reader, live)
	for _, recipient := range []string{"", f.owner.owner(), "99999999999", "team:1"} {
		deny(owner, documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Mode: docViewer, Recipient: recipient}})
	}
	deny(withAgentCaller(owner), documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Mode: docEditor, Recipient: f.member.owner()}})
	docShare(t, f, ref, docReport, cap.Capture)
	deny(reader, live)
	deny(reader, edit)
	deny(reader, documentCommand{Action: "frozen", DocumentRef: ref, Capture: "another"})
	if err := s.streamDocument(reader, "", httptest.NewRecorder(), documentCommand{DocumentRef: ref, Action: "subscribe"}); err == nil {
		t.Fatal("report subscription")
	}
	report := run(reader, frozen).(documentView)
	if report.Origin != nil || len(report.Document.Definitions) != 0 || report.Head != ref.Revision || report.Snapshot.ExecutionID != cap.Snapshot.ExecutionID {
		t.Fatal("report disclosed private metadata")
	}
	changed := run(owner, edit).(documentView)
	if run(reader, frozen).(documentView).Head != 1 {
		t.Fatal("pinned reader saw a later revision")
	}
	rows, err := s.listDocuments(reader, "")
	if err != nil || len(rows) != 1 || rows[0].Capture != cap.Capture || rows[0].Title != first.Document.Title {
		t.Fatal(rows, err)
	}
	ref = changed.Document.DocumentRef
	docShare(t, f, ref, docViewer, "")
	deny(reader, live)
	deny(reader, frozen)
	live.DocumentRef, edit.DocumentRef = ref, ref
	edit.Patch.Title = "Forbidden"
	view := run(reader, live).(documentView)
	if view.Access.Role != docViewer || view.Origin.Author != f.owner.owner() || view.Origin.Thread != "" || view.Origin.Run != "" {
		t.Fatal(view.Origin, view.Access)
	}
	deny(reader, edit)
	deny(reader, documentCommand{Action: "capture", DocumentRef: ref, Digest: view.Snapshot.Digest})
	deny(reader, documentCommand{Action: "access", DocumentRef: ref})
	deny(reader, documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Mode: docEditor, Recipient: f.member.owner()}})
	history := run(reader, documentCommand{Action: "history", DocumentRef: ref})
	if strings.Contains(jsonText(history), cap.Capture) {
		t.Fatal(history)
	}
	guard := new(documentReadGuard)
	run(context.WithValue(reader, documentReadGuardKey{}, guard), live)
	if !guard.current(reader, s, "") {
		t.Fatal("authorized read blocked")
	}
	a := docShare(t, f, ref, docEditor, "")
	if guard.current(reader, s, "") {
		t.Fatal("buffer released after grant replacement")
	}
	edit.Patch.Title = "From editor"
	run(withRunThread(reader, "other-thread", "other-run"), edit)
	latest := run(owner, documentCommand{Action: "live", DocumentRef: gjagent.DocumentRef{ID: ref.ID}}).(documentView)
	if latest.Origin.Author != f.member.owner() || latest.Origin.Thread != "" || latest.Origin.Run != "" || latest.Document.Title != "From editor" || latest.Access.Role != docOwner {
		t.Fatal(latest.Origin, latest.Document.Title)
	}
	revoke := documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}
	deny(reader, revoke)
	run(owner, revoke)
	deny(reader, live)
	deny(reader, edit)
	if rows, err = s.listDocuments(reader, ""); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestDocumentSharingAuthority(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner := f.scoped(t, f.manager)
	v, err := s.documentCommand(owner, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := v.(documentView).Document.DocumentRef
	docShare(t, f, ref, docEditor, "")
	hs := &HttpService{}
	hs.Store(s)
	api := hs.AgentDocuments(nil, nil)
	read := func(ctx context.Context, want int) {
		t.Helper()
		r := shareRequest(api, ctx, routeAgentDocuments, jsonText(documentCommand{Action: "live", DocumentRef: ref}))
		if r.Code != want || want != 200 && strings.Contains(r.Body.String(), "Orders") {
			t.Fatal(r.Code, r.Body)
		}
		list := shareRequest(api, ctx, routeAgentDocuments, "")
		if strings.Contains(list.Body.String(), "Orders") != (want == 200) {
			t.Fatal("list", list.Code, list.Body)
		}
	}
	read(f.reader, 200)
	if _, err := s.loadDocument(f.scoped(t, f.reader), "other", ref); err == nil {
		t.Fatal("namespace")
	}
	d := s.workspaceDirectory
	for _, m := range []workspaceMembership{f.member, f.owner} {
		p, err := d.currentPolicy(t.Context(), f.owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		delete(p.Assignments, m.owner())
		if p, err = d.savePolicy(t.Context(), m.ID, 0, p); err != nil {
			t.Fatal(err)
		}
		read(f.reader, 404)
		p.Assignments[m.owner()] = "read"
		if _, err = d.savePolicy(t.Context(), m.ID, 0, p); err != nil {
			t.Fatal(err)
		}
		read(f.reader, 200)
	}
	other, err := d.create(t.Context(), f.target, "Different")
	if err != nil {
		t.Fatal(err)
	}
	read(context.WithValue(f.reader, workspaceRequestedKey{}, other), 404)
	for _, role := range []string{"", "member"} {
		if _, err = d.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
	}
	read(f.reader, 404)
}

func TestDocumentCollaboration(t *testing.T) {
	t.Run("managed", func(t *testing.T) {
		f := newShareFixture(t)
		db := f.svc.dbs()["app"]
		db.SetMaxOpenConns(1)
		if err := configureManagedArtifactSQLite(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		checkConcurrentDocumentSaves(t, f)
	})
	t.Run("rollback_journal", func(t *testing.T) {
		f := newShareFixture(t)
		// Keep two independent connections with no busy timeout. Load the
		// schema on both before racing a commit against permission checks.
		d := f.svc.workspaceDirectory
		d.db.SetMaxOpenConns(2)
		account := workAccountID(f.scoped(t, f.reader))
		conn, err := d.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.grant(t.Context(), f.member.owner(), account)
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		checkConcurrentDocumentSaves(t, f)
	})
}

func checkConcurrentDocumentSaves(t *testing.T, f *shareFixture) {
	s := f.svc
	owner, editor := f.scoped(t, f.manager), f.scoped(t, f.reader)
	out, err := s.documentCommand(owner, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	a := docShare(t, f, ref, docEditor, "")
	base, err := s.loadDocument(editor, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	change := func(id, title string) documentCommand {
		return documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Rename: map[string]string{id: title}}}
	}
	// Both callers submit against the same immutable base.
	results := make(chan error, 2)
	for _, req := range []struct {
		ctx context.Context
		c   documentCommand
	}{{owner, change("intro", "Owner note")}, {editor, change("chart", "Reviewer chart")}} {
		go func() { _, err := s.documentCommand(req.ctx, "", req.c); results <- err }()
	}
	for range 2 {
		if err = <-results; err != nil {
			t.Error(err)
		}
	}
	next, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: ref.ID})
	if err != nil || next.Head != 3 || next.Document.Blocks[0].Title != "Owner note" || next.Document.Blocks[2].Title != "Reviewer chart" {
		t.Fatal(next.Head, err)
	}
	for _, id := range []string{"intro", "chart", "detail"} {
		if _, err = s.documentCommand(editor, "", change(id, "Overwrite")); !errors.Is(err, errDocumentConflict) {
			t.Fatal("expected semantic conflict", id, err)
		}
	}
	draft, err := base.Document.Apply(*change("metric", "Late").Patch, nil)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := s.prepareDocumentEdit(editor, "", base, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}); err != nil {
		t.Fatal(err)
	}
	if err = s.commitDocument(editor, "", staged); !errors.Is(err, errDocumentConflict) {
		t.Fatal("revoked edit committed", err)
	}
}

func TestDocumentSharedAction(t *testing.T) {
	f, owner := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	reader := f.scoped(t, f.reader)
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES (1,'open')"); err != nil {
		t.Fatal(err)
	}
	o, err := s.documentCommand(owner, "", orderForm())
	if err != nil {
		t.Fatal(err)
	}
	ref := o.(documentView).Document.DocumentRef
	docShare(t, f, ref, docViewer, "")
	cmd := documentCommand{Action: "submit", DocumentRef: ref, Submission: &documentSubmission{"route", taskRandomHex(), map[string]any{"id": 1.0, "status": "held"}}}
	if _, err = s.documentCommand(reader, "", cmd); err == nil {
		t.Fatal("viewer submitted")
	}
	docShare(t, f, ref, docEditor, "")
	x, err := s.documentCommand(reader, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	r := x.(documentActionReceipt)
	if r.Status != "pending" || r.Actor != f.member.owner() {
		t.Fatal(r)
	}
	if _, err = s.decideApproval(owner, r.Approval.ID, "approve", r.Approval.Hash); err == nil {
		t.Fatal("owner claimed editor's action")
	}
	docShare(t, f, ref, docViewer, "")
	docShare(t, f, ref, docEditor, "")
	if _, err = s.decideApproval(reader, r.Approval.ID, "approve", r.Approval.Hash); err == nil || orderStatus(t, s.dbs()["app"], 1) != "open" {
		t.Fatal("revived prior action")
	}
	cmd.Submission.RequestID = taskRandomHex()
	x, err = s.documentCommand(reader, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	r = x.(documentActionReceipt)
	if _, err = s.decideApproval(reader, r.Approval.ID, "approve", r.Approval.Hash); err != nil || orderStatus(t, s.dbs()["app"], 1) != "held" {
		t.Fatal("editor could not approve fresh submission", err)
	}
}

func TestDocumentShareHTTP(t *testing.T) {
	f := newShareFixture(t)
	hs := &HttpService{}
	hs.Store(f.svc)
	route := hs.AgentDocuments(nil, nil)
	var v documentView
	r := shareRequest(route, f.manager, routeAgentDocuments, jsonText(orderDocument()))
	if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil || r.Code != 200 {
		t.Fatal(r.Code, err)
	}
	c := documentCommand{Action: "share", DocumentRef: v.Document.DocumentRef, Sharing: &documentShareChange{Mode: docViewer, Recipient: f.member.owner()}}
	request := httptest.NewRequest("POST", routeAgentDocuments, strings.NewReader(jsonText(c))).WithContext(f.manager)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://elsewhere.invalid")
	w := httptest.NewRecorder()
	route.ServeHTTP(w, request)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	r = shareRequest(route, f.manager, routeAgentDocuments, jsonText(c))
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
}

func TestDocumentSharingProvenance(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner := f.scoped(t, f.manager)
	out, err := s.documentCommand(owner, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	out, err = s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Remove: []string{"metric", "chart", "detail"}}})
	if err != nil {
		t.Fatal(err)
	}
	ref = out.(documentView).Document.DocumentRef
	check := func() {
		t.Helper()
		v, err := s.loadDocument(owner, "", ref)
		if err != nil || len(v.evidence) != 0 || len(v.dependencies) == 0 {
			t.Fatal("lost original sources", err)
		}
		docShare(t, f, ref, docViewer, "")
		if _, err = s.loadDocument(f.scoped(t, f.reader), "", ref); err != nil {
			t.Fatal(err)
		}
	}
	check()
	// Simulate the additive upgrade of a document with only per-revision evidence.
	if _, err = s.internalStoreRows(owner, s.storeQuery("document_revisions", "id").Where(gql.Eq("document_id", ref.ID)).Update(map[string]any{"dependencies": ""})); err != nil {
		t.Fatal(err)
	}
	// A source from a private chat cannot be reconstructed from the saved
	// definitions. The owner still has to satisfy the historical reads.
	if v, err := s.loadDocument(owner, "", ref); err != nil || !v.Access.PrivateOnly || len(v.dependencies) == 0 {
		t.Fatal("legacy owner access", err)
	}
	if _, err = s.loadDocument(f.scoped(t, f.reader), "", ref); !errors.Is(err, errDocumentAccess) {
		t.Fatal("incomplete evidence allowed an existing share", err)
	}
	d := s.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(p.Assignments, f.member.owner())
	if _, err = d.savePolicy(t.Context(), f.member.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	reader := f.scoped(t, f.reader)
	if _, err = s.loadDocument(reader, "", ref); !errors.Is(err, errDocumentAccess) {
		t.Fatal("derived note remained visible", err)
	}
	if list, err := s.listDocuments(reader, ""); len(list) != 0 || err != nil && !errors.Is(err, errDocumentAccess) {
		t.Fatal("leaked title", list, err)
	}
}

func TestDocumentSharedStreamRevocation(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner := f.scoped(t, f.manager)
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(1,'open')"); err != nil {
		t.Fatal(err)
	}
	out, err := s.documentCommand(owner, "", queueDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	a := docShare(t, f, ref, docViewer, "")
	ctx, cancel := context.WithTimeout(f.scoped(t, f.reader), 10*time.Second)
	defer cancel()
	w := &documentStreamRecorder{ResponseRecorder: httptest.NewRecorder(), frames: make(chan string, 8)}
	done := make(chan error, 1)
	go func() { done <- s.streamDocument(ctx, "", w, documentCommand{Action: "subscribe", DocumentRef: ref}) }()
	select {
	case frame := <-w.frames:
		if !strings.Contains(frame, "event: change") {
			t.Fatal(frame)
		}
	case err := <-done:
		t.Fatal("premature close", err)
	case <-ctx.Done():
		t.Fatal("subscription timeout")
	}
	if _, err = s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(2,'open')"); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil || ctx.Err() != nil || len(w.frames) != 0 || !strings.Contains(w.Body.String(), "event: complete") {
		t.Fatal("stream after revocation", err, ctx.Err(), len(w.frames), w.Body)
	}
}

func TestDocumentSharedCacheGrant(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	run := func(ctx context.Context, cmd documentCommand) documentView {
		t.Helper()
		out, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatal(err)
		}
		return out.(documentView)
	}
	ref := run(owner, filteredOrders()).Document.DocumentRef
	docShare(t, f, ref, docViewer, "")
	cmd := documentCommand{Action: "live", DocumentRef: ref}
	run(owner, cmd)
	cmd.Action = "change"
	if len(run(reader, cmd).Snapshot.CachedAt) != 0 {
		t.Fatal("shared owner's cache")
	}
	if len(run(reader, cmd).Snapshot.CachedAt) != 3 {
		t.Fatal("missed same-grant cache")
	}
	docShare(t, f, ref, docViewer, "")
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status,updated_at) VALUES(1,'open','2026-05-03')"); err != nil {
		t.Fatal(err)
	}
	snap := run(reader, cmd).Snapshot
	if len(snap.CachedAt) != 0 || string(snap.Results["all"].Rows[0]["count_id"]) != "1" {
		t.Fatal("reused a prior grant's results", snap)
	}
}

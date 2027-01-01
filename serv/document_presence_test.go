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
	"github.com/dosco/graphjin/core/v4"
)

type presenceRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (w *presenceRecorder) Write(p []byte) (int, error) {
	select {
	case w.frames <- string(p):
		return len(p), nil
	default:
		return 0, errors.New("too many frames")
	}
}
func (w *presenceRecorder) next(t *testing.T, accept func(documentPresence) bool) documentPresence {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case raw := <-w.frames:
			if raw == ": ping\n\n" {
				continue
			}
			if accept == nil && strings.Contains(raw, "event: access") {
				return documentPresence{}
			}
			body, ok := strings.CutPrefix(raw, "event: presence\ndata: ")
			var frame documentPresence
			if !ok || json.Unmarshal([]byte(body), &frame) != nil || frame.Session == "" || strings.Contains(raw, "private") || strings.Contains(raw, "text") || strings.Contains(raw, "grant") {
				t.Fatal("unsafe presence event", raw)
			}
			if accept != nil && accept(frame) {
				return frame
			}
		case <-timer.C:
			t.Fatal("no presence frame")
		}
	}
}

func TestDocumentRealtime(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	hs := &HttpService{}
	hs.Store(s)
	handler := hs.AgentDocuments(nil, nil)
	owner, editor := f.scoped(t, f.manager), f.scoped(t, f.reader)
	note := gjagent.DocumentBlock{Kind: "markdown", ID: "note", Title: "Brief", Text: "🚚 private note"}
	sheet := gjagent.DocumentBlock{Kind: "spreadsheet", ID: "plan", Title: "Capacity", Sheet: &gjagent.DocumentSheet{Cells: map[string]any{"A1": 2.0, "A2": 3.0, "B1": "=A1*A2"}}}
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "private", Put: []gjagent.DocumentBlock{note, sheet}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := raw.(documentView).Document.DocumentRef
	join := documentCommand{Action: "collaborate", DocumentRef: ref}
	if err = s.collaborateDocument(editor, "", httptest.NewRecorder(), join); err == nil {
		t.Fatal("unshared")
	}
	a := docShare(t, f, ref, docEditor, "")
	open := func(c context.Context) (*presenceRecorder, string, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithCancel(c)
		r := httptest.NewRequest("POST", routeAgentDocuments, strings.NewReader(jsonText(join))).WithContext(ctx)
		r.Header.Set("Accept", "text/event-stream")
		r.Header.Set("Content-Type", "application/json")
		w := &presenceRecorder{httptest.NewRecorder(), make(chan string, 32)}
		done := make(chan struct{})
		go func() { defer close(done); handler.ServeHTTP(w, r) }()
		closeStream := func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("stream leaked")
			}
		}
		t.Cleanup(closeStream)
		frame := w.next(t, func(v documentPresence) bool { return v.Head >= ref.Revision })
		return w, frame.Session, closeStream
	}
	w1, one, _ := open(f.manager)
	w2, two, closeEditor := open(f.reader)
	captured, err := s.documentCommand(owner, "", documentCommand{Action: "capture", DocumentRef: ref, Digest: raw.(documentView).Snapshot.Digest})
	if err != nil {
		t.Fatal(err)
	}
	latest := captured.(documentView).Capture
	if latest == "" {
		t.Fatal("missing capture ID")
	}
	w1.next(t, func(v documentPresence) bool { return v.Latest == latest })
	if one == two {
		t.Fatal("reused session")
	}
	cursor := documentCommand{Action: "cursor", DocumentRef: ref, Session: two, Cursor: &documentPosition{Block: "note", Start: 1, End: 3}}
	if _, err = s.documentCommand(owner, "", cursor); err == nil {
		t.Fatal("stolen cursor")
	}
	if _, err = s.documentCommand(editor, "other", cursor); err == nil {
		t.Fatal("namespace")
	}
	for _, pos := range []documentPosition{{"note", -1, 0, ""}, {"note", 2, 1, ""}, {"note", 0, 15, ""}, {"note", 0, 0, "A1"}, {"plan", 0, 0, "Z101"}, {"missing", 0, 0, ""}} {
		bad := cursor
		bad.Cursor = &pos
		if _, err = s.documentCommand(editor, "", bad); err == nil {
			t.Fatal("invalid position", pos)
		}
	}
	if r := shareRequest(handler, f.reader, routeAgentDocuments, jsonText(cursor)); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	frame := w1.next(t, func(v documentPresence) bool { return len(v.Cursors) == 1 })
	if frame.Cursors[0].Member != f.member.owner() || frame.Cursors[0].documentPosition != *cursor.Cursor || frame.Session != one {
		t.Fatal(frame)
	}
	cursor.Cursor = &documentPosition{Block: "plan", Cell: "C4"}
	if _, err = s.documentCommand(editor, "", cursor); err != nil {
		t.Fatal(err)
	}
	w1.next(t, func(v documentPresence) bool { return len(v.Cursors) == 1 && v.Cursors[0].Cell == "C4" })
	save := func(ctx context.Context, session, body, key string, n float64) documentView {
		t.Helper()
		b := note
		b.Text = body
		result, err := s.documentCommand(ctx, "", documentCommand{Action: "edit", Session: session, DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{b}, Sheets: []gjagent.DocumentSheetEdit{{ID: "plan", Cells: map[string]any{key: n}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return result.(documentView)
	}
	save(owner, one, "🚚 private briefing", "A1", 4)
	if frame := w2.next(t, func(v documentPresence) bool { return v.Head == 2 }); frame.Latest != "" {
		t.Fatalf("owner capture exposed to editor: %+v", frame)
	}
	if _, err = s.documentCommand(editor, "", cursor); !errors.Is(err, errDocumentConflict) {
		t.Fatal("accepted stale position", err)
	}
	merged := save(editor, two, "📦 private note", "A2", 5)
	if merged.Document.Blocks[0].Text != "📦 private briefing" || jsonText(merged.Snapshot.Sheets["plan"].Values["B1"]) != "20" {
		t.Fatal(merged.Document, merged.Snapshot.Sheets)
	}
	w1.next(t, func(v documentPresence) bool { return v.Head == 3 && len(v.Cursors) == 0 })
	cursor.Revision = 3
	if _, err = s.documentCommand(editor, "", cursor); err != nil {
		t.Fatal(err)
	}
	w1.next(t, func(v documentPresence) bool { return len(v.Cursors) == 1 })
	if _, err = s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}); err != nil {
		t.Fatal(err)
	}
	w2.next(t, nil)
	closeEditor()
	w1.next(t, func(v documentPresence) bool { return len(v.Cursors) == 0 })
	if _, err = s.documentCommand(editor, "", cursor); err == nil {
		t.Fatal("revoked cursor")
	}
	ref.Revision = 3
	docShare(t, f, ref, docViewer, "")
	join.Revision = 3
	_, token, closeViewer := open(f.reader)
	cursor.Session = token
	if _, err = s.documentCommand(editor, "", cursor); err == nil {
		t.Fatal("viewer published")
	}
	closeViewer()
	docShare(t, f, ref, docEditor, "")
	cursor.Session = two
	if _, err = s.documentCommand(editor, "", cursor); err == nil {
		t.Fatal("prior session revived")
	}
}

func openDocumentPresence(t *testing.T, s *graphjinService, reader context.Context, ref gjagent.DocumentRef) (*presenceRecorder, documentPresence) {
	t.Helper()
	ctx, cancel := context.WithCancel(reader)
	w := &presenceRecorder{httptest.NewRecorder(), make(chan string, 16)}
	done := make(chan error, 1)
	go func() {
		done <- s.collaborateDocument(ctx, "", w, documentCommand{Action: "collaborate", DocumentRef: ref})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("stream leaked")
		}
	})
	return w, w.next(t, func(p documentPresence) bool { return p.Head == ref.Revision })
}

func TestDocumentPresenceReconcilesIdleReplica(t *testing.T) {
	f := newShareFixture(t)
	owner := f.scoped(t, f.manager)
	note := gjagent.DocumentBlock{Kind: "markdown", ID: "note", Text: "private"}
	out, err := f.svc.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Brief", Put: []gjagent.DocumentBlock{note}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	docShare(t, f, ref, docViewer, "")

	// A separate hub shares the installation store but never receives the
	// writer's local wakeups. Only the periodic check can see these changes.
	replica := f.svc.stagedView()
	reader := f.scoped(t, f.reader)
	// Measure the existing domain operations so the limits don't depend on
	// the number of queries used by a particular permission implementation.
	guard := new(documentReadGuard)
	probe, calls := core.WithDatabaseCallCounter(context.WithValue(reader, documentReadGuardKey{}, guard))
	if _, err := replica.loadDocument(probe, "", ref); err != nil {
		t.Fatal(err)
	}
	load := calls()
	if !guard.current(probe, replica, "") {
		t.Fatal("grant is not current")
	}
	check := calls() - load
	ctx, streamCalls := core.WithDatabaseCallCounter(reader)
	w, first := openDocumentPresence(t, replica, ctx, ref)
	opening := streamCalls()
	if opening > load+check {
		t.Fatalf("opening cost %d database calls, want at most one load (%d) and one check (%d)", opening, load, check)
	}
	select {
	case raw := <-w.frames:
		if raw != ": ping\n\n" {
			t.Fatalf("unexpected idle frame %q", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no idle heartbeat")
	}
	if idle := streamCalls() - opening; idle > check {
		t.Fatalf("idle poll cost %d database calls, want at most one check (%d)", idle, check)
	}
	out, err = f.svc.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "New title"}})
	if err != nil {
		t.Fatal(err)
	}
	ref = out.(documentView).Document.DocumentRef
	w.next(t, func(p documentPresence) bool { return p.Session == first.Session && p.Head == ref.Revision })
	// Even a replacement for the same reader at the same head must end
	// the old session.
	docShare(t, f, ref, docEditor, "")
	w.next(t, nil)
}

func TestDocumentPresenceDisabledLogin(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	person, err := s.accounts.create(t.Context(), "casey@example.test", inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	p, err := d.register(t.Context(), s.localPrincipal(person))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.setMember(t.Context(), f.owner.ID, p.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	members, err := d.memberships(t.Context(), p)
	if err != nil || len(members) != 1 {
		t.Fatal("local membership", err)
	}
	local := context.WithValue(t.Context(), localAccountKey{}, person.ID)
	local = context.WithValue(local, localAccountInstanceKey{}, person.InstanceID)
	local = s.workspaceContext(local, p, members[0])
	external := f.scoped(t, f.reader)
	// The local user owns one document and reads another. Disabling only
	// their login leaves both memberships and document grants in place.
	open := func(owner, reader context.Context) *presenceRecorder {
		t.Helper()
		note := gjagent.DocumentBlock{Kind: "markdown", ID: "note", Text: "private"}
		out, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Brief", Put: []gjagent.DocumentBlock{note}}})
		if err != nil {
			t.Fatal(err)
		}
		ref := out.(documentView).Document.DocumentRef
		id, _ := artifactUserID(reader)
		if _, err := s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{Recipient: id, Mode: docViewer}}); err != nil {
			t.Fatal(err)
		}
		w, _ := openDocumentPresence(t, s, reader, ref)
		return w
	}
	owned, shared := open(local, external), open(external, local)
	disabled := *person
	disabled.Disabled = true
	if err := s.accounts.store.upsert(t.Context(), accountKind, person.ID, &disabled, time.Time{}); err != nil {
		t.Fatal(err)
	}
	owned.next(t, nil)
	shared.next(t, nil)
}

func TestDocumentPresenceCoalescesEditsOnly(t *testing.T) {
	var h documentHub
	key := documentRoomKey{"account", "", "doc"}
	p := &documentPeer{member: "reader", wake: make(chan struct{}, 1)}
	token, err := h.join(key, p)
	if err != nil {
		t.Fatal(err)
	}
	defer h.leave(key, token)
	release, err := h.beginEdit(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	h.changed(key)
	h.changed(key)
	if len(p.wake) != 0 {
		t.Fatal("woke readers during queued edits")
	}
	h.audienceChanged(key)
	select {
	case <-p.wake:
	default:
		t.Fatal("delayed access change")
	}
	release()
	select {
	case <-p.wake:
	default:
		t.Fatal("missed final revision")
	}
}

func TestDocumentCursorExpiry(t *testing.T) {
	var h documentHub
	key := documentRoomKey{"a", "ns", "doc"}
	now := time.Now()
	view := documentView{Head: 1, Document: gjagent.WorkDocument{
		Blocks: []gjagent.DocumentBlock{{ID: "a", Kind: "markdown", Text: "Shared note"}},
	}}
	one, _ := h.join(key, &documentPeer{member: "1"})
	two, _ := h.join(key, &documentPeer{member: "2", revision: 1, position: documentPosition{Block: "a"}, until: now.Add(documentCursorTTL)})
	if len(h.snapshot(key, one, view, now).Cursors) != 1 || len(h.snapshot(key, one, view, now.Add(documentCursorTTL)).Cursors) != 0 {
		t.Fatal("cursor lease")
	}
	h.leave(key, two)
	h.leave(key, one)
	if len(h.rooms) != 0 || h.count != 0 {
		t.Fatal("room leaked")
	}
}

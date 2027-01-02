package serv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func maintenanceFixture(t *testing.T, f *shareFixture, ctx context.Context, edits, refresh string) documentView {
	t.Helper()
	s := f.svc
	out, err := s.documentCommand(ctx, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	p := &gjagent.DocumentMaintenance{Purpose: "Weekly operations for the owner", Edits: edits, Refresh: refresh, Checkpoints: "on_change", Protected: []string{"metric"}}
	c := documentCommand{Action: "maintenance", DocumentRef: ref, Maintenance: p}
	if _, e := s.documentCommand(withAgentCaller(ctx), "", c); e == nil {
		t.Fatal("agent granted itself a policy")
	}
	if _, err = s.documentCommand(ctx, "", c); err != nil {
		t.Fatal(err)
	}
	if _, e := s.documentCommand(ctx, "", c); e == nil {
		t.Fatal("stale owner update")
	}
	c.Revision++
	if _, err = s.documentCommand(ctx, "", c); err != nil {
		t.Fatal(err)
	}
	v, err := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: ref.ID})
	if err != nil || v.Head != 2 || v.Origin.Checkpoint == nil || v.Origin.Checkpoint.Kind != "policy" || documentHash(v.maintenance) != documentHash(p) {
		t.Fatal(v.Origin, err)
	}
	return v
}

func TestDocumentMaintenancePolicy(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := maintenanceFixture(t, f, ctx, "disabled", "manual")
	ref := v.Document.DocumentRef
	tools := documentTools{s: s}
	for _, req := range []gjagent.DocumentRequest{{Tool: "refresh_document", DocumentRef: ref, Rolling: "saved"}, {Tool: "edit_document", DocumentRef: ref, Selected: "intro", Instruction: "Change title"}} {
		if _, err := tools.DocumentTool(withRunThread(withAgentCaller(ctx), f.tid, "run"), req); err == nil {
			t.Fatal("agent ignored owner restrictions")
		}
	}
	live, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.documentCommand(ctx, "", documentCommand{Action: "capture", DocumentRef: ref, Digest: live.(documentView).Snapshot.Digest, Label: "Board approved May"})
	if err != nil || saved.(documentView).Snapshot.Checkpoint.Kind != "decision" {
		t.Fatal(saved, err)
	}
	pin := saved.(documentView)
	if _, err = s.scheduledDocument(ctx, scheduledDocumentReport{DocumentRef: ref, Capture: pin.Capture}); err == nil {
		t.Fatal("manual-only schedule")
	}
	docShare(t, f, ref, docEditor, "")
	other := f.scoped(t, f.reader)
	if _, err = s.documentCommand(other, "", documentCommand{Action: "maintenance", DocumentRef: ref, Maintenance: v.maintenance}); err == nil {
		t.Fatal("editor changed policy")
	}
	if view, err := s.loadDocument(other, "", ref); err != nil || strings.Contains(jsonText(view), v.maintenance.Purpose) {
		t.Fatal("editor policy privacy", err)
	}
	old, err := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: ref.ID, Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := old.Document.Apply(gjagent.DocumentPatch{Title: "Stale agent"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := s.prepareDocumentChange(ctx, "", old, draft, true); e == nil {
		t.Fatal("rebased through policy change")
	}
	if _, err = s.documentCommand(other, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Human revision"}}); err != nil {
		t.Fatal(err)
	}
	ref.Revision++
	if _, err = s.documentCommand(ctx, "", documentCommand{Action: "restore", DocumentRef: ref, RestoreRevision: 1}); err != nil {
		t.Fatal(err)
	}
	ref.Revision++
	head, err := s.loadDocument(ctx, "", ref)
	if err != nil || documentHash(head.maintenance) != documentHash(v.maintenance) || head.Origin.Checkpoint.Source != "restore" {
		t.Fatal(head.Origin, err)
	}
}

func TestDocumentMaintenanceApproval(t *testing.T) {
	for _, scenario := range []string{"approve", "reject", "changed", "audience", "expired", "rollback", "concurrent"} {
		t.Run(scenario, func(t *testing.T) {
			f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
			s := f.svc
			db := s.dbs()["app"]
			db.SetMaxOpenConns(1)
			v := maintenanceFixture(t, f, ctx, "review", "chat")
			ref := v.Document.DocumentRef
			agent := withRunThread(withAgentCaller(ctx), f.tid, "run")
			if s.checkAgentEdit(agent, v, "metric") == nil || s.checkAgentEdit(agent, v, "intro") != nil {
				t.Fatal("selection")
			}
			draft, err := v.Document.Apply(gjagent.DocumentPatch{Title: "Held update"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			changed := draft
			changed.Blocks = append([]gjagent.DocumentBlock(nil), draft.Blocks...)
			changed.Blocks[1].Title = "Bypass"
			if _, err = s.prepareDocumentChange(agent, "", v, changed, true); err == nil {
				t.Fatal("unselected protected edit")
			}
			next, err := s.prepareDocumentChange(agent, "", v, draft, true)
			if err != nil {
				t.Fatal(err)
			}
			a, err := s.proposeDocumentEdit(agent, "", v, next)
			if err != nil {
				t.Fatal(err)
			}
			row, err := s.approvalRow(ctx, a.ID)
			if err != nil || strings.Contains(jsonText(approvalAPIRow(row, time.Now()))+jsonText(a), "Held update") {
				t.Fatal("proposal leaked into generic approval", err)
			}
			preview := documentCommand{Action: "proposal", DocumentRef: ref, ApprovalID: a.ID}
			if view, err := s.documentCommand(ctx, "", preview); err != nil || !strings.Contains(jsonText(view), "Held update") {
				t.Fatal("preview", err)
			}
			for _, denied := range []context.Context{agent, f.scoped(t, f.reader)} {
				if _, err := s.documentCommand(denied, "", preview); err == nil {
					t.Fatal("unauthorized preview")
				}
				if _, err := s.decideApproval(denied, a.ID, "approve", a.Hash); err == nil {
					t.Fatal("unauthorized approval")
				}
			}
			if _, err := s.decideApproval(ctx, a.ID, "approve", "wrong"); err == nil {
				t.Fatal("invalid hash")
			}
			if head, err := s.loadDocument(ctx, "", ref); err != nil || head.Head != 2 {
				t.Fatal("premature edit", err)
			}
			decide := func() error { _, e := s.decideApproval(ctx, a.ID, "approve", a.Hash); return e }
			switch scenario {
			case "approve":
				if err = decide(); err != nil {
					t.Fatal(err)
				}
				ref.Revision++
			case "reject":
				if _, err = s.decideApproval(ctx, a.ID, "reject", a.Hash); err != nil {
					t.Fatal(err)
				}
			case "changed":
				if _, err = s.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Human edit"}}); err != nil {
					t.Fatal(err)
				}
				ref.Revision++
			case "audience":
				docShare(t, f, ref, docEditor, "")
			case "expired":
				if _, err = db.Exec(`UPDATE "_graphjin_approvals" SET expires_at='2020-01-01T00:00:00Z' WHERE id=?`, a.ID); err != nil {
					t.Fatal(err)
				}
			case "rollback":
				crashExec(t, db, `CREATE TRIGGER fail_approval_edit BEFORE INSERT ON _graphjin_document_revisions
                    BEGIN SELECT RAISE(ABORT, 'injected checkpoint failure'); END`)
				if e := decide(); e == nil || !strings.Contains(e.Error(), "injected checkpoint failure") {
					t.Fatal(e)
				}
				stored, e := s.approvalRow(ctx, a.ID)
				if e != nil || approvalStatus(stored, time.Now()) != approvalStatusPending || stored["wait_until_us"] != row["wait_until_us"] || stored["wait_end"] != row["wait_end"] {
					t.Fatal("claim survived a failed save", e)
				}
				crashExec(t, db, "DROP TRIGGER fail_approval_edit")
				if e = decide(); e != nil {
					t.Fatal(e)
				}
				ref.Revision++
			case "concurrent":
				results := make(chan error, 2)
				for range 2 {
					go func() { results <- decide() }()
				}
				first, second := <-results, <-results
				if (first == nil) == (second == nil) {
					t.Fatal(first, second)
				}
				ref.Revision++
			}
			if decide() == nil {
				t.Fatal("stale or replayed edit succeeded")
			}
			if _, err = s.documentCommand(ctx, "", preview); err == nil {
				t.Fatal("stale preview")
			}
			head, err := s.loadDocument(ctx, "", ref)
			if err != nil || head.Head != ref.Revision {
				t.Fatal(err, head.Head)
			}
			approved := scenario == "approve" || scenario == "concurrent" || scenario == "rollback"
			if approved || scenario == "reject" {
				saved, e := s.approvalRow(ctx, a.ID)
				if e != nil || saved["wait_end"] != map[bool]string{true: approvalStatusApproved, false: approvalStatusRejected}[approved] ||
					int64MapValue(saved, "wait_until_us") >= int64MapValue(row, "wait_until_us") {
					t.Fatal("missing atomic document decision", e)
				}
			}
			if approved != (head.Document.Title == "Held update") || approved && (head.Origin.Checkpoint.Approval != a.ID || head.Origin.Thread != f.tid || head.maintenance == nil) {
				t.Fatal(head.Origin)
			}
		})
	}
}

func TestDocumentMaintenanceCheckpoints(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	db := s.dbs()["app"]
	db.SetMaxOpenConns(1)
	v := maintenanceFixture(t, f, ctx, "direct", "chat")
	ref := v.Document.DocumentRef
	tools := documentTools{s: s, clock: gjagent.DefaultOperatingContext(time.Date(2026, 6, 8, 15, 0, 0, 0, time.UTC))}
	refresh := func(period string, unchanged bool) string {
		t.Helper()
		r, err := tools.DocumentTool(withRunThread(withAgentCaller(ctx), f.tid, taskRandomHex()), gjagent.DocumentRequest{Tool: "refresh_document", DocumentRef: ref, Rolling: period})
		if err != nil || r.Ref == nil || *r.Ref != ref || r.Capture == "" || boolMapValue(mapFromAny(r.Value), "unchanged") != unchanged {
			t.Fatal(err, r)
		}
		return r.Capture
	}
	fixed := refresh("saved", false)
	if fixed != refresh("saved", true) {
		t.Fatal("fixed refresh duplicated")
	}
	week := refresh("last_week", false)
	tools.clock.AsOf = tools.clock.AsOf.Add(time.Hour)
	if week != refresh("last_week", true) {
		t.Fatal("wall time created duplicate")
	}
	if _, err := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES (1,'open','2026-05-30')"); err != nil {
		t.Fatal(err)
	}
	corrected := refresh("last_week", false)
	if corrected == week || corrected != refresh("last_week", true) {
		t.Fatal("baseline correction lost")
	}
	if _, err := db.Exec("INSERT INTO orders(id,status,updated_at) VALUES (2,'open','2026-06-03')"); err != nil {
		t.Fatal(err)
	}
	current := refresh("last_week", false)
	tools.clock.AsOf = tools.clock.AsOf.AddDate(0, 0, 7)
	saved, err := s.openCapture(ctx, v, refresh("last_week", false))
	if err != nil || saved.Snapshot.Window.Baseline != current || saved.Snapshot.Checkpoint.Source != "chat" {
		t.Fatal(err, saved.Snapshot.Window)
	}
	history, _, _, err := s.documentHistoryPage(ctx, ref.ID, "", "")
	if err != nil || len(history) != 8 {
		t.Fatal(len(history), err)
	}
}

// A recovered draft goes through the same service checks as a fresh author.
// Neither the model nor a stale journal entry can authorize a write.
func TestDocumentMaintenanceDirect(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := maintenanceFixture(t, f, ctx, "direct", "chat")
	ref := v.Document.DocumentRef
	docShare(t, f, ref, docEditor, "")
	editor := f.scoped(t, f.reader)
	tools := documentTools{s: s}
	attempt := func(base gjagent.DocumentRef, patch gjagent.DocumentPatch) (gjagent.DocumentReply, error) {
		t.Helper()
		current, e := s.loadDocument(editor, "", base)
		if e != nil {
			t.Fatal(e)
		}
		draft, e := current.Document.Apply(patch, nil)
		if e != nil {
			t.Fatal(e)
		}
		j := gjagent.WithStepJournal(withRunThread(withAgentCaller(editor), f.tid, "run"), func(ctx context.Context, step string, _ any, _ bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
			if step == "document_draft" {
				return json.Marshal(documentDraft{Grant: current.Access.Grant, Document: draft, Checked: true})
			}
			return call(ctx)
		})
		return tools.DocumentTool(j, gjagent.DocumentRequest{Tool: "edit_document", DocumentRef: base, Instruction: "Revise this report"})
	}
	if _, err := attempt(ref, gjagent.DocumentPatch{Rename: map[string]string{"metric": "Wrong"}}); err == nil {
		t.Fatal("journal bypassed protected target")
	}
	reply, err := attempt(ref, gjagent.DocumentPatch{Title: "Weekly review"})
	if err != nil || reply.Approval != nil || reply.Ref == nil || reply.Ref.Revision != ref.Revision+1 || reply.Ref.ID != ref.ID {
		t.Fatal(reply, err)
	}
	head, err := s.loadDocument(ctx, "", *reply.Ref)
	if err != nil || head.Origin.Checkpoint.Source != "agent" || head.Document.Title != "Weekly review" || head.maintenance == nil {
		t.Fatal(err)
	}
	p := *head.maintenance
	p.Edits = "disabled"
	if _, err = s.documentCommand(ctx, "", documentCommand{Action: "maintenance", DocumentRef: *reply.Ref, Maintenance: &p}); err != nil {
		t.Fatal(err)
	}
	if _, err = attempt(*reply.Ref, gjagent.DocumentPatch{Title: "Stale draft"}); err == nil {
		t.Fatal("an old draft bypassed a newer policy")
	}
}

func TestDocumentMaintenanceApprovalGrant(t *testing.T) {
	f, _ := formFixture(t, gjagent.WriteApprovalRequired)
	s, ctx := f.svc, f.scoped(t, f.reader)
	v := maintenanceFixture(t, f, ctx, "review", "chat")
	draft, err := v.Document.Apply(gjagent.DocumentPatch{Title: "Private proposal"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.prepareDocumentChange(ctx, "", v, draft, true)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.createThread(ctx, threadSpec{Title: "Private review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.proposeDocumentEdit(withRunThread(ctx, f.tid, "wrong-thread"), "", v, next); err == nil {
		t.Fatal("another member's thread")
	}
	a, err := s.proposeDocumentEdit(withRunThread(ctx, stringMapValue(thread, "id"), "another-run"), "", v, next)
	if err != nil {
		t.Fatal(err)
	}
	deny := func(ctx context.Context) {
		t.Helper()
		if _, e := s.documentCommand(ctx, "", documentCommand{Action: "proposal", DocumentRef: v.Document.DocumentRef, ApprovalID: a.ID}); e == nil {
			t.Fatal("inherited preview")
		}
		if _, e := s.decideApproval(ctx, a.ID, "approve", a.Hash); e == nil {
			t.Fatal("inherited approval")
		}
	}
	d := s.workspaceDirectory
	other, err := d.create(ctx, f.target, "Separate account")
	if err != nil {
		t.Fatal(err)
	}
	deny(f.scoped(t, context.WithValue(f.reader, workspaceRequestedKey{}, other)))
	for _, role := range []string{"", "member"} {
		if _, err = d.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
		deny(ctx)
	}
	deny(f.scoped(t, f.reader))
}

package serv

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func sectionAgentFixture(t *testing.T) (*shareFixture, context.Context, context.Context, documentView) {
	t.Helper()
	f := mixedAccessFixture(t)
	s := f.svc
	s.setMetadataDB("")
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	ref := selectionDoc(t, f)
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Put: []gjagent.DocumentBlock{
		{ID: "hidden", Kind: "table", Title: "Sensitive", Source: "pricing", Fields: []string{"status"}},
	}}, Definitions: []gjagent.DocumentDefinition{{ID: "pricing", Query: "query { orders(order_by:{id:asc},limit:10) { status } }"}}})
	if err != nil {
		t.Fatal(err)
	}
	ref = raw.(documentView).Document.DocumentRef
	docShare(t, f, ref, docEditor, "")
	v, err := s.loadDocument(reader, "", ref)
	if err != nil || !v.Access.Limited || len(v.Document.Blocks) != 3 {
		t.Fatal("expected a limited editor", err)
	}
	return f, owner, reader, v
}

func sectionAgentEdit(ctx context.Context, s *graphjinService, v documentView, p gjagent.DocumentSelection, mutate func(*documentDraft)) (gjagent.DocumentReply, error) {
	p.Edit = true
	p.Binding = s.visibleDocumentBinding(ctx, "", p, v.Access)
	section, ok := isolatedDocumentSection(v.Document, &p)
	if !ok {
		return gjagent.DocumentReply{}, errDocumentAccess
	}
	section.Revision++
	draft := documentDraft{Checked: true, Grant: v.Access.Grant, SectionBinding: p.Binding, Document: section}
	mutate(&draft)
	j := gjagent.WithStepJournal(withRunThread(withAgentCaller(ctx), "private", "section"), func(ctx context.Context, step string, _ any, _ bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
		if step == "document_draft" {
			return json.Marshal(draft)
		}
		return call(ctx)
	})
	tools := documentTools{s: s, selection: &p, instruction: "Edit this section"}
	return tools.DocumentTool(j, gjagent.DocumentRequest{Tool: "edit_document", DocumentRef: p.DocumentRef, Selected: p.Block, Selection: &p, Instruction: "lead rewrite"})
}

func TestDocumentSectionAgent(t *testing.T) {
	f, owner, reader, v := sectionAgentFixture(t)
	s := f.svc
	ref := v.Document.DocumentRef
	p := gjagent.DocumentSelection{DocumentRef: ref, Block: "brief", Start: 30, End: 43, Edit: true}
	if _, err := s.chatDocument(reader, "", &documentChatRequest{Grant: v.Access.Grant, DocumentSelection: p}); err != nil {
		t.Fatal(err)
	}
	one, ok := isolatedDocumentSection(v.Document, &p)
	if !ok || len(one.Blocks) != 1 || strings.Contains(jsonText(one), "unrelated") || strings.Contains(jsonText(one), "Staffing") {
		t.Fatal("author input not isolated")
	}
	for _, bad := range []func(*documentDraft){
		func(d *documentDraft) { d.Checked = false },
		func(d *documentDraft) { d.SectionBinding = "different" },
		func(d *documentDraft) { d.Grant = "old" },
		func(d *documentDraft) { d.Document.Blocks[0].Text = "Replaced the whole note" },
		func(d *documentDraft) { d.Document.Blocks = append(d.Document.Blocks, v.Document.Blocks[1]) },
	} {
		if _, err := sectionAgentEdit(reader, s, v, p, func(d *documentDraft) {
			d.Document.Blocks[0].Text = "📦 Verify seals. Check labels. Notify dispatch."
			bad(d)
		}); err == nil {
			t.Fatal("accepted invalid replay")
		}
	}
	cell := gjagent.DocumentSelection{DocumentRef: ref, Block: "plan", Cell: "A1", Edit: true}
	if _, err := sectionAgentEdit(reader, s, v, cell, func(d *documentDraft) {
		b := d.Document.Blocks[0]
		b.Sheet = &gjagent.DocumentSheet{Cells: map[string]any{"A1": 2.0, "A2": 7.0}}
		d.Document.Blocks[0] = b
	}); err == nil {
		t.Fatal("changed another cell")
	}
	// Interleave a real edit to a different section before the draft returns.
	if _, err := s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Rename: map[string]string{"hidden": "Updated"}}}); err != nil {
		t.Fatal(err)
	}
	r, err := sectionAgentEdit(reader, s, v, p, func(d *documentDraft) {
		d.Document.Blocks[0].Text = "📦 Verify seals. Check labels. Notify dispatch."
	})
	if err != nil || r.Ref == nil || r.Ref.Revision != ref.Revision+2 || strings.Contains(jsonText(r.Value), "hidden") || strings.Contains(jsonText(r.Value), "plan") {
		t.Fatal(r, err)
	}
	visible, err := s.loadDocument(reader, "", *r.Ref)
	if err != nil || len(visible.Document.Blocks) != 3 || !strings.HasSuffix(visible.Document.Blocks[0].Text, "Notify dispatch.") {
		t.Fatal("lost shared note", err)
	}
	full, err := s.loadDocument(owner, "", *r.Ref)
	if err != nil || len(full.Document.Blocks) != 4 || full.Document.Blocks[3].Title != "Updated" || full.checkpoint.Source != "agent" || full.section("brief").Since != 1 {
		t.Fatal("lost other edit or changed lifetime", err)
	}
	cell.DocumentRef = *r.Ref
	r, err = sectionAgentEdit(reader, s, visible, cell, func(d *documentDraft) {
		before := d.Document
		before.Revision--
		d.Document, _ = before.Apply(gjagent.DocumentPatch{Sheets: []gjagent.DocumentSheetEdit{{ID: "plan", Cells: map[string]any{"A1": 9.0}}}}, nil)
	})
	if err != nil || r.Ref == nil {
		t.Fatal("cell", err)
	}
	full, err = s.loadDocument(owner, "", *r.Ref)
	if err != nil || full.Document.Blocks[1].Sheet.Cells["A1"] != 9.0 || full.Document.Blocks[1].Sheet.Cells["A2"] != 6.0 {
		t.Fatal("wrong cell", err)
	}
}

func TestLiveDocumentSectionEdit(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	f, owner, reader, v := sectionAgentFixture(t)
	s := f.svc
	thread, err := s.createThread(reader, threadSpec{Title: "Shipping"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, Selection: liveDocumentSelection(false)}
	t.Log("provider", cfg.Provider, "model", cfg.Model)
	p := &documentChatRequest{Grant: v.Access.Grant, DocumentSelection: gjagent.DocumentSelection{DocumentRef: v.Document.DocumentRef, Block: "brief", Start: 30, End: 43, Edit: true}}
	req := gjagent.Request{Instruction: `Replace the highlighted text with "Notify dispatch."`, Capabilities: s.agentCapabilityProfile(reader)}
	run, err := s.prepareThreadRunWith(reader, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true, Document: p})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := s.agentRunnerBeforeBudget(cfg)
	if err != nil {
		t.Fatal(err)
	}
	runner := runnerFunc(func(ctx context.Context, in gjagent.Request) (gjagent.Response, error) {
		data := jsonText(in.Context)
		if strings.Contains(data, "Sensitive") || strings.Contains(data, "unrelated") || !strings.Contains(data, "Verify seals.") {
			return gjagent.Response{}, errDocumentAccess
		}
		return lead.Run(ctx, in)
	})
	resp, err := s.chatExecutor(reader, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
	if err != nil || resp.Document == nil || resp.Status != gjagent.StatusAnswered {
		t.Fatal(resp.Status, resp.Answer, err)
	}
	for _, c := range []context.Context{reader, owner} {
		next, err := s.loadDocument(c, "", *resp.Document)
		if err != nil || next.Document.Blocks[0].Text != "📦 Verify seals. Check labels. Notify dispatch." || next.Access.Limited != (c == reader) || strings.Contains(jsonText(next.Document), "Sensitive") != (c == owner) {
			t.Fatal("incorrect saved view", err)
		}
	}
}

func TestDocumentSectionVisibility(t *testing.T) {
	f, owner, reader, v := sectionAgentFixture(t)
	s := f.svc
	hs := &HttpService{}
	hs.Store(s)
	handler := hs.AgentDocuments(nil, nil)
	check := func(ctx context.Context, block string, status, count int) {
		t.Helper()
		c := documentCommand{Action: "visibility", DocumentRef: v.Document.DocumentRef, Block: block}
		w := shareRequest(handler, ctx, routeAgentDocuments, jsonText(c))
		var out collaborationVisibility
		if w.Code != status || strings.Contains(w.Body.String(), "Sensitive") || strings.Contains(w.Body.String(), "pricing") || strings.Contains(w.Body.String(), v.Access.Grant) ||
			status == 200 && (json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Scope != "section" || len(out.People) != count) {
			t.Fatal(block, w.Code, w.Body.String())
		}
	}
	check(f.manager, "brief", 200, 2)
	check(f.manager, "hidden", 200, 1)
	check(f.reader, "brief", 200, 0)
	check(f.reader, "hidden", 404, 0)
	check(f.reader, "unknown", 404, 0)
	old := v.Document.DocumentRef
	policy := &gjagent.DocumentMaintenance{Purpose: "Owner instructions", Edits: "direct", Protected: []string{"brief", "hidden"}, Refresh: "manual", Checkpoints: "always"}
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "maintenance", DocumentRef: old, Maintenance: policy})
	if err != nil {
		t.Fatal(err)
	}
	selection := gjagent.DocumentSelection{DocumentRef: old, Block: "brief", Edit: true}
	if _, err = sectionAgentEdit(reader, s, v, selection, func(d *documentDraft) { d.Document.Blocks[0].Text = "Forbidden" }); err == nil {
		t.Fatal("rebased a draft over an owner protection")
	}
	selection.DocumentRef = raw.(documentView).Document.DocumentRef
	after, err := s.loadDocument(reader, "", selection.DocumentRef)
	if err != nil || len(after.Access.NoChatEdit) != 1 || after.Access.NoChatEdit[0] != "brief" || strings.Contains(jsonText(after), "Owner instructions") {
		t.Fatal("policy disclosure", err)
	}
	if _, err = s.chatDocument(reader, "", &documentChatRequest{DocumentSelection: selection, Grant: v.Access.Grant}); err == nil {
		t.Fatal("protected edit")
	}
	selection.Edit = false
	if _, err = s.chatDocument(reader, "", &documentChatRequest{DocumentSelection: selection, Grant: v.Access.Grant}); err != nil {
		t.Fatal("protected read", err)
	}
}

func TestDocumentReportVisibility(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	ref := selectionDoc(t, f)
	raw, err := s.documentCommand(owner, "", documentCommand{Action: "live", DocumentRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.documentCommand(owner, "", documentCommand{Action: "capture", DocumentRef: ref, Digest: raw.(documentView).Snapshot.Digest})
	if err != nil {
		t.Fatal(err)
	}
	capture := saved.(documentView).Capture
	docShare(t, f, ref, docReport, capture)
	c := documentCommand{Action: "visibility", DocumentRef: ref, Block: "brief"}
	live, err := s.documentCommand(owner, "", c)
	if err != nil || len(live.(collaborationVisibility).People) != 1 {
		t.Fatal("included frozen grant in live audience", err)
	}
	if _, err = s.documentCommand(reader, "", c); err == nil {
		t.Fatal("live access for report reader")
	}
	c.Capture = "different"
	if _, err = s.documentCommand(reader, "", c); err == nil {
		t.Fatal("wrong capture")
	}
	c.Capture = capture
	checked, err := s.documentCommand(owner, "", c)
	if err != nil || len(checked.(collaborationVisibility).People) != 2 || checked.(collaborationVisibility).Scope != "report" {
		t.Fatal("missing report grant", err)
	}
	checked, err = s.documentCommand(reader, "", c)
	if err != nil || len(checked.(collaborationVisibility).People) != 0 || checked.(collaborationVisibility).Scope != "report" {
		t.Fatal("report reader list disclosure", err)
	}
}

func TestDocumentSectionRecordEdit(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	table := func(text string) gjagent.DocumentBlock {
		return gjagent.DocumentBlock{ID: "queue", Kind: "records", Title: "Tasks", Records: &gjagent.DocumentRecords{
			Columns: []gjagent.RecordColumn{{ID: "task", Name: "Task", Type: "text"}},
			Rows:    []gjagent.RecordRow{{ID: "first", Cells: map[string]gjagent.RecordCell{"task": {Text: text}}}},
			Views:   []gjagent.RecordView{{ID: "all", Name: "All", Layout: "table"}},
		}}
	}
	out, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Operations", Put: []gjagent.DocumentBlock{
		table("Prepare shipment"), {ID: "private", Kind: "markdown", Text: "Private reminder"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := out.(documentView).Document.DocumentRef
	_, err = s.manageDocumentShares(owner, "", documentCommand{Action: "share", DocumentRef: ref, Sharing: &documentShareChange{
		Recipient: f.member.owner(), Mode: docEditor, Sections: []string{"queue"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.loadDocument(reader, "", ref)
	if err != nil || !v.Access.Limited || len(v.Document.Blocks) != 1 {
		t.Fatal("expected only the table", err)
	}
	reply, err := sectionAgentEdit(reader, s, v, gjagent.DocumentSelection{DocumentRef: ref, Block: "queue"}, func(d *documentDraft) { d.Document.Blocks[0] = table("Ship today") })
	if err != nil || reply.Ref == nil || strings.Contains(jsonText(reply.Value), "Ship today") || strings.Contains(jsonText(reply.Value), "reminder") {
		t.Fatal("unsafe receipt", err)
	}
	saved, err := s.loadDocument(owner, "", *reply.Ref)
	if err != nil || saved.Document.Blocks[0].Records.Rows[0].Cells["task"].Text != "Ship today" || saved.Document.Blocks[1].Text != "Private reminder" {
		t.Fatal("bad table edit", err)
	}
}

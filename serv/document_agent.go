package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const documentCheckpoint = "document_commit"
const documentOrderHint = "Ask the data agent again for this result with an explicit order_by on the requested field, then retry using the ordered source."

type documentReadsKey struct{}
type documentRead struct {
	Definition gjagent.DocumentDefinition
	Period     *gjagent.DocumentPeriod
	Defaults   map[string]any
}
type documentReads struct {
	mu      sync.Mutex
	entries []documentRead
}

func turnDocumentReads(ctx context.Context) *documentReads {
	reads, _ := ctx.Value(documentReadsKey{}).(*documentReads)
	return reads
}
func (r *documentReads) add(entries ...documentRead) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range entries {
		if len(r.entries) < 8 && !slices.ContainsFunc(r.entries, func(prev documentRead) bool { return prev.Definition.ID == e.Definition.ID }) {
			r.entries = append(r.entries, e)
		}
	}
}
func (r *documentReads) snapshot() []documentRead {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entries := slices.Clone(r.entries)
	slices.SortFunc(entries, func(a, b documentRead) int { return strings.Compare(a.Definition.ID, b.Definition.ID) })
	return entries
}

// Observe actual successful reads. Never reconstruct them from the answer,
// truncated action trails or a model's recollection. No rows enter the draft.
func (r *documentReads) record(args map[string]any, out any) {
	query := stringArg(args, "query")
	if query == "" || len(query) > 8192 {
		return
	}
	q := gjagent.DocumentDefinition{ID: "q" + documentHash(query)[:16], Query: query}
	root, bindings, err := q.Inspect()
	if err != nil {
		return
	}
	var result struct {
		Data   map[string]json.RawMessage `json:"data"`
		Errors []any                      `json:"errors"`
	}
	b, err := json.Marshal(out)
	if err != nil || len(b) > 1<<20 || json.Unmarshal(b, &result) != nil || len(result.Errors) > 0 || len(result.Data[root.Key]) == 0 {
		return
	}
	// Multi-row reads require explicit ordering. Keep a failed attempt
	// out of the author's source choices when the lead retries.
	if len(root.OrderBy) == 0 {
		var rows []json.RawMessage
		if json.Unmarshal(result.Data[root.Key], &rows) != nil || len(rows) != 1 {
			return
		}
	}
	entry := documentRead{Definition: q}
	if len(bindings) > 0 {
		var raw []byte
		switch v := args["variables"].(type) {
		case string:
			raw = []byte(v)
		default:
			raw, _ = json.Marshal(v)
		}
		// The worker may have supplied a literal GraphQL default instead
		// of a separate variables object. Explicit arguments take precedence.
		vars := map[string]any{}
		for name, binding := range bindings {
			if binding.Default != nil {
				vars[name] = binding.Default
			}
		}
		if len(raw) != 0 && string(raw) != "null" && json.Unmarshal(raw, &vars) != nil {
			return
		}
		if bindings.Dated() {
			var p gjagent.DocumentPeriod
			p.From, _ = vars["from"].(string)
			p.To, _ = vars["to"].(string)
			if !p.Valid() {
				return
			}
			entry.Period = &p
			entry.Definition.ID = "q" + documentHash(query, p)[:16]
		}
		values, err := bindings.Resolve(entry.Period, vars)
		if err != nil {
			return
		}
		delete(values, "from")
		delete(values, "to")
		if len(values) > 0 {
			entry.Defaults = values
		}
	}
	r.add(entry)
}

type documentTools struct {
	instruction string
	selection   *gjagent.DocumentSelection
	s           *graphjinService
	ns          string
	conf        gjagent.Config
	opts        []gjagent.Option
	reads       documentReads
	clock       *gjagent.OperatingContext
}

func (r leadRunner) documentTools(ctx context.Context, req gjagent.Request) *documentTools {
	s := r.service
	ref := runThreadFrom(ctx)
	origin := runOriginFrom(ctx)
	if s == nil || r.conf.ReadOnly || r.conf.HeldWritesOnly || ref.threadID == "" || ref.runID == "" || origin.RunAsID != "" || origin.Origin != approvalOriginChat || req.Profile != nil || req.TaskID != "" || !s.documentAllowed(ctx, systemActionRead) {
		return nil
	}
	thread, err := s.threadStoreRow(ctx, ref.threadID)
	if err != nil || !privateMetricThread(ctx, thread) {
		return nil
	}
	return &documentTools{s: s, ns: req.Namespace, instruction: req.Instruction, selection: req.DocumentSelection, conf: r.conf, opts: r.opts, clock: req.Operating}
}

type documentDraft struct {
	SectionBinding string `json:",omitempty"`
	// Persist the author's reads with the private draft for journal replay.
	// These include queries the author used without saving as a live view.
	AuthorReads  []core.AuditFragment `json:",omitempty"`
	Checked      bool
	Grant        string         `json:",omitempty"`
	SheetChanges map[string]any `json:",omitempty"`
	Document     gjagent.WorkDocument
	Evidence     []core.AuditFragment
	Stats        gjagent.DocumentStats
	Failure      string
}

// The journal uses UseNumber for arbitrary tool payloads. Decode a replay
// exactly like a stored document so spreadsheet literals remain float64.
func (d *documentDraft) UnmarshalJSON(data []byte) error {
	type wire documentDraft
	return json.Unmarshal(data, (*wire)(d))
}

// A private turn can turn a query into plain prose. Apply the thread
// disclosure checks before a draft can change a shared page. Do not close
// the recorder here, as the lead can continue after saving.
func (s *graphjinService) documentAuthorReads(ctx context.Context, binding string, available int) ([]core.AuditFragment, bool) {
	rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder)
	if rec == nil {
		return nil, false
	}
	rec.mu.Lock()
	a := rec.audit
	a.Queries = slices.Clone(a.Queries)
	closed := rec.closed
	rec.mu.Unlock()
	checked := !closed && a.Config == s.conf().storeVersion && a.Coverage == "complete" && !a.Truncated &&
		a.Inputs.ReviewedInputs && !a.Inputs.OtherHistory &&
		!a.Inputs.PermissionHistory && a.Inputs.LabelKey == "" && !a.Inputs.Supplied && rec.documentBinding == binding
	var deps shareRequirements
	reads := 0
	for _, q := range a.Queries {
		q.EmptyLookup = q.leadLookup != nil && q.leadLookup.empty.Load()
		if err := deps.addQuery(q); err != nil {
			checked = false
		} else if !q.EmptyLookup {
			reads++
		}
	}
	if len(a.Inputs.PriorRuns) != 0 && !s.documentAuthorHistory(ctx, a.Inputs.PriorRuns, &deps) {
		checked = false
	}
	// A recovered worker can have definitions without the original audit.
	return deps.fragments, checked && reads >= available
}

// A follow-up such as "put that in the document" can quote an earlier
// answer without issuing a new query. Verify the same chain as thread
// sharing, loading only the audits of turns that actually reached the model.
func (s *graphjinService) documentAuthorHistory(ctx context.Context, ids []string, deps *shareRequirements) bool {
	owner, ok := artifactUserID(ctx)
	thread := runThreadFrom(ctx).threadID
	if !ok || thread == "" || len(ids) > 64 {
		return false
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("runs", "id execution_audit").
		Where(workOwnerScope(ctx, owner), gql.Eq("thread_id", thread), gql.Eq("status", runStatusDone), gql.In("id", ids)).Limit(len(ids)))
	if err != nil || len(rows) != len(ids) {
		return false
	}
	audits := make(map[string]string, len(rows))
	for _, r := range rows {
		audits[stringMapValue(r, "id")] = jsonMapString(r, "execution_audit")
	}
	prior := make(map[string]bool, len(ids))
	for _, id := range ids {
		if deps.fold(audits[id], s.conf().storeVersion, prior) != nil || deps.labelKey != "" {
			return false
		}
		prior[id] = true
	}
	return true
}

func (s *graphjinService) bindDocumentAuthor(ctx context.Context, v *documentView, draft documentDraft) error {
	if v.Access.Collaborative && !draft.Checked {
		return errors.New("this chat has private or unverified inputs. Start a new chat with the shared document selection to edit it")
	}
	v.Access.PrivateOnly = v.Access.PrivateOnly || !draft.Checked
	if len(draft.AuthorReads) == 0 {
		return nil
	}
	owner := ctx
	if v.Access.Role == docEditor {
		owner = s.ownerContext(ctx, v.Access.owner, accountRoleUser, workAccountID(ctx))
	}
	if !shareScopesCurrent(owner, ctx) || !s.collaborationAccess(owner, ctx, true).allowsBot(draft.AuthorReads) ||
		!s.collaborationAccess(owner, owner, false).allowsBot(draft.AuthorReads) {
		return errDocumentAccess
	}
	deps, err := documentDependenciesForSave(v.dependencies, draft.AuthorReads)
	if err != nil {
		return errDocumentAccess
	}
	v.dependencies = deps
	return nil
}

func (t *documentTools) DocumentTool(ctx context.Context, req gjagent.DocumentRequest) (gjagent.DocumentReply, error) {
	guard := new(documentReadGuard)
	reply, err := t.runDocumentTool(context.WithValue(ctx, documentReadGuardKey{}, guard), req)
	if err == nil && (!guard.current(ctx, t.s, t.ns) || !core.SourceAccessStillCurrent(ctx)) {
		return gjagent.DocumentReply{}, errDocumentAccess
	}
	return reply, err
}

func (t *documentTools) runDocumentTool(ctx context.Context, req gjagent.DocumentRequest) (gjagent.DocumentReply, error) {
	s := t.s
	var reply gjagent.DocumentReply
	if !s.documentAllowed(ctx, systemActionRead) {
		return reply, errDocumentAccess
	}
	if t.selection != nil && (req.Tool != "edit_document" || !t.selection.Edit || documentHash(t.selection) != documentHash(req.Selection)) {
		return reply, errDocumentAccess
	}
	switch req.Tool {
	case "report_schedules", "plan_report_schedule":
		return t.reportScheduleTool(ctx, req)
	case "find_documents":
		rows, err := s.listDocuments(ctx, t.ns)
		if err != nil {
			return reply, errDocumentAccess
		}
		reply.Value = rows
		return reply, nil
	case "document_history", "compare_document":
		return t.documentHistoryTool(ctx, req)
	case "refresh_document", "checkpoint_document":
		return t.refreshDocument(ctx, req)
	case "open_document":
		if req.ID == "recent" {
			recent, err := t.previousDocument(ctx)
			if err != nil {
				return reply, err
			}
			req.ID = recent.ID
		}
		v, err := s.loadDocument(ctx, t.ns, gjagent.DocumentRef{ID: req.ID})
		if err != nil || v.Access.Role == docReport {
			return reply, errDocumentAccess
		}
		blocks := []gjagent.DocumentBlock{}
		for _, b := range v.Document.Blocks {
			blocks = append(blocks, gjagent.DocumentBlock{ID: b.ID, Kind: b.Kind, Title: b.Title})
		}
		reply.Ref = &v.Document.DocumentRef
		reply.Value = map[string]any{"id": v.Document.ID, "revision": v.Document.Revision, "title": v.Document.Title, "access": v.Access.Role, "blocks": blocks, "period": v.Document.Period}
		if p := v.maintenance; p != nil && v.Access.Role == docOwner {
			reply.Value.(map[string]any)["maintenance"] = map[string]any{"edits": p.Edits, "refresh": p.Refresh, "protected": p.Protected, "checkpoints": p.Checkpoints}
		}
		return reply, nil
	case "create_document", "edit_document":
	default:
		return reply, errDocumentAccess
	}
	action := systemActionInsert
	if req.Tool == "edit_document" {
		action = systemActionUpdate
	}
	if !s.documentAllowed(ctx, action) {
		return reply, errDocumentAccess
	}
	var base documentView
	var section gjagent.WorkDocument
	var isolated bool
	if action == systemActionUpdate {
		var err error
		base, err = s.loadDocument(ctx, t.ns, req.DocumentRef)
		if err != nil || !base.Access.editable() || req.Revision <= 0 {
			return reply, errDocumentAccess
		}
		if err := s.checkAgentEdit(ctx, base, req.Selected); err != nil {
			return reply, err
		}
		defer s.documentRooms.activity(documentRoomKey{workAccountID(ctx), t.ns, req.ID}, "Editing document")()
		if p := req.Selection; p != nil && (p.DocumentRef != req.DocumentRef || p.Block != req.Selected || !p.Edit || p.Binding != s.visibleDocumentBinding(ctx, t.ns, *p, base.Access)) {
			return reply, errDocumentAccess
		}
		section, isolated = isolatedDocumentSection(base.Document, req.Selection)
		if base.Access.Limited && !isolated {
			return reply, errDocumentAccess
		}
		if isolated {
			// A lead can see private history and other tool results. Only the
			// original human instruction may enter this fresh, one-section draft.
			if t.selection == nil || t.instruction == "" {
				return reply, errDocumentAccess
			}
			req.Instruction = t.instruction
		}
	}
	draft, err := gjagent.Checkpoint(ctx, "document_draft", req, false, func() (documentDraft, error) {
		g := gjagent.DocumentGoal{Selection: req.Selection, Instruction: req.Instruction, Selected: req.Selected, Defaults: map[string]map[string]any{}}
		if action == systemActionUpdate {
			g.Document = base.Document
			if base.maintenance != nil {
				policy := *base.maintenance
				if base.Access.Role != docOwner {
					policy.Purpose = ""
				}
				g.Maintenance = &policy
			}
		} else {
			g.Document.ID = taskRandomHex()
		}
		reads := t.reads.snapshot()
		for _, e := range reads {
			if e.Period != nil {
				if g.Document.Period != nil && *e.Period != *g.Document.Period || g.Period != nil && *g.Period != *e.Period {
					continue
				}
				g.Period = e.Period
			}
			g.Available = append(g.Available, e.Definition)
			g.Defaults[e.Definition.ID] = e.Defaults
		}
		if isolated {
			g = gjagent.DocumentGoal{Document: section, Instruction: req.Instruction, Selection: req.Selection, Selected: req.Selected}
		} else {
			g.FormTargets = s.documentFormTargets(ctx, g)
		}
		d, stats, err := gjagent.DraftDocument(ctx, t.conf, g, t.opts...)
		draft := documentDraft{Grant: base.Access.Grant, Document: d, Stats: stats}
		var binding string
		if req.Selection != nil && action == systemActionUpdate {
			binding = req.Selection.Binding
		}
		draft.AuthorReads, draft.Checked = s.documentAuthorReads(ctx, binding, len(reads))
		if isolated {
			draft.SectionBinding = binding
		}
		if err != nil {
			draft.Failure = "No valid edit. Check the requested block. For missing data, ask the data agent again for one flat read with explicit order_by per chart or table, or a separate aggregate for a metric. Interactive filters need declared filter_ variables in where."
			return draft, nil
		}
		draft.SheetChanges = documentSheetChanges(g.Document, d)
		// Edits are previewed after rebasing. Running the original bindings
		// here would read the business data twice for every chat edit.
		if action == systemActionUpdate {
			return draft, nil
		}
		v, err := s.previewDocument(ctx, t.ns, d, nil)
		if err != nil {
			draft.Failure = errDocumentRead.Error()
			if errors.Is(err, errDocumentOrder) {
				draft.Failure = documentOrderHint
			}
			return draft, nil
		}
		draft.Evidence = v.evidence
		return draft, nil
	})
	reply.Stats = draft.Stats
	if err != nil {
		return reply, errDocumentAccess
	}
	if draft.Failure != "" {
		return reply, errors.New(draft.Failure)
	}
	if action == systemActionInsert {
		if !s.checkDocumentEvidence(ctx, draft.Document, draft.Evidence) {
			return reply, errDocumentAccess
		}
		if err := s.checkDocumentPlanChanges(ctx, t.ns, gjagent.WorkDocument{}, draft.Document); err != nil {
			return reply, err
		}
	}
	if draft.Grant != base.Access.Grant {
		return reply, errDocumentAccess
	}
	proposed := draft.Document
	isolatedBlock := ""
	if isolated {
		if draft.SectionBinding != req.Selection.Binding || len(draft.AuthorReads) != 0 || !draft.Checked && base.Access.Collaborative {
			return reply, errDocumentAccess
		}
		proposed, err = req.Selection.ApplySectionDraft(base.Document, draft.Document)
		if err != nil {
			return reply, errDocumentAccess
		}
		isolatedBlock = req.Selected
	} else if draft.SectionBinding != "" {
		return reply, errDocumentAccess
	}
	// Use the original draft as the journal key. On replay its committed
	// revision can already be behind the current head.
	var ref gjagent.DocumentRef
	if action == systemActionUpdate {
		release, err := s.liveService().documentRooms.beginEdit(ctx, documentRoomKey{workAccountID(ctx), t.ns, req.ID})
		if err != nil {
			return reply, err
		}
		defer release()
	}
	edit := documentEdit{base: base, draft: proposed}
	for {
		v := documentView{Document: draft.Document, evidence: draft.Evidence}
		var prepareErr error
		if action == systemActionUpdate {
			v, prepareErr = s.prepareDocumentDraft(ctx, t.ns, &edit, true, isolatedBlock)
			if prepareErr == nil {
				if err := s.bindDocumentAuthor(ctx, &v, draft); err != nil {
					return reply, err
				}
			}
			if prepareErr == nil && v.maintenance != nil && v.maintenance.Edits == "review" {
				a, err := s.proposeDocumentEdit(ctx, t.ns, base, v)
				if err != nil {
					return reply, err
				}
				reply.Approval, reply.Ref = a, &base.Document.DocumentRef
				reply.Value = map[string]any{"status": "pending", "saved": false, "revision": base.Document.Revision}
				return reply, nil
			}
		} else {
			if err := s.bindDocumentAuthor(ctx, &v, draft); err != nil {
				return reply, err
			}
			v.checkpoint = definitionCheckpoint(base.Document, draft.Document, "agent")
		}
		ref, err = gjagent.CheckpointContext(ctx, documentCheckpoint, draft.Document, true, func(ctx context.Context) (gjagent.DocumentRef, error) {
			if prepareErr != nil {
				return gjagent.DocumentRef{}, prepareErr
			}
			return v.Document.DocumentRef, s.commitDocument(ctx, t.ns, v)
		})
		if err != nil && prepareErr != nil {
			switch {
			case errors.Is(prepareErr, errDocumentOrder):
				return reply, errors.New(documentOrderHint)
			case errors.Is(prepareErr, errDocumentAccess), errors.Is(prepareErr, errDocumentConflict):
				return reply, prepareErr
			default:
				return reply, errDocumentRead
			}
		}
		if action != systemActionUpdate || !errors.Is(err, errDocumentConflict) {
			break
		}
	}
	if err != nil {
		return reply, errDocumentConflict
	}
	// Journaled edits become visible only after the checkpoint commits.
	if ref.Revision > 1 {
		s.documentRooms.changed(documentRoomKey{workAccountID(ctx), t.ns, ref.ID})
	}
	saved, err := s.loadDocument(ctx, t.ns, ref)
	if err != nil || saved.Access.Grant != draft.Grant {
		return reply, errDocumentAccess
	}
	reply.Ref = &ref
	receiptDoc := saved.Document
	if isolated {
		receiptDoc.Blocks = slices.DeleteFunc(slices.Clone(receiptDoc.Blocks), func(b gjagent.DocumentBlock) bool { return b.ID != isolatedBlock })
		if len(receiptDoc.Blocks) != 1 {
			return reply, errDocumentAccess
		}
	}
	receipt := documentSaveReceipt(receiptDoc, req)
	receipt["access"] = saved.Access.Role
	if saved.Access.Role == docEditor {
		receipt["visibility"] = "shared"
	} else if saved.Access.version != "" {
		audience, err := s.documentAudience(ctx, ref.ID, saved.Access.owner, saved.Access.version)
		if err != nil {
			delete(receipt, "visibility")
		} else {
			for _, r := range audience.Recipients {
				if r.Mode != docReport && r.Revision <= ref.Revision {
					receipt["visibility"] = "shared"
					break
				}
			}
		}
	}
	if len(draft.SheetChanges) > 0 {
		receipt["sheet_changes"] = draft.SheetChanges
	}
	reply.Value = receipt
	return reply, nil
}

// Confirm the saved controls and their consumers from the validated revision.
// Leave prose, GraphQL, results and unrelated control values out of the reply.
func documentSaveReceipt(d gjagent.WorkDocument, req gjagent.DocumentRequest) map[string]any {
	blocks := slices.Clone(d.Blocks)
	visible := map[string]string{}
	for i, b := range blocks {
		blocks[i].Text = ""
		blocks[i].Sheet = nil
		blocks[i].Records = nil
		blocks[i].Image = nil
		blocks[i].Form = nil
		if b.Control == nil {
			continue
		}
		if req.Tool == "create_document" || b.ID == req.Selected {
			visible[b.Control.Variable] = b.ID
		} else {
			blocks[i].Control = nil
		}
	}
	receipt := map[string]any{
		"saved": true, "visibility": "private", "id": d.ID,
		"revision": d.Revision, "title": d.Title, "blocks": blocks,
	}
	if len(visible) > 0 {
		consumers := map[string][]string{}
		for _, def := range d.Definitions {
			_, bindings, _ := def.Inspect()
			for name := range bindings {
				if id, ok := visible[name]; ok {
					for _, b := range blocks {
						if b.Source == def.ID {
							consumers[id] = append(consumers[id], b.ID)
						}
					}
				}
			}
		}
		receipt["filtered_views"] = consumers
	}
	return receipt
}

// Only acknowledge cells changed by the author in this turn. Never feed
// the lead the full grid, calculation results, free text or query rows.
func documentSheetChanges(before, after gjagent.WorkDocument) map[string]any {
	old := map[string]*gjagent.DocumentSheet{}
	for _, b := range before.Blocks {
		if b.Sheet != nil {
			old[b.ID] = b.Sheet
		}
	}
	out := map[string]any{}
	for _, b := range after.Blocks {
		if b.Sheet == nil {
			continue
		}
		prev := old[b.ID]
		if prev == nil {
			prev = &gjagent.DocumentSheet{}
		}
		cells := map[string]any{}
		formats := map[string]string{}
		for k, v := range b.Sheet.Cells {
			if prev.Cells[k] == v {
				continue
			}
			if text, ok := v.(string); ok && (!strings.HasPrefix(text, "=") || strings.Contains(text, `"`)) {
				if strings.HasPrefix(text, "=") {
					v = "formula"
				} else {
					v = "text"
				}
			}
			cells[k] = v
			if f := b.Sheet.Formats[k]; f != "" {
				formats[k] = f
			}
		}
		for k := range prev.Cells {
			if _, ok := b.Sheet.Cells[k]; !ok {
				cells[k] = nil
			}
		}
		// A format change can target a blank cell. Report the change
		// without forwarding the underlying value of an unchanged cell.
		for k, v := range b.Sheet.Formats {
			if prev.Formats[k] != v {
				formats[k] = v
			}
		}
		for k := range prev.Formats {
			if b.Sheet.Formats[k] == "" {
				formats[k] = "general"
			}
		}
		changed := len(cells)
		for k := range formats {
			if _, ok := cells[k]; !ok {
				changed++
			}
		}
		if changed > 0 {
			details := map[string]any{"changed_cells": changed}
			if changed <= 16 {
				details["cells"] = cells
				details["formats"] = formats
			}
			out[b.ID] = details
		}
	}
	return out
}

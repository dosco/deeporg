package serv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Only coordinates and the tab's filter choices cross the request boundary.
// Values, formulas, text and block definitions come from the saved revision.
type documentChatRequest struct {
	gjagent.DocumentSelection
	Grant string `json:"grant,omitempty"`
}

func (s *graphjinService) documentChatBinding(ctx context.Context, ns string, p gjagent.DocumentSelection, grant string) string {
	member, _ := artifactUserID(ctx)
	p.Edit, p.Binding = false, ""
	return documentHash(workAccountID(ctx), member, chatScope(ctx), s.documentScope(ctx, ns), grant, p)
}

// An attachment to the whole document means the sections visible in that
// specific revision. A narrower view must never reopen a wider chat.
func (s *graphjinService) visibleDocumentBinding(ctx context.Context, ns string, p gjagent.DocumentSelection, a documentAccess) string {
	key := s.documentChatBinding(ctx, ns, p, a.Grant)
	if a.Limited {
		return documentHash(key, a.Visibility)
	}
	return key
}

// A new attachment carries the grant seen in the open document. Subsequent
// turns can use the server's binding. Neither replaces live authorization.
func (s *graphjinService) chatDocument(ctx context.Context, ns string, p *documentChatRequest) (documentView, error) {
	v, err := s.chatDocumentLocation(ctx, ns, p)
	if err == nil && p.Compare != nil {
		if _, _, err := s.reportPair(ctx, ns, v, p.Capture, *p.Compare); err != nil {
			return documentView{}, errDocumentAccess
		}
	}
	return v, err
}

func (s *graphjinService) chatDocumentLocation(ctx context.Context, ns string, p *documentChatRequest) (documentView, error) {
	var empty documentView
	if p == nil || p.Revision <= 0 || p.Whole != (p.Block == "") || len(p.ID) > 64 || len(p.Block) > 48 || len(p.Cell) > 4 {
		return empty, errDocumentAccess
	}
	v, err := s.loadDocument(ctx, ns, p.DocumentRef)
	if err != nil || v.Access.Role == docReport || p.Edit && (!v.Access.editable() || !s.documentAllowed(ctx, systemActionUpdate)) {
		return empty, errDocumentAccess
	}
	if p.Capture != "" || p.Compare != nil {
		b, ok := reportBlock(v.Document, p.Block)
		if !ok || p.Edit || p.Compare == nil || p.Cell != "" || p.Start != 0 || p.End != 0 || p.Period != nil || len(p.Inputs) > 0 || p.Compare.ID != p.ID && p.Compare.BaselineBlock != b.ID {
			return empty, errDocumentAccess
		}
	}
	if p.Whole {
		if p.Edit || p.Start != 0 || p.End != 0 || p.Cell != "" || p.Compare != nil || p.Capture != "" {
			return empty, errDocumentAccess
		}
	} else if _, _, err = p.Resolve(v.Document); err != nil {
		return empty, errDocumentAccess
	}
	if p.Edit {
		_, isolated := isolatedDocumentSection(v.Document, &p.DocumentSelection)
		if v.Access.Limited && !isolated || s.checkAgentEdit(ctx, v, p.Block) != nil {
			return empty, errDocumentAccess
		}
	}
	binding := s.visibleDocumentBinding(ctx, ns, p.DocumentSelection, v.Access)
	if p.Binding != "" && p.Binding != binding || p.Binding == "" && p.Grant != v.Access.Grant {
		return empty, errDocumentAccess
	}
	if _, err = v.Document.Inputs(p.Inputs); err != nil || p.Period != nil && (v.Document.Period == nil || !p.Period.Valid()) {
		return empty, errDocumentAccess
	}
	return v, nil
}

func (s *graphjinService) bindDocumentChat(ctx context.Context, thread map[string]any, req *gjagent.Request, p *documentChatRequest) error {
	if !privateMetricThread(ctx, thread) || threadHasSource(thread) || req.TaskID != "" || req.Profile != nil || len(req.Context) != 0 || isAgentCaller(ctx) {
		return errDocumentAccess
	}
	v, err := s.chatDocument(ctx, req.Namespace, p)
	if err != nil {
		return err
	}
	p.Binding = s.visibleDocumentBinding(ctx, req.Namespace, p.DocumentSelection, v.Access)
	req.DocumentSelection = &p.DocumentSelection
	return nil
}

func (s *graphjinService) attachDocumentChat(ctx context.Context, req *gjagent.Request, p *documentChatRequest) error {
	v, err := s.chatDocumentLocation(ctx, req.Namespace, p)
	if err != nil || p.Binding == "" {
		return errDocumentAccess
	}
	if p.Whole {
		return s.attachWholeDocument(ctx, req, p, v)
	}
	b, text, err := p.Resolve(v.Document)
	if err != nil {
		return errDocumentAccess
	}
	if p.Compare != nil {
		return s.attachReportPair(ctx, req, v, p, b)
	}
	data := map[string]any{"document": v.Document.Title, "revision": p.Revision, "title": b.Title, "kind": b.Kind}
	var snap documentSnapshot
	if b.Source != "" || b.Sheet != nil || b.Control != nil {
		// Use the same scoped reads, filter validation and formula engine as
		// the live view. Never trust client-supplied rows or a rendered value.
		// All document evidence was checked when opening the revision. Only
		// rerun the selected definition. Retain controls for input validation.
		d := v.Document
		d.Definitions = slices.DeleteFunc(slices.Clone(d.Definitions), func(q gjagent.DocumentDefinition) bool { return q.ID != b.Source })
		d.Blocks = slices.DeleteFunc(slices.Clone(d.Blocks), func(other gjagent.DocumentBlock) bool {
			return other.ID != b.ID && other.Control == nil && !(b.Source != "" && other.Source == b.Source && other.PageSize > 0)
		})
		live, err := s.executeDocument(ctx, req.Namespace, d, documentCommand{Action: "selection", Period: p.Period, Inputs: p.Inputs, traceCell: p.Cell}, v.Access.Grant)
		if err != nil {
			return errDocumentRead
		}
		snap = live.Snapshot
		if snap.Period != nil {
			data["period"] = snap.Period
		}
		if b.Control != nil {
			data["current_value"] = snap.Inputs[b.Control.Variable]
		}
		if b.Source != "" {
			for _, def := range d.Definitions {
				if def.ID != b.Source {
					continue
				}
				root, bindings, _ := def.Inspect()
				data["source"] = root.Name
				values := map[string]any{}
				for key := range bindings {
					if val, ok := snap.Inputs[key]; ok {
						values[key] = val
					}
				}
				if len(values) > 0 {
					data["filters"] = values
				}
			}
		}
	}
	switch {
	case p.End > 0:
		data["selected_text"] = text
	case p.Cell != "":
		result := snap.Sheets[b.ID]
		data["cell"], data["value"], data["raw"], data["format"] = p.Cell, result.Values[p.Cell], b.Sheet.Cells[p.Cell], b.Sheet.Formats[p.Cell]
		if msg := result.Errors[p.Cell]; msg != "" {
			data["error"] = msg
		}
		if raw, ok := b.Sheet.Cells[p.Cell].(string); ok && strings.HasPrefix(raw, "=") {
			refs := map[string]any{}
			for _, key := range result.References[:min(32, len(result.References))] {
				refs[key] = result.Values[key]
			}
			data["referenced_cells"] = refs
			if len(result.References) > len(refs) {
				data["partial"] = true
			}
			data["ranges"] = b.Sheet.Ranges
		}
	default:
		addSelectionBlock(data, b, snap)
	}
	return s.finishDocumentAttachment(ctx, req, p, data)
}

// The request carries coordinates only. Project visible fields using the
// current reader's rights, and keep queries and file bodies out of the turn.
func (s *graphjinService) attachWholeDocument(ctx context.Context, req *gjagent.Request, p *documentChatRequest, v documentView) error {
	live, err := s.executeDocument(ctx, req.Namespace, v.Document, documentCommand{Action: "selection", Period: p.Period, Inputs: p.Inputs}, v.Access.Grant)
	if err != nil {
		return errDocumentRead
	}
	data := map[string]any{"document": v.Document.Title, "revision": p.Revision, "kind": "document", "period": live.Snapshot.Period}
	blocks := make([]map[string]any, 0, len(v.Document.Blocks))
	remaining := 44 << 10
	for _, block := range v.Document.Blocks {
		part := map[string]any{}
		addSelectionBlock(part, block, live.Snapshot)
		size := len(jsonText(part))
		if size > remaining {
			data["partial"] = true
			continue
		}
		remaining -= size
		blocks = append(blocks, part)
	}
	data["sections"] = blocks
	return s.finishDocumentAttachment(ctx, req, p, data)
}

func addSelectionBlock(data map[string]any, b gjagent.DocumentBlock, snap documentSnapshot) {
	if b.Records != nil {
		table := *b.Records
		table.Rows = table.Rows[:min(len(table.Rows), 30)]
		for len(table.Rows) > 0 && len(jsonText(table)) > 32<<10 {
			table.Rows = table.Rows[:len(table.Rows)/2]
		}
		data["row_count"] = len(b.Records.Rows)
		data["partial"] = len(table.Rows) < len(b.Records.Rows)
		b.Records = &table
	}
	if b.Control != nil {
		data["current_value"] = snap.Inputs[b.Control.Variable]
	}
	source := b.Source
	b.Source = ""
	data["block"] = b
	if b.Sheet != nil {
		data["calculated"] = snap.Sheets[b.ID]
	}
	var fields []string
	switch b.Kind {
	case "metric":
		fields = []string{b.Field}
	case "chart":
		fields = []string{b.X, b.Y}
	case "table":
		fields = b.Fields
	}
	if len(fields) > 0 {
		result := snap.Results[source]
		sample := []map[string]json.RawMessage{}
		for _, row := range result.Rows[:min(10, len(result.Rows))] {
			values := map[string]json.RawMessage{}
			for _, key := range fields {
				values[key] = row[key]
			}
			if len(jsonText(values)) > 4096 {
				break
			}
			sample = append(sample, values)
		}
		data["rows"] = sample
		data["partial"] = result.AtLimit || len(sample) < len(result.Rows)
	}
}

func (s *graphjinService) finishDocumentAttachment(ctx context.Context, req *gjagent.Request, p *documentChatRequest, data map[string]any) error {
	if len(jsonText(data)) > 48<<10 {
		return errDocumentRead
	}
	if _, err := s.chatDocument(ctx, req.Namespace, p); err != nil {
		return err
	}
	req.DocumentSelection = &p.DocumentSelection
	req.Context = map[string]any{"document_selection": data}
	return nil
}

// Keep plaintext history, generic run replay, exports and background jobs
// free of selected content. Only an authorized private thread read unwraps
// the stored response. Follow-ups must be bound to the same location.
const documentChatPlaceholder = "This reply is linked to a document selection."

func documentMessageContent(resp gjagent.Response) string {
	if resp.DocumentSelection != nil {
		return documentChatPlaceholder
	}
	if resp.PermissionContext {
		return permissionChatPlaceholder
	}
	if resp.Answer == "" && len(resp.Errors) > 0 {
		return resp.Errors[0].Message
	}
	return resp.Answer
}

func documentEventResponse(resp gjagent.Response) gjagent.Response {
	// The private message projection verifies a Blueprint draft's binding.
	// Generic run history and event replay carry only the answer text.
	resp.BlueprintDraft = nil
	if resp.PermissionContext && resp.DocumentSelection == nil {
		return gjagent.Response{Status: resp.Status, Answer: permissionChatPlaceholder, PermissionContext: true, Usage: resp.Usage}
	}
	if resp.DocumentSelection == nil {
		return resp
	}
	return gjagent.Response{Status: resp.Status, Answer: documentChatPlaceholder, DocumentContext: true, Usage: resp.Usage}
}

func (s *graphjinService) documentMessageRow(ctx context.Context, row map[string]any) map[string]any {
	out := messageAPIRow(row)
	s.projectBlueprintChatDraft(ctx, row, out)
	if out["content"] == permissionChatPlaceholder && out["role"] == "assistant" {
		delete(out, "response")
		var resp gjagent.Response
		owner, _ := artifactUserID(ctx)
		if json.Unmarshal([]byte(jsonMapString(row, "response_json")), &resp) != nil || !resp.PermissionContext || resp.PermissionBinding == "" ||
			!matchesThreadOwner(row, owner, workAccountID(ctx)) || isAgentCaller(ctx) {
			return out
		}
		binding := s.permissionChatBinding(ctx)
		if binding == resp.PermissionBinding {
			resp.PermissionBinding = ""
			out["content"], out["response"] = resp.Answer, resp
		} else if binding != "" {
			// Keep only the card positions after a policy revision, including
			// when the change from this very card advanced that revision.
			var resumable []gjagent.PermissionReview
			for i, review := range resp.PermissionReviews {
				if permissionChatDraft(review) {
					if resumable == nil {
						resumable = make([]gjagent.PermissionReview, len(resp.PermissionReviews))
					}
					resumable[i].Resume = true
				}
			}
			if resumable != nil {
				out["response"] = gjagent.Response{Status: resp.Status, Answer: permissionChatPlaceholder, PermissionContext: true, PermissionReviews: resumable}
			}
		}
		return out
	}
	if out["content"] != documentChatPlaceholder || out["role"] != "assistant" {
		return out
	}
	delete(out, "response")
	var resp gjagent.Response
	if json.Unmarshal([]byte(jsonMapString(row, "response_json")), &resp) != nil || resp.DocumentSelection == nil || resp.DocumentSelection.Binding == "" {
		return out
	}
	p := *resp.DocumentSelection
	if _, err := s.chatDocument(ctx, s.reviewNamespace(ctx), &documentChatRequest{DocumentSelection: p}); err != nil || !core.SourceAccessStillCurrent(ctx) {
		return out
	}
	out["content"], out["response"] = resp.Answer, parseJSONValue(jsonMapString(row, "response_json"))
	return out
}

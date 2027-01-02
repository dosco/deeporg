package serv

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// A positive selection is an additional ceiling, never a way to override a
// source restriction. Bind each ID to an uninterrupted section lifetime.
// Removing and reusing an ID must not resurrect an old grant.
type documentSectionGrant struct {
	Title  string           `json:"title,omitempty"`
	Blocks map[string]int64 `json:"blocks"`
}

type documentSection struct {
	Since int64 `json:"since"`
	Whole bool  `json:"whole,omitempty"`
}

func (v documentView) section(id string) documentSection {
	if m, ok := v.sections[id]; ok && m.Since > 0 && m.Since <= v.Document.Revision {
		return m
	}
	// Older documents only recorded cumulative dependencies.
	return documentSection{Since: v.Document.Revision, Whole: true}
}

func reviewedDocumentSections(v documentView, c *documentShareChange) (*documentSectionGrant, error) {
	if c.Sections == nil && c.SharedTitle == "" {
		return nil, nil
	}
	if len(c.Sections) == 0 || len(c.Sections) > len(v.Document.Blocks) || len(c.SharedTitle) > 160 || strings.ContainsRune(c.SharedTitle, 0) {
		return nil, errShareRecipient
	}
	p := &documentSectionGrant{Title: strings.TrimSpace(c.SharedTitle), Blocks: map[string]int64{}}
	for _, b := range v.Document.Blocks {
		if slices.Contains(c.Sections, b.ID) {
			p.Blocks[b.ID] = v.section(b.ID).Since
		}
	}
	if len(p.Blocks) != len(c.Sections) {
		return nil, errShareRecipient
	}
	return p, nil
}

// Only the service records provenance. A bound view needs its complete
// definition (including predicates), never just its displayed columns.
// A note, attachment or sheet created alongside private results could be
// derived from any of them. It keeps the cumulative check. Standalone
// sections written before those sources were added can remain collaborative.
func documentSectionsForSave(before, next documentView) map[string]documentSection {
	old := make(map[string]gjagent.DocumentBlock)
	for _, b := range before.Document.Blocks {
		old[b.ID] = b
	}
	out := make(map[string]documentSection, len(next.Document.Blocks))
	for _, b := range next.Document.Blocks {
		prev, exists := old[b.ID]
		m := documentSection{Since: next.Document.Revision}
		if exists {
			m = before.section(b.ID)
		}
		if exists && documentHash(prev) == documentHash(b) && !next.restored {
			out[b.ID] = m
			continue
		}
		rebound := exists && !sameSectionBinding(prev, b)
		// A model editing the whole page can draw on any other section.
		// Never reuse a selective grant for its output or a restored block.
		if next.restored || rebound || next.checkpoint != nil && next.checkpoint.Source == "agent" && next.isolatedBlock != b.ID {
			m = documentSection{Since: next.Document.Revision, Whole: true}
		} else if !exists {
			switch b.Kind {
			case "table", "metric", "chart", "control":
				// The checked definition supplies the read dependencies.
			default:
				m.Whole = len(next.evidence) != 0 || len(before.dependencies) != 0
			}
		}
		out[b.ID] = m
	}
	return out
}

// Switching the displayed columns of a shared query, replacing a file or
// changing a sheet's ranges can reveal content outside the reviewed section.
func sameSectionBinding(a, b gjagent.DocumentBlock) bool {
	if a.Kind != b.Kind || a.Source != b.Source || a.Field != b.Field || a.X != b.X || a.Y != b.Y || !slices.Equal(a.Fields, b.Fields) {
		return false
	}
	if a.Sheet != nil && b.Sheet != nil && documentHash(a.Sheet.Ranges) != documentHash(b.Sheet.Ranges) {
		return false
	}
	if a.Records != nil && b.Records != nil {
		before := gjagent.WorkDocument{Blocks: []gjagent.DocumentBlock{a}}
		after := gjagent.WorkDocument{Blocks: []gjagent.DocumentBlock{b}}
		if documentHash(before.Files()) != documentHash(after.Files()) {
			return false
		}
	}
	return documentHash(a.Control, a.Form, a.Image, a.Plan) == documentHash(b.Control, b.Form, b.Image, b.Plan)
}

// Resolve the selection before executing queries, assembling chat context,
// looking up a file, validating a form or publishing a cursor. Never send a
// full document to a client and rely on it to hide sections.
func (s *graphjinService) visibleDocument(owner, viewer context.Context, ns string, v documentView, publish bool) (documentView, error) {
	var empty documentView
	access, whole := s.documentReader(owner, viewer, ns, v, publish)
	if !access.allows(nil) {
		return empty, errDocumentAccess
	}
	whole = whole && s.checkDocumentEvidence(viewer, v.Document, v.evidence)
	policy := v.Access.sections
	if policy == nil && whole {
		if !access.current() {
			return empty, errDocumentAccess
		}
		return v, nil
	}
	// executeReports records exactly one fragment per definition, in the
	// original order, including when it reuses a cached report.
	if len(v.evidence) != len(v.Document.Definitions) {
		return empty, errDocumentAccess
	}
	allowed := map[string]bool{}
	controls := map[string]string{}
	for _, b := range v.Document.Blocks {
		m := v.section(b.ID)
		if policy != nil && policy.Blocks[b.ID] != m.Since {
			continue
		}
		// A legacy or generated live view can still render a newly checked
		// database result. Its authored title, query text and unused fields
		// stay private. Notes, controls and local cells retain the cumulative
		// check even when explicitly selected.
		if m.Whole && !whole && !dataOnlyBlock(b) {
			continue
		}
		if b.Form != nil && !s.documentFormVisible(viewer, b) {
			continue
		}
		if b.Plan != nil && (!s.documentPlanVisible(owner, ns, b.Plan) || !s.documentPlanVisible(viewer, ns, b.Plan)) {
			continue
		}
		allowed[b.ID] = true
		if b.Control != nil {
			controls[b.Control.Variable] = b.ID
		}
	}
	d := gjagent.WorkDocument{DocumentRef: v.Document.DocumentRef, Title: "Shared document"}
	if policy != nil && policy.Title != "" {
		d.Title = policy.Title
	}
	var proof []core.AuditFragment
	used := map[string]bool{}
	needed := map[string]bool{}
	for i, def := range v.Document.Definitions {
		if !slices.ContainsFunc(v.Document.Blocks, func(b gjagent.DocumentBlock) bool { return allowed[b.ID] && b.Source == def.ID }) ||
			!access.allows(v.evidence[i:i+1]) {
			continue
		}
		_, bindings, err := def.Inspect()
		if err != nil {
			return empty, errDocumentAccess
		}
		ready := true
		for name := range bindings {
			if name != "from" && name != "to" && controls[name] == "" {
				ready = false
			}
		}
		if !ready {
			continue
		}
		for name := range bindings {
			needed[controls[name]] = true
		}
		if bindings.Dated() {
			d.Period = v.Document.Period
		}
		used[def.ID] = true
		d.Definitions = append(d.Definitions, def)
		proof = append(proof, v.evidence[i])
	}
	var ids []string
	for _, b := range v.Document.Blocks {
		if !allowed[b.ID] || b.Source != "" && !used[b.Source] || b.Control != nil && !needed[b.ID] {
			continue
		}
		if !whole && v.section(b.ID).Whole {
			b.Title = ""
		}
		d.Blocks = append(d.Blocks, b)
		ids = append(ids, b.ID)
	}
	if len(ids) == 0 || !access.current() {
		return empty, errDocumentAccess
	}
	a := v.Access
	a.Limited = true
	a.Visibility = documentHash(a.Grant, workspaceScope(viewer).version, whole, ids)
	return documentView{Document: d, Access: a, Head: v.Head, maintenance: v.maintenance, evidence: proof, dependencies: proof}, nil
}

func dataOnlyBlock(b gjagent.DocumentBlock) bool {
	return b.Source != "" && (b.Kind == "metric" || b.Kind == "chart" || b.Kind == "table")
}

// Two visible/hidden blocks can refer to different fields of one query.
// Filter rows and column metadata without mutating the shared read cache.
func sectionResult(d gjagent.WorkDocument, source string, r documentResult) documentResult {
	fields := map[string]bool{}
	for _, b := range d.Blocks {
		if b.Source != source {
			continue
		}
		switch b.Kind {
		case "metric":
			fields[b.Field] = true
		case "chart":
			fields[b.X], fields[b.Y] = true, true
		case "table":
			for _, field := range b.Fields {
				fields[field] = true
			}
		case "spreadsheet":
			for _, field := range b.Sheet.Ranges {
				fields[field] = true
			}
		}
	}
	r.Columns = slices.DeleteFunc(slices.Clone(r.Columns), func(c core.ResultColumn) bool { return !fields[c.Name] })
	rows := make([]map[string]json.RawMessage, len(r.Rows))
	for i, original := range r.Rows {
		rows[i] = make(map[string]json.RawMessage, len(fields))
		for field, value := range original {
			if fields[field] {
				rows[i][field] = value
			}
		}
	}
	r.Rows = rows
	return r
}

func (v documentView) forReader() documentView {
	if v.Access.Limited {
		v.Document.Definitions = nil
		for id, r := range v.Snapshot.Results {
			v.Snapshot.Results[id] = sectionResult(v.Document, id, r)
		}
		v.Snapshot.Digest = v.Snapshot.digest(v.Document)
	}
	return v
}

// Edits by someone with a filtered view can change existing notes, cells,
// record values and section titles. Structure and data bindings belong to the
// full document. Never interpret an omitted block as a deletion.
func sectionEdits(before, after gjagent.WorkDocument) (gjagent.DocumentPatch, error) {
	var p gjagent.DocumentPatch
	if before.Title != after.Title || len(before.Blocks) != len(after.Blocks) ||
		documentHash(before.Definitions, before.Period, before.Files()) != documentHash(after.Definitions, after.Period, after.Files()) {
		return p, errDocumentAccess
	}
	for i, b := range after.Blocks {
		old := before.Blocks[i]
		if documentHash(b) == documentHash(old) {
			continue
		}
		// A data-only rendering can intentionally omit an authored title.
		// Do not let a rename overwrite content the editor never saw.
		if dataOnlyBlock(old) && old.Title == "" {
			return p, errDocumentAccess
		}
		old.Title = b.Title
		switch old.Kind {
		case "markdown":
			old.Text = b.Text
		case "spreadsheet":
			if b.Sheet == nil || documentHash(old.Sheet.Ranges) != documentHash(b.Sheet.Ranges) {
				return p, errDocumentAccess
			}
			old.Sheet = b.Sheet
		case "records":
			old.Records = b.Records
		}
		if documentHash(b) != documentHash(old) {
			return p, errDocumentAccess
		}
		p.Put = append(p.Put, b)
	}
	if len(p.Put) == 0 {
		return p, errDocumentConflict
	}
	return p, nil
}

// Reconstruct a complete revision only inside the trusted write path. The
// editor ran the visible queries. Omitted definitions are byte-for-byte
// unchanged, so retain their checked evidence without running them as owner.
func (s *graphjinService) mergeSectionEdit(ctx, owner context.Context, ns string, previous, edit documentView) (documentView, error) {
	var empty documentView
	access, head, err := s.documentAccessFor(ctx, ns, edit.Document.ID)
	if err != nil || access.Role != docEditor || access.Grant != edit.Access.Grant || access.owner != edit.Access.owner {
		return empty, errDocumentAccess
	}
	if access.version != edit.Access.version || head != previous.Document.Revision {
		return empty, errDocumentConflict
	}
	previous.Access, previous.Head = access, head
	visible, err := s.visibleDocument(owner, ctx, ns, previous, false)
	if err != nil || !visible.Access.Limited || visible.Access.Visibility != edit.Access.Visibility ||
		len(edit.uploads) != 0 || edit.restored || edit.checkpoint == nil || edit.checkpoint.Source != "manual" && (edit.checkpoint.Source != "agent" || edit.isolatedBlock == "") {
		return empty, errDocumentAccess
	}
	patch, err := sectionEdits(visible.Document, edit.Document)
	if err != nil {
		return empty, err
	}
	d, err := previous.Document.Apply(patch, nil)
	if err != nil || documentHash(d.Definitions) != documentHash(previous.Document.Definitions) {
		return empty, errDocumentConflict
	}
	// A hidden block might share the same file ID or affect validation.
	// Only return a generic conflict, never details of the complete page.
	if edit.checkpoint.Source == "agent" {
		if len(patch.Put) != 1 || patch.Put[0].ID != edit.isolatedBlock ||
			s.checkAgentEdit(ctx, previous, edit.isolatedBlock) != nil || previous.maintenance.CheckEdit(previous.Document, d) != nil {
			return empty, errDocumentAccess
		}
		previous.isolatedBlock = edit.isolatedBlock
	}
	previous.checkpoint = definitionCheckpoint(previous.Document, d, edit.checkpoint.Source)
	previous.Document = d
	return previous, nil
}

// A fresh author can work from one local block alone. It has no
// document outline, page title, external data, form catalog or policy text.
func isolatedDocumentSection(d gjagent.WorkDocument, p *gjagent.DocumentSelection) (gjagent.WorkDocument, bool) {
	if p != nil && p.Edit && p.Capture == "" && p.Compare == nil {
		b, _, err := p.Resolve(d)
		if err == nil && b.Source == "" && (b.Kind == "markdown" || b.Kind == "spreadsheet" || b.Kind == "records") {
			return gjagent.WorkDocument{DocumentRef: d.DocumentRef, Title: "Selected section", Blocks: []gjagent.DocumentBlock{b}}, true
		}
	}
	return gjagent.WorkDocument{}, false
}

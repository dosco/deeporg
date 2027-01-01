package serv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The flat document layout keeps existing stored revisions readable. Only the
// service can write the extra fields. They never enter a document patch.
type storedDocumentRevision struct {
	// Only new revisions with complete provenance can be shared. Missing
	// metadata on pre-release revisions means owner-only.
	SharingVerified bool                       `json:"sharing_verified"`
	Sections        map[string]documentSection `json:"section_provenance,omitempty"`
	gjagent.WorkDocument
	Maintenance *gjagent.DocumentMaintenance `json:"maintenance,omitempty"`
	Checkpoint  *documentCheckpointInfo      `json:"checkpoint,omitempty"`
}

type documentCheckpointInfo struct {
	Routine  string   `json:"routine,omitempty"`
	Evidence string   `json:"evidence,omitempty"`
	Kind     string   `json:"kind"`
	Source   string   `json:"source"`
	Label    string   `json:"label"`
	Approval string   `json:"approval,omitempty"`
	Blocks   []string `json:"blocks,omitempty"`
}

func definitionCheckpoint(before, after gjagent.WorkDocument, source string) *documentCheckpointInfo {
	c := &documentCheckpointInfo{Kind: "definition", Source: source, Label: "Updated document"}
	if before.ID == "" {
		c.Label = "Created document"
		return c
	}
	old := map[string]string{}
	for _, b := range before.Blocks {
		old[b.ID] = documentHash(b)
	}
	for i, b := range after.Blocks {
		if old[b.ID] != documentHash(b) || i >= len(before.Blocks) || before.Blocks[i].ID != b.ID {
			c.Blocks = append(c.Blocks, b.ID)
		}
		delete(old, b.ID)
	}
	for _, b := range before.Blocks {
		if _, ok := old[b.ID]; ok {
			c.Blocks = append(c.Blocks, b.ID)
		}
	}
	if len(c.Blocks) == 0 && before.Title != after.Title {
		c.Label = "Renamed document"
	}
	return c
}

func (s *graphjinService) canReviewMaintenance(ctx context.Context) bool {
	return s.approvalsEnabled() && !s.conf().Agent.ReadOnly && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) &&
		s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)
}

func (s *graphjinService) setDocumentMaintenance(ctx context.Context, ns string, v documentView, c documentCommand) (documentView, error) {
	var empty documentView
	if isAgentCaller(ctx) || v.Access.Role != docOwner || c.Revision <= 0 || !s.documentAllowed(ctx, systemActionUpdate) || c.Maintenance == nil || c.Patch != nil || len(c.Definitions) > 0 || c.Capture != "" {
		return empty, errDocumentAccess
	}
	if v.Head != c.Revision {
		return empty, errDocumentConflict
	}
	p := *c.Maintenance
	p.Purpose = strings.TrimSpace(p.Purpose)
	p.Protected = slices.Clone(p.Protected)
	slices.Sort(p.Protected)
	if err := p.Validate(v.Document); err != nil {
		return empty, err
	}
	if p.Edits == "review" && !s.canReviewMaintenance(ctx) {
		return empty, errDocumentAccess
	}
	if documentHash(v.maintenance) == documentHash(p) {
		return v, nil
	}
	v.Document.Revision++
	v.Head = v.Document.Revision
	v.maintenance = &p
	v.checkpoint = &documentCheckpointInfo{Kind: "policy", Source: "owner", Label: "Changed maintenance policy"}
	v.Origin = nil
	if err := s.commitDocument(ctx, ns, v); err != nil {
		return empty, err
	}
	return v, nil
}

func (s *graphjinService) checkAgentEdit(ctx context.Context, v documentView, selected string) error {
	p := v.maintenance
	if p == nil {
		return nil
	}
	if p.Edits == "disabled" || slices.Contains(p.Protected, selected) {
		return errors.New("The maintenance policy protects this target. Leave it unchanged.")
	}
	if p.Edits == "review" && (v.Access.Role != docOwner || !s.canReviewMaintenance(ctx)) {
		return errors.New("This document requires an owner with approval access to request agent edits.")
	}
	return nil
}

func (v documentView) allowsRefresh(scheduled bool) bool {
	p := v.maintenance
	return p == nil || p.Refresh == "scheduled" || !scheduled && p.Refresh == "chat"
}

func dataCheckpoint(source string, v documentView) *documentCheckpointInfo {
	c := &documentCheckpointInfo{Kind: "data", Source: source, Label: "Refreshed saved data"}
	if p := v.Snapshot.Period; p != nil {
		c.Label = fmt.Sprintf("Reporting period starting %s", p.From)
	}
	if r := v.Snapshot.Review; r != nil {
		c.Blocks = []string{r.Rule.Metric}
		switch r.Outcome {
		case "matched":
			c.Label = "Metric condition met"
		case "unavailable":
			c.Label = "Metric check unavailable"
		}
	}
	return c
}

// Compare only the latest point and its one baseline. Wall time, the ID of
// the capture and the generated explanation do not change the observations.
// A correction in either period or a new rule must still create a point.
func (s *graphjinService) matchingCheckpoint(ctx context.Context, before, after documentView) (documentView, error) {
	var none documentView
	if before.maintenance == nil || before.maintenance.Checkpoints != "on_change" {
		return none, nil
	}
	last, err := s.latestDocumentCapture(ctx, before)
	if err != nil || last.Capture == "" {
		return none, err
	}
	a, b := last.Snapshot, after.Snapshot
	x, y := a.Window, b.Window
	a.Window, b.Window = nil, nil
	if (x == nil) != (y == nil) || a.digest(last.Document) != b.digest(after.Document) {
		return none, nil
	}
	r, q := a.Review, b.Review
	if (r == nil) != (q == nil) {
		return none, nil
	}
	// A failed draft must be eligible for recovery on the next tick.
	if r != nil && r.NoteStatus == "failed" {
		return none, nil
	}
	if r != nil && (documentHash(r.Rule) != documentHash(q.Rule) || r.Outcome != q.Outcome || documentHash(r.Change) != documentHash(q.Change) ||
		x == nil && r.Baseline != q.Baseline || r.Finding == "" && q.Finding != "") {
		return none, nil
	}
	if x != nil {
		if x.Rolling != y.Rolling || x.Zone != y.Zone || x.Previous != y.Previous {
			return none, nil
		}
		base, err := s.openCapture(ctx, before, x.Baseline)
		if err != nil {
			return none, err
		}
		data := before.Snapshot
		base.Snapshot.Window, data.Window = nil, nil
		if base.Snapshot.digest(base.Document) != data.digest(before.Document) {
			return none, nil
		}
	}
	return last, nil
}

func (s *graphjinService) latestDocumentCapture(ctx context.Context, before documentView) (documentView, error) {
	var none documentView
	ref := before.Document.DocumentRef
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_captures", "id revision").Where(gql.Eq("document_id", ref.ID)).OrderBy(gql.Desc("created_at"), gql.Desc("id")).Limit(1))
	if err != nil || len(rows) == 0 || int64MapValue(rows[0], "revision") != ref.Revision {
		return none, err
	}
	return s.openCapture(ctx, before, stringMapValue(rows[0], "id"))
}

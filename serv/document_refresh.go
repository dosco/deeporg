package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Resolve "this report" from the last visible reply only. Never parse IDs out
// of user text or search backwards through an arbitrarily long conversation.
// The caller must still open the document under the current member's grant.
func (t *documentTools) previousDocument(ctx context.Context) (gjagent.DocumentRef, error) {
	var empty gjagent.DocumentRef
	thread := runThreadFrom(ctx).threadID
	owner, ok := artifactUserID(ctx)
	if thread == "" || !ok {
		return empty, errDocumentAccess
	}
	rows, err := t.s.internalStoreRows(ctx, t.s.storeQuery("messages", "response_json").
		Where(gql.Eq("thread_id", thread), gql.Eq("owner_id", owner), gql.Eq("account_id", workAccountID(ctx)),
			visibleLabelRows(ctx), gql.Eq("role", "assistant")).OrderBy(gql.Desc("seq")).Limit(1))
	var prev struct {
		Document *gjagent.DocumentRef `json:"document"`
	}
	if err != nil || len(rows) != 1 || json.Unmarshal([]byte(jsonMapString(rows[0], "response_json")), &prev) != nil || prev.Document == nil {
		return empty, errors.New("No document in the previous reply. Ask which saved document to use.")
	}
	return *prev.Document, nil
}

// A foreground refresh reuses the approved definitions and control defaults.
// It never invokes an author, drafts a new revision, or changes a schedule.
func (t *documentTools) refreshDocument(ctx context.Context, req gjagent.DocumentRequest) (gjagent.DocumentReply, error) {
	var empty gjagent.DocumentReply
	s, run := t.s, runThreadFrom(ctx)
	if run.threadID == "" || run.runID == "" || req.ID == "" ||
		req.Selection != nil || !s.documentAllowed(ctx, systemActionInsert) {
		return empty, errDocumentAccess
	}
	if req.ID == "recent" {
		last, err := t.previousDocument(ctx)
		if err != nil || req.Revision != 0 && req.Revision != last.Revision {
			return empty, errDocumentAccess
		}
		req.DocumentRef = last
	}
	if req.Revision <= 0 {
		return empty, errDocumentAccess
	}
	v, err := s.loadDocument(ctx, t.ns, req.DocumentRef)
	if err != nil || v.Access.Role != docOwner || v.Head != req.Revision {
		return empty, errDocumentAccess
	}
	if !v.allowsRefresh(false) {
		return empty, errors.New("The owner has restricted this document to manual refresh.")
	}
	if req.Rolling != "saved" && (!completedPeriod(req.Rolling) || v.Document.Period == nil) {
		return empty, errors.New("Choose a completed reporting period on a dated document, or saved for the document defaults.")
	}
	id := documentHash("refresh", run.threadID, run.runID, req.DocumentRef, req.Rolling)[:32]
	label := strings.TrimSpace(req.Label)
	if req.Tool == "checkpoint_document" {
		if label == "" || len(req.Label) > 160 {
			return empty, errors.New("Supply a checkpoint label of up to 160 bytes.")
		}
		id = documentHash("checkpoint", run.threadID, run.runID, req.DocumentRef, req.Rolling, label)[:32]
	} else if req.Label != "" {
		return empty, errDocumentAccess
	}
	defer s.documentRooms.activity(documentRoomKey{workAccountID(ctx), t.ns, req.ID}, "Refreshing report")()
	var baseline string
	if req.Rolling != "saved" {
		baseline, id = rollingCaptureIDs(id)
	}
	// Re-enter the journal at the same step on recovery, without reading
	// live business data again or silently advancing a calendar boundary.
	live, err := s.openCapture(ctx, v, id)
	if errors.Is(err, errDocumentAccess) {
		if req.Rolling == "saved" {
			live, err = s.executeDocument(ctx, t.ns, v.Document, documentCommand{Action: "capture"}, v.Access.Grant)
		} else {
			v, live, err = s.rollingReport(ctx, t.ns, v, t.clock, req.Rolling, baseline)
		}
	}
	if err != nil {
		return empty, errDocumentRead
	}
	receipt, err := gjagent.CheckpointContext(ctx, documentCheckpoint, id, true, func(ctx context.Context) (string, error) {
		if live.Capture == id {
			return id, nil
		}
		live.Snapshot.Checkpoint = dataCheckpoint("chat", live)
		if label != "" {
			live.Snapshot.Checkpoint = &documentCheckpointInfo{Kind: "decision", Source: "lead", Label: label}
		}
		saved, err := s.commitReport(ctx, t.ns, v, live, id)
		return saved.Capture, err
	})
	if err != nil || receipt == "" {
		return empty, errDocumentConflict
	}
	return gjagent.DocumentReply{Ref: &req.DocumentRef, Capture: receipt, Value: map[string]any{"unchanged": receipt != id,
		"capture": receipt, "label": label, "saved": true, "id": req.ID, "revision": req.Revision, "title": v.Document.Title,
		"period": live.Snapshot.Period, "rolling": req.Rolling, "visibility": "private",
	}}, nil
}

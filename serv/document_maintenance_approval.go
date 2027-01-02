package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const maintenanceApprovalPrefix = documentApprovalPrefix + "maintenance_"
const documentEditOperation = "Edit document definition"

// Keep the exact proposed definition private. A chat, notification or list
// receipt only identifies the proposal. Access to the preview is checked
// again when the owner opens it.
type heldDocumentEdit struct {
	IsolatedBlock                          string `json:"isolated_block,omitempty"`
	SharingVerified                        bool
	Dependencies                           []core.AuditFragment `json:"dependencies,omitempty"`
	Routine                                *routineEditBinding  `json:"routine,omitempty"`
	Document                               gjagent.WorkDocument
	Audience, Policy, Account, Thread, Run string
}

func (s *graphjinService) proposeDocumentEdit(ctx context.Context, ns string, base, next documentView) (*gjagent.Approval, error) {
	_, ok := artifactUserID(ctx)
	run := runThreadFrom(ctx)
	p := base.maintenance
	if !ok || base.Access.Role != docOwner || p == nil || p.Edits != "review" || !s.canReviewMaintenance(ctx) ||
		!s.documentAllowed(ctx, systemActionUpdate) || run.threadID == "" || run.runID == "" ||
		runOriginFrom(ctx).Origin != approvalOriginChat || runOriginFrom(ctx).RunAsID != "" ||
		next.Document.ID != base.Document.ID || next.Document.Revision != base.Document.Revision+1 ||
		p.CheckEdit(base.Document, next.Document) != nil {
		return nil, errDocumentAccess
	}
	thread, err := s.threadStoreRow(ctx, run.threadID)
	if err != nil || !privateMetricThread(ctx, thread) {
		return nil, errDocumentAccess
	}
	row := s.documentEditRow(ctx, ns, base, next, nil)
	id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
	receipt, err := gjagent.CheckpointContext(ctx, documentCheckpoint, hash, true, func(ctx context.Context) (string, error) {
		return id, s.insertApproval(ctx, row)
	})
	if err != nil || receipt != id {
		return nil, errDocumentConflict
	}
	current, err := s.approvalRow(ctx, id)
	if err != nil || approvalStatus(current, time.Now().UTC()) != approvalStatusPending || !s.workspaceRowAllowed(ctx, current) {
		return nil, errApprovalStale
	}
	s.notify(ctx, approvalPendingNotification(current, documentEditSummary))
	return documentEditReceipt(current), nil
}

const documentEditSummary = "Review the proposed changes to this document."

func documentEditReceipt(row map[string]any) *gjagent.Approval {
	return &gjagent.Approval{ID: stringMapValue(row, "id"), Hash: stringMapValue(row, "hash"), Summary: documentEditSummary, Query: documentEditOperation, Preview: mapFromAny(parseJSONValue(jsonMapString(row, "preview_json"))), ExpiresAt: stringMapValue(row, "expires_at")}
}
func (s *graphjinService) documentEditRow(ctx context.Context, ns string, base, next documentView, binding *routineEditBinding) map[string]any {
	owner, _ := artifactUserID(ctx)
	run := runThreadFrom(ctx)
	role, account := runtimeRoleClass(ctx), workAccountID(ctx)
	payload := jsonText(heldDocumentEdit{Document: next.Document, IsolatedBlock: next.isolatedBlock, SharingVerified: !next.Access.PrivateOnly && !base.Access.PrivateOnly, Dependencies: next.dependencies, Routine: binding, Audience: base.Access.version, Policy: documentHash(base.maintenance), Account: account, Thread: run.threadID, Run: run.runID})
	hash := approvalHash(documentEditOperation, payload, ns, owner, role)
	id := maintenanceApprovalPrefix + hash

	preview := map[string]any{"kind": "document", "id": base.Document.ID, "revision": base.Document.Revision}
	now := time.Now().UTC()
	expires := now.Add(s.approvalTTL()).Format(time.RFC3339Nano)
	origin := runOriginFrom(ctx)
	return map[string]any{
		"id": id, "owner_id": owner, "owner_role": role, "account_id": account,
		"thread_id": run.threadID, "run_id": run.runID, "namespace": ns, "origin": origin.Origin, "watch_id": origin.WatchID, "event_id": origin.EventID,
		"query": documentEditOperation, "variables_json": payload, "actions": "[]",
		"summary_json": jsonText(map[string]string{"text": documentEditSummary}), "preview_json": jsonText(preview),
		"hash": hash, "status": approvalStatusPending, "created_at": now.Format(time.RFC3339Nano), "expires_at": expires,
	}
}

func (s *graphjinService) reviewDocumentEdit(ctx context.Context, ns string, row map[string]any) (documentView, documentView, error) {
	var empty documentView
	owner, ok := artifactUserID(ctx)
	role := runtimeRoleClass(ctx)
	payload := stringMapValue(row, "variables_json")
	hash := approvalHash(documentEditOperation, payload, ns, owner, role)
	var held heldDocumentEdit
	if !ok || isAgentCaller(ctx) || !s.canReviewMaintenance(ctx) || !s.documentAllowed(ctx, systemActionUpdate) ||
		!s.workspaceRowAllowed(ctx, row) || owner != stringMapValue(row, "owner_id") || role != stringMapValue(row, "owner_role") ||
		ns != stringMapValue(row, "namespace") || stringMapValue(row, "id") != maintenanceApprovalPrefix+hash ||
		stringMapValue(row, "hash") != hash || stringMapValue(row, "query") != documentEditOperation ||
		approvalStatus(row, time.Now().UTC()) != approvalStatusPending ||
		json.Unmarshal([]byte(payload), &held) != nil || held.Account != workAccountID(ctx) ||
		held.Thread != stringMapValue(row, "thread_id") || held.Run != stringMapValue(row, "run_id") {
		return empty, empty, errApprovalStale
	}
	base, err := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: held.Document.ID})
	if err != nil || base.Access.Role != docOwner || base.Head+1 != held.Document.Revision || held.Audience != base.Access.version ||
		base.maintenance == nil || base.maintenance.Edits != "review" || documentHash(base.maintenance) != held.Policy ||
		base.maintenance.CheckEdit(base.Document, held.Document) != nil {
		return empty, empty, errApprovalStale
	}
	next, err := s.previewDocument(ctx, ns, held.Document, nil)
	if err != nil {
		return empty, empty, errApprovalStale
	}
	next.Access, next.dependencies, next.maintenance = base.Access, base.dependencies, base.maintenance
	next.Access.PrivateOnly = !held.SharingVerified || base.Access.PrivateOnly
	if next.Access.PrivateOnly && base.Access.Collaborative {
		return empty, empty, errApprovalStale
	}
	if len(held.Dependencies) > 0 {
		if !s.gj().CanReadSharedAudit(ctx, held.Dependencies, false) {
			return empty, empty, errApprovalStale
		}
		next.dependencies, err = documentDependenciesForSave(base.dependencies, held.Dependencies)
		if err != nil {
			return empty, empty, errApprovalStale
		}
	}
	next.isolatedBlock = held.IsolatedBlock
	next.checkpoint = definitionCheckpoint(base.Document, next.Document, "agent")
	if b := held.Routine; b != nil {
		if b.Watch != stringMapValue(row, "watch_id") || b.Event != stringMapValue(row, "event_id") || stringMapValue(row, "origin") != approvalOriginRoutine {
			return empty, empty, errApprovalStale
		}
		next.checkpoint, err = s.recheckRoutineEdit(ctx, b, base, next.Document)
		if err != nil {
			return empty, empty, err
		}
	}
	next.checkpoint.Kind, next.checkpoint.Label, next.checkpoint.Approval = "decision", "Approved agent edit", stringMapValue(row, "id")
	return base, next, nil
}

func (s *graphjinService) documentProposalPreview(ctx context.Context, ns string, v documentView, c documentCommand) (any, error) {
	if !strings.HasPrefix(c.ApprovalID, maintenanceApprovalPrefix) || v.Access.Role != docOwner || c.Revision != v.Head || isAgentCaller(ctx) {
		return nil, errDocumentAccess
	}
	row, err := s.approvalRow(ctx, c.ApprovalID)
	if err != nil || row == nil {
		return nil, errDocumentAccess
	}
	base, next, err := s.reviewDocumentEdit(ctx, ns, row)
	if err != nil || base.Document.DocumentRef != c.DocumentRef {
		return nil, errDocumentAccess
	}
	return map[string]any{"before": base.Document, "after": next.Document, "checkpoint": next.checkpoint, "hash": stringMapValue(row, "hash")}, nil
}

var claimDocumentEdit = func() core.Document {
	c := storecols.Approvals
	return mustStoreDocument(gql.From(c).Where(c.ID.EqParam("v7"), c.Hash.EqParam("v8"), c.Status.EqParam("v9"), c.OwnerID.EqParam("v10"), c.AccountID.EqParam("v11")).Update(storeBindings(c.Status, c.DecidedAt, c.DecidedBy, c.ResultJSON, c.WaitUntilUs, c.WaitEnd)).Returning("affected_rows"))
}()

// Claim the pending decision and advance the document in the same store
// transaction. A concurrent reject, audience change or edit aborts both.
func (s *graphjinService) decideDocumentEdit(ctx context.Context, row map[string]any) (map[string]any, error) {
	ns := s.reviewNamespace(ctx)
	base, next, err := s.reviewDocumentEdit(ctx, ns, row)
	if err != nil {
		return nil, err
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return nil, errDocumentAccess
	}
	id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
	owner, account := stringMapValue(row, "owner_id"), workAccountID(ctx)
	ctx = withRunThread(ctx, stringMapValue(row, "thread_id"), stringMapValue(row, "run_id"))
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	result := jsonText(next.Document.DocumentRef)
	write := func(tx *sql.Tx) error {
		ctx := withAccessTx(withStoreTx(ctx, tx), db, tx)
		if next.checkpoint.Routine != "" {
			var held heldDocumentEdit
			if json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &held) != nil || held.Routine == nil {
				return errApprovalStale
			}
			if _, err := s.recheckRoutineEdit(ctx, held.Routine, base, next.Document); err != nil {
				return err
			}
		}
		decided := storeNow()
		until, end := approvalWaitEnd(row, approvalStatusApproved, decided)
		res, e := storeStatement(kind, schema, claimDocumentEdit).Exec(ctx, tx, approvalStatusExecuted, decided, owner, result, until, end, id, hash, approvalStatusPending, owner, account)
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 || approvalStatus(row, time.Now().UTC()) != approvalStatusPending {
			return errApprovalStale
		}
		return s.commitDocument(ctx, ns, next)
	}
	_, err = storeWithBusyRetry(ctx, kind, func() (struct{}, error) { return struct{}{}, storeTransaction(ctx, db, kind, write) })
	if err != nil {
		return nil, err
	}
	s.documentRooms.changed(documentRoomKey{account, ns, next.Document.ID})
	s.markNotificationSeenByKey(ctx, owner, account, approvalPendingKey(id))
	settled, err := s.approvalRow(ctx, id)
	if err != nil {
		return nil, err
	}
	return approvalAPIRow(settled, time.Now().UTC()), nil
}

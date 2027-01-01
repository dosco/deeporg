package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
	"go.opentelemetry.io/otel/trace"
)

var (
	permCol       = storecols.WorkspacePermissions
	permEvent     = storecols.WorkspacePermissionEvents
	permissionGet = mustStoreRows(gql.Rows(permCol).
			Where(gql.Match(permCol.AccountID, "eq", gql.Param("v1")), gql.Match(permCol.PermissionID, "eq", gql.Param("v2"))).
			Select(permCol.Data))
	permissionList = gql.Rows(permCol).
			Where(gql.Match(permCol.AccountID, "eq", gql.Param("v1")), gql.Match(permCol.PermissionID, "gt", gql.Param("v2"))).
			OrderBy(permCol.PermissionID.Asc()).Limit(51).Select(permCol.Data)
	permissionAccount     = mustStoreRows(permissionList)
	permissionDefinitions = mustStoreRows(permissionList.Where(gql.Match(permCol.Kind, "eq", "report")))
	permissionPersonal    = mustStoreRows(permissionList.Where(gql.AnyOf(
		gql.Match(permCol.IssuerID, "eq", gql.Param("v3")), gql.Match(permCol.RecipientID, "eq", gql.Param("v4")))))
	permissionManaged = mustStoreRows(permissionList.Where(gql.AnyOf(
		gql.Match(permCol.Kind, "eq", "report"), gql.Match(permCol.Kind, "eq", "temporary"), gql.Match(permCol.Kind, "eq", teamReportGrant))))
	permissionInsert = mustStoreRows(insertColumns(permCol.Table, permCol.AccountID, permCol.PermissionID, permCol.Kind,
		permCol.IssuerID, permCol.RecipientID, permCol.Revision, permCol.Data))
	permissionUpdate = mustStoreRows(gql.Rows(permCol).Where(
		gql.Match(permCol.AccountID, "eq", gql.Param("v3")), gql.Match(permCol.PermissionID, "eq", gql.Param("v4")),
		gql.Match(permCol.Revision, "eq", gql.Param("v5"))).Update(rowParams(permCol.Revision, permCol.Data)...))
	permissionEventGet = mustStoreRows(gql.Rows(permEvent).
				Where(gql.Match(permEvent.AccountID, "eq", gql.Param("v1")), gql.Match(permEvent.OperationID, "eq", gql.Param("v2"))).
				Select(permEvent.Fingerprint, permEvent.PermissionID))
	permissionEventInsert = mustStoreRows(insertColumns(permEvent.Table, permEvent.AccountID, permEvent.OperationID,
		permEvent.PermissionID, permEvent.ActorID, permEvent.Action, permEvent.OccurredAt, permEvent.Fingerprint, permEvent.Data))
)

func (d *workspaceDirectory) permission(ctx context.Context, db accessQueryer, account int64, id string) (permission, error) {
	var raw string
	var p permission
	err := d.statement(permissionGet).Row(ctx, db, account, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errAccessResourceUnavailable
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal([]byte(raw), &p); err != nil || p.ID != id || p.Revision < 1 {
		return permission{}, errAccessInspection
	}
	return p, nil
}

func (d *workspaceDirectory) listPermissions(ctx context.Context, a permissionActor, after string) ([]permission, error) {
	doc, args := permissionPersonal, []any{a.account, after, a.membership, a.membership}
	if a.manage {
		doc, args = permissionManaged, args[:2]
	}
	return accessRows(ctx, d.db, d.statement(doc), scanPermission, args...)
}

// Definitions must not be crowded off the page by an unrelated team's grants.
func (d *workspaceDirectory) reportDefinitions(ctx context.Context, a permissionActor, after string) ([]permission, error) {
	if !a.manage || a.membership == 0 {
		return nil, errAccessResourceUnavailable
	}
	return accessRows(ctx, d.db, d.statement(permissionDefinitions), scanPermission, a.account, after)
}

func scanPermission(r *sql.Rows) (permission, error) {
	var raw string
	var p permission
	if err := r.Scan(&raw); err != nil {
		return p, err
	}
	err := json.Unmarshal([]byte(raw), &p)
	return p, err
}

// Mutations and final read releases serialize with policy edits. No business
// query or provider call runs under the directory lock. A retry repeats only
// the private transaction, never the effect.
func (s *graphjinService) permissionTx(ctx context.Context, a permissionActor, policy, config string, fn func(context.Context, *sql.Tx) error) error {
	d := s.workspaceDirectory
	_, err := storeWithBusyRetry(ctx, d.dbType, func() (struct{}, error) {
		var held trace.Span
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			ctx := withAccessTx(ctx, d.db, tx)
			var admin int64
			if a.manage && !a.installation {
				admin = a.membership
			}
			if err := d.lockMembershipChange(ctx, tx, a.account, admin); err != nil {
				return err
			}
			// Measure from acquiring the account lock through commit or
			// rollback. A retried transaction gets its own interval.
			ctx, held = s.spanStart(ctx, "permissions.account.locked")
			h, err := d.accessHeader(ctx, tx, a.account)
			if err != nil {
				return err
			}
			now, err := s.workspaceAccessConfigRevision(ctx)
			if err != nil {
				return err
			}
			if h.version != policy || now != config {
				return errWorkspacePolicyConflict
			}
			return fn(ctx, tx)
		})
		if held != nil {
			held.End()
		}
		return struct{}{}, err
	})
	return err
}

func (a permissionActor) operation(request string) string {
	return documentHash(a.account, a.user, a.membership, a.manage, request)
}

func (d *workspaceDirectory) permissionReplay(ctx context.Context, db accessQueryer, a permissionActor, op, fp string) (string, error) {
	var old, id string
	err := d.statement(permissionEventGet).Row(ctx, db, a.account, op).Scan(&old, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if old != fp {
		return "", errWorkspacePolicyConflict
	}
	return id, nil
}

func (d *workspaceDirectory) savePermission(ctx context.Context, tx *sql.Tx, a permissionActor, p permission, op, fp, action string, now time.Time) error {
	if p.Revision == 1 && p.workflows() != (PermissionWorkflowConfig{}) {
		p.WorkflowsDefaultOn = true
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if p.Revision == 1 {
		_, err = d.statement(permissionInsert).Exec(ctx, tx, a.account, p.ID, p.Kind, p.Issuer, p.Recipient, p.Revision, string(raw))
	} else {
		err = storeRevisionError(d.statement(permissionUpdate).ExecRevision(ctx, tx, p.Revision, string(raw), a.account, p.ID, p.Revision-1), errWorkspacePolicyConflict)
	}
	if err != nil {
		return err
	}
	// Use events keep an opaque reference and time, never a returned value.
	evidence := ""
	if action != "open" && action != "propose" {
		evidence = string(raw)
	}
	_, err = d.statement(permissionEventInsert).Exec(ctx, tx, a.account, op, p.ID, a.membership, action, now.Unix(), fp, evidence)
	if err != nil || !a.manage {
		return err
	}
	return d.appendAccessAudit(ctx, tx, a.account, p.Policy, "permission_"+action,
		accessAuditActor{userID: a.user, membershipID: a.membership, comment: p.Purpose}, []accessChange{{
			Resource: p.Kind, Key: p.ID, After: map[string]any{"name": p.Name, "membership_id": p.recipient(), "revision": p.Revision, "expires_at": p.Expires, "state": p.state(now)}}})
}

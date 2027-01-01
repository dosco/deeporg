package serv

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const (
	routePermissions       = "/api/v1/access/grants"
	routeManagePermissions = "/api/v1/account-access/grants"
	routePermissionBatch   = routeManagePermissions + "/batch"
)

func (s *graphjinService) permissionCaller(r *http.Request) (permissionActor, bool) {
	ctx := r.Context()
	id, _ := ctx.Value(workspaceRequestedKey{}).(int64)
	a := permissionActor{}
	if id == 0 || s.workspaceDirectory == nil || !consoleSameOrigin(r) || isAgentCaller(ctx) {
		return a, false
	}
	if strings.HasPrefix(r.URL.Path, routeManagePermissions) {
		admin, ok := workspaceAdminRequest(r)
		if !ok {
			return a, false
		}
		if admin.installation {
			d := s.workspaceDirectory
			err := d.statement(wsInviteAdmin).Row(ctx, d.db, admin.user, id).Scan(&admin.membership)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return a, false
			}
		}
		return permissionActor{admin, true}, true
	}
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || id != m.ID || m.MembershipID == 0 || workspaceScope(ctx).membership != m.owner() {
		return a, false
	}
	a.account, a.membership = id, m.MembershipID
	return a, true
}

func (s1 *HttpService) permissionHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := r.Context()
		w.Header().Set("Cache-Control", "private, no-store")
		a, ok := s.permissionCaller(r)
		if !ok {
			workspaceError(w, 404, errAccessResourceUnavailable.Error())
			return
		}
		d := s.workspaceDirectory
		h, err := d.accessHeader(ctx, d.db, a.account)
		if err != nil || !a.installation && !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, 409, errWorkspacePolicyConflict.Error())
			return
		}
		var result any
		preview := strings.HasSuffix(r.URL.Path, "/preview")
		use := r.URL.Path == routePermissions+"/use"
		decode := func(v any) bool {
			return decodePermissionBody(http.MaxBytesReader(w, r.Body, 16384), v)
		}
		switch {
		case r.Method == http.MethodGet && !preview && !use:
			config, e := s.workspaceAccessConfigRevision(ctx)
			if e != nil {
				err = e
				break
			}
			after := r.URL.Query().Get("after")
			if after != "" && !documentRequestID.MatchString(after) {
				err = errPermissionInput
				break
			}
			rows, e := d.listPermissions(ctx, a, after)
			if e != nil {
				err = e
				break
			}
			now := time.Now()
			list := []permissionView{}
			for _, p := range rows[:min(50, len(rows))] {
				if a.visible(p) {
					list = append(list, s.viewPermission(ctx, a, p, config, now))
				}
			}
			next := ""
			if len(rows) > 50 {
				next = rows[49].ID
			}
			result = map[string]any{"grants": list, "next_after": next, "can_define": a.installation, "can_issue": a.manage && a.membership != 0, "membership_id": (workspaceMembership{MembershipID: a.membership}).owner(), "workflows": s.conf().PermissionWorkflows}
		case r.Method != http.MethodPost:
			workspaceError(w, 405, "use GET to list permissions and POST for one operation")
			return
		case use:
			var c permissionUse
			if !decode(&c) {
				err = errPermissionInput
				break
			}
			result, err = s.usePermission(ctx, a, c)
		case r.URL.Path == routePermissionBatch || r.URL.Path == routePermissionBatch+"/preview":
			var c permissionBatchCommand
			if !decode(&c) {
				err = errPermissionInput
				break
			}
			result, err = s.changePermissionBatch(ctx, a, c, preview)
		default:
			var c permissionCommand
			if !decode(&c) {
				err = errPermissionInput
				break
			}
			result, err = s.changePermission(ctx, a, c, preview)
		}
		if err == nil {
			latest, e := d.accessHeader(ctx, d.db, a.account)
			if e != nil || latest.version != h.version || !a.installation && !core.SourceAccessStillCurrent(ctx) {
				// A later policy edit cannot roll back a committed batch.
				// Acknowledge only the caller's write, without returning
				// any grants, identities, review material or private data.
				if _, ok := result.(permissionBatchResult); ok && !preview {
					writeJSONStatus(w, http.StatusOK, map[string]bool{"committed": true})
					return
				}
				err = errWorkspacePolicyConflict
			}
		}
		switch {
		case err == nil:
			writeJSONStatus(w, 200, result)
		case errors.Is(err, errPolicyAutonomy), errors.Is(err, errPolicyPlan), errors.Is(err, errPolicyFields):
			workspaceError(w, 400, err.Error())
		case errors.Is(err, errPermissionInput), errors.Is(err, errPermissionSelf), errors.Is(err, errReportScope):
			workspaceError(w, 400, err.Error())
		case errors.Is(err, errWorkspacePolicyConflict):
			workspaceError(w, 409, errWorkspacePolicyConflict.Error())
		case errors.Is(err, errPermissionEnded):
			workspaceError(w, 409, errPermissionEnded.Error())
		case errors.Is(err, errAccessResourceUnavailable), errors.Is(err, errWorkspaceAdmin):
			workspaceError(w, 404, errAccessResourceUnavailable.Error())
		default:
			workspaceError(w, 503, errAccessInspection.Error())
		}
	}), ah)
}

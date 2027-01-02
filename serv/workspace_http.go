package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const (
	routeAccounts             = "/api/v1/accounts"
	routeAccountMembers       = "/api/v1/account-members"
	routeUnifiedNotifications = "/api/v1/inbox/notifications"
)

type workspaceRequestedKey struct{}
type workspaceAdminKey struct{}
type installationAuthorityKey struct{}

type workspaceAdministration struct {
	account, user, membership int64
	installation              bool
}

func workspaceAdminRequest(r *http.Request) (workspaceAdministration, bool) {
	ctx := r.Context()
	admin, ok := ctx.Value(workspaceAdminKey{}).(workspaceAdministration)
	account, _ := ctx.Value(workspaceRequestedKey{}).(int64)
	return admin, ok && admin.account == account && account != 0 && consoleSameOrigin(r)
}

func workspaceRoute(mux Mux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		id, tail, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, routeAccounts+"/"), "/")
		account, valid := positiveWorkspaceID(id)
		if !ok || !valid || path.Clean(tail) != strings.TrimSuffix(tail, "/") || !workspaceAPI(tail) {
			http.NotFound(w, r)
			return
		}
		scoped := r.Clone(context.WithValue(r.Context(), workspaceRequestedKey{}, account))
		scoped.URL.Path = "/api/v1/" + tail
		scoped.URL.RawPath = ""
		scoped.RequestURI = scoped.URL.RequestURI()
		mux.ServeHTTP(w, scoped)
	})
}

func workspaceAPI(path string) bool {
	switch path {
	case "graphql", "graphql/complete", "mcp", "console/bootstrap", "console/pulse", "agent", "agent/status", "agent/context", "agent/feedback", "agent/metrics", "agent/documents", "agent/skills",
		"agent/experience", "agent/shares", "agent/threads", "agent/approvals", "agent/reliability", "watches", "watch-events", "notifications", "account-members", "account-access", "account-invites", "account-invites/preview", "account-invites/confirm",
		"access/me", "access/explain", "access/check-read", "account-access/first-grant", "access/requests", "access/requests/preview", "access/requests/chat", "account-access/preview",
		"access/grants", "access/grants/preview", "access/grants/use", "account-access/grants", "account-access/grants/preview",
		"account-access/grants/batch", "account-access/grants/batch/preview":
		return true
	}
	for _, prefix := range []string{"agent/approvals/", "agent/threads/", "agent/runs/", "agent/profiles/", "notifications/", "rest/", "workflows/", "watches/", "watch-events/", "routines/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func workspaceError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSONStatus(w, status, map[string]string{"error": message})
}

func (s *graphjinService) workspaceMemberships(ctx context.Context) (workspacePrincipal, []workspaceMembership, error) {
	p, ok, err := s.workspacePrincipal(ctx)
	if err != nil || !ok {
		return p, nil, err
	}
	if s.hasConfigStore() && p.localID == "" && !s.workspaceInstallationAdmin(ctx, p) {
		p.id, err = s.workspaceDirectory.admittedExternalUser(ctx, p.key)
		if errors.Is(err, sql.ErrNoRows) {
			return p, nil, nil
		}
	} else {
		p, err = s.workspaceDirectory.register(ctx, p)
	}
	if err != nil {
		return p, nil, err
	}
	rows, err := s.workspaceDirectory.memberships(ctx, p)
	return p, rows, err
}

func (s *graphjinService) workspaceInstallationAdmin(ctx context.Context, p workspacePrincipal) bool {
	if p.key == "" || !auth.IsAuth(ctx) {
		return false
	}
	if p.localID != "" {
		return p.installationAdmin
	}
	return s.callerIsAdmin(ctx)
}

func (s *graphjinService) installationAdmin(ctx context.Context) bool {
	if s.workspaceDirectory == nil {
		return s.callerIsAdmin(ctx)
	}
	if role, _ := ctx.Value(installationAuthorityKey{}).(string); role != "" {
		return true
	}
	p, ok, err := s.workspacePrincipal(ctx)
	return err == nil && ok && s.workspaceInstallationAdmin(ctx, p)
}

// Called after the ordinary authentication middleware and before any handler
// can use an account. Identity binding is done once, including for REST/SSE.
func (s *graphjinService) authorizeWorkspaceRequest(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	requested, _ := r.Context().Value(workspaceRequestedKey{}).(int64)
	if s.hasConfigStore() && s.workspaceDirectory == nil {
		workspaceError(w, http.StatusServiceUnavailable, "account directory unavailable")
		return r, false
	}
	if s.workspaceDirectory == nil && requested == 0 {
		return r, true
	}
	ctx := s.applyIdentityContext(r.Context())
	if requested == 0 && r.URL.Path == routeWorkspaceInvite {
		return r.WithContext(ctx), true
	}
	if s.hasConfigStore() && !auth.IsAuth(ctx) && (requested != 0 || (r.URL.Path != routeConsoleBootstrap && r.URL.Path != routeSetup && !strings.HasPrefix(r.URL.Path, routeSetup+"/") && r.URL.Path != routeAuthSession && r.URL.Path != routeMCPOAuthConsent)) {
		workspaceError(w, http.StatusUnauthorized, "a verified login is required")
		return r, false
	}
	// These endpoints act on the login or the installation. A login with
	// zero memberships can still sign in and use the account directory.
	if requested == 0 {
		switch r.URL.Path {
		case routeAccounts, routeUnifiedNotifications, routeConsoleEvents, routeConsoleBootstrap, routeAuthSession, routeMCPOAuthConsent:
			return r.WithContext(ctx), true
		}
		if !auth.IsAuth(ctx) || r.URL.Path == routeSetup || strings.HasPrefix(r.URL.Path, routeSetup+"/") {
			return r.WithContext(ctx), true
		}
	}
	p, memberships, err := s.workspaceMemberships(ctx)
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "account membership could not be verified")
		return r, false
	}
	if p.id == 0 && requested == 0 {
		workspaceError(w, http.StatusUnauthorized, "a verified login is required")
		return r, false
	}
	management := r.URL.Path == routeAccountMembers || r.URL.Path == routeWorkspacePolicy || r.URL.Path == routeWorkspacePreview || r.URL.Path == routeWorkspaceFirstGrant || r.URL.Path == routeManagePermissions || r.URL.Path == routeManagePermissions+"/preview" || r.URL.Path == routePermissionBatch || r.URL.Path == routePermissionBatch+"/preview" || r.URL.Path == routeWorkspaceInvites || r.URL.Path == routeWorkspaceInvitePreview || r.URL.Path == routeWorkspaceInviteConfirm
	if requested != 0 && management && s.workspaceInstallationAdmin(ctx, p) {
		admin := workspaceAdministration{account: requested, user: p.id, installation: true}
		return r.WithContext(context.WithValue(ctx, workspaceAdminKey{}, admin)), true
	}
	if requested == 0 && len(memberships) == 1 && !management {
		// A legacy unprefixed client must never be sent to a different
		// account after the grant it used is withdrawn.
		var other bool
		dir := s.workspaceDirectory
		err := dir.statement(wsOtherAccounts).Row(ctx, dir.db, p.id, memberships[0].ID).Scan(&other)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			workspaceError(w, http.StatusServiceUnavailable, "account membership could not be verified")
			return r, false
		}
		if !other {
			requested = memberships[0].ID
		}
	}
	for _, m := range memberships {
		if m.ID == requested {
			w.Header().Set("Cache-Control", "private, no-store")
			if s.workspaceInstallationAdmin(ctx, p) {
				ctx = context.WithValue(ctx, installationAuthorityKey{}, s.installationAdminRoleName())
			}
			scoped := s.workspaceContext(ctx, p, m)
			if management && m.Role == "admin" {
				admin := workspaceAdministration{account: m.ID, user: p.id, membership: m.MembershipID}
				scoped = context.WithValue(scoped, workspaceAdminKey{}, admin)
			}
			if r.URL.Path == routeNotifications || strings.HasPrefix(r.URL.Path, routeNotifications+"/") {
				if !s.nativeSystemRootAccess(scoped, notificationsRootTable, systemActionRead) {
					workspaceError(w, http.StatusNotFound, "account notifications are unavailable")
					return r, false
				}
			}
			if r.URL.Path == routeAgent || isSSERequest(r) || strings.HasSuffix(r.URL.Path, "/stream") || strings.HasSuffix(r.URL.Path, "/events") {
				scoped = s.watchWorkspaceMembership(scoped, ctx, m, p.localRole)
			}
			return r.WithContext(scoped), true
		}
	}
	if requested == 0 && len(memberships) > 0 && !management {
		workspaceError(w, http.StatusBadRequest, "choose an account using /api/v1/accounts/{id}/")
	} else {
		workspaceError(w, http.StatusNotFound, "account is unavailable")
	}
	return r, false
}

func (s1 *HttpService) workspaceAccountsHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		if s.workspaceDirectory == nil {
			http.NotFound(w, r)
			return
		}
		p, rows, err := s.workspaceMemberships(ctx)
		if err != nil {
			workspaceError(w, http.StatusServiceUnavailable, "account membership could not be verified")
			return
		}
		if p.id == 0 {
			workspaceError(w, http.StatusUnauthorized, "sign in to view your accounts")
			return
		}
		switch r.Method {
		case http.MethodGet:
			for i, m := range rows {
				accountCtx := s.workspaceContext(ctx, p, m)
				rows[i].InboxNotifications = s.notificationsEnabled() && s.nativeSystemRootAccess(accountCtx, notificationsRootTable, systemActionRead)
				rows[i].InboxReviews = s.reviewAllowed(accountCtx, systemActionRead)
			}
			admin := s.workspaceInstallationAdmin(ctx, p)
			result := map[string]any{
				"accounts": rows, "user_id": strconv.FormatInt(p.id, 10), "can_create": admin,
			}
			if admin {
				accounts, err := s.workspaceDirectory.accounts(ctx)
				if err != nil {
					workspaceError(w, http.StatusServiceUnavailable, "accounts could not be listed")
					return
				}
				result["managed_accounts"] = accounts
			}
			writeJSONStatus(w, http.StatusOK, result)
		case http.MethodPost:
			if !s.workspaceInstallationAdmin(ctx, p) || !consoleSameOrigin(r) {
				workspaceError(w, http.StatusForbidden, "an installation admin must create the account")
				return
			}
			var body struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Comment     string `json:"comment"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
				workspaceError(w, http.StatusBadRequest, "provide an account name")
				return
			}
			name := strings.TrimSpace(body.Name)
			if name == "" || len([]rune(name)) > 120 {
				workspaceError(w, http.StatusBadRequest, "account name must be between 1 and 120 characters")
				return
			}
			if len(body.Description) > 2000 || len(body.Comment) > 1000 {
				workspaceError(w, http.StatusBadRequest, "account descriptions can have up to 2000 bytes and comments up to 1000 bytes")
				return
			}
			id, err := s.workspaceDirectory.createWithDetails(ctx, p, name, body.Description, body.Comment)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "account could not be created")
				return
			}
			writeJSONStatus(w, http.StatusCreated, map[string]string{"id": strconv.FormatInt(id, 10)})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), ah)
}

func (s1 *HttpService) workspaceMembersHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := r.Context()
		admin, allowed := workspaceAdminRequest(r)
		if !allowed {
			workspaceError(w, http.StatusNotFound, "account membership management is unavailable")
			return
		}
		dir := s.workspaceDirectory
		var accountID int64
		if err := dir.statement(wsAccountExists).Row(ctx, dir.db, admin.account).Scan(&accountID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				workspaceError(w, http.StatusNotFound, "account is unavailable")
			} else {
				workspaceError(w, http.StatusServiceUnavailable, "account could not be verified")
			}
			return
		}

		switch r.Method {
		case http.MethodGet:
			rows, err := dir.members(ctx, accountID)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "members could not be listed")
				return
			}
			s.workspaceMemberContacts(ctx, rows)
			writeJSONStatus(w, http.StatusOK, map[string]any{"members": rows})
		case http.MethodPost, http.MethodDelete:
			user, valid := positiveWorkspaceID(r.URL.Query().Get("user_id"))
			if !valid {
				workspaceError(w, http.StatusBadRequest, "provide the user's DeepORG ID")
				return
			}
			role := ""
			if r.Method == http.MethodPost {
				role = firstNonEmpty(r.URL.Query().Get("role"), "member")
				if role != "member" && role != "admin" {
					workspaceError(w, http.StatusBadRequest, "choose the member or admin role")
					return
				}
			}
			var input struct {
				Comment string `json:"comment"`
			}
			if r.Body != nil && r.ContentLength != 0 {
				dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
				if err := dec.Decode(&input); err != nil && !errors.Is(err, io.EOF) {
					workspaceError(w, http.StatusBadRequest, "provide a valid membership change comment")
					return
				}
			}
			if len(input.Comment) > 1000 {
				workspaceError(w, http.StatusBadRequest, "comments can have up to 1000 bytes")
				return
			}
			found, err := dir.setMemberAs(ctx, accountID, user, role, accessAuditActor{userID: admin.user, membershipID: admin.membership, comment: strings.TrimSpace(input.Comment)})
			if errors.Is(err, errWorkspaceAdmin) {
				workspaceError(w, http.StatusNotFound, "account membership management is unavailable")
				return
			}
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "membership could not be updated")
				return
			}
			if !found {
				workspaceError(w, http.StatusNotFound, "user has not signed in to this DeepORG installation")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), ah)
}

func (s1 *HttpService) workspaceInboxHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		if !s.notificationsEnabled() || s.workspaceDirectory == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == routeUnifiedNotifications && isSSERequest(r) && r.URL.Query().Get("sync") == "1" {
			s.streamInboxList(ctx, w)
			return
		}
		p, memberships, err := s.workspaceMemberships(ctx)
		if err != nil {
			workspaceError(w, http.StatusServiceUnavailable, "account membership could not be verified")
			return
		}
		if p.id == 0 {
			workspaceError(w, http.StatusUnauthorized, "sign in to view your account Inbox")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = notificationListDefaultLimit
		}
		if limit > notificationListMaxLimit {
			limit = notificationListMaxLimit
		}
		unseen := r.URL.Query().Get("unseen")
		out := []map[string]any{}
		var count int64
		for _, m := range memberships {
			accountCtx := s.workspaceContext(ctx, p, m)
			if !s.nativeSystemRootAccess(accountCtx, notificationsRootTable, systemActionRead) {
				continue
			}
			rows, err := s.listNotifications(accountCtx, unseen == "true" || unseen == "1", limit, "")
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "notifications could not be loaded")
				return
			}
			n, err := s.unseenNotificationCount(accountCtx)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "notifications could not be counted")
				return
			}
			count += n
			for _, row := range rows {
				row["workspace_id"] = strconv.FormatInt(m.ID, 10)
				row["workspace_name"] = m.Name
				out = append(out, row)
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, _ := parseWatchTime(stringMapValue(out[i], "created_at"))
			b, _ := parseWatchTime(stringMapValue(out[j], "created_at"))
			return a.After(b)
		})
		if len(out) > limit {
			out = out[:limit]
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{"notifications": out, "unseen_count": count})
	}), ah)
}

// Streams stop when a numeric membership is removed or replaced, including
// when the change is made by a different server replica.
func (s *graphjinService) watchWorkspaceMembership(scoped, original context.Context, membership workspaceMembership, localRole string) context.Context {
	ctx, cancel := context.WithCancel(scoped)
	go func() {
		defer cancel()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p, ok, err := s.workspacePrincipal(original)
				if err != nil || !ok || (localRole != "" && p.localRole != localRole) {
					return
				}
				p.id, err = s.workspaceDirectory.user(ctx, p.key)
				if err != nil {
					return
				}
				rows, err := s.workspaceDirectory.memberships(ctx, p)
				if err != nil {
					return
				}
				if !core.SourceAccessStillCurrent(scoped) {
					return
				}
				active := false
				for _, row := range rows {
					active = active || (row.ID == membership.ID && row.MembershipID == membership.MembershipID && row.Role == membership.Role)
				}
				if !active {
					return
				}
			}
		}
	}()
	return ctx
}

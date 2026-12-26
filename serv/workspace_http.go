package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
)

const (
	routeAccounts             = "/api/v1/accounts"
	routeUnifiedNotifications = "/api/v1/inbox/notifications"
)

type workspaceRequestedKey struct{}

func workspaceRoute(mux Mux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		id, tail, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, routeAccounts+"/"), "/")
		account, valid := positiveWorkspaceID(id)
		if !ok || !valid || path.Clean(tail) != strings.TrimSuffix(tail, "/") || !workspaceAPI(tail) {
			http.NotFound(w, r)
			return
		}
		// WebSocket authentication and session lifetime are handled by their
		// legacy transport. Use the authorized account SSE transport here.
		if isWebSocketUpgrade(r) {
			http.Error(w, "use SSE for account-scoped subscriptions", http.StatusBadRequest)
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
	case "graphql", "mcp", "mcp/message", "console/bootstrap", "agent", "agent/status", "agent/feedback", "agent/metrics",
		"agent/experience", "agent/approvals", "agent/reliability", "watches", "watch-events", "notifications", "account-members":
		return true
	}
	for _, prefix := range []string{"agent/approvals/", "agent/runs/", "agent/profiles/", "notifications/", "rest/", "workflows/", "watches/", "watch-events/", "routines/"} {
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
	p, err = s.workspaceDirectory.register(ctx, p)
	if err != nil {
		return p, nil, err
	}
	role := firstNonEmpty(p.localRole, runtimeRoleClass(ctx))
	rows, err := s.workspaceDirectory.memberships(ctx, p, role)
	return p, rows, err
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
	if s.hasConfigStore() && !auth.IsAuth(ctx) && (requested != 0 || (r.URL.Path != routeConsoleBootstrap && r.URL.Path != routeSetup && !strings.HasPrefix(r.URL.Path, routeSetup+"/") && r.URL.Path != routeAuthSession && r.URL.Path != routeMCPOAuthConsent)) {
		workspaceError(w, http.StatusUnauthorized, "a verified login is required")
		return r, false
	}
	// Directory endpoints need the verified login to enumerate accounts.
	// All other authenticated work, including unprefixed clients and MCP,
	// runs under exactly one numeric grant.
	if requested == 0 && (r.URL.Path == routeAccounts || r.URL.Path == routeUnifiedNotifications || !auth.IsAuth(ctx)) {
		return r, true
	}
	if isWebSocketUpgrade(r) {
		workspaceError(w, http.StatusBadRequest, "use SSE for account-scoped subscriptions")
		return r, false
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
	for _, m := range memberships {
		if m.ID == requested || (requested == 0 && m.Home) {
			w.Header().Set("Cache-Control", "private, no-store")
			scoped := s.workspaceContext(ctx, p, m)
			if r.URL.Path == routeNotifications || strings.HasPrefix(r.URL.Path, routeNotifications+"/") {
				if !s.nativeSystemRootAccess(scoped, notificationsRootTable, systemActionRead) {
					workspaceError(w, http.StatusNotFound, "account notifications are unavailable")
					return r, false
				}
			}
			if isSSERequest(r) || strings.HasSuffix(r.URL.Path, "/stream") || strings.HasSuffix(r.URL.Path, "/events") {
				// Home-account report turns check their source before emitting a
				// result and return a terminal error when access is removed.
				// Preserve that response while policing role changes on managed
				// streams and on home-account data and notification subscriptions.
				var localRole string
				if !m.Home || r.URL.Path == routeGraphQL || r.URL.Path == routeNotifications+"/stream" {
					localRole = p.localRole
				}
				scoped = s.watchWorkspaceMembership(scoped, ctx, m, localRole)
			}
			return r.WithContext(scoped), true
		}
	}
	workspaceError(w, http.StatusNotFound, "account is unavailable")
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
			writeJSONStatus(w, http.StatusOK, map[string]any{
				"accounts": rows, "user_id": strconv.FormatInt(p.id, 10), "can_create": s.callerIsAdmin(ctx),
			})
		case http.MethodPost:
			if !s.callerIsAdmin(ctx) || !consoleSameOrigin(r) {
				workspaceError(w, http.StatusForbidden, "an installation admin must create the account")
				return
			}
			var body struct {
				Name string `json:"name"`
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
			id, err := s.workspaceDirectory.create(ctx, p, name)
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
		m, ok := r.Context().Value(workspaceContextKey{}).(workspaceMembership)
		if !ok || m.Home || m.Role != "admin" || !consoleSameOrigin(r) {
			workspaceError(w, http.StatusNotFound, "account membership management is unavailable")
			return
		}
		dir := s.workspaceDirectory
		switch r.Method {
		case http.MethodGet:
			rows, err := dir.members(r.Context(), m.ID)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "members could not be listed")
				return
			}
			writeJSONStatus(w, http.StatusOK, map[string]any{"members": rows})
		case http.MethodPost, http.MethodDelete:
			user, valid := positiveWorkspaceID(r.URL.Query().Get("user_id"))
			if !valid {
				workspaceError(w, http.StatusBadRequest, "provide the user's DeepORG ID")
				return
			}
			found, err := dir.setMember(r.Context(), m.ID, user, r.Method == http.MethodPost)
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
				rows, err := s.workspaceDirectory.memberships(ctx, p, runtimeRoleClass(original))
				if err != nil {
					return
				}
				active := false
				for _, row := range rows {
					active = active || (row.ID == membership.ID && row.MembershipID == membership.MembershipID)
				}
				if !active {
					return
				}
			}
		}
	}()
	return ctx
}

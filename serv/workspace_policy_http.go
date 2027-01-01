package serv

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const (
	routeWorkspacePolicy  = "/api/v1/account-access"
	routeWorkspacePreview = routeWorkspacePolicy + "/preview"
)

func (s1 *HttpService) workspacePolicyHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := r.Context()
		admin, allowed := workspaceAdminRequest(r)
		if !allowed {
			workspaceError(w, http.StatusNotFound, "account access administration is unavailable")
			return
		}
		account, scoped := admin.account, !admin.installation
		dir := s.workspaceDirectory
		var id int64
		if err := dir.statement(wsAccountExists).Row(ctx, dir.db, account).Scan(&id); err != nil {
			workspaceError(w, http.StatusNotFound, "account is unavailable")
			return
		}

		if r.URL.Path == routeWorkspaceFirstGrant {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var in struct {
				Source string
				Role   string
			}
			if !decodeSetupJSONLimit(w, r, &in, 4096) {
				return
			}
			policy, err := dir.currentPolicy(ctx, account)
			if err != nil {
				writeWorkspaceAccessError(w, err, "could not load account access")
				return
			}
			active, err := dir.members(ctx, account)
			if err != nil {
				writeWorkspaceAccessError(w, err, "could not verify members")
				return
			}
			actor := accessAuditActor{userID: admin.user, membershipID: admin.membership}
			patch, err := s.firstGrantPatch(ctx, dir.db, account, actor, policy, active, in.Source, in.Role, "Set up initial read access")
			if err != nil {
				writeWorkspaceAccessError(w, err, "could not prepare initial access")
				return
			}
			review, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
			if err != nil {
				writeWorkspaceAccessError(w, err, "could not review initial access")
				return
			}
			patch.Review = review.Review
			writeJSONStatus(w, http.StatusOK, map[string]any{"draft": patch, "preview": review})
			return
		}
		preview := r.URL.Path == routeWorkspacePreview
		switch {
		case r.Method == http.MethodGet && !preview:
			if scoped && !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, http.StatusNotFound, "account access administration is unavailable")
				return
			}
			if rawEvent := r.URL.Query().Get("history_event"); rawEvent != "" {
				event, valid := positiveWorkspaceID(rawEvent)
				raw := r.URL.Query().Get("after_change")
				start, validStart := positiveWorkspaceID(raw)
				if !valid || raw != "" && !validStart {
					workspaceError(w, http.StatusBadRequest, "invalid access change cursor")
					return
				}
				const page = 25
				changes, err := dir.accessChanges(ctx, account, event, start, page+1)
				if errors.Is(err, sql.ErrNoRows) {
					workspaceError(w, http.StatusNotFound, "access event is unavailable")
					return
				}
				if err != nil {
					workspaceError(w, http.StatusServiceUnavailable, "audit changes could not be loaded")
					return
				}
				var next string
				if len(changes) > page {
					changes = changes[:page]
					next = strconv.FormatInt(start+page, 10)
				}
				now := time.Now()
				for i := range changes {
					if err := dir.describeInviteAudit(ctx, account, &changes[i], now); err != nil {
						workspaceError(w, http.StatusServiceUnavailable, "invitation status could not be verified")
						return
					}
				}
				if scoped && !core.SourceAccessStillCurrent(ctx) {
					workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
					return
				}
				writeJSONStatus(w, http.StatusOK, map[string]any{"changes": changes, "next_after_change": next})
				return
			}
			if history := r.URL.Query().Get("history"); history == "1" || history == "invitations" {
				raw := r.URL.Query().Get("before")
				before, ok := positiveWorkspaceID(raw)
				if raw != "" && !ok {
					workspaceError(w, http.StatusBadRequest, "invalid access history cursor")
					return
				}
				const page = 25
				events, err := dir.accessHistory(ctx, account, before, page+1, history == "invitations")
				if err != nil {
					workspaceError(w, http.StatusServiceUnavailable, "access history could not be loaded")
					return
				}
				var next string
				if len(events) > page {
					events = events[:page]
					next = strconv.FormatInt(events[page-1].ID, 10)
				}
				writeJSONStatus(w, http.StatusOK, map[string]any{"events": events, "next_before": next})
				return
			}
			raw := r.URL.Query().Get("after_user")
			after, valid := positiveWorkspaceID(raw)
			if raw != "" && !valid {
				workspaceError(w, http.StatusBadRequest, "invalid member cursor")
				return
			}
			source := r.URL.Query().Get("source")
			standingReview := r.URL.Query().Get("review") == "standing"
			if source != "" && standingReview {
				workspaceError(w, http.StatusBadRequest, "choose source access or standing access review")
				return
			}
			readRevision, err := dir.accessHeader(ctx, dir.db, account)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "account access could not be verified")
				return
			}
			if revision := r.URL.Query().Get("version"); revision != "" && revision != readRevision.version {
				workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
				return
			}
			const membersPerPage = 50
			limit := membersPerPage + 1
			search := strings.TrimSpace(r.URL.Query().Get("person"))
			var found int64
			if search != "" {
				if raw != "" || source != "" || standingReview || len(search) > 254 {
					workspaceError(w, http.StatusBadRequest, "search by exact email address or user ID")
					return
				}
				var exact bool
				found, exact = positiveWorkspaceID(search)
				if !exact {
					if !validAccountEmail(search) {
						workspaceError(w, http.StatusBadRequest, "search by exact email address or user ID")
						return
					}
					login, _, err := s.workspaceInviteLogin(ctx, dir.db, accountID(normalizeEmail(search)))
					if err != nil {
						workspaceError(w, http.StatusServiceUnavailable, "could not verify the person")
						return
					}
					if login != nil && !login.Disabled {
						p := s.localPrincipal(login)
						found, err = dir.user(ctx, p.key)
						if err != nil && !errors.Is(err, sql.ErrNoRows) {
							workspaceError(w, http.StatusServiceUnavailable, "could not verify the person")
							return
						}
					}
				}
				limit = 1
				if found > 0 {
					after = found - 1
				}
			}
			active, err := dir.membersPage(ctx, dir.db, account, after, limit)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "members could not be verified")
				return
			}
			if search != "" && len(active) != 0 && active[0].UserID != found {
				active = active[:0]
			}
			var nextAfter string
			if len(active) > membersPerPage {
				active = active[:membersPerPage]
				nextAfter = strconv.FormatInt(active[membersPerPage-1].UserID, 10)
			}
			window := memberWindow{after: after}
			if len(active) > 0 {
				window.through = active[len(active)-1].UserID
			}
			policy, err := dir.loadPolicyView(ctx, dir.db, account, &window)
			if err != nil {
				workspaceError(w, http.StatusServiceUnavailable, "account access could not be loaded")
				return
			}
			policy.prune(active)
			if readRevision.version != policy.Version || scoped && !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
				return
			}
			if standingReview {
				s.workspaceStandingReviewPage(w, r, admin, policy, active, nextAfter)
				return
			}
			if source != "" {
				s.workspaceSourceAccessPage(w, r, admin, source, policy, active, nextAfter)
				return
			}
			s.workspaceMemberContacts(ctx, active)
			sources := []map[string]any{}
			configured := map[string]bool{}
			for _, source := range s.conf().Core.Sources {
				configured[source.Name] = true
				write, granted := policy.SourceCeiling[source.Name]
				if scoped && !granted {
					continue
				}
				readOnly := source.ReadOnly || scoped && granted && !write
				sources = append(sources, map[string]any{"name": source.Name, "read_only": readOnly})
			}
			if !scoped {
				retired := map[string]bool{}
				for source := range policy.SourceCeiling {
					retired[source] = !configured[source]
				}
				for _, label := range policy.Labels {
					for source := range label.Sources {
						retired[source] = !configured[source]
					}
				}
				for _, source := range slices.Sorted(maps.Keys(retired)) {
					if retired[source] {
						sources = append(sources, map[string]any{"name": source, "retired": true})
					}
				}
			}
			roles := s.customRoles()
			if s.validAccessRole("user") {
				roles = append([]string{"user"}, roles...)
			}
			roles = append(roles, workspaceIdentityRole)
			if scoped {
				roles = slices.DeleteFunc(roles, func(role string) bool { return !slices.Contains(policy.LabelRoles, role) })
			}
			writeJSONStatus(w, http.StatusOK, map[string]any{
				"policy": policy, "members": active, "can_manage_ceiling": !scoped,
				"can_define_labels": true, "sources": sources, "roles": roles, "next_after_user": nextAfter,
			})
		case r.Method == http.MethodPost && preview, r.Method == http.MethodPatch && !preview:
			var patch workspaceAccessPatch
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
			dec.DisallowUnknownFields()
			if dec.Decode(&patch) != nil || dec.Decode(new(any)) != io.EOF || patch.Version == "" || len(patch.Comment) > 1000 || len(patch.Review) > 128 || preview && patch.Review != "" {
				workspaceError(w, http.StatusBadRequest, "provide an access revision and a change batch with a comment of up to 1000 bytes")
				return
			}
			if scoped && patch.Ceiling != nil {
				workspaceError(w, http.StatusForbidden, errWorkspacePolicyCeiling.Error())
				return
			}
			actor := accessAuditActor{userID: admin.user, membershipID: admin.membership, comment: strings.TrimSpace(patch.Comment)}
			if preview {
				result, err := s.previewWorkspaceAccess(ctx, account, actor, patch)
				if err != nil {
					writeWorkspaceAccessError(w, err, "account access changes could not be previewed")
					return
				}
				writeJSONStatus(w, http.StatusOK, result)
				return
			}
			saved, err := s.applyAccessPatch(ctx, account, actor, patch)
			if err != nil {
				writeWorkspaceAccessError(w, err, "account access could not be saved")
				return
			}
			writeJSONStatus(w, http.StatusOK, map[string]string{"version": saved.Version})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), ah)
}

func writeWorkspaceAccessError(w http.ResponseWriter, err error, fallback string) {
	status := workspaceAccessErrorStatus(err)
	if status == http.StatusServiceUnavailable {
		workspaceError(w, status, fallback)
		return
	}
	workspaceError(w, status, err.Error())
}

type workspacePatchError struct{ error }

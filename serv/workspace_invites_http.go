package serv

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

func workspaceInviteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWorkspaceInvite), errors.Is(err, sql.ErrNoRows):
		workspaceError(w, http.StatusNotFound, inviteGone)
	case errors.Is(err, errWorkspaceAdmin):
		workspaceError(w, http.StatusNotFound, "account invitation administration is unavailable")
	case errors.Is(err, errInviteSignIn), errors.Is(err, errInviteRequired):
		workspaceError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errInviteMember):
		workspaceError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errInviteChoices):
		workspaceError(w, http.StatusBadRequest, err.Error())
	default:
		workspaceError(w, http.StatusServiceUnavailable, "could not process the invitation")
	}
}

func (s1 *HttpService) workspaceInvitesHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := s1.Load().(*graphjinService)
		admin, ok := workspaceAdminRequest(r)
		if !ok {
			workspaceInviteError(w, errWorkspaceAdmin)
			return
		}
		d, ctx := s.workspaceDirectory, r.Context()

		switch r.Method {
		case http.MethodGet:
			var account int64
			if err := d.gql(`query { workspace_accounts(where: {id: {eq: $v1}}) { id } }`).Row(ctx, d.db, admin.account).Scan(&account); err != nil {
				workspaceInviteError(w, err)
				return
			}
			invites, err := accessRows(ctx, d.db, d.gql(`query { workspace_invites(
    where: {account_id: {eq: $v1}, expires_at: {gt: $v2}},
    order_by: [{col: "expires_at", dir: desc}, {col: "id", dir: asc}]
  ) { data } }`),
				func(row *sql.Rows) (workspaceInvite, error) {
					var raw string
					var invite workspaceInvite
					if err := row.Scan(&raw); err != nil {
						return invite, err
					}
					err := json.Unmarshal([]byte(raw), &invite)
					return invite, err
				}, account, time.Now().Unix())
			if err != nil {
				workspaceInviteError(w, err)
				return
			}
			if !admin.installation && !core.SourceAccessStillCurrent(ctx) {
				workspaceInviteError(w, errWorkspaceAdmin)
				return
			}
			writeJSONStatus(w, http.StatusOK, map[string]any{"invites": invites})
		case http.MethodPost:
			var input struct {
				Email   string `json:"email"`
				Role    string `json:"role"`
				Label   string `json:"label_id"`
				Team    string `json:"team_id"`
				Comment string `json:"comment"`
			}
			if !decodeSetupJSONLimit(w, r, &input, 4096) {
				return
			}
			input.Role = firstNonEmpty(input.Role, "member")
			if !validAccountEmail(input.Email) || (input.Role != "member" && input.Role != "admin") ||
				len(input.Comment) > 1000 || !validInviteChoice(input.Label) || !validInviteChoice(input.Team) {
				workspaceError(w, http.StatusBadRequest, "provide a valid email, account role, access label, team and comment")
				return
			}
			invite, token, err := s.issueWorkspaceInvite(ctx, admin, workspaceInvite{
				Email: normalizeEmail(input.Email), Role: input.Role, Label: input.Label, Team: input.Team,
			}, strings.TrimSpace(input.Comment))
			if err != nil {
				workspaceInviteError(w, err)
				return
			}
			writeJSONStatus(w, http.StatusCreated, struct {
				workspaceInvite
				Link string `json:"link"`
			}{invite, publicBaseURL(r) + consoleWorkspaceInvitePath + "#token=" + token})
		case http.MethodDelete:
			id := r.URL.Query().Get("id")
			if !workspaceInviteID.MatchString(id) {
				workspaceInviteError(w, errWorkspaceInvite)
				return
			}
			var input struct {
				Comment string `json:"comment"`
			}
			if r.Body != nil && r.ContentLength != 0 && !decodeSetupJSONLimit(w, r, &input, 4096) {
				return
			}
			if len(input.Comment) > 1000 {
				workspaceError(w, http.StatusBadRequest, "comments can have up to 1000 bytes")
				return
			}
			if err := d.revokeWorkspaceInvite(ctx, admin, id, strings.TrimSpace(input.Comment)); err != nil {
				workspaceInviteError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), ah)
}

func validInviteChoice(id string) bool {
	return id == "" || len(id) <= 48 && roleNamePattern.MatchString(id)
}

// The unscoped endpoint allows a verified person with no memberships to join.
// For new password users the single-use link authorizes creating their login.
func (s1 *HttpService) workspaceInviteHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1HandlerWithAuthOptions(s1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := s1.Load().(*graphjinService)
		d, ctx := s.workspaceDirectory, r.Context()
		if d == nil {
			workspaceInviteError(w, errWorkspaceInvite)
			return
		}
		if !consoleSameOrigin(r) {
			workspaceError(w, http.StatusForbidden, "cross-origin requests are refused")
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var input struct {
			Action   string `json:"action"`
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if !decodeSetupJSONLimit(w, r, &input, 4096) {
			return
		}
		if input.Action != "preview" && input.Action != "accept" {
			workspaceError(w, http.StatusBadRequest, "choose preview or accept")
			return
		}
		who := "account-invite:" + clientAddress(r)
		if s.accounts != nil && !s.accounts.failures.allow(who) {
			workspaceError(w, http.StatusTooManyRequests, "too many attempts; wait a minute and try again")
			return
		}
		invite, err := d.loadWorkspaceInvite(ctx, d.db, input.Token)
		if err != nil {
			if s.accounts != nil && errors.Is(err, errWorkspaceInvite) {
				s.accounts.failures.fail(who)
			}
			workspaceInviteError(w, err)
			return
		}
		if err := s.checkWorkspaceInvite(ctx, d.db, invite); err != nil {
			workspaceInviteError(w, err)
			return
		}
		p, _, err := s.workspacePrincipal(ctx)
		if err != nil {
			workspaceInviteError(w, err)
			return
		}
		canCreate := p.key == "" && s.accounts != nil && !s.conf().AuthLogin.Enabled && invite.TargetKey == ""
		if canCreate {
			login, _, err := s.workspaceInviteLogin(ctx, d.db, accountID(invite.Email))
			if err != nil {
				workspaceInviteError(w, err)
				return
			}
			canCreate = login == nil
		}
		if input.Action == "preview" {
			var name string
			if err := d.gql(`query { workspace_accounts(where: {id: {eq: $v1}}) { name } }`).Row(ctx, d.db, invite.Account).Scan(&name); err != nil {
				workspaceInviteError(w, err)
				return
			}
			email, err := s.workspaceInviteRecipient(ctx, d.db, p)
			if err != nil && !errors.Is(err, errInviteSignIn) {
				workspaceInviteError(w, err)
				return
			}
			writeJSONStatus(w, http.StatusOK, map[string]any{
				"email": invite.Email, "account_name": name, "role": invite.Role,
				"can_create_login": canCreate, "can_accept": email == invite.Email && (invite.TargetKey == "" || invite.TargetKey == p.key),
			})
			return
		}

		var signup *localAccount
		var session string
		var expires time.Time
		if input.Password != "" {
			if !canCreate {
				workspaceInviteError(w, errInviteSignIn)
				return
			}
			signup, err = newLocalAccount(invite.Email, input.Password, accountRoleUser)
			if err != nil {
				workspaceError(w, http.StatusBadRequest, err.Error())
				return
			}
			session, expires, err = s.mintAccountSession(signup)
			if err != nil {
				workspaceInviteError(w, err)
				return
			}
		} else if p.key == "" {
			workspaceInviteError(w, errInviteSignIn)
			return
		}
		user, err := s.acceptWorkspaceInvite(ctx, input.Token, invite, p, signup)
		if err != nil {
			workspaceInviteError(w, err)
			return
		}
		if signup != nil {
			s.accounts.forget(signup.ID)
			setConsoleSessionCookie(w, r, session, expires)
		}
		writeJSONStatus(w, http.StatusOK, map[string]string{"account_id": strconv.FormatInt(invite.Account, 10), "user_id": user})
	}), ah, auth.Options{})
}

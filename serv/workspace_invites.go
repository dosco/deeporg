package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/dosco/graphjin/auth/v4"
)

const (
	routeWorkspaceInvites      = "/api/v1/account-invites"
	routeWorkspaceInvite       = "/api/v1/account-invite"
	consoleWorkspaceInvitePath = "/invite/account"
)

var (
	workspaceInviteToken = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	workspaceInviteID    = regexp.MustCompile(`^[a-zA-Z0-9_-]{24}$`)
	errWorkspaceInvite   = errors.New(inviteGone)
	errInviteSignIn      = errors.New("sign in with the email address on this invitation")
	errInviteMember      = errors.New("you already belong to this account")
	errInviteChoices     = errors.New("choose an available access label and team")
	errInviteRequired    = errors.New("ask an account admin to invite you to DeepORG")
)

type workspaceInvite struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	Label     string `json:"label_id,omitempty"`
	Team      string `json:"team_id,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
}

type storedWorkspaceInvite struct {
	workspaceInvite
	Account       int64  `json:"account"`
	Issuer        int64  `json:"issuer"`
	IssuerMember  int64  `json:"issuer_member"`
	IssuerVersion int64  `json:"issuer_version"`
	TargetKey     string `json:"target_key,omitempty"`
	LabelPin      string `json:"label_pin,omitempty"`
	MemberThrough int64  `json:"member_through"`
}

func (d *workspaceDirectory) loadWorkspaceInvite(ctx context.Context, db accessQueryer, token string) (storedWorkspaceInvite, error) {
	var invite storedWorkspaceInvite
	if !workspaceInviteToken.MatchString(token) {
		return invite, errWorkspaceInvite
	}
	var raw string
	err := d.gql(`query { workspace_invites(where: {token_hash: {eq: $v1}, expires_at: {gt: $v2}}) { data } }`).Row(ctx, db,
		authStoreKey(token), time.Now().Unix()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return invite, errWorkspaceInvite
	}
	if err != nil {
		return invite, err
	}
	err = json.Unmarshal([]byte(raw), &invite)
	return invite, err
}

func (s *graphjinService) workspaceInviteLogin(ctx context.Context, db accessQueryer, id string) (*localAccount, int64, error) {
	if s.accounts == nil {
		return nil, 0, nil
	}
	store := s.accounts.store
	lock := ""
	if _, locked := db.(*sql.Tx); locked && store.dbType != "sqlite" && store.dbType != "sqlite3" {
		lock = ", lock: update"
	}
	row, err := store.scanRow(store.gql(`query { auth_sessions(where: {kind: {eq: $v1}, id: {eq: $v2}}`+lock+`) { id state_key data version expires_at } }`).Row(ctx, db, accountKind, id))
	if err != nil || row == nil {
		return nil, 0, err
	}
	var login localAccount
	err = json.Unmarshal(row.data, &login)
	return &login, row.version, err
}

// Account admins are bound to the membership that issued the invitation.
// A local installation admin can also issue without a membership in the account.
func (s *graphjinService) workspaceInviteIssuer(ctx context.Context, db accessQueryer, invite storedWorkspaceInvite) (int64, error) {
	d := s.workspaceDirectory
	var key, local string
	var role string
	if invite.IssuerMember != 0 {
		err := d.gql(`query { workspace_users(
    as: u,
    join: [{table: workspace_members, as: m, kind: inner, on: {m: {user_id: {eq: {col: "u.id"}}}}}],
    where: {m: {id: {eq: $v1}, account_id: {eq: $v2}, user_id: {eq: $v3}, active: {eq: 1}}}
  ) { credential_key(from: u) local_id(from: u) role(from: m) } }`).Row(ctx, db,
			invite.IssuerMember, invite.Account, invite.Issuer).Scan(&key, &local, &role)
		if errors.Is(err, sql.ErrNoRows) || err == nil && role != "admin" {
			return 0, errWorkspaceAdmin
		}
		if err != nil || local == "" {
			return -1, err
		}
	} else if err := d.gql(`query { workspace_users(where: {id: {eq: $v1}}) { credential_key local_id } }`).Row(ctx, db, invite.Issuer).Scan(&key, &local); err != nil {
		return 0, err
	}
	if local == "" {
		return 0, errWorkspaceAdmin
	}
	login, version, err := s.workspaceInviteLogin(ctx, db, local)
	if err != nil {
		return 0, err
	}
	if login == nil || login.Disabled || s.localPrincipal(login).key != key ||
		(invite.IssuerMember == 0 && login.Role != accountRoleAdmin) {
		return 0, errWorkspaceAdmin
	}
	return version, nil
}

func (s *graphjinService) workspaceInviteChoices(ctx context.Context, db accessQueryer, invite storedWorkspaceInvite) (string, error) {
	d := s.workspaceDirectory
	var pin string
	if invite.Label != "" {
		policy, err := d.loadLabelDraft(ctx, db, invite.Account, []workspaceAccessLabel{{ID: invite.Label}})
		if err != nil {
			return "", err
		}
		if len(policy.Labels) != 1 || !policy.allowsLabel(policy.Labels[0]) || !s.validAccessRole(policy.Labels[0].Role) {
			return "", errInviteChoices
		}
		label := policy.Labels[0]
		sources, err := json.Marshal(label.Sources)
		if err != nil {
			return "", err
		}
		pin = workspaceKey(label.Role, string(sources))
	}
	if invite.Team != "" {
		var active int
		err := d.gql(`query { workspace_teams(where: {account_id: {eq: $v1}, team_id: {eq: $v2}, archived: {eq: 0}}) { value0(expr: 1) } }`).Row(ctx, db,
			invite.Account, invite.Team).Scan(&active)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errInviteChoices
		}
		if err != nil {
			return "", err
		}
	}
	return pin, nil
}

func (s *graphjinService) checkWorkspaceInvite(ctx context.Context, db accessQueryer, invite storedWorkspaceInvite) error {
	version, err := s.workspaceInviteIssuer(ctx, db, invite)
	if errors.Is(err, errWorkspaceAdmin) || err == nil && version != invite.IssuerVersion {
		return errWorkspaceInvite
	}
	if err != nil {
		return err
	}
	pin, err := s.workspaceInviteChoices(ctx, db, invite)
	if errors.Is(err, errInviteChoices) || err == nil && pin != invite.LabelPin {
		return errWorkspaceInvite
	}
	return err
}

func (i storedWorkspaceInvite) auditData() map[string]any {
	return map[string]any{"email": i.Email, "role": i.Role, "label_id": i.Label, "team_id": i.Team}
}

func (s *graphjinService) issueWorkspaceInvite(ctx context.Context, admin workspaceAdministration, invite workspaceInvite, comment string) (workspaceInvite, string, error) {
	d := s.workspaceDirectory
	token, err := randomURLToken(32)
	if err != nil {
		return invite, "", err
	}
	invite.ID, err = randomURLToken(18)
	if err != nil {
		return invite, "", err
	}
	invite.ExpiresAt = time.Now().Add(inviteTTL).Unix()
	actor := accessAuditActor{userID: admin.user, membershipID: admin.membership, comment: comment}
	_, err = storeWithBusyRetry(ctx, d.dbType, func() (bool, error) {
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, admin.account, admin.membership); err != nil {
				return err
			}
			record := storedWorkspaceInvite{workspaceInvite: invite, Account: admin.account, Issuer: admin.user, IssuerMember: admin.membership}
			if admin.installation {
				// Prefer persisted account authority where available, including for SSO admins.
				err := d.gql(`query { workspace_members(where: {user_id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}, role: {eq: "admin"}}) { id } }`).Row(ctx, tx,
					admin.user, admin.account).Scan(&record.IssuerMember)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			var err error
			record.IssuerVersion, err = s.workspaceInviteIssuer(ctx, tx, record)
			if err != nil {
				return err
			}
			record.LabelPin, err = s.workspaceInviteChoices(ctx, tx, record)
			if err != nil {
				return err
			}
			target, _, err := s.workspaceInviteLogin(ctx, tx, accountID(invite.Email))
			if err != nil {
				return err
			}
			if target != nil {
				record.TargetKey = s.localPrincipal(target).key
				var member int
				err := d.gql(`query { workspace_members(
    as: m,
    join: [{table: workspace_users, as: u, kind: inner, on: {u: {id: {eq: {col: "m.user_id"}}}}}],
    where: {m: {account_id: {eq: $v1}, active: {eq: 1}}, u: {credential_key: {eq: $v2}}}
  ) { value0(expr: 1) } }`).Row(ctx, tx, admin.account, record.TargetKey).Scan(&member)
				if err == nil {
					return errInviteMember
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			if err := d.gql(`query { workspace_accounts(
    as: a,
    join: [{table: workspace_members, as: m, kind: left, on: {m: {account_id: {eq: {col: "a.id"}}}}}],
    where: {a: {id: {eq: $v1}}},
    group_by: ["a.id"]
  ) { value0(expr: {coalesce: [{max: "m.id"}, 0]}) } }`).Row(ctx, tx,
				admin.account).Scan(&record.MemberThrough); err != nil {
				return err
			}
			var replaced string
			err = d.gql(`query { workspace_invites(where: {account_id: {eq: $v1}, email: {eq: $v2}, expires_at: {gt: $v3}}) { id } }`).Row(ctx, tx,
				admin.account, invite.Email, time.Now().Unix()).Scan(&replaced)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := d.gql(`mutation { workspace_invites(
    where: {account_id: {eq: $v1}, or: [{email: {eq: $v2}}, {expires_at: {lte: $v3}}]}, delete: true
  ) { affected_rows } }`).Exec(ctx, tx,
				admin.account, invite.Email, time.Now().Unix()); err != nil {
				return err
			}
			raw, err := json.Marshal(record)
			if err != nil {
				return err
			}
			if _, err := d.gql(`mutation { workspace_invites(
    insert: {id: $v1, account_id: $v2, email: $v3, token_hash: $v4, issuer_membership_id: $v5, expires_at: $v6, data: $v7}
  ) { affected_rows } }`).Exec(ctx, tx, invite.ID, admin.account, invite.Email, authStoreKey(token), record.IssuerMember, invite.ExpiresAt, string(raw)); err != nil {
				return err
			}
			h, err := d.accessHeader(ctx, tx, admin.account)
			if err != nil {
				return err
			}
			changes := []accessChange{{Resource: "account_invite", Key: invite.ID, After: record.auditData()}}
			if replaced != "" {
				changes = append(changes, accessChange{Resource: "account_invite", Key: replaced, Before: map[string]any{"email": invite.Email}})
			}
			actor.membershipID = record.IssuerMember
			return d.appendAccessAudit(ctx, tx, admin.account, h.version, "account_invite_issued", actor, changes)
		})
		return err == nil, err
	})
	return invite, token, err
}

func (d *workspaceDirectory) revokeWorkspaceInvite(ctx context.Context, admin workspaceAdministration, id, comment string) error {
	_, err := storeWithBusyRetry(ctx, d.dbType, func() (bool, error) {
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, admin.account, admin.membership); err != nil {
				return err
			}
			var email string
			err := d.gql(`query { workspace_invites(where: {account_id: {eq: $v1}, id: {eq: $v2}, expires_at: {gt: $v3}}) { email } }`).Row(ctx, tx,
				admin.account, id, time.Now().Unix()).Scan(&email)
			if errors.Is(err, sql.ErrNoRows) {
				return errWorkspaceInvite
			}
			if err != nil {
				return err
			}
			if _, err := d.gql(`mutation { workspace_invites(where: {account_id: {eq: $v1}, id: {eq: $v2}}, delete: true) { affected_rows } }`).Exec(ctx, tx, admin.account, id); err != nil {
				return err
			}
			h, err := d.accessHeader(ctx, tx, admin.account)
			if err != nil {
				return err
			}
			return d.appendAccessAudit(ctx, tx, admin.account, h.version, "account_invite_revoked",
				accessAuditActor{userID: admin.user, membershipID: admin.membership, comment: comment},
				[]accessChange{{Resource: "account_invite", Key: id, Before: map[string]any{"email": email}}})
		})
		return err == nil, err
	})
	return err
}

func (s *graphjinService) workspaceInviteRecipient(ctx context.Context, db accessQueryer, p workspacePrincipal) (string, error) {
	if p.localID != "" {
		login, _, err := s.workspaceInviteLogin(ctx, db, p.localID)
		if err != nil {
			return "", err
		}
		if login == nil || login.Disabled || login.InstanceID != localAccountInstance(ctx) ||
			issuedBefore(auth.UserClaims(ctx), login.SessionsAfter) || p.key != s.localPrincipal(login).key {
			return "", errInviteSignIn
		}
		return login.Email, nil
	}
	if p.key != "" {
		return verifiedWorkspaceEmail(ctx), nil
	}
	return "", nil
}

func verifiedWorkspaceEmail(ctx context.Context) string {
	verified, _ := auth.UserClaims(ctx)["email_verified"].(bool)
	if !verified {
		return ""
	}
	return normalizeEmail(auth.UserEmail(ctx))
}

// An eligible invite permits identity verification. Only accepting its
// secret link creates the DeepORG user and account membership.
func (s *graphjinService) admitWorkspaceLogin(ctx context.Context, key, email string, allowPending bool) error {
	d := s.workspaceDirectory
	if d == nil || key == "" {
		return errInviteRequired
	}
	if _, err := d.admittedExternalUser(ctx, key); !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !allowPending || !validAccountEmail(email) {
		return errInviteRequired
	}
	invites, err := accessRows(ctx, d.db, d.gql(`query { workspace_invites(where: {email: {eq: $v1}, expires_at: {gt: $v2}}) { data } }`),
		func(row *sql.Rows) (storedWorkspaceInvite, error) {
			var invite storedWorkspaceInvite
			var raw string
			if err := row.Scan(&raw); err != nil {
				return invite, err
			}
			err := json.Unmarshal([]byte(raw), &invite)
			return invite, err
		}, normalizeEmail(email), time.Now().Unix())
	if err != nil {
		return err
	}
	for _, invite := range invites {
		if invite.TargetKey != "" && invite.TargetKey != key {
			continue
		}
		if err := s.checkWorkspaceInvite(ctx, d.db, invite); !errors.Is(err, errWorkspaceInvite) {
			return err
		}
	}
	return errInviteRequired
}

func (s *graphjinService) acceptWorkspaceInvite(ctx context.Context, token string, invite storedWorkspaceInvite, p workspacePrincipal, signup *localAccount) (string, error) {
	d := s.workspaceDirectory
	return storeWithBusyRetry(ctx, d.dbType, func() (string, error) {
		var userID string
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, invite.Account, 0); err != nil {
				return err
			}
			record, err := d.loadWorkspaceInvite(ctx, tx, token)
			if err != nil {
				return err
			}
			if err := s.checkWorkspaceInvite(ctx, tx, record); err != nil {
				return err
			}
			person := p
			if signup != nil {
				if record.TargetKey != "" || signup.Email != record.Email {
					return errInviteSignIn
				}
				existing, _, err := s.workspaceInviteLogin(ctx, tx, signup.ID)
				if err != nil {
					return err
				}
				if existing != nil {
					return errInviteSignIn
				}
				store := *s.accounts.store
				store.tx = tx
				if err := store.insert(ctx, accountKind, signup.ID, accountRoleUser, signup, time.Time{}); err != nil {
					return err
				}
				person = s.localPrincipal(signup)
			} else {
				email, err := s.workspaceInviteRecipient(ctx, tx, p)
				if err != nil {
					return err
				}
				if email != record.Email || (record.TargetKey != "" && record.TargetKey != p.key) {
					return errInviteSignIn
				}
			}
			if _, err := d.gql(`mutation { workspace_users(
    insert: {credential_key: $v1, local_id: $v2},
    on_conflict: {columns: [credential_key], action: ignore}
  ) { affected_rows } }`).Exec(ctx, tx, person.key, person.localID); err != nil {
				return err
			}
			if err := d.gql(`query { workspace_users(where: {credential_key: {eq: $v1}}) { id } }`).Row(ctx, tx, person.key).Scan(&person.id); err != nil {
				return err
			}
			var active int
			err = d.gql(`query { workspace_members(
    where: {account_id: {eq: $v1}, user_id: {eq: $v2}, or: [{active: {eq: 1}}, {id: {gt: $v3}}]},
    limit: 1
  ) { value0(expr: 1) } }`).Row(ctx, tx,
				record.Account, person.id, record.MemberThrough).Scan(&active)
			if err == nil {
				return errInviteMember
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			member, change, err := d.changeMembership(ctx, tx, record.Account, person.id, record.Role)
			if err != nil {
				return err
			}
			changes := []accessChange{change, {Resource: "account_invite", Key: record.ID, Before: record.auditData()}}
			ref := strconv.FormatInt(member, 10)
			old, next := emptyWorkspacePolicy(), emptyWorkspacePolicy()
			if record.Label != "" {
				next.Assignments[ref] = record.Label
			}
			if record.Team != "" {
				next.Teams = []workspaceTeam{{ID: record.Team, Members: map[string]workspaceTeamRights{ref: {}}}}
				old.Teams = []workspaceTeam{{ID: record.Team}}
			}
			next.Version, err = randomURLToken(18)
			if err != nil {
				return err
			}
			grants, err := d.diffAccessRows(ctx, tx, record.Account, old, next)
			if err != nil {
				return err
			}
			if _, err := d.gql(`mutation { workspace_invites(where: {account_id: {eq: $v1}, id: {eq: $v2}}, delete: true) { affected_rows } }`).Exec(ctx, tx, record.Account, record.ID); err != nil {
				return err
			}
			if err := d.appendAccessAudit(ctx, tx, record.Account, next.Version, "account_invite_accepted",
				accessAuditActor{userID: person.id, membershipID: member}, append(changes, grants...)); err != nil {
				return err
			}
			userID = fmt.Sprint(person.id)
			return nil
		})
		return userID, err
	})
}

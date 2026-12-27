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
	err := db.QueryRowContext(ctx, d.bind(`SELECT data FROM {invites} WHERE token_hash=? AND expires_at>?`),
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
	query := `SELECT id,state_key,data,version,expires_at FROM {t} WHERE kind=? AND id=?`
	if _, locked := db.(*sql.Tx); locked && store.dbType != "sqlite" && store.dbType != "sqlite3" {
		query += " FOR UPDATE"
	}
	row, err := store.scanRow(db.QueryRowContext(ctx, store.q(query), accountKind, id))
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
		err := db.QueryRowContext(ctx, d.bind(`SELECT u.credential_key,u.local_id,m.role FROM {users} u JOIN {members} m ON m.user_id=u.id
			WHERE m.id=? AND m.account_id=? AND m.user_id=? AND m.active=1`),
			invite.IssuerMember, invite.Account, invite.Issuer).Scan(&key, &local, &role)
		if errors.Is(err, sql.ErrNoRows) || err == nil && role != "admin" {
			return 0, errWorkspaceAdmin
		}
		if err != nil || local == "" {
			return -1, err
		}
	} else if err := db.QueryRowContext(ctx, d.bind(`SELECT credential_key,local_id FROM {users} WHERE id=?`), invite.Issuer).Scan(&key, &local); err != nil {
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
		err := db.QueryRowContext(ctx, d.bind(`SELECT 1 FROM {teams} WHERE account_id=? AND team_id=? AND archived=0`),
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
				err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {members} WHERE user_id=? AND account_id=? AND active=1 AND role='admin'`),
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
				err := tx.QueryRowContext(ctx, d.bind(`SELECT 1 FROM {members} m JOIN {users} u ON u.id=m.user_id
					WHERE m.account_id=? AND u.credential_key=? AND m.active=1`), admin.account, record.TargetKey).Scan(&member)
				if err == nil {
					return errInviteMember
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			if err := tx.QueryRowContext(ctx, d.bind(`SELECT COALESCE(MAX(m.id),0) FROM {accounts} a LEFT JOIN {members} m ON m.account_id=a.id WHERE a.id=? GROUP BY a.id`),
				admin.account).Scan(&record.MemberThrough); err != nil {
				return err
			}
			var replaced string
			err = tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {invites} WHERE account_id=? AND email=? AND expires_at>?`),
				admin.account, invite.Email, time.Now().Unix()).Scan(&replaced)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {invites} WHERE account_id=? AND (email=? OR expires_at<=?)`),
				admin.account, invite.Email, time.Now().Unix()); err != nil {
				return err
			}
			raw, err := json.Marshal(record)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {invites}(id,account_id,email,token_hash,issuer_membership_id,expires_at,data)
				VALUES (?,?,?,?,?,?,?)`), invite.ID, admin.account, invite.Email, authStoreKey(token), record.IssuerMember, invite.ExpiresAt, string(raw)); err != nil {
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
			err := tx.QueryRowContext(ctx, d.bind(`SELECT email FROM {invites} WHERE account_id=? AND id=? AND expires_at>?`),
				admin.account, id, time.Now().Unix()).Scan(&email)
			if errors.Is(err, sql.ErrNoRows) {
				return errWorkspaceInvite
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {invites} WHERE account_id=? AND id=?`), admin.account, id); err != nil {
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
	invites, err := accessRows(ctx, d.db, d.bind(`SELECT data FROM {invites} WHERE email=? AND expires_at>?`),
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
			if err := d.insertOnce(ctx, tx, `INSERT INTO {users}(credential_key,local_id) VALUES (?,?)`, "credential_key", person.key, person.localID); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {users} WHERE credential_key=?`), person.key).Scan(&person.id); err != nil {
				return err
			}
			var active int
			err = tx.QueryRowContext(ctx, d.bind(`SELECT 1 FROM {members} WHERE account_id=? AND user_id=? AND (active=1 OR id>?) LIMIT 1`),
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
			if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {invites} WHERE account_id=? AND id=?`), record.Account, record.ID); err != nil {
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

package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/dosco/graphjin/auth/v4"
)

const (
	routeWorkspaceInvites       = "/api/v1/account-invites"
	routeWorkspaceInvitePreview = routeWorkspaceInvites + "/preview"
	routeWorkspaceInviteConfirm = routeWorkspaceInvites + "/confirm"
	routeWorkspaceInvite        = "/api/v1/account-invite"
	consoleWorkspaceInvitePath  = "/invite/account"
)

var (
	workspaceInviteToken = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	workspaceInviteID    = regexp.MustCompile(`^[a-zA-Z0-9_-]{24}$`)
	errWorkspaceInvite   = errors.New(inviteGone)
	errInviteSignIn      = errors.New("sign in with the email address on this invitation")
	errInviteMember      = errors.New("you already belong to this account")
	errInviteChoices     = errors.New("check the access profile and any optional team")
	errInviteRequired    = errors.New("ask an account admin to invite you to DeepORG")
)

type workspaceInvite struct {
	NeedsReview bool   `json:"needs_review,omitempty"`
	ID          string `json:"id"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Label       string `json:"label_id,omitempty"`
	Team        string `json:"team_id,omitempty"`
	ExpiresAt   int64  `json:"expires_at"`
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
	err := d.statement(wsInvitePayload).Row(ctx, db,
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
	doc := authGet
	if _, locked := db.(*sql.Tx); locked && store.dbType != "sqlite" && store.dbType != "sqlite3" {
		doc = authGetLocked
	}
	row, err := store.scanRow(store.statement(doc).Row(ctx, db, accountKind, id))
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
		err := d.statement(wsInviteIssuer).Row(ctx, db,
			invite.IssuerMember, invite.Account, invite.Issuer).Scan(&key, &local, &role)
		if errors.Is(err, sql.ErrNoRows) || err == nil && role != "admin" {
			return 0, errWorkspaceAdmin
		}
		if err != nil || local == "" {
			return -1, err
		}
	} else if err := d.statement(wsIssuerLogin).Row(ctx, db, invite.Issuer).Scan(&key, &local); err != nil {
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
		pin = workspaceInviteLabelPin(label)
	}
	if invite.Team != "" {
		var active int
		err := d.statement(wsActiveTeam).Row(ctx, db,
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

func workspaceInviteLabelPin(label workspaceAccessLabel) string {
	// A map whose values are bools cannot fail to marshal.
	sources, _ := json.Marshal(label.Sources)
	return workspaceKey(label.Role, string(sources))
}

type workspaceInviteImpact struct {
	Lost, Restored []string
}

// Review the invitation IDs that may change state. A count alone would
// miss an invitation replaced between preview and commit.
func (s *graphjinService) workspaceAccessInviteImpact(ctx context.Context, db accessQueryer, account int64, before, after workspacePolicy, active []workspaceMember, changes []workspaceMembershipChange) (workspaceInviteImpact, error) {
	var out workspaceInviteImpact
	admins := make(map[string]bool)
	for _, member := range active {
		if member.Role == "admin" {
			admins[member.ID] = true
		}
	}
	demoted := make(map[string]bool)
	for _, change := range changes {
		if admins[change.id] && change.role != "admin" {
			demoted[change.id] = true
		}
	}
	choices := func(policy workspacePolicy) (map[string]string, map[string]bool) {
		pins, teams := make(map[string]string), make(map[string]bool)
		for _, label := range policy.Labels {
			if policy.allowsLabel(label) && s.validAccessRole(label.Role) {
				pins[label.ID] = workspaceInviteLabelPin(label)
			}
		}
		for _, team := range policy.Teams {
			if !team.Archived {
				teams[team.ID] = true
			}
		}
		return pins, teams
	}
	oldPins, oldTeams := choices(before)
	newPins, newTeams := choices(after)
	if len(demoted) == 0 && maps.Equal(oldPins, newPins) && maps.Equal(oldTeams, newTeams) {
		return out, nil
	}
	d := s.workspaceDirectory
	invites, err := accessRows(ctx, db, d.statement(wsListInvites), func(row *sql.Rows) (storedWorkspaceInvite, error) {
		var invitation storedWorkspaceInvite
		var raw string
		if err := row.Scan(&raw); err != nil {
			return invitation, err
		}
		err := json.Unmarshal([]byte(raw), &invitation)
		return invitation, err
	}, account, time.Now().Unix())
	if err != nil {
		return out, err
	}
	matches := func(invite storedWorkspaceInvite, pins map[string]string, teams map[string]bool) bool {
		pin, exists := pins[invite.Label]
		return (invite.Label == "" || exists && pin == invite.LabelPin) && (invite.Team == "" || teams[invite.Team])
	}
	for _, invitation := range invites {
		switch {
		case demoted[strconv.FormatInt(invitation.IssuerMember, 10)]:
			out.Lost = append(out.Lost, invitation.ID)
		case matches(invitation, oldPins, oldTeams) && !matches(invitation, newPins, newTeams):
			out.Lost = append(out.Lost, invitation.ID)
		case !matches(invitation, oldPins, oldTeams) && matches(invitation, newPins, newTeams):
			out.Restored = append(out.Restored, invitation.ID)
		}
	}
	slices.Sort(out.Lost)
	slices.Sort(out.Restored)
	return out, nil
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
	return map[string]any{"email": i.Email, "role": i.Role, "label_id": i.Label, "team_id": i.Team, "expires_at": i.ExpiresAt}
}

func (s *graphjinService) issueWorkspaceInvite(ctx context.Context, admin workspaceAdministration, invite workspaceInvite, comment string) (workspaceInvite, string, error) {
	return s.issueWorkspaceInviteAtVersion(ctx, admin, invite, comment, "")
}

func (s *graphjinService) issueWorkspaceInviteAtVersion(ctx context.Context, admin workspaceAdministration, invite workspaceInvite, comment, version string) (workspaceInvite, string, error) {
	return s.issueReviewedWorkspaceInvite(ctx, admin, invite, comment, version, "")
}

func (s *graphjinService) issueReviewedWorkspaceInvite(ctx context.Context, admin workspaceAdministration, invite workspaceInvite, comment, version, review string) (workspaceInvite, string, error) {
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
			if version != "" {
				header, err := d.accessHeader(ctx, tx, admin.account)
				if err != nil || header.version != version {
					return errWorkspacePolicyConflict
				}
			}
			record, replaced, err := s.workspaceInviteFacts(ctx, tx, admin, invite)
			if err != nil {
				return err
			}
			if review != "" {
				expected, err := s.workspaceInviteReview(withAccessTx(ctx, d.db, tx), tx, admin, record, replaced, comment)
				if err != nil {
					return err
				}
				if expected.Version != version || expected.Review != review {
					return errWorkspacePolicyConflict
				}
			}
			if _, err := d.statement(wsPruneInvites).Exec(ctx, tx,
				admin.account, invite.Email, time.Now().Unix()); err != nil {
				return err
			}
			raw, err := json.Marshal(record)
			if err != nil {
				return err
			}
			if _, err := d.statement(wsInsertInvite).Exec(ctx, tx, invite.ID, admin.account, invite.Email, authStoreKey(token), record.IssuerMember, invite.ExpiresAt, string(raw)); err != nil {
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
	if err == nil {
		s.consoleChanged(ctx, "invites", fmt.Sprint(admin.account), "")
	}
	return invite, token, err
}

func (d *workspaceDirectory) revokeWorkspaceInvite(ctx context.Context, admin workspaceAdministration, id, comment string) error {
	_, err := storeWithBusyRetry(ctx, d.dbType, func() (bool, error) {
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, admin.account, admin.membership); err != nil {
				return err
			}
			var email string
			err := d.statement(wsInviteEmail).Row(ctx, tx,
				admin.account, id, time.Now().Unix()).Scan(&email)
			if errors.Is(err, sql.ErrNoRows) {
				return errWorkspaceInvite
			}
			if err != nil {
				return err
			}
			if _, err := d.statement(wsDeleteInvite).Exec(ctx, tx, admin.account, id); err != nil {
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
	if err == nil {
		d.console.consoleChanged(ctx, "invites", fmt.Sprint(admin.account), "")
	}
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
	invites, err := accessRows(ctx, d.db, d.statement(wsPendingInvites),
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

// Recovery checks the committed audit event and the original active grant.
// It does not consume a link, create an identity or issue a session.
func (s *graphjinService) recoverWorkspaceInvite(ctx context.Context, p workspacePrincipal, account int64, inviteID string) (string, error) {
	d := s.workspaceDirectory
	var membership int64
	if err := d.statement(wsInviteAcceptance).Row(ctx, d.db, account, inviteID).Scan(&membership); err != nil {
		return "", err
	}
	grant, err := d.grant(ctx, strconv.FormatInt(membership, 10), strconv.FormatInt(account, 10))
	if err != nil {
		return "", err
	}
	if grant.principal.key != p.key {
		return "", errWorkspaceInvite
	}
	return strconv.FormatInt(grant.principal.id, 10), nil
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
			if _, err := d.statement(wsRegisterUser).Exec(ctx, tx, person.key, person.localID); err != nil {
				return err
			}
			if err := d.statement(wsUserID).Row(ctx, tx, person.key).Scan(&person.id); err != nil {
				return err
			}
			var active int
			err = d.statement(wsExistingMember).Row(ctx, tx,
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
			if _, err := d.statement(wsDeleteInvite).Exec(ctx, tx, record.Account, record.ID); err != nil {
				return err
			}
			if err := d.appendAccessAudit(ctx, tx, record.Account, next.Version, "account_invite_accepted",
				accessAuditActor{userID: person.id, membershipID: member}, append(changes, grants...)); err != nil {
				return err
			}
			userID = fmt.Sprint(person.id)
			return nil
		})
		if err == nil {
			d.accessChanged(ctx)
		}
		return userID, err
	})
}

func (s *graphjinService) workspaceInviteFacts(ctx context.Context, db accessQueryer, admin workspaceAdministration, invite workspaceInvite) (storedWorkspaceInvite, string, error) {
	d := s.workspaceDirectory
	record := storedWorkspaceInvite{workspaceInvite: invite, Account: admin.account, Issuer: admin.user, IssuerMember: admin.membership}
	if admin.installation {
		// Prefer persisted account authority where available, including for SSO admins.
		err := d.statement(wsInviteAdmin).Row(ctx, db,
			admin.user, admin.account).Scan(&record.IssuerMember)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return record, "", err
		}
	}
	var err error
	record.IssuerVersion, err = s.workspaceInviteIssuer(ctx, db, record)
	if err != nil {
		return record, "", err
	}
	record.LabelPin, err = s.workspaceInviteChoices(ctx, db, record)
	if err != nil {
		return record, "", err
	}
	target, _, err := s.workspaceInviteLogin(ctx, db, accountID(invite.Email))
	if err != nil {
		return record, "", err
	}
	if target != nil {
		record.TargetKey = s.localPrincipal(target).key
		var member int
		err := d.statement(wsInvitedMember).Row(ctx, db, admin.account, record.TargetKey).Scan(&member)
		if err == nil {
			return record, "", errInviteMember
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return record, "", err
		}
	}
	if err := d.statement(wsLatestMember).Row(ctx, db,
		admin.account).Scan(&record.MemberThrough); err != nil {
		return record, "", err
	}
	var replaced string
	err = d.statement(wsInviteByEmail).Row(ctx, db,
		admin.account, invite.Email, time.Now().Unix()).Scan(&replaced)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return record, "", err
	}
	return record, replaced, nil
}

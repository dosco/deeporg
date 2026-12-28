package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Account IDs are serialized as decimal strings so clients can round-trip the
// entire range of a SQL BIGINT.
type workspaceMembership struct {
	ID                 int64  `json:"id,string"`
	Name               string `json:"name"`
	Role               string `json:"role"`
	MembershipID       int64  `json:"membership_id,string"`
	InboxNotifications bool   `json:"inbox_notifications"`
	InboxReviews       bool   `json:"inbox_reviews"`
}

type workspacePrincipal struct {
	id                int64
	key               string
	sourceNamespace   string
	localID           string
	localRole         string
	installationAdmin bool
}

type workspaceDirectory struct {
	db             *sql.DB
	dbType, schema string
}

const (
	workspaceUsers    = "workspace_users"
	workspaceAccounts = "workspace_accounts"
	workspaceMembers  = "workspace_members"
)

func workspaceDirectoryEnabled(conf *Config) bool {
	return consoleSessionsEnabled(conf) && effectiveMode(conf) == modeAgentic && conf.Core.Artifacts.Enabled
}

func (s *graphjinService) initWorkspaceDirectory(ctx context.Context) error {
	if !workspaceDirectoryEnabled(s.conf()) {
		return nil
	}
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return nil
	}
	dir := &workspaceDirectory{db: db, dbType: dbType, schema: s.conf().Core.EffectiveArtifactsConfig().Schema}
	if err := dir.init(ctx); err != nil {
		return err
	}
	// Synthetic operators use the demo's fixture identities. Still create the
	// private tables so the compiler applies the same role blocks as a real installation.
	if s.demoSignIn == nil {
		s.workspaceDirectory = dir
	}
	return nil
}

func (d *workspaceDirectory) table(name string) string {
	return artifactTableName(d.dbType, d.schema, name)
}

func (d *workspaceDirectory) init(ctx context.Context) error {
	return migrateStore(ctx, d.db, d.dbType, d.schema, "workspace")
}

func workspaceKey(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// OIDC login tokens are signed by DeepORG. Verify the configured issuer and
// exact provider prefix before recovering the original OIDC subject from older
// tokens whose sub is issuer#subject.
func (s *graphjinService) workspacePrincipal(ctx context.Context) (workspacePrincipal, bool, error) {
	var p workspacePrincipal
	if s.workspaceDirectory == nil || !auth.IsAuth(ctx) || isAgentCaller(ctx) {
		return p, false, nil
	}
	p.sourceNamespace = workAccountID(ctx)
	if user, _ := artifactUserID(ctx); user == "" {
		return p, false, nil
	}
	if local, ok := ctx.Value(localAccountKey{}).(string); ok && s.accounts != nil {
		account, err := s.accounts.current(ctx, local)
		if err != nil {
			return p, false, err
		}
		if account == nil || account.Disabled || account.InstanceID != localAccountInstance(ctx) ||
			issuedBefore(auth.UserClaims(ctx), account.SessionsAfter) {
			return p, false, nil
		}
		return s.localPrincipal(account), true, nil
	}
	claims := auth.UserClaims(ctx)
	issuer, _ := claims["iss"].(string)
	subject, _ := claims["sub"].(string)
	if cfg := s.conf().AuthLogin; cfg.Enabled && issuer == firstNonEmpty(cfg.Issuer, s.conf().Auth.JWT.Issuer) {
		upstream := cfg.OIDC.IssuerURL
		if original, ok := strings.CutPrefix(subject, upstream+"#"); upstream != "" && original != "" && ok {
			issuer, subject = upstream, original
		}
	}
	if strings.TrimSpace(subject) == "" {
		return p, false, nil
	}
	// A directly verified, installation-signed JWT can omit iss. Give that
	// signer a separate domain so it cannot alias any local or OIDC login.
	if _, hasIssuer := claims["iss"]; !hasIssuer && issuer == "" && !s.conf().AuthLogin.Enabled &&
		s.conf().Auth.JWT.Issuer == "" && s.conf().Auth.JWT.Secret != "" {
		p.key = workspaceKey("installation-jwt", subject)
		return p, true, nil
	}
	if strings.TrimSpace(issuer) == "" {
		return p, false, nil
	}
	p.key = workspaceKey("oidc", issuer, subject)
	return p, true, nil
}

func (s *graphjinService) localPrincipal(account *localAccount) workspacePrincipal {
	return workspacePrincipal{
		localID: account.ID, localRole: s.localAccountRole(account),
		key: workspaceKey("local", account.ID, account.InstanceID), installationAdmin: account.Role == accountRoleAdmin,
	}
}

func (d *workspaceDirectory) user(ctx context.Context, key string) (int64, error) {
	var id int64
	err := d.gql(`query { workspace_users(where: {credential_key: {eq: $v1}}) { id } }`).Row(ctx, d.db, key).Scan(&id)
	return id, err
}

// Earlier installations registered verified external logins before admission.
// A prior membership is proof of admission even when it has since been retired.
func (d *workspaceDirectory) admittedExternalUser(ctx context.Context, key string) (int64, error) {
	var id int64
	err := d.gql(`query { workspace_users(
    as: u,
    where: {u: {credential_key: {eq: $v1}}, exists: {table: workspace_members, as: m,
    where: {m: {user_id: {eq: {col: "u.id"}}}}}}
  ) { id(from: u) } }`).Row(ctx, d.db, key).Scan(&id)
	return id, err
}

// A verified login registers the person even when they have no accounts.
func (d *workspaceDirectory) register(ctx context.Context, p workspacePrincipal) (workspacePrincipal, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() (workspacePrincipal, error) {
		return d.registerOnce(ctx, p)
	})
}

func (d *workspaceDirectory) registerOnce(ctx context.Context, p workspacePrincipal) (workspacePrincipal, error) {
	id, err := d.user(ctx, p.key)
	if !errors.Is(err, sql.ErrNoRows) {
		p.id = id
		return p, err
	}
	err = storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
		if _, err := d.gql(`mutation { workspace_users(
    insert: {credential_key: $v1, local_id: $v2},
    on_conflict: {columns: [credential_key], action: ignore}
  ) { affected_rows } }`).Exec(ctx, tx, p.key, p.localID); err != nil {
			return err
		}
		return d.gql(`query { workspace_users(where: {credential_key: {eq: $v1}}) { id } }`).Row(ctx, tx, p.key).Scan(&p.id)
	})
	return p, err
}

func (d *workspaceDirectory) memberships(ctx context.Context, p workspacePrincipal) ([]workspaceMembership, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() ([]workspaceMembership, error) {
		rows, err := d.gql(`query { workspace_accounts(
    as: a,
    join: [{table: workspace_members, as: m, kind: inner, on: {a: {id: {eq: {col: "m.account_id"}}}}}],
    where: {m: {user_id: {eq: $v1}, active: {eq: 1}}},
    order_by: [{col: "a.id", dir: asc}]
  ) { id(from: a) name(from: a) role(from: m) id(from: m) } }`).Query(ctx, d.db, p.id)
		if err != nil {
			return nil, err
		}
		defer rows.Close() //nolint:errcheck
		out := []workspaceMembership{}
		for rows.Next() {
			var m workspaceMembership
			if err := rows.Scan(&m.ID, &m.Name, &m.Role, &m.MembershipID); err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		return out, rows.Err()
	})
}

type workspaceAccount struct {
	ID          int64  `json:"id,string"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (d *workspaceDirectory) accounts(ctx context.Context) ([]workspaceAccount, error) {
	rows, err := d.gql(`query { workspace_accounts(order_by: [{col: "id", dir: asc}]) { id name value2(expr: {coalesce: [description, ""]}) } }`).Query(ctx, d.db)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	out := []workspaceAccount{}
	for rows.Next() {
		var account workspaceAccount
		if err := rows.Scan(&account.ID, &account.Name, &account.Description); err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

func (d *workspaceDirectory) create(ctx context.Context, p workspacePrincipal, name string) (int64, error) {
	return d.createWithDetails(ctx, p, name, "", "")
}

func (d *workspaceDirectory) createWithDetails(ctx context.Context, p workspacePrincipal, name, description, comment string) (int64, error) {
	key, err := randomURLToken(24)
	if err != nil {
		return 0, err
	}
	return storeWithBusyRetry(ctx, d.dbType, func() (int64, error) {
		var id int64
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if _, err := d.gql(`mutation { workspace_accounts(insert: {account_key: $v1, name: $v2, description: $v3}) { affected_rows } }`).Exec(ctx, tx, key, name, description); err != nil {
				return err
			}
			if err := d.gql(`query { workspace_accounts(where: {account_key: {eq: $v1}}) { id } }`).Row(ctx, tx, key).Scan(&id); err != nil {
				return err
			}
			if _, err := d.gql(`mutation { workspace_members(insert: {user_id: $v1, account_id: $v2, role: "admin", active: 1}) { affected_rows } }`).Exec(ctx, tx, p.id, id); err != nil {
				return err
			}
			version, err := randomURLToken(18)
			if err != nil {
				return err
			}
			if err := d.setAccessHeader(ctx, tx, id, version); err != nil {
				return err
			}
			return d.appendAccessAudit(ctx, tx, id, version, "account_created", accessAuditActor{userID: p.id, comment: comment},
				[]accessChange{{Resource: "account", After: map[string]any{"name": name, "description": description}}})

		})
		return id, err
	})
}

type workspaceMember struct {
	ID            string `json:"membership_id"`
	UserID        int64  `json:"user_id,string"`
	Role          string `json:"role"`
	Email         string `json:"email,omitempty"`
	localID       string
	credentialKey string
}

func (d *workspaceDirectory) members(ctx context.Context, account int64) ([]workspaceMember, error) {
	return d.membersFrom(ctx, d.db, account)
}

func (d *workspaceDirectory) membersFrom(ctx context.Context, db accessQueryer, account int64) ([]workspaceMember, error) {
	return d.membersPage(ctx, db, account, 0, 0)
}

func (d *workspaceDirectory) membersPage(ctx context.Context, db accessQueryer, account, after int64, limit int) ([]workspaceMember, error) {
	limitArg := ""
	args := []any{account, after}
	if limit != 0 {
		limitArg = ", limit: $v3"
		args = append(args, limit)
	}
	return accessRows(ctx, db, d.gql(`query { workspace_members(as: m, join: [{table: workspace_users, as: u, on: {u: {id: {eq: {col: "m.user_id"}}}}}], where: {account_id: {eq: $v1}, active: {eq: 1}, user_id: {gt: $v2}}, order_by: {user_id: asc}`+limitArg+`) { user_id role id local_id(from:u) credential_key(from:u) } }`), func(row *sql.Rows) (workspaceMember, error) {
		var m workspaceMember
		err := row.Scan(&m.UserID, &m.Role, &m.ID, &m.localID, &m.credentialKey)
		return m, err
	}, args...)
}

// Serialize policy and membership changes on the same account row.
func (d *workspaceDirectory) lockMembershipChange(ctx context.Context, tx *sql.Tx, account, actor int64) error {
	if _, err := d.gql(`mutation { workspace_accounts(where: {id: {eq: $v1}}, update_expr: {name: name}) { affected_rows } }`).Exec(ctx, tx, account); err != nil {
		return err
	}
	if actor == 0 {
		return nil
	}
	var active int
	err := d.gql(`query { workspace_members(where: {id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}, role: {eq: "admin"}}) { active } }`).Row(ctx, tx, actor, account).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return errWorkspaceAdmin
	}
	return err
}

var errWorkspaceAdmin = errors.New("account membership administration is unavailable")

// A role change keeps the membership. Revocation retires it permanently,
// so inviting the same person back cannot reopen work under the old grant.
func (d *workspaceDirectory) setMember(ctx context.Context, account, user int64, role string, actor int64) (bool, error) {
	return d.setMemberAs(ctx, account, user, role, accessAuditActor{membershipID: actor})
}

func (d *workspaceDirectory) setMemberAs(ctx context.Context, account, user int64, role string, actor accessAuditActor) (bool, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() (bool, error) {
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, account, actor.membershipID); err != nil {
				return err
			}
			member, change, err := d.changeMembership(ctx, tx, account, user, role)
			if err != nil || change.Resource == "" {
				return err
			}
			version, err := randomURLToken(18)
			if err != nil {
				return err
			}
			if err := d.setAccessHeader(ctx, tx, account, version); err != nil {
				return err
			}
			action := "membership_changed"
			changes := []accessChange{change}
			if role == "" {
				action = "membership_revoked"
			} else if change.Before == nil {
				action = "membership_added"
				var label string
				err := d.gql(`query { workspace_default_labels(where: {account_id: {eq: $v1}}) { label_id } }`).Row(ctx, tx, account).Scan(&label)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if label != "" {
					if _, err := d.gql(`mutation { workspace_label_assignments(insert: {account_id: $v1, membership_id: $v2, label_id: $v3}) { affected_rows } }`).Exec(ctx, tx, account, member, label); err != nil {
						return err
					}
					changes = append(changes, accessChange{Resource: "label_assignment", Key: change.Key, After: map[string]any{"membership_id": change.Key, "label_id": label}})
				}
			}
			return d.appendAccessAudit(ctx, tx, account, version, action, actor, changes)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

func (d *workspaceDirectory) changeMembership(ctx context.Context, tx *sql.Tx, account, user int64, role string) (int64, accessChange, error) {
	var change accessChange
	var previousRole string
	var membership int64
	err := d.gql(`query { workspace_members(where: {user_id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}}) { id role } }`).Row(ctx, tx,
		user, account).Scan(&membership, &previousRole)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, change, err
	}
	if role == previousRole {
		return membership, change, nil
	}
	if previousRole == "admin" {
		if _, err := d.gql(`mutation { workspace_invites(where: {account_id: {eq: $v1}, issuer_membership_id: {eq: $v2}}, delete: true) { affected_rows } }`).Exec(ctx, tx, account, membership); err != nil {
			return 0, change, err
		}
	}
	if role == "" {
		if _, err := d.gql(`mutation { workspace_members(where: {id: {eq: $v1}, account_id: {eq: $v2}}, update: {active: null}) { affected_rows } }`).Exec(ctx, tx, membership, account); err != nil {
			return 0, change, err
		}
		for _, table := range []string{"workspace_label_assignments", "workspace_team_grants"} {
			if _, err := d.gql(`mutation { `+table+`(where: {account_id: {eq: $v1}, membership_id: {eq: $v2}}, delete: true) { affected_rows } }`).Exec(ctx, tx, account, membership); err != nil {
				return 0, change, err
			}
		}
	} else if membership != 0 {
		if _, err := d.gql(`mutation { workspace_members(where: {id: {eq: $v2}, account_id: {eq: $v3}}, update: {role: $v1}) { affected_rows } }`).Exec(ctx, tx, role, membership, account); err != nil {
			return 0, change, err
		}
	} else {
		if _, err := d.gql(`mutation { workspace_members(
    insert: {user_id: {col: "u.id"}, account_id: {col: "a.id"}, role: $v1, active: 1},
    from: {table: workspace_users, as: u,
    join: [{table: workspace_accounts, as: a, kind: cross}],
    where: {u: {id: {eq: $v2}}, a: {id: {eq: $v3}}}},
    on_conflict: {columns: [user_id,account_id,active], action: ignore}
  ) { affected_rows } }`).Exec(ctx, tx, role, user, account); err != nil {
			return 0, change, err
		}
		if err := d.gql(`query { workspace_members(where: {user_id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}}) { id } }`).Row(ctx, tx, user, account).Scan(&membership); err != nil {
			return 0, change, err
		}
	}
	change = accessChange{Resource: "membership", Key: strconv.FormatInt(membership, 10)}
	if previousRole != "" {
		change.Before = map[string]any{"role": previousRole, "user_id": strconv.FormatInt(user, 10)}
	}
	if role != "" {
		change.After = map[string]any{"role": role, "user_id": strconv.FormatInt(user, 10)}
	}
	return membership, change, nil
}

type workspaceContextKey struct{}

func (m workspaceMembership) account() string { return strconv.FormatInt(m.ID, 10) }
func (m workspaceMembership) owner() string   { return strconv.FormatInt(m.MembershipID, 10) }

func positiveWorkspaceID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

func (s *graphjinService) workspaceContext(ctx context.Context, p workspacePrincipal, m workspaceMembership) context.Context {
	ctx = context.WithValue(ctx, workspaceContextKey{}, m)
	if p.localRole != "" {
		ctx = context.WithValue(ctx, core.UserRoleKey, p.localRole)
		ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{p.localRole})
	}
	// Customer source claims remain separate from DeepORG's work owner.
	user := strconv.FormatInt(p.id, 10)
	vars := map[string]any{"user_id": user, "account_id": m.account()}
	id := s.conf().Core.EffectiveIdentityConfig()
	vars[id.UserIDClaim], vars[id.NamespaceClaim] = user, m.account()
	// Verified provider groups carry authority only for the account in that token.
	if p.localID == "" && p.sourceNamespace == m.account() {
		if groups, ok := identityVarsFromContext(ctx)[core.UserGroupsVar].([]string); ok {
			vars[core.UserGroupsVar] = groups
		}
	}
	if email, ok := identityVarString(ctx, core.UserEmailVar); ok {
		vars[core.UserEmailVar] = email
	}
	ctx = context.WithValue(ctx, core.UserIDKey, user)

	vars["user_ref"] = safeArtifactIdentity(m.owner(), false)
	vars["account_ref"] = safeArtifactIdentity(m.account(), false)
	ctx = context.WithValue(ctx, core.IdentityVarsKey, vars)
	// Keep the verified role candidates in their original order so the engine
	// still applies its configured role selection or union. Installation
	// admin roles do not grant account data authority to an ordinary member.
	roles, _ := ctx.Value(core.IdentityRolesKey).([]string)
	scopedRoles := make([]string, 0, len(roles))
	for _, role := range roles {
		if s.workspaceDataRole(role) == role {
			scopedRoles = append(scopedRoles, role)
		}
	}
	if explicit, ok := ctx.Value(core.UserRoleKey).(string); ok {
		ctx = context.WithValue(ctx, core.UserRoleKey, s.workspaceDataRole(explicit))
	}
	ctx = context.WithValue(ctx, core.IdentityRolesKey, scopedRoles)
	return s.attachWorkspacePolicy(ctx, m)
}

// Account-aware control-plane admin shortcuts only extend to rows within the
// selected account. Synthetic demo servers have no directory.
func (s *graphjinService) workspaceRowAllowed(ctx context.Context, row map[string]any) bool {
	return s.workspaceDirectory == nil || stringMapValue(row, "account_id") == workAccountID(ctx)
}

func (s *graphjinService) workOwnerAllowed(ctx context.Context, row map[string]any, owner string) bool {
	return row != nil && (matchesThreadOwner(row, owner, workAccountID(ctx)) ||
		(s.workspaceDirectory == nil && s.identityRoleIsAdmin(ctx)))
}

func (s *graphjinService) workspaceDataRole(role string) string {
	if s.configuredAdminRole(role) {
		return accountRoleUser
	}
	if role == "" {
		return accountRoleUser
	}
	return role
}

// A stored owner identifies one grant, including when work is resumed
// without a browser session. Never reconstruct a grant from the current
// user/account pair: the original grant may have been withdrawn.
type workspaceGrant struct {
	member    workspaceMembership
	principal workspacePrincipal
}

func (d *workspaceDirectory) grant(ctx context.Context, owner, account string) (workspaceGrant, error) {
	var g workspaceGrant
	mid, ok := positiveWorkspaceID(owner)
	aid, valid := positiveWorkspaceID(account)
	if !ok || !valid {
		return g, sql.ErrNoRows
	}
	g.member.ID, g.member.MembershipID = aid, mid
	err := d.gql(`query { workspace_members(
    as: m,
    join: [{table: workspace_users, as: u, kind: inner, on: {m: {user_id: {eq: {col: "u.id"}}}}}],
    where: {m: {id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}}}
  ) { id(from: u) credential_key(from: u) local_id(from: u) role(from: m) } }`).Row(ctx, d.db, mid, aid).Scan(
		&g.principal.id, &g.principal.key, &g.principal.localID, &g.member.Role)
	return g, err
}

func (s *graphjinService) grantLogin(ctx context.Context, g workspaceGrant) (*localAccount, error) {
	if s.accounts == nil || g.principal.localID == "" {
		return nil, nil
	}
	person, err := s.accounts.current(ctx, g.principal.localID)
	if err != nil || person == nil || person.Disabled || s.localPrincipal(person).key != g.principal.key {
		return nil, err
	}
	return person, nil
}

func (s *graphjinService) backgroundWorkspaceMember(ctx context.Context, owner, scope, role string) bool {
	if s.workspaceDirectory == nil {
		return true
	}
	g, err := s.workspaceDirectory.grant(ctx, owner, scope)
	if err != nil {
		return false
	}
	if g.principal.localID == "" {
		if current, restricted := s.configuredWorkspaceRole(ctx, g.member); restricted {
			return current != "" && role == current
		}
		return g.member.Role == "admin" || s.workspaceDataRole(role) == role
	}
	person, err := s.grantLogin(ctx, g)
	if err != nil || person == nil {
		return false
	}
	return s.workspaceMemberDataRole(ctx, g.member, person) == role
}

func (s *graphjinService) workspaceMemberDataRole(ctx context.Context, member workspaceMembership, person *localAccount) string {
	if role, restricted := s.configuredWorkspaceRole(ctx, member); restricted {
		return role
	}
	role := s.localAccountRole(person)
	if member.Role != "admin" {
		return s.workspaceDataRole(role)
	}
	return role
}

// Resolve an email to its active membership in the selected account. The
// membership, rather than the email, is the owner of any work sent to it.
func (s *graphjinService) localRecipient(ctx context.Context, email string) (*localAccount, string, string, error) {
	person, err := s.accounts.current(ctx, accountID(email))
	if err != nil || person == nil || person.Disabled {
		return nil, "", "", err
	}
	if s.workspaceDirectory == nil {
		return person, person.ID, s.localAccountRole(person), nil
	}
	p := s.localPrincipal(person)
	var member workspaceMembership
	member.ID, _ = positiveWorkspaceID(workAccountID(ctx))
	err = s.workspaceDirectory.gql(`query { workspace_members(
    as: m,
    join: [{table: workspace_users, as: u, kind: inner, on: {u: {id: {eq: {col: "m.user_id"}}}}}],
    where: {u: {credential_key: {eq: $v1}}, m: {account_id: {eq: $v2}, active: {eq: 1}}}
  ) { id(from: m) role(from: m) } }`).Row(ctx, s.workspaceDirectory.db,
		p.key, workAccountID(ctx)).Scan(&member.MembershipID, &member.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", "", nil
	}
	if err != nil {
		return nil, "", "", err
	}
	return person, member.owner(), s.workspaceMemberDataRole(ctx, member, person), nil
}

// Background work must resolve the exact grant it was created under. The
// reported role has the same installation-admin restrictions as HTTP work.
func (s *graphjinService) localWorkLogin(ctx context.Context, owner, scope string) (*localAccount, string, error) {
	if s.accounts == nil {
		return nil, "", nil
	}
	if s.workspaceDirectory == nil {
		if scope != "" {
			return nil, "", nil
		}
		person, err := s.accounts.current(ctx, owner)
		if err != nil || person == nil || person.Disabled {
			return nil, "", err
		}
		return person, s.localAccountRole(person), nil
	}
	g, err := s.workspaceDirectory.grant(ctx, owner, scope)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	person, err := s.grantLogin(ctx, g)
	if err != nil || person == nil {
		return nil, "", err
	}
	return person, s.workspaceMemberDataRole(ctx, g.member, person), nil
}

// localWorkOwner is only meaningful after local authentication. The login
// key belongs to the credentials store, not the reviews or inbox.
func localWorkOwner(ctx context.Context) (string, bool) {
	local, ok := ctx.Value(localAccountKey{}).(string)
	if m, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership); scoped && ok {
		return m.owner(), true
	}
	return local, ok
}

func (s *graphjinService) workspaceMemberContacts(ctx context.Context, members []workspaceMember) {
	if s.accounts == nil {
		return
	}
	for i, member := range members {
		if member.localID == "" {
			continue
		}
		person, err := s.accounts.get(ctx, member.localID)
		if err == nil && person != nil && !person.Disabled && s.localPrincipal(person).key == member.credentialKey {
			members[i].Email = person.Email
		}
	}
}

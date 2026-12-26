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
	sourceBound        bool
	InboxNotifications bool `json:"inbox_notifications"`
	InboxReviews       bool `json:"inbox_reviews"`
}

type workspacePrincipal struct {
	id              int64
	key             string
	sourceUser      string
	sourceNamespace string
	authority       string
	localID         string
	localRole       string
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

func (d *workspaceDirectory) bind(query string) string {
	return (&sqlAuthStore{dbType: d.dbType}).q(strings.NewReplacer(
		"{users}", d.table(workspaceUsers),
		"{accounts}", d.table(workspaceAccounts),
		"{members}", d.table(workspaceMembers),
	).Replace(query))
}

func (d *workspaceDirectory) init(ctx context.Context) error {
	unlock, err := lockStoreTables(ctx, d.db, d.dbType)
	if err != nil {
		return err
	}
	defer unlock()
	if err := d.checkFormat(ctx); err != nil {
		return err
	}
	if err := ensureStoreSchema(ctx, d.db, d.dbType, d.schema); err != nil {
		return err
	}
	id := "BIGSERIAL PRIMARY KEY"
	switch d.dbType {
	case "sqlite", "sqlite3":
		id = "INTEGER PRIMARY KEY AUTOINCREMENT"
	case "mysql", "mariadb":
		id = "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}
	// One immutable membership id per grant. Setting active to NULL retires
	// the grant without losing the owner of historical work. All supported
	// stores allow multiple NULLs but only one live (1) grant in this index.
	for _, ddl := range []string{
		"CREATE TABLE IF NOT EXISTS {users} (id " + id + ", credential_key VARCHAR(64) NOT NULL UNIQUE, local_id VARCHAR(191) NOT NULL)",
		"CREATE TABLE IF NOT EXISTS {accounts} (id " + id + ", account_key VARCHAR(64) NOT NULL UNIQUE, name VARCHAR(120) NOT NULL, source_namespace TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS {members} (id " + id + `,
			user_id BIGINT NOT NULL REFERENCES {users}(id), account_id BIGINT NOT NULL REFERENCES {accounts}(id),
			role VARCHAR(16) NOT NULL, active INTEGER, source_user TEXT NOT NULL,
			UNIQUE (user_id, account_id, active))`,
	} {
		if _, err := d.db.ExecContext(ctx, d.bind(ddl)); err != nil {
			return err
		}
	}
	return d.upgradeMemberships(ctx)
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
	p.sourceUser, _ = artifactUserID(ctx)
	p.sourceNamespace = workAccountID(ctx)
	if p.sourceUser == "" {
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
		p.authority = workspaceKey("installation-jwt")
		return p, true, nil
	}
	if strings.TrimSpace(issuer) == "" {
		return p, false, nil
	}
	p.key = workspaceKey("oidc", issuer, subject)
	p.authority = workspaceKey("oidc", issuer)
	return p, true, nil
}

func (s *graphjinService) localPrincipal(account *localAccount) workspacePrincipal {
	return workspacePrincipal{
		localID: account.ID, localRole: s.localAccountRole(account),
		key: workspaceKey("local", account.ID, account.InstanceID), authority: workspaceKey("local"),
	}
}

// Existing source-bound grants retain their verified issuer and namespace binding.
func (p workspacePrincipal) sourceKey() string {
	return workspaceKey("home", p.authority, p.sourceNamespace)
}

func (d *workspaceDirectory) insertOnce(ctx context.Context, tx *sql.Tx, query, conflict string, args ...any) error {
	if d.dbType == "mysql" || d.dbType == "mariadb" {
		field := strings.Split(conflict, ",")[0]
		query += " ON DUPLICATE KEY UPDATE " + field + " = VALUES(" + field + ")"
	} else {
		query += " ON CONFLICT (" + conflict + ") DO NOTHING"
	}
	_, err := tx.ExecContext(ctx, d.bind(query), args...)
	return err
}

func (d *workspaceDirectory) user(ctx context.Context, key string) (int64, error) {
	var id int64
	err := d.db.QueryRowContext(ctx, d.bind(`SELECT id FROM {users} WHERE credential_key = ?`), key).Scan(&id)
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
		if err := d.insertOnce(ctx, tx, `INSERT INTO {users}(credential_key, local_id) VALUES (?, ?)`,
			"credential_key", p.key, p.localID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {users} WHERE credential_key=?`), p.key).Scan(&p.id)
	})
	return p, err
}

func (d *workspaceDirectory) memberships(ctx context.Context, p workspacePrincipal) ([]workspaceMembership, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() ([]workspaceMembership, error) {
		rows, err := d.db.QueryContext(ctx, d.bind(`
			SELECT a.id, a.name, m.role, m.id, m.source_user
			FROM {accounts} a JOIN {members} m ON a.id=m.account_id
			WHERE m.user_id=? AND m.active=1
			  AND (m.source_user='' OR (a.account_key=? AND m.source_user=?))
			ORDER BY a.id`), p.id, p.sourceKey(), p.sourceUser)
		if err != nil {
			return nil, err
		}
		defer rows.Close() //nolint:errcheck
		out := []workspaceMembership{}
		for rows.Next() {
			var m workspaceMembership
			var sourceUser string
			if err := rows.Scan(&m.ID, &m.Name, &m.Role, &m.MembershipID, &sourceUser); err != nil {
				return nil, err
			}
			m.sourceBound = sourceUser != ""
			out = append(out, m)
		}
		return out, rows.Err()
	})
}

type workspaceAccount struct {
	ID   int64  `json:"id,string"`
	Name string `json:"name"`
}

func (d *workspaceDirectory) accounts(ctx context.Context) ([]workspaceAccount, error) {
	rows, err := d.db.QueryContext(ctx, d.bind(`SELECT id, name FROM {accounts} ORDER BY id`))
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	out := []workspaceAccount{}
	for rows.Next() {
		var account workspaceAccount
		if err := rows.Scan(&account.ID, &account.Name); err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

func (d *workspaceDirectory) create(ctx context.Context, p workspacePrincipal, name string) (int64, error) {
	key, err := randomURLToken(24)
	if err != nil {
		return 0, err
	}
	return storeWithBusyRetry(ctx, d.dbType, func() (int64, error) {
		var id int64
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {accounts}(account_key, name, source_namespace) VALUES (?, ?, '')`), key, name); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {accounts} WHERE account_key=?`), key).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {members}(user_id, account_id, role, active, source_user) VALUES (?, ?, 'admin', 1, '')`), p.id, id); err != nil {
				return err
			}
			return nil
		})
		return id, err
	})
}

type workspaceMember struct {
	UserID int64  `json:"user_id,string"`
	Role   string `json:"role"`
}

func (d *workspaceDirectory) members(ctx context.Context, account int64) ([]workspaceMember, error) {
	rows, err := d.db.QueryContext(ctx, d.bind(`SELECT user_id, role FROM {members} WHERE account_id = ? AND active = 1 ORDER BY user_id`), account)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	out := []workspaceMember{}
	for rows.Next() {
		var member workspaceMember
		if err := rows.Scan(&member.UserID, &member.Role); err != nil {
			return nil, err
		}
		out = append(out, member)
	}
	return out, rows.Err()
}

var errWorkspaceAdmin = errors.New("account membership administration is unavailable")

// A role change keeps the membership. Revocation retires it permanently,
// so inviting the same person back cannot reopen work under the old grant.
func (d *workspaceDirectory) setMember(ctx context.Context, account, user int64, role string, actor int64) (bool, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() (bool, error) {
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			// Serialize changes to this account, and recheck delegated admins
			// under that lock so a concurrent removal cannot authorize a change.
			if _, err := tx.ExecContext(ctx, d.bind(`UPDATE {accounts} SET name=name WHERE id=?`), account); err != nil {
				return err
			}
			if actor != 0 {
				var active int
				err := tx.QueryRowContext(ctx, d.bind(`SELECT active FROM {members}
				WHERE id=? AND account_id=? AND active=1 AND role='admin'`), actor, account).Scan(&active)
				if errors.Is(err, sql.ErrNoRows) {
					return errWorkspaceAdmin
				}
				if err != nil {
					return err
				}
			}
			if role == "" {
				_, err := tx.ExecContext(ctx, d.bind(`UPDATE {members} SET active=NULL
					WHERE user_id=? AND account_id=? AND active=1`), user, account)
				return err
			}
			if _, err := tx.ExecContext(ctx, d.bind(`UPDATE {members} SET role=?
				WHERE user_id=? AND account_id=? AND active=1 AND role<>?`), role, user, account, role); err != nil {
				return err
			}
			var sourceUser string
			err := tx.QueryRowContext(ctx, d.bind(`SELECT source_user FROM {members}
			WHERE user_id=? AND account_id=? ORDER BY id DESC LIMIT 1`), user, account).Scan(&sourceUser)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err := d.insertOnce(ctx, tx, `INSERT INTO {members}(user_id, account_id, role, active, source_user)
			SELECT u.id, a.id, ?, 1, ? FROM {users} u CROSS JOIN {accounts} a WHERE u.id=? AND a.id=?`,
				"user_id,account_id,active", role, sourceUser, user, account); err != nil {
				return err
			}
			var active int
			return tx.QueryRowContext(ctx, d.bind(`SELECT active FROM {members}
			WHERE user_id=? AND account_id=? AND active=1`), user, account).Scan(&active)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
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
	vars := identityVarsFromContext(ctx)
	if !m.sourceBound {
		user := strconv.FormatInt(p.id, 10)
		vars = map[string]any{"user_id": user, "account_id": m.account()}
		id := s.conf().Core.EffectiveIdentityConfig()
		vars[id.UserIDClaim] = user
		vars[id.NamespaceClaim] = m.account()
		// Verified groups can authorize team work only in the account the
		// issuer named. Source queries still use the DeepORG numeric IDs.
		if p.localID == "" && p.sourceNamespace == m.account() {
			if groups, ok := identityVarsFromContext(ctx)[core.UserGroupsVar].([]string); ok {
				vars[core.UserGroupsVar] = groups
			}
		}
		if email, ok := identityVarString(ctx, core.UserEmailVar); ok {
			vars[core.UserEmailVar] = email
		}
		ctx = context.WithValue(ctx, core.UserIDKey, user)
	}
	vars["user_ref"] = safeArtifactIdentity(m.owner(), false)
	vars["account_ref"] = safeArtifactIdentity(m.account(), false)
	ctx = context.WithValue(ctx, core.IdentityVarsKey, vars)
	if m.Role == "admin" {
		return ctx
	}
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
	return ctx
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
	for _, admin := range s.conf().Core.EffectiveIdentityConfig().AdminRoles {
		if strings.EqualFold(role, strings.TrimSpace(admin)) {
			return accountRoleUser
		}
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
	err := d.db.QueryRowContext(ctx, d.bind(`
		SELECT u.id, u.credential_key, u.local_id, m.role, a.source_namespace, m.source_user
		FROM {members} m JOIN {accounts} a ON m.account_id=a.id JOIN {users} u ON m.user_id=u.id
		WHERE m.id=? AND m.account_id=? AND m.active=1`), mid, aid).Scan(
		&g.principal.id, &g.principal.key, &g.principal.localID, &g.member.Role, &g.principal.sourceNamespace, &g.principal.sourceUser)
	g.member.sourceBound = g.principal.sourceUser != ""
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
		return g.member.Role == "admin" || s.workspaceDataRole(role) == role
	}
	person, err := s.grantLogin(ctx, g)
	if err != nil || person == nil {
		return false
	}
	return s.workspaceMemberDataRole(g.member, person) == role
}

func (s *graphjinService) workspaceMemberDataRole(member workspaceMembership, person *localAccount) string {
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
	err = s.workspaceDirectory.db.QueryRowContext(ctx, s.workspaceDirectory.bind(`SELECT m.id, m.role
		FROM {members} m JOIN {users} u ON u.id=m.user_id
		WHERE u.credential_key=? AND m.account_id=? AND m.active=1`),
		p.key, workAccountID(ctx)).Scan(&member.MembershipID, &member.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", "", nil
	}
	if err != nil {
		return nil, "", "", err
	}
	return person, member.owner(), s.workspaceMemberDataRole(member, person), nil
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
	return person, s.workspaceMemberDataRole(g.member, person), nil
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

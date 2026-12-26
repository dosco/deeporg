package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/auth/v3"
	"github.com/dosco/graphjin/core/v3"
)

// Account IDs are serialized as decimal strings so clients can round-trip the
// entire range of a SQL BIGINT.
type workspaceMembership struct {
	ID                 int64  `json:"id,string"`
	Name               string `json:"name"`
	Role               string `json:"role"`
	Version            int64  `json:"version"`
	Legacy             bool   `json:"legacy"`
	InboxNotifications bool   `json:"inbox_notifications"`
	InboxReviews       bool   `json:"inbox_reviews"`
	scope              string
}

type workspacePrincipal struct {
	id        int64
	key       string
	owner     string
	scope     string
	authority string
	localID   string
	localRole string
}

type workspaceDirectory struct {
	db             *sql.DB
	dbType, schema string
}

const (
	workspaceUsers         = "workspace_users"
	workspaceAccounts      = "workspace_accounts"
	workspaceMembers       = "workspace_members"
	managedWorkspacePrefix = "deeporg-account:"
)

func workspaceDirectoryEnabled(conf *Config) bool {
	return conf != nil && effectiveMode(conf) == modeAgentic && conf.Core.Artifacts.Enabled &&
		(localAccountsEnabled(conf) || conf.Auth.Type == "jwt")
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
	s.workspaceDirectory = dir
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
	id := "BIGSERIAL PRIMARY KEY"
	switch d.dbType {
	case "sqlite", "sqlite3":
		id = "INTEGER PRIMARY KEY AUTOINCREMENT"
	case "mysql", "mariadb":
		id = "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}
	for _, ddl := range []string{
		"CREATE TABLE IF NOT EXISTS {users} (id " + id + ", login_key VARCHAR(64) NOT NULL UNIQUE, legacy_owner TEXT NOT NULL, local_id VARCHAR(191) NOT NULL)",
		"CREATE TABLE IF NOT EXISTS {accounts} (id " + id + ", scope_key VARCHAR(64) NOT NULL UNIQUE, scope_alias TEXT NOT NULL, authority_key VARCHAR(64) NOT NULL, name VARCHAR(120) NOT NULL, legacy INTEGER NOT NULL)",
		`CREATE TABLE IF NOT EXISTS {members} (
			user_id BIGINT NOT NULL REFERENCES {users}(id), account_id BIGINT NOT NULL REFERENCES {accounts}(id),
			role VARCHAR(16) NOT NULL, active INTEGER NOT NULL, version BIGINT NOT NULL,
			PRIMARY KEY (user_id, account_id))`,
	} {
		if _, err := d.db.ExecContext(ctx, d.bind(ddl)); err != nil {
			return err
		}
	}
	return nil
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
	p.owner, _ = artifactUserID(ctx)
	p.scope = workAccountID(ctx)
	if p.owner == "" || managedWorkspaceScope(p.scope) {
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
		p.localID = local
		p.localRole = s.localAccountRole(account)
		p.key = workspaceKey("local", local, account.InstanceID)
		p.authority = workspaceKey("local")
		return p, true, nil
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
	if issuer == "" || subject == "" {
		return p, false, nil
	}
	p.key = workspaceKey("oidc", issuer, subject)
	p.authority = workspaceKey("oidc", issuer)
	return p, true, nil
}

func managedWorkspaceScope(scope string) bool {
	return strings.HasPrefix(scope, managedWorkspacePrefix)
}

func (d *workspaceDirectory) insertOnce(ctx context.Context, tx *sql.Tx, query, conflict string, args ...any) error {
	if d.dbType == "mysql" || d.dbType == "mariadb" {
		query += " ON DUPLICATE KEY UPDATE " + strings.Split(conflict, ",")[0] + " = " + strings.Split(conflict, ",")[0]
	} else {
		query += " ON CONFLICT (" + conflict + ") DO NOTHING"
	}
	_, err := tx.ExecContext(ctx, d.bind(query), args...)
	return err
}

func (d *workspaceDirectory) user(ctx context.Context, key string) (int64, error) {
	var id int64
	err := d.db.QueryRowContext(ctx, d.bind(`SELECT id FROM {users} WHERE login_key = ?`), key).Scan(&id)
	return id, err
}

// register preserves the deployment or verified external namespace as an
// alias for existing work. Active eligibility for that legacy account is
// calculated on each request from the existing auth, never from a stale row.
func (d *workspaceDirectory) register(ctx context.Context, p workspacePrincipal) (workspacePrincipal, error) {
	id, err := d.user(ctx, p.key)
	if err == nil {
		p.id = id
		var exists int
		err = d.db.QueryRowContext(ctx, d.bind(`SELECT 1 FROM {accounts} a JOIN {members} m ON m.account_id = a.id WHERE a.scope_key = ? AND m.user_id = ?`), workspaceKey("legacy", p.scope), p.id).Scan(&exists)
	}
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := d.insertOnce(ctx, tx, `INSERT INTO {users}(login_key, legacy_owner, local_id) VALUES (?, ?, ?)`,
		"login_key", p.key, p.owner, p.localID); err != nil {
		return p, err
	}
	if err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {users} WHERE login_key = ?`), p.key).Scan(&p.id); err != nil {
		return p, err
	}
	// A deployment without an external namespace has one existing account.
	// For external namespaces the first verified issuer owns the mapping.
	authority := p.authority
	if p.scope == "" {
		authority = ""
	}
	name := "Default account"
	if p.scope != "" {
		name = p.scope
		if chars := []rune(name); len(chars) > 120 {
			name = string(chars[:120])
		}
	}
	if err := d.insertOnce(ctx, tx, `INSERT INTO {accounts}(scope_key, scope_alias, authority_key, name, legacy) VALUES (?, ?, ?, ?, 1)`,
		"scope_key", workspaceKey("legacy", p.scope), p.scope, authority, name); err != nil {
		return p, err
	}
	var accountID int64
	err = tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {accounts} WHERE scope_key = ? AND (authority_key = '' OR authority_key = ?)`),
		workspaceKey("legacy", p.scope), p.authority).Scan(&accountID)
	if err == nil {
		err = d.insertOnce(ctx, tx, `INSERT INTO {members}(user_id, account_id, role, active, version) VALUES (?, ?, 'legacy', 1, 1)`,
			"user_id, account_id", p.id, accountID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	return p, tx.Commit()
}

func (d *workspaceDirectory) memberships(ctx context.Context, p workspacePrincipal, role string) ([]workspaceMembership, error) {
	rows, err := d.db.QueryContext(ctx, d.bind(`
		SELECT a.id, a.name, a.scope_alias, a.legacy, COALESCE(m.role, ''), COALESCE(m.version, 0)
		FROM {accounts} a JOIN {members} m ON a.id = m.account_id AND m.user_id = ?
		JOIN {users} member_user ON member_user.id = m.user_id
		WHERE (a.legacy = 1 AND a.scope_key = ? AND m.active = 1 AND member_user.legacy_owner = ?
			AND (a.authority_key = '' OR a.authority_key = ?)
			AND (SELECT COUNT(*) FROM {members} known JOIN {users} u ON u.id = known.user_id
				WHERE known.account_id = a.id AND u.legacy_owner = ?) = 1)
		   OR (a.legacy = 0 AND m.active = 1)
		ORDER BY a.legacy DESC, a.id`), p.id, workspaceKey("legacy", p.scope), p.owner, p.authority, p.owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	out := []workspaceMembership{}
	for rows.Next() {
		var m workspaceMembership
		if err := rows.Scan(&m.ID, &m.Name, &m.scope, &m.Legacy, &m.Role, &m.Version); err != nil {
			return nil, err
		}
		if m.Legacy {
			m.Role = role
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *workspaceDirectory) create(ctx context.Context, p workspacePrincipal, name string) (int64, error) {
	alias, err := randomURLToken(24)
	if err != nil {
		return 0, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck
	key := workspaceKey("managed", alias)
	if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {accounts}(scope_key, scope_alias, authority_key, name, legacy) VALUES (?, '', '', ?, 0)`), key, name); err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, d.bind(`SELECT id FROM {accounts} WHERE scope_key = ?`), key).Scan(&id); err != nil {
		return 0, err
	}
	scope := managedWorkspacePrefix + strconv.FormatInt(id, 10)
	if _, err := tx.ExecContext(ctx, d.bind(`UPDATE {accounts} SET scope_alias = ? WHERE id = ?`), scope, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {members}(user_id, account_id, role, active, version) VALUES (?, ?, 'admin', 1, 1)`), p.id, id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (d *workspaceDirectory) memberQualifier() string {
	if d.dbType == "postgres" || d.dbType == "" {
		return quotePGIdent(workspaceMembers)
	}
	return d.table(workspaceMembers)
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

// Creation assigns one permanent account admin. Adding or revoking members is
// idempotent. Reactivation gets a new generation so old work cannot run again
// on the strength of a new membership.
func (d *workspaceDirectory) setMember(ctx context.Context, account, user int64, add bool) (bool, error) {
	var query string
	if add {
		query = `INSERT INTO {members}(user_id, account_id, role, active, version)
			SELECT id, ?, 'member', 1, 1 FROM {users} WHERE id = ?`
		if d.dbType == "mysql" || d.dbType == "mariadb" {
			query += " ON DUPLICATE KEY UPDATE version = version + IF(active = 0, 1, 0), active = 1"
		} else {
			query += " ON CONFLICT (user_id, account_id) DO UPDATE SET version = " + d.memberQualifier() + ".version + 1, active = 1 WHERE " + d.memberQualifier() + ".active = 0"
		}
		_, err := d.db.ExecContext(ctx, d.bind(query), account, user)
		if err != nil {
			return false, err
		}
		var active int
		err = d.db.QueryRowContext(ctx, d.bind(`SELECT active FROM {members} WHERE user_id = ? AND account_id = ?`), user, account).Scan(&active)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return active == 1, err
	}
	_, err := d.db.ExecContext(ctx, d.bind(`UPDATE {members} SET active = 0, version = version + 1
		WHERE user_id = ? AND account_id = ? AND role = 'member' AND active = 1`), user, account)
	return err == nil, err
}

type workspaceContextKey struct{}

func workspaceManagedOwner(user, account, version int64) string {
	return fmt.Sprintf("deeporg-user:%d:%d:%d", user, account, version)
}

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
	if m.Legacy {
		return ctx
	}
	owner := workspaceManagedOwner(p.id, m.ID, m.Version)
	vars := map[string]interface{}{
		"user_id": owner, "user_ref": safeArtifactIdentity(owner, false),
		"account_id": m.scope, "account_ref": safeArtifactIdentity(m.scope, false),
	}
	id := s.conf().Core.EffectiveIdentityConfig()
	// The configured names are also exposed as query variables by the existing
	// verified identity binding.
	vars[id.UserIDClaim] = owner
	vars[id.NamespaceClaim] = m.scope
	if email, ok := identityVarString(ctx, core.UserEmailVar); ok {
		vars[core.UserEmailVar] = email
	}
	ctx = context.WithValue(ctx, core.UserIDKey, owner)
	// Keep the verified role candidates in their original order so the engine
	// still applies its configured role selection or union. Installation
	// admin roles are specific to the original account.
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
	return context.WithValue(ctx, core.IdentityVarsKey, vars)
}

// Account-aware control-plane admin shortcuts only extend to rows within the
// selected account. Legacy deployments without a directory keep their previous
// installation-wide behavior.
func (s *graphjinService) workspaceRowAllowed(ctx context.Context, row map[string]any) bool {
	return s.workspaceDirectory == nil || stringMapValue(row, "account_id") == workAccountID(ctx)
}

func (s *graphjinService) workOwnerAllowed(ctx context.Context, row map[string]any, owner string) bool {
	return row != nil && (matchesThreadOwner(row, owner, workAccountID(ctx)) ||
		(s.identityRoleIsAdmin(ctx) && s.workspaceRowAllowed(ctx, row)))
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

func (s *graphjinService) backgroundWorkspaceMember(ctx context.Context, owner, scope, role string) bool {
	if !managedWorkspaceScope(scope) {
		return true
	}
	if s.workspaceDirectory == nil {
		return false
	}
	value, ok := strings.CutPrefix(owner, "deeporg-user:")
	if !ok {
		return false
	}
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return false
	}
	userID, userOK := positiveWorkspaceID(parts[0])
	accountID, accountOK := positiveWorkspaceID(parts[1])
	version, versionOK := positiveWorkspaceID(parts[2])
	if !userOK || !accountOK || !versionOK {
		return false
	}
	var login, local string
	d := s.workspaceDirectory
	err := d.db.QueryRowContext(ctx, d.bind(`
		SELECT u.login_key, u.local_id FROM {members} m JOIN {accounts} a ON a.id = m.account_id JOIN {users} u ON u.id = m.user_id
		WHERE m.user_id = ? AND m.account_id = ? AND m.version = ? AND m.active = 1 AND a.scope_alias = ?`),
		userID, accountID, version, scope).Scan(&login, &local)
	if err != nil {
		return false
	}
	if local == "" {
		return true
	}
	if s.accounts == nil {
		return false
	}
	account, err := s.accounts.current(ctx, local)
	return err == nil && account != nil && !account.Disabled &&
		workspaceKey("local", local, account.InstanceID) == login &&
		s.workspaceDataRole(s.localAccountRole(account)) == role
}

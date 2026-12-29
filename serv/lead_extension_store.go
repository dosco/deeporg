package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
	"golang.org/x/oauth2"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// A definition chooses who supplies credentials. Secrets and tool selections
// stay in a separate grant bound to the designated owner.
type extensionDefinition struct {
	Bot             *botConfig `json:"bot,omitempty"`
	WriteMode       string     `json:"write_mode,omitempty"`
	CredentialScope string     `json:"credential_scope,omitempty" jsonschema:"enum=personal,enum=account,enum=installation"`
	Audience        string     `json:"audience,omitempty" jsonschema:"enum=all,enum=labels"`
	Kind            string     `json:"kind,omitempty"`
	Target          string     `json:"target,omitempty"`
	Description     string     `json:"description,omitempty"`
	Content         string     `json:"content,omitempty"`
	Name            string     `json:"name,omitempty"`
	URL             string     `json:"url,omitempty"`
	Auth            string     `json:"auth,omitempty"`
	ClientID        string     `json:"client_id,omitempty"`
	Scopes          string     `json:"scopes,omitempty"`
}

type connectorTool struct {
	WriteSpec   string         `json:"write_spec,omitempty"`
	Write       bool           `json:"write,omitempty"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Input       map[string]any `json:"input"`
}

type connectorGrant struct {
	// Stable through token refresh and tool selection, new on every sign-in.
	Instance string
	Contact  string // Membership grant or setup principal key, sealed with the connection.
	Token    *oauth2.Token
	OAuth    *oauth2.Config
	Catalog  []connectorTool
	Tools    []string
}

type extensionView struct {
	ProfileBacked  bool     `json:"profile_backed,omitempty"`
	Assigned       bool     `json:"assigned,omitempty"`
	WriteCount     int      `json:"write_count,omitempty"`
	WriteTools     []string `json:"write_tools,omitempty"`
	writesDisabled bool
	instance       string
	contact        string
	capabilityRestrictions
	Health           *connectorHealth `json:"health,omitempty"`
	ToolsBlocked     bool             `json:"tools_blocked,omitempty"`
	BlockedTools     []string         `json:"blocked_tools,omitempty"`
	ToolCount        int              `json:"tool_count,omitempty"`
	LabelIDs         []string         `json:"label_ids,omitempty"`
	ConnectionLocked bool             `json:"connection_locked,omitempty"`
	Connected        bool             `json:"connected,omitempty"`
	Restricted       bool             `json:"restricted,omitempty"`
	Author           string           `json:"author,omitempty"`
	extensionDefinition
	ID        string   `json:"id"`
	Scope     string   `json:"scope"`
	Revision  string   `json:"revision,omitempty"`
	Available []string `json:"available,omitempty"`
	Tools     []string `json:"tools,omitempty"`
	Version   string   `json:"version"`
	Status    string   `json:"status"`
	Inactive  string   `json:"inactive,omitempty"`
}

var extensionTargets = []string{"all", "custom", "default", "selected"}
var extensionScopes = []string{"installation", "account", "personal"}

func (v extensionDefinition) key() string {
	name := strings.Join(strings.Fields(norm.NFKC.String(v.Name)), " ")
	return v.Kind + "/" + cases.Fold().String(name)
}

// A different label or sign-in method must not bypass the inherited target
// for the same server. Keep paths case-sensitive and keep distinct services
// hosted on the same domain separate. Never rewrite the URL sent to OAuth.
func (v extensionDefinition) endpointKey() string {
	if v.Kind != "mcp" {
		return ""
	}
	u, err := url.Parse(v.URL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(host, port) + path.Clean("/"+u.Path)
}

func canAddExtension(defs []extensionView, scope string, def extensionDefinition) bool {
	n := 0
	name, endpoint := def.key(), def.endpointKey()
	for _, v := range defs {
		if slices.Index(extensionScopes, v.Scope) > slices.Index(extensionScopes, scope) {
			continue
		}
		if v.Scope == scope {
			n++
		}
		if v.key() == name || endpoint != "" && endpoint == v.endpointKey() {
			return false
		}
	}
	return n < 64
}

var (
	cc                    = storecols.LeadExtensions
	cg                    = storecols.McpConnectorGrants
	extensionRows         = gql.Rows(cc).Where(gql.Match(cc.Scope, "eq", gql.Param("v1")))
	listExtensions        = mustStoreRows(extensionRows.OrderBy(cc.ID.Asc()).Limit(65).Select(cc.ID, cc.Definition, cc.Version, cc.Status))
	extensionAtVersion    = gql.Rows(cc).Where(gql.Match(cc.ID, "eq", gql.Param("v1")), gql.Match(cc.Version, "eq", gql.Param("v2")))
	currentExtensionScope = mustStoreRows(extensionAtVersion.Select(cc.Scope))
	lockExtensionScope    = mustStoreRows(extensionAtVersion.Select(cc.Scope).LockForUpdate())
	updateExtensionTarget = mustStoreRows(gql.Rows(cc).Where(gql.Match(cc.Scope, "eq", gql.Param("v3")), gql.Match(cc.ID, "eq", gql.Param("v4")), gql.Match(cc.Version, "eq", gql.Param("v5"))).Update(rowParams(cc.Definition, cc.Version)...))
	insertExtension       = mustStoreRows(insertColumns(cc.Table, cc.ID, cc.Scope, cc.Definition, cc.NameKey, cc.Author, cc.Version, cc.Status))
	removeExtension       = mustStoreRows(extensionRows.Where(gql.Match(cc.ID, "eq", gql.Param("v2")), gql.Match(cc.Version, "eq", gql.Param("v3"))).Delete())
	connectorGrants       = gql.Rows(cg).Where(gql.Match(cg.ConnectorID, "eq", gql.Param("v1")))
	ownerGrant            = connectorGrants.Where(gql.Match(cg.Owner, "eq", gql.Param("v2")))
	currentGrantRevision  = mustStoreRows(ownerGrant.Select(cg.Revision))
	readConnectorGrant    = mustStoreRows(ownerGrant.Select(cg.Revision, cg.Sealed))
	insertConnectorGrant  = mustStoreRows(insertColumns(cg.Table, cg.ConnectorID, cg.Owner, cg.Revision, cg.Sealed, cg.AccountID, cg.MemberID))
	grantAtRevision       = ownerGrant.Where(gql.Match(cg.Revision, "eq", gql.Param("v3")))
	updateConnectorGrant  = mustStoreRows(grantAtRevision.Update(gql.Set(cg.Revision, gql.Param("v4")), gql.Set(cg.Sealed, gql.Param("v5")), gql.Set(cg.AccountID, gql.Param("v6")), gql.Set(cg.MemberID, gql.Param("v7"))))
	removeConnectorGrant  = mustStoreRows(grantAtRevision.Delete())
	clearConnectorGrants  = mustStoreRows(connectorGrants.Delete())
	errConnector          = errors.New("MCP connector unavailable")
)

type extensionStore struct {
	service                  *graphjinService
	defaults                 *capabilityRule
	audit                    *capabilityEvent
	botID                    string
	threadProfile            *string // Saved profile when a message addresses a different bot.
	db                       *sql.DB
	directory                *workspaceDirectory
	setup                    bool
	kind, schema, key, owner string
}

func (s *graphjinService) extensionStore(ctx context.Context) (extensionStore, error) {
	db, kind, _, ok := s.artifactDB()
	_, user := artifactUserID(ctx)
	if !ok || !user || !s.profilesEnabled() ||
		!s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) || !core.SourceAccessStillCurrent(ctx) {
		return extensionStore{}, errConnector
	}
	return extensionStore{service: s, db: db, directory: s.workspaceDirectory, kind: kind, schema: s.conf().Core.EffectiveArtifactsConfig().Schema,
		key: s.conf().storeSealKey, owner: capabilityMemberKey(ctx)}, nil
}
func (st extensionStore) stmt(doc core.Document) core.StoreStatement {
	return storeStatement(st.kind, st.schema, doc)
}
func (st extensionStore) keyFor(id, purpose string) string {
	return st.grantKey(st.owner, id, purpose)
}
func (st extensionStore) grantKey(owner, id, purpose string) string {
	return DeriveStoreSecret(st.key, "mcp/"+owner+"/"+id+"/"+purpose)
}
func (st extensionStore) definitions(ctx context.Context) ([]extensionView, error) {
	return storeWithBusyRetry(ctx, st.kind, func() ([]extensionView, error) { return st.definitionsAt(ctx, st.db) })
}
func (st extensionStore) definitionsAt(ctx context.Context, db accessQueryer) ([]extensionView, error) {
	account, owner := workAccountID(ctx), st.owner
	if st.setup {
		account, owner = "", ""
	}
	return st.readDefinitions(ctx, db, account, owner)
}

func extensionStorageScope(ctx context.Context, scope string) string {
	return extensionScopeKey(scope, workAccountID(ctx), capabilityMemberKey(ctx))
}

func extensionScopeKey(scope, account, owner string) string {
	switch scope {
	case "installation":
		return scope
	case "account":
		if account != "" {
			return "account:" + hashString(account)
		}
	case "personal":
		if owner != "" {
			return "member:" + owner
		}
	}
	return ""
}

// Publication uses the same resolution as chat, inside its transaction,
// without any personal definitions belonging to the reviewer.
func (st extensionStore) readDefinitions(ctx context.Context, db accessQueryer, account, owner string) ([]extensionView, error) {
	out := []extensionView{}
	seen := map[string]string{}
	for _, scope := range extensionScopes {
		key := extensionScopeKey(scope, account, owner)
		if key == "" {
			continue
		}
		rows, err := st.stmt(listExtensions).Query(ctx, db, key)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			v := extensionView{Scope: scope}
			var raw string
			if err = rows.Scan(&v.ID, &raw, &v.Version, &v.Status); err != nil || json.Unmarshal([]byte(raw), &v.extensionDefinition) != nil {
				rows.Close()
				return nil, errConnector
			}
			name, endpoint := v.key(), v.endpointKey()
			v.Inactive = seen[name]
			if v.Inactive == "" && endpoint != "" {
				v.Inactive = seen[endpoint]
			}
			// A shadowed account rule still takes priority over personal settings.
			if seen[name] == "" {
				seen[name] = scope
			}
			if endpoint != "" && seen[endpoint] == "" {
				seen[endpoint] = scope
			}
			out = append(out, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for i := range out {
		if err := st.readAudience(ctx, db, account, &out[i]); err != nil {
			return nil, err
		}
	}
	defaults, err := st.applyRules(ctx, db, account, out)
	if st.defaults != nil {
		*st.defaults = defaults
	}
	return out, err
}

func (st extensionStore) grant(ctx context.Context, v *extensionView) (connectorGrant, error) {
	var g connectorGrant
	owner := v.grantOwner(ctx, st)
	if owner == "" {
		return g, errConnector
	}
	var sealed string
	err := st.stmt(readConnectorGrant).Row(ctx, st.db, v.ID, owner).Scan(&v.Revision, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		v.Revision = ""
		return g, nil
	}
	if err != nil {
		return g, err
	}
	raw, err := openStoredConfig(st.grantKey(owner, v.ID, v.Revision), sealed)
	if err != nil || json.Unmarshal([]byte(raw), &g) != nil {
		return g, errConnector
	}
	v.instance, v.contact = g.Instance, g.Contact
	v.Available = nil
	v.WriteTools = nil
	v.writesDisabled = st.service == nil || !st.service.connectorWritesEnabled(ctx)
	for _, t := range g.Catalog {
		if t.Write {
			v.WriteTools = append(v.WriteTools, t.Name)
		}
		v.Available = append(v.Available, t.Name)
	}
	v.Tools = v.selectedTools(g)
	v.ToolCount = len(v.Tools)
	v.WriteCount = 0
	for _, name := range v.Tools {
		if slices.Contains(v.WriteTools, name) {
			v.WriteCount++
		}
	}
	v.ToolsBlocked = v.Blocked == "" && len(g.Tools) > 0 && len(v.Tools) == 0
	v.BlockedTools = nil
	for _, name := range v.Available {
		if !v.permitsTool(name) {
			v.BlockedTools = append(v.BlockedTools, name)
		}
	}
	return g, nil
}

func (st extensionStore) current(ctx context.Context, v extensionView) bool {
	return st.connectionCurrent(ctx, v, true)
}

// An authorized shared grant owner can check or refresh the connection even
// when their label prevents using tools. Tool calls always require the label.
func (st extensionStore) connectionCurrent(ctx context.Context, v extensionView, requireLabel bool) bool {
	if ctx.Err() != nil || !core.SourceAccessStillCurrent(ctx) || st.owner != capabilityMemberKey(ctx) {
		return false
	}
	owner := v.grantOwner(ctx, st)
	if owner == "" {
		return false
	}
	var revision string
	if v.Revision == "" || st.stmt(currentGrantRevision).Row(ctx, st.db, v.ID, owner).Scan(&revision) != nil || v.Revision != revision {
		return false
	}
	defs, err := st.definitions(ctx)
	return err == nil && slices.ContainsFunc(defs, func(d extensionView) bool {
		return d.ID == v.ID && d.Inactive == "" && d.Blocked == "" && d.policyVersion == v.policyVersion && d.Version == v.Version && d.CredentialScope == v.CredentialScope && (!requireLabel || d.allows(workspaceScope(ctx).label))
	})
}

// A token refresh or reconnect cannot replace a later choice or resurrect a
// disconnect. Bind the ciphertext to both the grant and its random revision.
func (st extensionStore) save(ctx context.Context, v *extensionView, g connectorGrant) error {
	owner := v.grantOwner(ctx, st)
	if owner == "" {
		return errConnector
	}
	rev := taskRandomHex()
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	sealed, err := sealStoredConfig(st.grantKey(owner, v.ID, rev), string(raw))
	if err != nil {
		return err
	}
	err = st.change(ctx, func(tx *sql.Tx) error {
		if err := st.lockDefinition(ctx, tx, *v); err != nil {
			return err
		}
		defs, err := st.definitionsAt(ctx, tx)
		if err != nil || !slices.ContainsFunc(defs, func(d extensionView) bool {
			return d.ID == v.ID && d.Blocked == "" && d.Inactive == "" && d.policyVersion == v.policyVersion
		}) {
			return errConnector
		}
		account, member := workAccountID(ctx), ""
		if v.CredentialScope == "installation" {
			account = ""
		} else if v.CredentialScope == "" {
			member, _ = artifactUserID(ctx)
		}
		if st.audit != nil {
			st.audit.connection = connectionKey(v.ID, owner, g.Instance)
		}
		if v.Revision == "" {
			_, err := st.stmt(insertConnectorGrant).Exec(ctx, tx, v.ID, owner, rev, sealed, account, member)
			return err
		}
		res, err := st.stmt(updateConnectorGrant).Exec(ctx, tx, v.ID, owner, v.Revision, rev, sealed, account, member)
		if err != nil {
			return err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errConnector
		}
		return nil
	})
	if err == nil {
		v.Revision = rev
	}
	return err
}

func (st extensionStore) lockDefinition(ctx context.Context, tx *sql.Tx, v extensionView) error {
	var scope string
	query := lockExtensionScope
	if st.kind == "sqlite" {
		query = currentExtensionScope
	}
	if st.stmt(query).Row(ctx, tx, v.ID, v.Version).Scan(&scope) != nil || scope != extensionStorageScope(ctx, v.Scope) {
		return errConnector
	}
	return nil
}

// A cached admin flag is not sufficient to commit a change. Serialize
// account writes with membership changes and check the original grant again.
func (st extensionStore) change(ctx context.Context, fn func(*sql.Tx) error) error {
	// A busy SQLite transaction rolls back the mutation and audit together.
	// Callbacks must be repeatable and keep external effects after commit.
	_, err := storeWithBusyRetry(ctx, st.kind, func() (struct{}, error) {
		return struct{}{}, st.changeOnce(ctx, fn)
	})
	return err
}

func (st extensionStore) changeOnce(ctx context.Context, fn func(*sql.Tx) error) error {
	return storeTransaction(ctx, st.db, st.kind, func(tx *sql.Tx) error {
		if d := st.directory; d != nil && !st.setup {
			m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
			if !ok {
				return errSkillPublisher
			}
			if err := d.lockMembershipChange(ctx, tx, m.ID, 0); err != nil {
				return err
			}
			h, label, _, err := d.currentRoleLabel(ctx, tx, m)
			if err != nil || h.version != workspaceScope(ctx).version || label != workspaceScope(ctx).label {
				return errSkillChanged
			}
		}
		if err := fn(tx); err != nil {
			return err
		}
		if st.audit != nil {
			return st.recordActivity(ctx, tx, *st.audit)
		}
		return nil
	})
}

func (st extensionStore) disconnect(ctx context.Context, v extensionView) error {
	owner := v.grantOwner(ctx, st)
	if owner == "" || v.Revision == "" {
		return errConnector
	}
	return st.change(ctx, func(tx *sql.Tx) error {
		res, err := st.stmt(removeConnectorGrant).Exec(ctx, tx, v.ID, owner, v.Revision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errSkillChanged
		}
		return nil
	})
}

func (st extensionStore) create(ctx context.Context, in extensionCommand) (string, error) {
	v := extensionView{Scope: in.Scope, extensionDefinition: in.extensionDefinition, ID: "ext_" + taskRandomHex(), Version: taskRandomHex()}
	if err := v.setPolicy(in); err != nil {
		return "", err
	}
	raw, err := json.Marshal(v.extensionDefinition)
	if err != nil {
		return "", err
	}
	scope := extensionStorageScope(ctx, v.Scope)
	actor, _ := artifactUserID(ctx)
	if st.audit != nil {
		st.audit.ID = v.ID
		st.audit.Scope = v.Scope
	}
	err = st.change(ctx, func(tx *sql.Tx) error {
		defs, err := st.definitionsAt(ctx, tx)
		if err != nil {
			return err
		}
		if !canAddExtension(defs, v.Scope, v.extensionDefinition) {
			return errSkillChanged
		}
		if _, err = st.stmt(insertExtension).Exec(ctx, tx, v.ID, scope, string(raw), hashString(scope+v.key()), actor, v.Version, "approved"); err != nil {
			return err
		}
		if err := st.initialLimit(ctx, tx, v, in); err != nil {
			return err
		}
		return st.writeAudience(ctx, tx, v, in.AccessRevision)
	})
	return v.ID, err
}

// Any expansion of target, audience or credential sharing requires fresh consent.
func (st extensionStore) retarget(ctx context.Context, v extensionView, in extensionCommand) error {
	old := v
	v.Target = in.Target
	if err := v.setPolicy(in); err != nil {
		return err
	}
	if v.extensionDefinition == old.extensionDefinition && slices.Equal(v.LabelIDs, old.LabelIDs) {
		return errSkillChanged
	}
	if in.Audience == "" {
		in.AccessRevision = workspaceScope(ctx).version
	}
	raw, err := json.Marshal(v.extensionDefinition)
	if err != nil {
		return err
	}
	v.Version = taskRandomHex()
	return st.change(ctx, func(tx *sql.Tx) error {
		res, err := st.stmt(updateExtensionTarget).Exec(ctx, tx, string(raw), v.Version, extensionStorageScope(ctx, v.Scope), v.ID, old.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errSkillChanged
		}
		if err := st.writeAudience(ctx, tx, v, in.AccessRevision); err != nil {
			return err
		}
		_, err = st.stmt(clearConnectorGrants).Exec(ctx, tx, v.ID)
		return err
	})
}
func (st extensionStore) remove(ctx context.Context, v extensionView) error {
	return st.change(ctx, func(tx *sql.Tx) error {
		res, err := st.stmt(removeExtension).Exec(ctx, tx, extensionStorageScope(ctx, v.Scope), v.ID, v.Version)
		if err != nil {
			return err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errConnector
		}
		if _, err = st.stmt(removeCapabilityRules).Exec(ctx, tx, v.ID); err != nil {
			return err
		}
		if v.Kind == "bot" {
			if _, err = st.stmt(deleteBotMemories).Exec(ctx, tx, v.ID); err != nil {
				return err
			}
		}
		if v.Scope == "account" && st.directory != nil {
			if _, err = st.stmt(privateRemoveAudience).Exec(ctx, tx, v.ID); err != nil {
				return err
			}
		}
		_, err = st.stmt(clearConnectorGrants).Exec(ctx, tx, v.ID)
		return err
	})
}

func (s *graphjinService) validateExtensionPins(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > 8 {
		return errConnector
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return errConnector
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return errConnector
	}
	return checkExtensionPins(defs, ids, workspaceScope(ctx).label)
}

func checkExtensionPins(defs []extensionView, ids []string, label string) error {
	for i, id := range ids {
		if slices.Contains(ids[:i], id) || !slices.ContainsFunc(defs, func(v extensionView) bool {
			return v.Kind != "bot" && v.ID == id && v.Blocked == "" && v.allows(label) && v.Inactive == "" && v.Target == "selected"
		}) {
			return errConnector
		}
	}
	return nil
}

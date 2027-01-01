package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

// Roles an admin makes on a server set up in the browser.
//
// Access is decided by role, as everywhere else in DeepORG. Beside "user" and
// "admin", an admin can make roles such as "emea_sales" and give each person
// one. A role has a rule for each table everyone may read: all rows (the
// default, so no rule is kept), only the rows where a column equals a value
// or the person's own email, or none at all.
//
// A rule that shows only some rows of a table carries to the tables that
// point at it: the engine shows only the invoices of the accounts a role
// sees. A table can be given every row instead, which is kept as a grant
// with ignore_related_limits.
//
// The rules are kept in the stored configuration as the role's name under
// roles and as grants under each database's access, which the engine already
// enforces for every query, including totals and the agent's own queries. A
// table a role may not read is also left out of that role's catalog, so the
// agent does not use it for them. Nothing here decides access; it only writes
// the two settings.

const (
	routeSetupRoles = "/api/v1/setup/roles"

	ruleMatching = "matching"
	ruleHidden   = "hidden"
	ruleInherit  = "inherit"
	// ruleEvery shows every row of a table, even those that point at rows
	// another rule of the role hides.
	ruleEvery = "every"

	equalsValue = "value"
	equalsEmail = "email"

	maxRoleName = 40
)

var roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// The two row filters the console writes. A grant whose filter has another
// shape was written by hand and is kept as it is.
var (
	emailRuleFilter = regexp.MustCompile(`^\{ ([A-Za-z_][A-Za-z0-9_]*): \{ eq: \$user_email \} \}$`)
	valueRuleFilter = regexp.MustCompile(`^\{ ([A-Za-z_][A-Za-z0-9_]*): \{ eq: (.+) \} \}$`)
)

// roleRule is one table's rule for a role, as the console shows it.
type roleRule struct {
	Database          string   `json:"database"`
	Table             string   `json:"table"`
	Access            string   `json:"access"`
	Column            string   `json:"column,omitempty"`
	Equals            string   `json:"equals,omitempty"`
	Value             string   `json:"value,omitempty"`
	BlockedOperations []string `json:"blocked_operations,omitempty"`
}

// customRoleDefined reports whether name is a role an admin made.
func (s *graphjinService) customRoleDefined(name string) bool {
	for _, role := range s.customRoles() {
		if strings.EqualFold(role, name) {
			return true
		}
	}
	return false
}

// customRoles lists the roles of the running config other than the built-in
// ones, sorted by name.
func (s *graphjinService) customRoles() []string {
	if s == nil || s.conf() == nil {
		return nil
	}
	builtIn := map[string]bool{"user": true, "anon": true, accountRoleAdmin: true}
	for _, role := range s.conf().Core.EffectiveIdentityConfig().AdminRoles {
		builtIn[strings.ToLower(strings.TrimSpace(role))] = true
	}
	var out []string
	for _, role := range s.conf().Core.Roles {
		name := strings.TrimSpace(role.Name)
		if name == "" || builtIn[strings.ToLower(name)] || core.IsReservedRoleName(name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// roleNameProblem says what is wrong with a new role's name, or "".
func (s *graphjinService) roleNameProblem(name string) string {
	switch {
	case name == "":
		return "give the role a name"
	case len(name) > maxRoleName || !roleNamePattern.MatchString(name):
		return fmt.Sprintf("a role's name uses lower-case letters, digits and underscores, starts with a letter and is at most %d characters", maxRoleName)
	case name == "user" || name == "anon" || name == accountRoleAdmin:
		return fmt.Sprintf("%s is a built-in role", name)
	}
	for _, role := range s.conf().Core.EffectiveIdentityConfig().AdminRoles {
		if strings.EqualFold(strings.TrimSpace(role), name) {
			return fmt.Sprintf("%s is a built-in role", name)
		}
	}
	return ""
}

// roleDetails lists the roles an admin made, with how many people have each,
// how many invites not yet accepted give it, and each role's rules, for the
// setup page. People and invites are counted apart: "1 person" must mean
// someone who can sign in with the role today.
func (s *graphjinService) roleDetails(people, invites []map[string]any) []map[string]any {
	count := func(list []map[string]any) map[string]int {
		n := map[string]int{}
		for _, item := range list {
			if role, _ := item["role"].(string); role != "" {
				n[strings.ToLower(role)]++
			}
		}
		return n
	}
	holders, invited := count(people), count(invites)
	out := []map[string]any{}
	for _, role := range s.customRoles() {
		rules := []roleRule{}
		custom := []map[string]any{}
		for _, source := range s.conf().Core.Sources {
			if source.Kind != "" && !strings.EqualFold(source.Kind, "database") {
				continue
			}
			for _, grant := range source.Access.Grants {
				if !strings.EqualFold(grant.Role, role) {
					continue
				}
				for _, table := range grant.Tables {
					if rule, ok := consoleRule(source.Name, table); ok {
						rules = append(rules, rule)
					} else {
						custom = append(custom, map[string]any{"database": source.Name, "table": table.Name})
					}
				}
			}
		}
		sort.SliceStable(rules, func(i, j int) bool {
			if rules[i].Database != rules[j].Database {
				return rules[i].Database < rules[j].Database
			}
			return rules[i].Table < rules[j].Table
		})
		out = append(out, map[string]any{"name": role, "people": holders[strings.ToLower(role)], "invites": invited[strings.ToLower(role)], "rules": rules, "custom": custom})
	}
	return out
}

// consoleRule reads a grant the console wrote back into a rule. A grant
// written by hand, with a column list or a filter of another shape, is not
// one.
func consoleRule(database string, table core.SourceAccessGrantTable) (roleRule, bool) {
	rule := roleRule{Database: database, Table: table.Name, BlockedOperations: table.BlockedOperations}
	if len(table.Columns) != 0 {
		return rule, false
	}
	if table.Block {
		rule.Access = ruleHidden
		return rule, true
	}
	filter := strings.TrimSpace(table.Filter)
	if table.IgnoreRelatedLimits {
		if filter != "" {
			return rule, false
		}
		rule.Access = ruleEvery
		return rule, true
	}
	if filter == "" && len(table.BlockedOperations) != 0 {
		rule.Access = ruleInherit
		return rule, true
	}
	if m := emailRuleFilter.FindStringSubmatch(filter); m != nil {
		rule.Access, rule.Column, rule.Equals = ruleMatching, m[1], equalsEmail
		return rule, true
	}
	if m := valueRuleFilter.FindStringSubmatch(filter); m != nil {
		var literal any
		if json.Unmarshal([]byte(m[2]), &literal) != nil {
			return rule, false
		}
		switch v := literal.(type) {
		case string:
			rule.Value = v
		case float64, bool:
			rule.Value = m[2]
		default:
			return rule, false
		}
		rule.Access, rule.Column, rule.Equals = ruleMatching, m[1], equalsValue
		return rule, true
	}
	return rule, false
}

// tableColumns returns the columns of one table of a connected database.
func (s *graphjinService) tableColumns(database, name string) []core.ColumnInfo {
	if s.gj() == nil {
		return nil
	}
	schema := ""
	if i := strings.LastIndex(name, "."); i > 0 {
		schema, name = name[:i], name[i+1:]
	}
	var info *core.TableSchema
	var err error
	if schema != "" {
		info, err = s.gj().GetTableSchemaForDatabaseSchema(database, schema, name)
	} else {
		info, err = s.gj().GetTableSchemaForDatabase(database, name)
	}
	if err != nil || info == nil {
		return nil
	}
	return info.Columns
}

// grantForRule turns a rule into the grant the engine enforces, after
// checking it against the table.
func (s *graphjinService) grantForRule(rule roleRule) (core.SourceAccessGrantTable, error) {
	grant := core.SourceAccessGrantTable{Name: rule.Table, BlockedOperations: rule.BlockedOperations, Block: rule.Access == ruleHidden}
	if err := grant.ValidateBlockedOperations(); err != nil {
		return grant, err
	}
	switch rule.Access {
	case ruleHidden:
		return grant, nil
	case ruleInherit:
		if len(grant.BlockedOperations) == 0 {
			return grant, fmt.Errorf("a rule using source read access must block at least one write operation for %s", rule.Table)
		}
		return grant, nil
	case ruleEvery:
		grant.IgnoreRelatedLimits = true
		return grant, nil
	case ruleMatching:
	default:
		return grant, fmt.Errorf("a rule for %s is matching rows, every row or hidden", rule.Table)
	}
	var column *core.ColumnInfo
	for _, col := range s.tableColumns(rule.Database, rule.Table) {
		if strings.EqualFold(col.Name, strings.TrimSpace(rule.Column)) {
			col := col
			column = &col
		}
	}
	if column == nil {
		return grant, fmt.Errorf("the table %s has no column named %s", rule.Table, rule.Column)
	}
	switch rule.Equals {
	case equalsEmail:
		grant.Filter = fmt.Sprintf("{ %s: { eq: $user_email } }", column.Name)
	case equalsValue:
		literal, err := filterLiteral(column.Type, rule.Value)
		if err != nil {
			return grant, fmt.Errorf("%s.%s: %w", rule.Table, column.Name, err)
		}
		grant.Filter = fmt.Sprintf("{ %s: { eq: %s } }", column.Name, literal)
	default:
		return grant, fmt.Errorf("a rule for %s matches a value or the person's email", rule.Table)
	}
	return grant, nil
}

// filterLiteral writes value as a literal for a column of the given type: a
// number for a numeric column, true or false for a boolean one, a quoted
// string otherwise.
func filterLiteral(columnType, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("enter the value the rows must have")
	}
	if strings.ContainsAny(value, "\"\\\n\r\t") {
		return "", errors.New("a value cannot contain quotes, backslashes or line breaks")
	}
	kind := strings.ToLower(columnType)
	switch {
	case strings.Contains(kind, "int") || strings.Contains(kind, "numeric") || strings.Contains(kind, "decimal") ||
		strings.Contains(kind, "real") || strings.Contains(kind, "double") || strings.Contains(kind, "float") || kind == "number":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return "", fmt.Errorf("the column holds numbers, and %q is not one", value)
		}
		return value, nil
	case strings.HasPrefix(kind, "bool"):
		switch strings.ToLower(value) {
		case "true", "false":
			return strings.ToLower(value), nil
		}
		return "", fmt.Errorf("the column holds true or false, and %q is neither", value)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// setRoleGrants replaces the grants of one role with tables. A grant the
// console did not write is kept unless tables names its table.
func setRoleGrants(grants []core.SourceAccessGrant, database, role string, tables []core.SourceAccessGrantTable) []core.SourceAccessGrant {
	named := map[string]bool{}
	for _, table := range tables {
		named[strings.ToLower(table.Name)] = true
	}
	var kept []core.SourceAccessGrantTable
	var out []core.SourceAccessGrant
	for _, grant := range grants {
		if !strings.EqualFold(grant.Role, role) {
			out = append(out, grant)
			continue
		}
		for _, table := range grant.Tables {
			if _, ours := consoleRule(database, table); !ours && !named[strings.ToLower(table.Name)] {
				kept = append(kept, table)
			}
		}
	}
	all := append(kept, tables...)
	if len(all) != 0 {
		sort.SliceStable(all, func(i, j int) bool { return all[i].Name < all[j].Name })
		out = append(out, core.SourceAccessGrant{Role: role, Tables: all})
	}
	return out
}

// dropRoleGrants removes every grant of one role.
func dropRoleGrants(grants []core.SourceAccessGrant, role string) []core.SourceAccessGrant {
	var out []core.SourceAccessGrant
	for _, grant := range grants {
		if !strings.EqualFold(grant.Role, role) {
			out = append(out, grant)
		}
	}
	return out
}

// storedConfigEditGrants changes the grants of one database in the stored
// document. A database name of "" changes every database's.
func storedConfigEditGrants(doc, database string, edit func([]core.SourceAccessGrant) []core.SourceAccessGrant) (string, error) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", err
	}
	if err := editDocGrants(settings, database, edit); err != nil {
		return "", err
	}
	return marshalStoredConfig(settings)
}

func editDocGrants(settings map[string]any, database string, edit func([]core.SourceAccessGrant) []core.SourceAccessGrant) error {
	sources, _ := settings["sources"].([]any)
	for _, item := range sources {
		source, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if kind := fmt.Sprint(source["kind"]); source["kind"] != nil && kind != "" && !strings.EqualFold(kind, "database") {
			continue
		}
		if database != "" && !strings.EqualFold(fmt.Sprint(source["name"]), database) {
			continue
		}
		access, _ := source["access"].(map[string]any)
		var grants []core.SourceAccessGrant
		if raw, ok := access["grants"]; ok {
			data, err := yaml.Marshal(raw)
			if err != nil {
				return err
			}
			if err := yaml.Unmarshal(data, &grants); err != nil {
				return fmt.Errorf("the stored grants of %v could not be read: %w", source["name"], err)
			}
		}
		grants = edit(grants)
		if len(grants) == 0 {
			if access != nil {
				delete(access, "grants")
			}
		} else {
			data, err := yaml.Marshal(grants)
			if err != nil {
				return err
			}
			var raw []any
			if err := yaml.Unmarshal(data, &raw); err != nil {
				return err
			}
			if access == nil {
				access = map[string]any{}
			}
			access["grants"] = raw
		}
		if len(access) == 0 {
			delete(source, "access")
		} else {
			source["access"] = access
		}
	}
	return nil
}

func marshalStoredConfig(settings map[string]any) (string, error) {
	out, err := yaml.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// editDocRoles adds the role to the stored document's roles, or removes it.
func editDocRoles(settings map[string]any, role string, keep bool) {
	roles, _ := settings["roles"].([]any)
	var out []any
	found := false
	for _, item := range roles {
		entry, ok := item.(map[string]any)
		if ok && strings.EqualFold(fmt.Sprint(entry["name"]), role) {
			found = true
			if !keep {
				continue
			}
		}
		out = append(out, item)
	}
	if keep && !found {
		out = append(out, map[string]any{"name": role})
	}
	if len(out) == 0 {
		delete(settings, "roles")
	} else {
		settings["roles"] = out
	}
}

// editLiveRoles makes the same change to a running config.
func editLiveRoles(conf *core.Config, role string, keep bool) {
	var out []core.Role
	found := false
	for _, r := range conf.Roles {
		if strings.EqualFold(strings.TrimSpace(r.Name), role) {
			found = true
			if !keep {
				continue
			}
		}
		out = append(out, r)
	}
	if keep && !found {
		out = append(out, core.Role{Name: role})
	}
	conf.Roles = out
}

// roleHolders counts the people and pending invites with a role.
func (s *graphjinService) roleHolders(ctx context.Context, role string) (int, error) {
	people, err := s.accounts.listPeople(ctx, "")
	if err != nil {
		return 0, err
	}
	invites, err := s.accounts.listInvites(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, list := range [][]map[string]any{people, invites} {
		for _, item := range list {
			if r, _ := item["role"].(string); strings.EqualFold(r, role) {
				n++
			}
		}
	}
	return n, nil
}

// setupRoles makes or changes a role (POST) or removes one (DELETE).
func (s *graphjinService) setupRoles(w http.ResponseWriter, r *http.Request, ah auth.HandlerFunc) {
	if !s.storeBacked() {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "database setup is unavailable for this server"})
		return
	}
	ctx, ok := s.setupAdminContext(w, r, ah)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.saveRole(ctx, w, r)
	case http.MethodDelete:
		s.removeRole(ctx, w, strings.ToLower(strings.TrimSpace(r.URL.Query().Get("name"))), r.URL.Query().Get("version"))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *graphjinService) saveRole(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string     `json:"name"`
		Rules   []roleRule `json:"rules"`
		Version string     `json:"version"`
		Comment string     `json:"comment"`
	}
	if !decodeSetupJSONLimit(w, r, &req, installationAccessDraftBytes) {
		return
	}
	if len(req.Comment) > 1000 {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "a change comment can have up to 1000 bytes"})
		return
	}
	version, err := s.configEditRevision(ctx, req.Version)
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not verify the settings revision")
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if !s.customRoleDefined(name) {
		if problem := s.roleNameProblem(name); problem != "" {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": problem})
			return
		}
	}

	// Every rule is checked against the running server before anything is
	// written: the database is connected, the table is one everyone may
	// read, and the column is the table's.
	grants := map[string][]core.SourceAccessGrantTable{}
	seen := map[string]bool{}
	type tableAccess struct{ name, access string }
	sourceTables := map[string]map[string]tableAccess{}
	for _, rule := range req.Rules {
		rule.Database = strings.TrimSpace(rule.Database)
		rule.Table = strings.TrimSpace(rule.Table)
		rule.Access = strings.ToLower(strings.TrimSpace(rule.Access))
		rule.Equals = strings.ToLower(strings.TrimSpace(rule.Equals))
		source := databaseSource(&s.conf().Core, rule.Database)
		if source == nil {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("no database named %s is connected", rule.Database)})
			return
		}
		tables, loaded := sourceTables[source.Name]
		if !loaded {
			tables = map[string]tableAccess{}
			for _, table := range s.databaseTables(*source) {
				name := table["name"].(string)
				tables[strings.ToLower(name)] = tableAccess{name: name, access: table["access"].(string)}
			}
			sourceTables[source.Name] = tables
		}
		table := tables[strings.ToLower(rule.Table)]
		switch table.access {
		case "":
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("the database %s has no table named %s", source.Name, rule.Table)})
			return
		case tableForAdmins, tableForNobody:
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("%s is not open to everyone, so a role's rule cannot change it", rule.Table)})
			return
		}
		rule.Table = table.name
		key := strings.ToLower(source.Name + "\x00" + rule.Table)
		if seen[key] {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("%s has more than one rule", rule.Table)})
			return
		}
		seen[key] = true
		rule.Database = source.Name
		grant, err := s.grantForRule(rule)
		if err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		grants[source.Name] = append(grants[source.Name], grant)
	}
	var databases []string
	for _, source := range s.conf().Core.Sources {
		if source.Kind == "" || strings.EqualFold(source.Kind, "database") {
			databases = append(databases, source.Name)
		}
	}

	applyLive := func(conf *core.Config) error {
		editLiveRoles(conf, name, true)
		for _, database := range databases {
			if source := databaseSource(conf, database); source != nil {
				source.Access.Grants = setRoleGrants(source.Access.Grants, database, name, grants[database])
			}
		}
		return nil
	}
	if r.URL.Query().Get("preview") == "1" {
		w.Header().Set("Cache-Control", "private, no-store")
		config := s.conf()
		draft := config.Core
		draft.Roles = append([]core.Role(nil), draft.Roles...)
		draft.Sources = append([]core.SourceConfig(nil), draft.Sources...)
		_ = applyLive(&draft)
		engine := s.gj()
		if engine == nil {
			writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": "the database schema is unavailable"})
			return
		}
		limits, err := engine.PreviewRelatedAccess(ctx, &draft, name)
		if err != nil {
			writeJSONStatus(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if _, err := s.configEditRevision(ctx, version); err != nil {
			writeStoredConfigUpdateError(w, err, "could not verify the settings revision")
			return
		}
		if config != s.conf() || engine != s.gj() {
			writeStoredConfigUpdateError(w, ErrStoredConfigChanged, "could not verify the settings revision")
			return
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{"related_limits": limits})
		return
	}

	ctx, err = s.withInstallationAccessAudit(ctx, installationAccessAudit{Role: name, Comment: strings.TrimSpace(req.Comment), expected: version})
	if err != nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": "could not verify the administrator"})
		return
	}
	restarting, err := s.saveConfigChange(ctx,
		func(doc string) (string, error) {
			settings, err := parseStoredConfig(doc)
			if err != nil {
				return "", err
			}
			editDocRoles(settings, name, true)
			for _, database := range databases {
				tables := grants[database]
				if err := editDocGrants(settings, database, func(g []core.SourceAccessGrant) []core.SourceAccessGrant {
					return setRoleGrants(g, database, name, tables)
				}); err != nil {
					return "", err
				}
			}
			return marshalStoredConfig(settings)
		}, applyLive)
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not save the change")
		return
	}
	if s.log != nil {
		s.log.Infof("setup: role %q saved with %d table rules", name, len(req.Rules))
	}
	s.replyConfigChange(w, map[string]any{"name": name}, restarting)
}

func (s *graphjinService) removeRole(ctx context.Context, w http.ResponseWriter, name, version string) {
	expected, err := s.configEditRevision(ctx, version)
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not verify the settings revision")
		return
	}
	if !s.customRoleDefined(name) {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "there is no role of that name"})
		return
	}
	holders, err := s.roleHolders(ctx, name)
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": "could not read the account store"})
		return
	}
	if holders > 0 {
		writeJSONStatus(w, http.StatusConflict, map[string]any{"error": fmt.Sprintf("%d people or invites have the role %s. Give them another role first.", holders, name)})
		return
	}
	ctx, err = s.withInstallationAccessAudit(ctx, installationAccessAudit{Role: name, expected: expected})
	if err != nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": "could not verify the administrator"})
		return
	}
	restarting, err := s.saveConfigChange(ctx,
		func(doc string) (string, error) {
			settings, err := parseStoredConfig(doc)
			if err != nil {
				return "", err
			}
			editDocRoles(settings, name, false)
			if err := editDocGrants(settings, "", func(g []core.SourceAccessGrant) []core.SourceAccessGrant {
				return dropRoleGrants(g, name)
			}); err != nil {
				return "", err
			}
			return marshalStoredConfig(settings)
		},
		func(conf *core.Config) error {
			editLiveRoles(conf, name, false)
			for i := range conf.Sources {
				conf.Sources[i].Access.Grants = dropRoleGrants(conf.Sources[i].Access.Grants, name)
			}
			return nil
		})
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not save the change")
		return
	}
	if s.log != nil {
		s.log.Infof("setup: role %q removed", name)
	}
	s.replyConfigChange(w, map[string]any{"name": name, "removed": true}, restarting)
}

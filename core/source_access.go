package core

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func (gj *graphjinEngine) applySourceAccessRules(dbinfo *sdata.DBInfo, database string) error {
	return gj.compileSourceAccessRules(dbinfo, database, "", nil)
}

func (gj *graphjinEngine) compileSourceAccessRules(dbinfo *sdata.DBInfo, database, previewRole string, limits *[]RelatedAccessLimit) error {
	if gj == nil || gj.conf == nil || dbinfo == nil {
		return nil
	}
	source, ok := gj.conf.SourceByName(database)
	if !ok {
		return nil
	}
	kind := source.CanonicalKind()
	if kind != sourcecap.KindDatabase {
		return nil
	}

	access := gj.conf.EffectiveSourceAccess(source)
	readEnabled := gj.conf.effectiveSourceCapability(source, sourcecap.KeyDataRead)
	writeEnabled := gj.conf.effectiveSourceCapability(source, sourcecap.KeyDataWrite)
	roles := sourceAccessRoleNames(gj.conf)
	if limits != nil {
		roles = []string{previewRole}
		var grants []SourceAccessGrant
		for _, grant := range access.Grants {
			if strings.EqualFold(grant.Role, previewRole) {
				grants = append(grants, grant)
			}
		}
		access.Grants = grants
	}
	adminRoles := stringSet(gj.conf.EffectiveIdentityConfig().AdminRoles)
	grants := newSourceGrantIndex(source.Name, access)

	// Each role's rule for each table is worked out first, so the row
	// filters can then be carried to the tables that point at them.
	n := len(dbinfo.Tables)
	ruled := make([]bool, n)
	tableRules := make(map[string][]RoleTable, len(roles))
	tableGrants := make(map[string][]*sourceGrantEntry, len(roles))
	for _, role := range roles {
		tableRules[role] = make([]RoleTable, n)
		tableGrants[role] = make([]*sourceGrantEntry, n)
	}

	for i := range dbinfo.Tables {
		table := &dbinfo.Tables[i]
		if table.Type == "remote" || table.Type == "managed" {
			continue
		}
		if gj.isStoreTable(table) {
			if err := grants.rejectClosedTable(table, "DeepORG's own tables are internal"); err != nil {
				return err
			}
			table.Blocked = true
			continue
		}
		class := classifySourceAccessTable(access, table)
		if class.blocked {
			if err := grants.rejectClosedTable(table, "the table is in blocked_tables"); err != nil {
				return err
			}
			table.Blocked = true
			continue
		}

		tableRead := class.readMode
		tableWrite := class.writeMode
		tableDelete := class.deleteMode
		tableRead = modeForMissingNamespaceColumn(tableRead, table, access)
		tableWrite = modeForMissingNamespaceColumn(tableWrite, table, access)
		tableDelete = modeForMissingNamespaceColumn(tableDelete, table, access)
		if tableRead == AccessModeOwner && !tableHasColumn(table, access.OwnerColumn) {
			tableRead = AccessModeBlocked
		}
		if tableWrite == AccessModeOwner && !tableHasColumn(table, access.OwnerColumn) {
			tableWrite = AccessModeBlocked
		}
		if tableDelete == AccessModeOwner && !tableHasColumn(table, access.OwnerColumn) {
			tableDelete = AccessModeBlocked
		}

		ruled[i] = true
		for _, role := range roles {
			rt, err := sourceAccessRoleTable(role, adminRoles, table, access, tableRead, tableWrite, tableDelete)
			if err != nil {
				return err
			}
			if !roleInSet(role, adminRoles) {
				grant, err := grants.find(role, table)
				if err != nil {
					return err
				}
				if grant != nil {
					if err := applySourceGrant(&rt, grant, table, access, tableRead, source.Name); err != nil {
						return err
					}
				}
				tableGrants[role][i] = grant
			}
			if !readEnabled {
				rt.Query.Block = true
			}
			if !writeEnabled {
				rt.Insert.Block = true
				rt.Update.Block = true
				rt.Upsert.Block = true
				rt.Delete.Block = true
			}
			tableRules[role][i] = rt
		}
	}

	links := relatedLinks(dbinfo)
	for _, role := range roles {
		rules := tableRules[role]
		if !roleInSet(role, adminRoles) {
			gj.carryRowFilters(source.Name, role, dbinfo, links, ruled, rules, tableGrants[role], limits)
		}
		if limits == nil {
			for i := range rules {
				if ruled[i] {
					appendRuntimeRoleTableCore(gj.conf, role, rules[i])
				}
			}
		}
	}
	for _, skipped := range grants.skippedMissing() {
		if gj.log != nil {
			gj.log.Printf("sources[%q].access.grants: role %q has a rule for table %q, which is not in the database; the rule is skipped", source.Name, skipped.role, skipped.table.Name)
		}
	}
	return grants.unmatched()
}

func modeForMissingNamespaceColumn(mode string, table *sdata.DBTable, access SourceAccessConfig) string {
	if mode != AccessModeAccount || tableHasColumn(table, access.NamespaceColumn) {
		return mode
	}
	if strings.EqualFold(strings.TrimSpace(access.MissingNamespaceColumn), MissingNamespaceBlock) {
		return AccessModeBlocked
	}
	return AccessModeAuthenticated
}

// defaultArtifactsSchema is the store schema (or table prefix) when the config
// names none.
const defaultArtifactsSchema = "_graphjin"

// hideStoreTables blocks every table DeepORG keeps in its own store, in
// whichever database discovered it. A blocked table can be read only by the
// internal store role, which serves the gj_* roots, so no person and no agent
// reads these rows directly, admins included. Tables are matched by where they
// live, not by name, so a table left behind by a feature that is now off, or
// one added later, is covered too.
func (gj *graphjinEngine) hideStoreTables(dbinfo *sdata.DBInfo) {
	if gj == nil || dbinfo == nil {
		return
	}
	for i := range dbinfo.Tables {
		table := &dbinfo.Tables[i]
		if gj.isStoreTable(table) {
			table.Blocked = true
			// Store reads must see all revisions, regardless of age. They
			// have their own keys and paging, independent of report filters.
			table.PartitionKey = ""
			table.PartitionRangeDays = 0
		}
	}
}

// isStoreTable reports whether a table belongs to DeepORG's store: it sits in
// the store schema (Postgres), or its name carries the store prefix (SQLite,
// MySQL and others). The default schema is checked as well as the configured
// one, so tables written before the schema was renamed stay hidden.
func (gj *graphjinEngine) isStoreTable(table *sdata.DBTable) bool {
	if gj == nil || table == nil || table.Type == "remote" || table.Type == "managed" {
		return false
	}
	schemas := []string{defaultArtifactsSchema}
	if gj.conf != nil {
		if schema := strings.TrimSpace(gj.conf.EffectiveArtifactsConfig().Schema); schema != "" {
			schemas = append(schemas, schema)
		}
	}
	for _, schema := range schemas {
		if strings.EqualFold(table.Schema, schema) ||
			strings.HasPrefix(strings.ToLower(table.Name), strings.ToLower(schema)+"_") {
			return true
		}
	}
	return false
}

type tableAccessClass struct {
	readMode   string
	writeMode  string
	deleteMode string
	blocked    bool
}

func classifySourceAccessTable(access SourceAccessConfig, table *sdata.DBTable) tableAccessClass {
	out := tableAccessClass{
		readMode:   normalizeAccessMode(access.Read),
		writeMode:  normalizeAccessMode(access.Write),
		deleteMode: normalizeAccessMode(access.Delete),
	}
	if sourceAccessTableListed(access.BlockedTables, table) {
		out.blocked = true
		return out
	}
	if sourceAccessTableListed(access.PublicTables, table) {
		out.readMode = AccessModePublic
		out.writeMode = AccessModeBlocked
		out.deleteMode = AccessModeBlocked
		return out
	}
	if sourceAccessTableListed(access.AdminTables, table) {
		out.readMode = AccessModeAdmin
		out.writeMode = AccessModeBlocked
		out.deleteMode = AccessModeBlocked
		return out
	}
	return out
}

func sourceAccessRoleNames(conf *Config) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(role string) {
		role = strings.TrimSpace(role)
		if role == "" {
			return
		}
		key := strings.ToLower(role)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, role)
	}
	add("anon")
	add("user")
	if conf != nil {
		for _, role := range conf.Roles {
			add(role.Name)
		}
		for _, role := range conf.EffectiveIdentityConfig().AdminRoles {
			add(role)
		}
	}
	return out
}

func sourceAccessRoleTable(
	role string,
	adminRoles map[string]struct{},
	table *sdata.DBTable,
	access SourceAccessConfig,
	readMode, writeMode, deleteMode string,
) (RoleTable, error) {
	if table == nil {
		return RoleTable{}, fmt.Errorf("source access: nil table")
	}
	isAdmin := roleInSet(role, adminRoles)
	rt := RoleTable{
		Name:      table.Name,
		Schema:    table.Schema,
		Database:  table.Database,
		Generated: true,
		Query:     &Query{Block: modeBlocksRole(readMode, role, isAdmin)},
		Insert:    &Insert{Block: modeBlocksRole(writeMode, role, isAdmin)},
		Update:    &Update{Block: modeBlocksRole(writeMode, role, isAdmin)},
		Upsert:    &Upsert{Block: modeBlocksRole(writeMode, role, isAdmin)},
		Delete:    &Delete{Block: modeBlocksRole(deleteMode, role, isAdmin)},
	}
	if !rt.Query.Block {
		rt.Query.Filters = modeFilters(readMode, access, isAdmin)
	}
	if !rt.Insert.Block {
		rt.Insert.Presets = modePresets(writeMode, access, isAdmin)
	}
	if !rt.Update.Block {
		rt.Update.Filters = modeFilters(writeMode, access, isAdmin)
		rt.Update.Presets = modePresets(writeMode, access, isAdmin)
	}
	if !rt.Upsert.Block {
		rt.Upsert.Filters = modeFilters(writeMode, access, isAdmin)
		rt.Upsert.Presets = modePresets(writeMode, access, isAdmin)
	}
	if !rt.Delete.Block {
		rt.Delete.Filters = modeFilters(deleteMode, access, isAdmin)
	}
	return rt, nil
}

func modeBlocksRole(mode, role string, isAdmin bool) bool {
	mode = normalizeAccessMode(mode)
	switch mode {
	case AccessModePublic:
		return false
	case AccessModeAuthenticated:
		return strings.EqualFold(role, "anon")
	case AccessModeAccount, AccessModeOwner:
		return strings.EqualFold(role, "anon")
	case AccessModeAdmin:
		return !isAdmin
	case AccessModeBlocked, "":
		return true
	default:
		return true
	}
}

func modeFilters(mode string, access SourceAccessConfig, isAdmin bool) []string {
	if isAdmin {
		return nil
	}
	switch normalizeAccessMode(mode) {
	case AccessModeAccount:
		return []string{fmt.Sprintf("{ %s: { eq: $account_id } }", access.NamespaceColumn)}
	case AccessModeOwner:
		return []string{fmt.Sprintf("{ %s: { eq: $user_id } }", access.OwnerColumn)}
	default:
		return nil
	}
}

func modePresets(mode string, access SourceAccessConfig, isAdmin bool) map[string]string {
	if isAdmin {
		return nil
	}
	switch normalizeAccessMode(mode) {
	case AccessModeAccount:
		return map[string]string{access.NamespaceColumn: "$account_id"}
	case AccessModeOwner:
		return map[string]string{access.OwnerColumn: "$user_id"}
	default:
		return nil
	}
}

func sourceAccessTableListed(list []string, table *sdata.DBTable) bool {
	for _, item := range list {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if item == strings.ToLower(table.Name) ||
			item == strings.ToLower(table.Schema+"."+table.Name) ||
			item == strings.ToLower(table.Database+":"+table.Name) ||
			item == strings.ToLower(table.Database+":"+table.Schema+"."+table.Name) {
			return true
		}
	}
	return false
}

func tableHasColumn(table *sdata.DBTable, column string) bool {
	column = strings.ToLower(strings.TrimSpace(column))
	if column == "" || table == nil {
		return false
	}
	for _, col := range table.Columns {
		if strings.ToLower(col.Name) == column {
			return true
		}
	}
	return false
}

func stringSet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			out[value] = struct{}{}
		}
	}
	return out
}

func roleInSet(role string, set map[string]struct{}) bool {
	_, ok := set[strings.ToLower(strings.TrimSpace(role))]
	return ok
}

func appendRuntimeRoleTableCore(conf *Config, role string, table RoleTable) {
	if conf == nil {
		return
	}
	for i := range conf.Roles {
		if strings.EqualFold(conf.Roles[i].Name, role) {
			if !roleTableExistsCore(conf.Roles[i], table.Name, table.Schema, table.Database) {
				conf.Roles[i].Tables = append(conf.Roles[i].Tables, table)
			}
			return
		}
	}
	conf.Roles = append(conf.Roles, Role{Name: role, Tables: []RoleTable{table}})
}

func roleTableExistsCore(role Role, table, schema, database string) bool {
	for _, rt := range role.Tables {
		if rt.Database != "" && database != "" && !strings.EqualFold(rt.Database, database) {
			continue
		}
		if rt.Schema != "" && schema != "" && !strings.EqualFold(rt.Schema, schema) {
			continue
		}
		if strings.EqualFold(rt.Name, table) {
			return true
		}
	}
	return false
}

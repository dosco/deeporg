package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"

	"gopkg.in/yaml.v3"
)

const storedCompilerRulesTable = "compiler_permission_rules"

type compilerRulePosition struct {
	Source      string
	Role, Table int
}

const sourcePolicyHeader = -4

var sourceTableLists = []string{"public_tables", "admin_tables", "blocked_tables"}

// Negative section keys in the installation scope hold explicit compiler
// overrides. Discovered tables never become settings rows.
const schemaOverrideStart = -7

var schemaOverrideLists = []string{"tables", "relationships", "functions"}

type storedCompilerRule struct {
	position     compilerRulePosition
	blob, digest string
}

// Keep role and table order because the existing role matcher can use order
// when several candidates match. Each rule remains in the compiler's format.
func splitCompilerRules(settings map[string]any, key string) ([]storedCompilerRule, bool, error) {
	var rows []storedCompilerRule
	changed := false
	store := func(position compilerRulePosition, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		sealKey := compilerRuleKey(key, position)
		encrypted, err := sealStoredConfig(sealKey, string(data))
		if err != nil {
			return err
		}
		rows = append(rows, storedCompilerRule{position, encrypted, DeriveStoreSecret(sealKey, "rule:"+string(data))})
		return nil
	}
	storeRoles := func(source string, value any) error {
		if value == nil {
			return nil
		}
		roles, ok := value.([]any)
		if !ok {
			return errors.New("roles and source grants must be lists")
		}
		for i, entry := range roles {
			role, ok := entry.(map[string]any)
			if !ok {
				return errors.New("role or source grant must be an object")
			}
			var tables []any
			if raw := role["tables"]; raw != nil {
				tables, ok = raw.([]any)
				if !ok {
					return errors.New("role tables must be a list")
				}
			}
			delete(role, "tables")
			if err := store(compilerRulePosition{source, i, -1}, role); err != nil {
				return err
			}
			for j, table := range tables {
				if err := store(compilerRulePosition{source, i, j}, table); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if roles, has := settings["roles"]; has {
		if err := storeRoles("", roles); err != nil {
			return nil, false, err
		}
		delete(settings, "roles")
		changed = true
	}
	for i, section := range schemaOverrideLists {
		value, has := settings[section]
		if !has || value == nil {
			continue
		}
		entries, ok := value.([]any)
		if !ok {
			return nil, false, fmt.Errorf("%s must be a list", section)
		}
		if len(entries) == 0 {
			continue
		}
		for j, entry := range entries {
			if _, ok := entry.(map[string]any); !ok {
				return nil, false, fmt.Errorf("%s entries must be objects", section)
			}
			if err := store(compilerRulePosition{"", schemaOverrideStart + i, j}, entry); err != nil {
				return nil, false, err
			}
		}
		delete(settings, section)
		changed = true
	}
	sources, _ := settings["sources"].([]any)
	for _, entry := range sources {
		source, _ := entry.(map[string]any)
		if source["access"] == nil {
			continue
		}
		scope, _ := source["name"].(string)
		policy, ok := source["access"].(map[string]any)
		if !ok || scope == "" {
			return nil, false, errors.New("source access requires a named source and an access object")
		}
		grants := policy["grants"]
		delete(policy, "grants")
		for i, list := range sourceTableLists {
			raw := policy[list]
			if raw == nil {
				continue
			}
			tables, ok := raw.([]any)
			if !ok {
				return nil, false, fmt.Errorf("%s must list tables", list)
			}
			for j, table := range tables {
				if err := store(compilerRulePosition{scope, sourcePolicyHeader + 1 + i, j}, table); err != nil {
					return nil, false, err
				}
			}
			delete(policy, list)
		}
		if err := store(compilerRulePosition{scope, sourcePolicyHeader, -1}, policy); err != nil {
			return nil, false, err
		}
		if err := storeRoles(scope, grants); err != nil {
			return nil, false, err
		}
		delete(source, "access")
		changed = true
	}
	return rows, changed, nil
}

func compilerRuleKey(key string, position compilerRulePosition) string {
	return DeriveStoreSecret(key, "compiler-rule/"+strconv.Quote(position.Source)+"/"+strconv.Itoa(position.Role)+"/"+strconv.Itoa(position.Table))
}

var (
	ruleCols = storecols.CompilerPermissionRules
	ruleList = mustStoreDocument(gql.From(ruleCols).
			Select(ruleCols.SourceName, ruleCols.RolePosition, ruleCols.TablePosition, ruleCols.Digest))
	ruleUpdate = mustStoreDocument(gql.From(ruleCols).
			Where(ruleCols.SourceName.EqParam("v3"), ruleCols.RolePosition.EqParam("v4"), ruleCols.TablePosition.EqParam("v5")).
			Update(storeBindings(ruleCols.Digest, ruleCols.SealedRule)).Returning("affected_rows"))
	ruleInsert = mustStoreDocument(gql.From(ruleCols).
			Insert(storeBindings(ruleCols.SourceName, ruleCols.RolePosition, ruleCols.TablePosition, ruleCols.Digest, ruleCols.SealedRule)).
			Returning("affected_rows"))
	ruleDelete = mustStoreDocument(gql.From(ruleCols).
			Where(ruleCols.SourceName.EqParam("v1"), ruleCols.RolePosition.EqParam("v2"), ruleCols.TablePosition.EqParam("v3")).
			Delete().Returning("affected_rows"))
)

func persistCompilerRules(ctx context.Context, tx *sql.Tx, st *sqlAuthStore, rules []storedCompilerRule) error {
	previous, err := accessRows(ctx, tx, st.statement(ruleList), func(row *sql.Rows) (storedCompilerRule, error) {
		var r storedCompilerRule
		err := row.Scan(&r.position.Source, &r.position.Role, &r.position.Table, &r.digest)
		return r, err
	})
	if err != nil {
		return err
	}
	known := make(map[compilerRulePosition]string, len(previous))
	for _, r := range previous {
		known[r.position] = r.digest
	}
	for _, rule := range rules {
		version, exists := known[rule.position]
		delete(known, rule.position)
		if version == rule.digest {
			continue
		}
		if exists {
			_, err = st.statement(ruleUpdate).Exec(ctx, tx, rule.digest, rule.blob, rule.position.Source, rule.position.Role, rule.position.Table)
		} else {
			_, err = st.statement(ruleInsert).Exec(ctx, tx,
				rule.position.Source, rule.position.Role, rule.position.Table, rule.digest, rule.blob)
		}
		if err != nil {
			return err
		}
	}
	for k := range known {
		if _, err := st.statement(ruleDelete).Exec(ctx, tx, k.Source, k.Role, k.Table); err != nil {
			return err
		}
	}
	return nil
}

func hydrateCompilerRoles(ctx context.Context, st *sqlAuthStore, key, doc string, version int64, count int, definitions []any, present bool) (string, error) {
	// One statement binds the rule rows to the configuration revision. A
	// concurrent replacement cannot combine old settings and new rules.
	rows, err := accessRows(ctx, st.db, st.gql(`query { auth_sessions(
    as: c,
    join: [{table: compiler_permission_rules, as: r, kind: left, on: {always: true}}],
    where: {c: {kind: {eq: $v1}, id: {eq: $v2}, version: {eq: $v3}}},
    order_by: [{col: "r.source_name", dir: asc}, {col: "r.role_position", dir: asc}, {col: "r.table_position", dir: asc}]
  ) { source_name(from: r) role_position(from: r) table_position(from: r) sealed_rule(from: r) } }`), func(row *sql.Rows) (storedCompilerRule, error) {
		var role, table sql.NullInt64
		var blob, source sql.NullString
		err := row.Scan(&source, &role, &table, &blob)
		return storedCompilerRule{position: compilerRulePosition{source.String, int(role.Int64), int(table.Int64)}, blob: blob.String}, err
	}, storedConfigKind, storedConfigID, version)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", ErrStoredConfigChanged
	}
	if len(rows) == 1 && rows[0].blob == "" {
		rows = nil
	}
	if count != len(rows) {
		return "", errors.New("stored compiler permission rules are incomplete")
	}
	if len(rows) == 0 && !present {
		return doc, nil
	}
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", err
	}
	if present {
		if definitions == nil {
			definitions = []any{}
		}
		settings["sources"] = definitions
	}

	type scopeRules struct {
		source map[string]any
		roles  []map[string]any
	}
	bySource := map[string]*scopeRules{}
	overrides := make(map[string][]any, len(schemaOverrideLists))
	for _, rule := range rows {
		clear, err := openStoredConfig(compilerRuleKey(key, rule.position), rule.blob)
		if err != nil {
			return "", err
		}
		var value any
		decoder := json.NewDecoder(strings.NewReader(clear))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return "", err
		}
		value = compilerRuleNumbers(value)
		pos := rule.position
		if pos.Source == "" && pos.Role >= schemaOverrideStart && pos.Role < schemaOverrideStart+len(schemaOverrideLists) {
			section := schemaOverrideLists[pos.Role-schemaOverrideStart]
			if _, exists := settings[section]; exists {
				return "", fmt.Errorf("stored %s has two definitions", section)
			}
			if _, ok := value.(map[string]any); !ok || pos.Table != len(overrides[section]) {
				return "", fmt.Errorf("stored %s order is invalid", section)
			}
			overrides[section] = append(overrides[section], value)
			continue
		}
		rules := bySource[pos.Source]
		if rules == nil {
			rules = &scopeRules{}
			bySource[pos.Source] = rules
		}
		object, _ := value.(map[string]any)
		switch {
		case pos.Role == sourcePolicyHeader:
			if pos.Source == "" || (value != nil && object == nil) {
				return "", errors.New("invalid stored source policy")
			}
			rules.source = object
			if rules.source == nil {
				rules.source = map[string]any{}
			}
		case pos.Role < 0:
			index := pos.Role - sourcePolicyHeader - 1
			if rules.source == nil || index < 0 || index >= len(sourceTableLists) {
				return "", errors.New("invalid stored source table list")
			}
			name := sourceTableLists[index]
			tables, _ := rules.source[name].([]any)
			rules.source[name] = append(tables, value)
		case pos.Table == -1:
			if pos.Role != len(rules.roles) || object == nil {
				return "", errors.New("stored compiler role order is invalid")
			}
			rules.roles = append(rules.roles, object)
		default:
			if pos.Role != len(rules.roles)-1 || len(rules.roles) == 0 {
				return "", errors.New("stored compiler table rule has no role")
			}
			role := rules.roles[pos.Role]
			tables, _ := role["tables"].([]any)
			if pos.Table != len(tables) {
				return "", errors.New("stored compiler table rule order is invalid")
			}
			role["tables"] = append(tables, value)
		}
	}
	for section, value := range overrides {
		settings[section] = value
	}
	if root := bySource[""]; root != nil {
		settings["roles"] = root.roles
		delete(bySource, "")
	}
	sources, _ := settings["sources"].([]any)
	for _, entry := range sources {
		source, _ := entry.(map[string]any)
		name, _ := source["name"].(string)
		if scope := bySource[name]; scope != nil && scope.source != nil {
			if len(scope.roles) != 0 {
				scope.source["grants"] = scope.roles
			}
			source["access"] = scope.source
			delete(bySource, name)
		}
	}

	if len(bySource) != 0 {
		return "", errors.New("stored compiler policy has no configured source")
	}
	data, err := yaml.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("assemble compiler role settings: %w", err)
	}
	return string(data), nil
}

// Keep integer values exact across the JSON row representation and YAML export.
func compilerRuleNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		if integer, err := v.Int64(); err == nil {
			return integer
		}
		if integer, err := strconv.ParseUint(string(v), 10, 64); err == nil {
			return integer
		}
		if fractional, err := v.Float64(); err == nil {
			return fractional
		}
	case map[string]any:
		for key, entry := range v {
			v[key] = compilerRuleNumbers(entry)
		}
	case []any:
		for i, entry := range v {
			v[i] = compilerRuleNumbers(entry)
		}
	}
	return value
}

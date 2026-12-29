package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// Definition ownership, audiences, targets, approvals and suspension are shared.
// A kind only declares its payload validation and what it can offer the lead.
type capabilityKind struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Connection bool   `json:"connection"`
	resolve    func(*leadCapabilities, extensionView, bool)
	validate   func(*extensionCommand, extensionStore) bool
}

var capabilityKinds = []capabilityKind{
	// Bots are selected by the caller. Never attach one as a tool or guidance.
	{"bot", "Bot", false, nil, validateBotCapability},
	{"instruction", "Instructions", false, (*leadCapabilities).guidance, validateGuidance},
	{"knowledge", "Knowledge", false, (*leadCapabilities).guidance, validateGuidance},
	{"builtin", "Built-in tool", false, (*leadCapabilities).builtin, validateBuiltin},
	{"skill", "Skill", false, (*leadCapabilities).skill, func(in *extensionCommand, _ extensionStore) bool {
		in.Description = strings.TrimSpace(in.Description)
		in.Content = strings.TrimSpace(in.Content)
		return validateSkillText(in.Name, in.Description, in.Content) == nil && in.URL+in.Auth+in.ClientID+in.Scopes == ""
	}},
	{"mcp", "MCP connector", true, (*leadCapabilities).connector, func(in *extensionCommand, st extensionStore) bool {
		u, e := url.Parse(in.URL)
		return st.key != "" && in.Name != "" && len(in.Name) <= 80 && in.Content+in.Description == "" && e == nil && connectorURL(in.URL) && u.RawQuery == "" && len(in.ClientID) <= 512 && len(in.Scopes) <= 512 && slices.Contains([]string{"none", "bearer", "oauth"}, in.Auth) && (in.Auth == "oauth" || in.ClientID+in.Scopes == "")
	}},
}

func capabilityType(name string) *capabilityKind {
	for i := range capabilityKinds {
		if capabilityKinds[i].Name == name {
			return &capabilityKinds[i]
		}
	}
	return nil
}

// An explicit empty allowlist denies all tools. An absent list inherits.
// Keep policy independent of credential ownership and grant revisions.
type capabilityRule struct {
	Version      string   `json:"version,omitempty"`
	Suspended    bool     `json:"suspended,omitempty"`
	Limited      bool     `json:"limited,omitempty"`
	Allowed      []string `json:"allowed,omitempty"`
	Distribution string   `json:"distribution,omitempty"`
	PersonalMode string   `json:"personal_mode,omitempty"`
}
type capabilityRestrictions struct {
	Rule          *capabilityRule `json:"rule,omitempty"`
	Inherited     *capabilityRule `json:"inherited,omitempty"`
	Blocked       string          `json:"blocked,omitempty"`
	CanGovern     bool            `json:"can_govern,omitempty"`
	policyVersion string
}

const personalRuleID = "personal_connectors"

var (
	cr                    = storecols.CapabilityRules
	rulesAtScope          = gql.Rows(cr).Where(gql.Match(cr.Scope, "eq", gql.Param("v1")))
	listCapabilityRules   = mustStoreRows(rulesAtScope.Select(cr.CapabilityID, cr.Version, cr.Settings))
	insertCapabilityRule  = mustStoreRows(insertColumns(cr.Table, cr.Scope, cr.CapabilityID, cr.Version, cr.Settings))
	updateCapabilityRule  = mustStoreRows(gql.Rows(cr).Where(gql.Match(cr.Scope, "eq", gql.Param("v3")), gql.Match(cr.CapabilityID, "eq", gql.Param("v4")), gql.Match(cr.Version, "eq", gql.Param("v5"))).Update(rowParams(cr.Version, cr.Settings)...))
	removeCapabilityRules = mustStoreRows(gql.Rows(cr).Where(gql.Match(cr.CapabilityID, "eq", gql.Param("v1"))).Delete())
)

func (st extensionStore) rules(ctx context.Context, db accessQueryer, scope string) (map[string]capabilityRule, error) {
	out := map[string]capabilityRule{}
	if scope == "" {
		return out, nil
	}
	rows, err := st.stmt(listCapabilityRules).Query(ctx, db, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, version, raw string
		var rule capabilityRule
		if rows.Scan(&id, &version, &raw) != nil || json.Unmarshal([]byte(raw), &rule) != nil {
			return nil, errConnector
		}
		rule.Version = version
		out[id] = rule
	}
	return out, rows.Err()
}
func (st extensionStore) applyRules(ctx context.Context, db accessQueryer, account string, defs []extensionView) (capabilityRule, error) {
	global, err := st.rules(ctx, db, extensionScopeKey("installation", "", ""))
	if err != nil {
		return capabilityRule{}, err
	}
	local, err := st.rules(ctx, db, extensionScopeKey("account", account, ""))
	if err != nil {
		return capabilityRule{}, err
	}
	defaults := global[personalRuleID]
	if defaults.PersonalMode == "" {
		defaults.PersonalMode = "open"
	}
	for i := range defs {
		v := &defs[i]
		top, lower := global[v.ID], local[v.ID]
		if top.Version != "" || lower.Version != "" || defaults.Version != "" {
			v.policyVersion = top.Version + "/" + lower.Version + "/" + defaults.Version
		}
		if st.setup {
			v.Rule = &top
		} else {
			v.Rule = &lower
			if top.Version != "" {
				v.Inherited = &top
			}
		}
		switch {
		case top.Suspended:
			v.Blocked = "suspended_installation"
		case lower.Suspended:
			v.Blocked = "suspended_account"
		case v.Kind == "builtin" && !st.service.builtinEnabled(v.Name):
			v.Blocked = "builtin_unavailable"
		case v.Kind == "mcp" && v.Scope == "personal" && defaults.PersonalMode == "managed":
			v.Blocked = "managed_only"
		case v.Kind == "mcp" && v.CredentialScope == "" && defaults.PersonalMode == "shared":
			v.Blocked = "shared_only"
		}
	}
	return defaults, nil
}

func (r *capabilityRule) permits(name string) bool {
	return r == nil || !r.Limited || slices.Contains(r.Allowed, name)
}
func (v extensionView) permitsTool(name string) bool {
	return v.Blocked == "" && (!slices.Contains(v.WriteTools, name) || v.WriteMode == "approval" && !v.writesDisabled) && v.Inherited.permits(name) && v.Rule.permits(name)
}
func (v extensionView) selectedTools(g connectorGrant) []string {
	var out []string
	for _, name := range g.Tools {
		if v.permitsTool(name) {
			out = append(out, name)
		}
	}
	return out
}
func (st extensionStore) initialLimit(ctx context.Context, tx *sql.Tx, v extensionView, in extensionCommand) error {
	if !in.Limited && len(in.Tools) == 0 {
		return nil
	}
	if v.Kind != "mcp" || v.Scope == "personal" || v.Scope == "installation" && !st.setup {
		return errConnector
	}
	rule := capabilityRule{}
	if err := rule.setTools(in, nil); err != nil {
		return err
	}
	return st.putRule(ctx, tx, v.ID, rule)
}

func (r *capabilityRule) setTools(in extensionCommand, parent *capabilityRule) error {
	if len(in.Tools) > 100 || (!in.Limited && len(in.Tools) > 0) {
		return errConnector
	}
	for i, name := range in.Tools {
		if !connectorToolName.MatchString(name) || !parent.permits(name) || slices.Contains(in.Tools[:i], name) {
			return errConnector
		}
	}
	r.Limited, r.Allowed = in.Limited, slices.Clone(in.Tools)
	slices.Sort(r.Allowed)
	return nil
}

func (st extensionStore) governable(v extensionView, editable []string) bool {
	if st.setup {
		return v.Scope == "installation"
	}
	return v.Scope != "personal" && slices.Contains(editable, "account")
}

func (st extensionStore) putRule(ctx context.Context, tx *sql.Tx, id string, rule capabilityRule) error {
	scope := extensionStorageScope(ctx, "account")
	if st.setup {
		scope = extensionStorageScope(ctx, "installation")
	}
	if scope == "" {
		return errConnector
	}
	prior := rule.Version
	rule.Version = ""
	return st.putScopedRule(ctx, tx, scope, id, prior, rule)
}

func (st extensionStore) putScopedRule(ctx context.Context, tx *sql.Tx, scope, id, prior string, settings any) error {
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	next := taskRandomHex()
	if prior == "" {
		_, err = st.stmt(insertCapabilityRule).Exec(ctx, tx, scope, id, next, string(raw))
		return err
	}
	res, err := st.stmt(updateCapabilityRule).Exec(ctx, tx, next, string(raw), scope, id, prior)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errSkillChanged
	}
	return nil
}

// A policy edit never changes the selected tools or resets OAuth. Compare both
// the definition and the local rule, and re-read the parent inside the lock.
func (st extensionStore) govern(ctx context.Context, v extensionView, in extensionCommand) error {
	return st.change(ctx, func(tx *sql.Tx) error {
		if in.Action == "personal_policy" {
			if !st.setup || !slices.Contains([]string{"open", "managed", "shared"}, in.PersonalMode) {
				return errConnector
			}
			return st.putRule(ctx, tx, personalRuleID, capabilityRule{Version: in.RuleVersion, PersonalMode: in.PersonalMode})
		}
		if err := st.lockDefinition(ctx, tx, v); err != nil {
			return err
		}
		defs, err := st.definitionsAt(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(defs, func(d extensionView) bool { return d.ID == v.ID })
		if i < 0 || defs[i].policyVersion != v.policyVersion || v.Rule == nil || v.Rule.Version != in.RuleVersion {
			return errSkillChanged
		}
		next := *v.Rule
		switch in.Action {
		case "suspend", "resume":
			next.Suspended = in.Action == "suspend"
		case "tool_policy":
			if v.Kind != "mcp" || next.setTools(in, v.Inherited) != nil {
				return errConnector
			}
		default:
			return errConnector
		}
		return st.putRule(ctx, tx, v.ID, next)
	})
}

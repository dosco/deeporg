package serv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"golang.org/x/oauth2"
)

type extensionCommand struct {
	RuleVersion    string   `json:"rule_version,omitempty"`
	PersonalMode   string   `json:"personal_mode,omitempty"`
	Limited        bool     `json:"limited,omitempty"`
	Owner          string   `json:"owner,omitempty"`
	Stamp          string   `json:"stamp,omitempty"`
	LabelIDs       []string `json:"label_ids,omitempty"`
	AccessRevision string   `json:"access_revision,omitempty"`
	extensionDefinition
	Action       string   `json:"action" jsonschema:"enum=create,enum=assign,enum=unassign,enum=retarget,enum=recommend,enum=withdraw,enum=publish,enum=decline,enum=delete,enum=connect,enum=authorize,enum=exchange,enum=select,enum=disconnect,enum=check,enum=suspend,enum=resume,enum=personal_policy,enum=tool_policy,enum=revoke,enum=revoke_all"`
	Scope        string   `json:"scope,omitempty"`
	ID           string   `json:"id,omitempty"`
	Revision     string   `json:"revision,omitempty"`
	Token        string   `json:"token,omitempty"`
	State        string   `json:"state,omitempty"`
	Continuation string   `json:"continuation,omitempty"`
	Code         string   `json:"code,omitempty"`
	Issuer       string   `json:"issuer,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	Version      string   `json:"version,omitempty"`
}
type extensionDirectory struct {
	StandingBlueprints []string              `json:"standing_blueprints,omitempty"`
	RevenueOperations  bool                  `json:"revenue_operations,omitempty"`
	BlueprintActions   bool                  `json:"blueprint_actions,omitempty"`
	BlueprintProtocols bool                  `json:"blueprint_protocols,omitempty"`
	BlueprintLibrary   bool                  `json:"blueprint_library,omitempty"`
	Blueprints         []blueprint           `json:"blueprints,omitempty"`
	Catalog            []extensionDefinition `json:"catalog"`
	WritesEnabled      bool                  `json:"writes_enabled"`
	Kinds              []capabilityKind      `json:"kinds,omitempty"`
	Defaults           capabilityRule        `json:"defaults"`
	LabelOptions       *skillTargetAccount   `json:"label_options,omitempty"`
	Editable           []string              `json:"editable"`
	Extensions         []extensionView       `json:"extensions"`
	Reviews            []extensionView       `json:"reviews,omitempty"`
}

func (s *graphjinService) extensionScopes(ctx context.Context) []string {
	out := []string{"personal"}
	admin := s.installationAdmin(ctx)
	if m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok && (admin || m.Role == "admin") {
		out = append(out, "account")
	}

	return out
}

// Managed skills must obey the same installation lock as library skills.
// Resolve the kind from storage for changes to an existing definition.
func (s *graphjinService) extensionWritable(kind string) bool {
	if kind == "bot" {
		return s.checkArtifactKindWritable(artifactKindAgentProfile) == nil
	}
	return kind != "skill" || s.checkArtifactKindWritable(artifactKindSkill) == nil
}

// Re-read the authorized directory after a change. Never send names,
// URLs, tool choices or review decisions on the console event stream.
func (s *graphjinService) extensionsChanged(ctx context.Context, scope string) {
	switch scope {
	case "installation":
		s.consoleChanged(ctx, "extensions", "", "")
	case "account":
		s.consoleChanged(ctx, "extensions", workAccountID(ctx), "")
	case "personal", "":
		owner, ok := artifactUserID(ctx)
		if ok {
			s.consoleChanged(ctx, "extensions", workAccountID(ctx), owner)
		}
	}
}

const setupExtensions = "/api/v1/setup/extensions"

func (s1 *HttpService) setupExtensionsHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Cache-Control", "private, no-store")
		s.serveExtensions(r.Context(), w, r, connectorHTTP)
	}), ah)
}

func (s *graphjinService) serveExtensions(ctx context.Context, w http.ResponseWriter, r *http.Request, c *http.Client) {
	st, err := s.extensionStore(ctx)
	st.setup = r.URL.Path == setupExtensions
	if err != nil || st.setup && !s.installationAdmin(ctx) || isAgentCaller(ctx) || !consoleSameOrigin(r) {
		workspaceError(w, 403, "Capabilities are unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var defaults capabilityRule
	st.defaults = &defaults
	defs, err := st.definitions(ctx)
	if err != nil {
		workspaceError(w, 503, "Could not load capabilities.")
		return
	}
	if !st.setup && r.Method == "GET" && (r.URL.Query().Get("view") == "" || r.URL.Query().Get("view") == "activity") {
		defs, err = st.directoryWithBots(ctx, defs)
		if err != nil {
			workspaceError(w, 503, "Could not load bots.")
			return
		}
	}
	editable := s.extensionScopes(ctx)
	if st.setup {
		editable = []string{"installation"}
	}
	dir := extensionDirectory{Catalog: capabilityCatalog, WritesEnabled: s.connectorWritesEnabled(ctx), Editable: editable, Extensions: defs, Defaults: defaults, Kinds: capabilityKinds}
	if !st.setup && r.Method == http.MethodGet && r.URL.Query().Get("view") == "" {
		dir.BlueprintProtocols = s.protocolsAllowed(ctx)
		dir.RevenueOperations = s.reviewNamespace(ctx) == "" && s.standingAllowed(ctx)
		if dir.RevenueOperations {
			for _, w := range standingWorkflows {
				dir.StandingBlueprints = append(dir.StandingBlueprints, w.Release)
			}
		}
		dir.BlueprintActions = dir.BlueprintProtocols && s.reviewNamespace(ctx) == "" && s.blueprintWriteAllowed(ctx)
		if s.blueprintsAllowed(ctx) {
			dir.Blueprints = blueprintCatalog
			dir.BlueprintLibrary = s.blueprintStore() != nil
		}
	}
	if r.Method == "GET" && r.URL.Query().Get("view") != "" {
		query := r.URL.Query()
		switch query.Get("view") {
		case "activity":
			out, err := st.activity(ctx, defs, slices.Contains(editable, "account"), query.Get("before"))
			if err != nil {
				workspaceError(w, 503, "Could not load activity.")
				return
			}
			writeJSONStatus(w, 200, out)
		case "connections":
			idx := slices.IndexFunc(defs, func(v extensionView) bool {
				return v.ID == query.Get("id") && v.Kind == "mcp" && st.governable(v, editable) && (st.setup || v.CredentialScope != "installation")
			})
			if idx < 0 {
				workspaceError(w, 404, "Connector unavailable.")
				return
			}
			out, err := st.connections(ctx, defs[idx], query.Get("after"))
			if err != nil {
				workspaceError(w, 503, "Could not load connections.")
				return
			}
			writeJSONStatus(w, 200, out)
		default:
			workspaceError(w, 400, "Unknown view.")
		}
		return
	}
	if r.Method == "GET" && slices.Contains(editable, "account") && s.workspaceDirectory != nil {
		m := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		targets, e := st.directory.skillTargets(ctx, m.ID, false)
		if e != nil || len(targets) != 1 {
			workspaceError(w, 503, "Could not load access labels.")
			return
		}
		dir.LabelOptions = &targets[0]
		dir.Reviews, err = st.reviews(ctx, s.workspaceDirectory)
		if err == nil {
			// Show bot submissions in the same queue, retaining the full
			// revision and audience review in the bot editor.
			var view publicationManagementView
			view, err = s.publicationManagement(ctx, m, s.installationAdmin(ctx), artifactKindAgentProfile)
			for _, bot := range view.Recommendations {
				dir.Reviews = append(dir.Reviews, extensionView{ID: bot.ID, Version: strconv.FormatInt(bot.Revision, 10), Scope: "personal", ProfileBacked: true, Status: skillRecommended,
					extensionDefinition: extensionDefinition{Kind: "bot", Name: bot.Name, Description: bot.Description, Content: bot.Content, Target: "default"}})
			}
		}
		if err != nil {
			workspaceError(w, 503, "Could not read recommendations.")
			return
		}
	}
	if r.Method == "GET" {
		dir.Extensions = make([]extensionView, 0, len(defs))
		for _, v := range defs {
			v.Restricted = !v.allows(workspaceScope(ctx).label)
			manager := slices.Contains(editable, v.Scope)
			v.CanGovern = st.governable(v, editable)
			if v.Restricted && !manager {
				continue
			}
			if v.Kind == "mcp" {
				v.ConnectionLocked = !v.canConnect(ctx, st, editable)
				if !v.ConnectionLocked || !st.setup && !v.Restricted {
					g, err := st.grant(ctx, &v)
					if err != nil {
						workspaceError(w, 503, "Could not load connector access.")
						return
					}
					v.Connected = v.Revision != "" && len(v.Tools) > 0
					if !v.ConnectionLocked || v.CredentialScope == "account" {
						v.Health, err = st.health(ctx, v, g)
						if err != nil {
							workspaceError(w, 503, "Could not load connection status.")
							return
						}
					}
					if v.ConnectionLocked {
						v.Revision = ""
						v.Available = nil
						v.WriteTools = nil
						v.BlockedTools = nil
						if v.Health != nil {
							v.Health.LastSuccess = ""
							v.Health.Checked = ""
						}
						v.Tools = nil
					}
				}
			}
			if !v.CanGovern {
				v.Rule = nil
				v.Inherited = nil
			}
			if !manager {
				v.LabelIDs = nil
			}
			dir.Extensions = append(dir.Extensions, v)
		}
		if !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, 403, "Access changed.")
			return
		}
		writeJSONStatus(w, 200, dir)
		return
	}
	if r.Method != "POST" {
		workspaceError(w, 405, "Use GET or POST.")
		return
	}
	var in extensionCommand
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		workspaceError(w, 400, "Invalid extension request.")
		return
	}
	if in.WriteMode != "" && (in.Action != "publish" && in.Action != "create" && in.Action != "retarget" || in.WriteMode == "approval" && !s.connectorWritesEnabled(ctx)) {
		workspaceError(w, 403, "Write tools require enabled approvals and write access.")
		return
	}
	action := systemActionUpdate
	switch in.Action {
	case "create", "authorize", "connect", "exchange":
		action = systemActionInsert
	case "delete", "disconnect", "revoke", "revoke_all":
		action = systemActionDelete
	}
	if !s.nativeSystemRootAccess(ctx, artifactsRootTable, action) {
		workspaceError(w, 403, "Capability changes are unavailable.")
		return
	}
	st.audit = &capabilityEvent{ID: in.ID, Action: in.Action}
	if in.Action == "personal_policy" {
		if !st.setup {
			workspaceError(w, 403, "Only setup admins can change installation policy.")
			return
		}
		st.audit.ID, st.audit.Scope = personalRuleID, "installation"
		if st.govern(ctx, extensionView{}, in) != nil {
			workspaceError(w, 409, "Refresh and check the current policy.")
			return
		}
		s.extensionsChanged(ctx, "installation")
		w.WriteHeader(204)
		return
	}
	if in.Action == "publish" || in.Action == "create" {
		if err := (&capabilityRule{}).setTools(in, nil); err != nil {
			workspaceError(w, 400, "Check the allowed tool names.")
			return
		}
	}
	switch in.Action {
	case "recommend", "withdraw", "publish", "decline":
		if err := s.reviewExtension(ctx, st, in, dir); err != nil {
			workspaceError(w, 409, "Review unavailable. Check account permissions, name conflicts and the latest version.")
			return
		}
		w.WriteHeader(204)
		return
	}
	if in.Action == "create" {
		if !slices.Contains(editable, in.Scope) || !s.extensionWritable(in.Kind) || in.Limited && (in.Kind != "mcp" || in.Scope == "personal") {
			workspaceError(w, 403, "Cannot add a capability in this scope.")
			return
		}
		in.Name = strings.Join(strings.Fields(in.Name), " ")
		if !validCapabilityTarget(in.Kind, in.Target) {
			workspaceError(w, 409, "Choose where this capability is available.")
			return
		}
		kind := capabilityType(in.Kind)
		if kind == nil || in.Kind != "bot" && in.Bot != nil || !kind.validate(&in, st) {
			workspaceError(w, 400, "Check the capability name, content and connection settings.")
			return
		}
		if in.Kind == "mcp" && defaults.PersonalMode == "shared" && (in.Scope == "personal" || in.CredentialScope == "" || in.CredentialScope == "personal") {
			workspaceError(w, 403, "Setup requires a shared connection.")
			return
		}
		id, err := st.create(ctx, in)
		if err == errSkillAudience {
			workspaceError(w, 400, "Check the credential owner, access labels and pinned capabilities.")
			return
		}
		if err == errSkillChanged {
			workspaceError(w, 409, "Check your access and choose a unique name and endpoint. Each level can have up to 64 capabilities.")
			return
		}
		if err != nil {
			workspaceError(w, 503, "Could not save the capability.")
			return
		}
		s.extensionsChanged(ctx, in.Scope)
		writeJSONStatus(w, 201, map[string]string{"id": id})
		return
	}
	if !st.setup && (strings.HasPrefix(in.ID, artifactKindAgentProfile+":") || in.Action == "assign" || in.Action == "unassign") {
		defs, err = st.directoryWithBots(ctx, defs)
		if err != nil {
			workspaceError(w, 503, "Could not load bots.")
			return
		}
	}
	i := slices.IndexFunc(defs, func(v extensionView) bool { return v.ID == in.ID })
	if i < 0 || !defs[i].allows(workspaceScope(ctx).label) && !slices.Contains(editable, defs[i].Scope) {
		workspaceError(w, 404, "Capability unavailable.")
		return
	}
	v := defs[i]
	if in.Action == "assign" || in.Action == "unassign" {
		assigned := in.Action == "assign"
		if st.setup || v.Kind != "bot" || !v.allows(workspaceScope(ctx).label) || v.Inactive != "" || v.Blocked != "" || v.Target == "required" || v.Version != in.Version {
			workspaceError(w, 403, "This bot assignment is unavailable.")
			return
		}
		st.audit.Scope = "personal"
		if err := st.updateChoice(ctx, v.ID, func(c *botChoice) { c.Assigned = &assigned }); err != nil {
			workspaceError(w, 409, "Refresh your bots and try again.")
			return
		}
		s.extensionsChanged(ctx, "personal")
		w.WriteHeader(204)
		return
	}
	if !s.extensionWritable(v.Kind) {
		workspaceError(w, 403, "This capability type is locked.")
		return
	}
	st.audit.Scope = v.Scope
	if v.ProfileBacked {
		if !st.governable(v, editable) || v.Version != in.Version || st.governProfile(ctx, v, in) != nil {
			workspaceError(w, 409, "Check the current bot and its distribution. Use Bots to edit or publish a revision.")
			return
		}
		s.extensionsChanged(ctx, "account")
		w.WriteHeader(204)
		return
	}
	switch in.Action {
	case "suspend", "resume", "tool_policy", "revoke", "revoke_all":
		if !st.governable(v, editable) {
			workspaceError(w, 403, "Only the responsible admin can change this policy.")
			return
		}
		if in.Version != v.Version {
			workspaceError(w, 409, "Capability changed. Refresh first.")
			return
		}
		var err error
		if in.Action == "revoke" || in.Action == "revoke_all" {
			if v.Kind != "mcp" || !st.setup && v.CredentialScope == "installation" {
				workspaceError(w, 403, "Only the responsible admin can revoke this connection.")
				return
			}
			err = st.revoke(ctx, v, in)
		} else {
			err = st.govern(ctx, v, in)
		}
		if err != nil {
			workspaceError(w, 409, "Check the current policy and permitted tools. Refresh before retrying.")
			return
		}
		scope := "account"
		if st.setup {
			scope = "installation"
		}
		s.extensionsChanged(ctx, scope)
		w.WriteHeader(204)
		return
	}
	if in.Action == "retarget" {
		if !slices.Contains(editable, v.Scope) {
			workspaceError(w, 403, "Cannot change this scope.")
			return
		}
		if v.Kind == "mcp" && defaults.PersonalMode == "shared" && in.CredentialScope == "personal" {
			workspaceError(w, 403, "Setup requires a shared connection.")
			return
		}
		if v.Version != in.Version || v.Status == skillRecommended || v.Inactive != "" || !validCapabilityTarget(v.Kind, in.Target) || st.retarget(ctx, v, in) != nil {
			workspaceError(w, 409, "Refresh and check the latest capability settings.")
			return
		}
		s.extensionsChanged(ctx, v.Scope)
		w.WriteHeader(204)
		return
	}
	if in.Action == "delete" {
		if !slices.Contains(editable, v.Scope) || in.Version != v.Version {
			workspaceError(w, 403, "Cannot remove this capability.")
			return
		}
		if err := st.remove(ctx, v); err != nil {
			workspaceError(w, 409, "Could not remove capability.")
			return
		}
		s.extensionsChanged(ctx, v.Scope)
		if v.Status == skillRecommended {
			s.consoleChanged(ctx, "extension-reviews", workAccountID(ctx), "")
		}
		w.WriteHeader(204)
		return
	}
	if !v.canConnect(ctx, st, editable) {
		workspaceError(w, 403, "Only the designated credential owner can change this connection.")
		return
	}
	s.serveConnection(ctx, st, w, r, c, v, in)
}

func (s *graphjinService) serveConnection(ctx context.Context, st extensionStore, w http.ResponseWriter, r *http.Request, c *http.Client, v extensionView, in extensionCommand) {
	if v.Kind != "mcp" || st.key == "" || ((v.Blocked != "" || v.Inactive != "") && in.Action != "disconnect") {
		workspaceError(w, 403, "Connector unavailable.")
		return
	}
	g, err := st.grant(ctx, &v)
	if err != nil || v.Revision != in.Revision || v.Version != in.Version {
		workspaceError(w, 409, "Connection changed. Refresh and try again.")
		return
	}
	switch in.Action {
	case "check":
		if v.Revision == "" {
			workspaceError(w, 409, "Connect first.")
			return
		}
		started := time.Now()
		st.audit = nil
		probeErr := st.probe(ctx, c, &v, g)
		if st.observe(ctx, v, "check", "", started, probeErr) != nil {
			workspaceError(w, 503, "Could not record connection status.")
			return
		}
		s.extensionsChanged(ctx, v.CredentialScope)
		writeJSONStatus(w, 200, map[string]string{"status": healthOutcome(probeErr)})
		return
	case "authorize":
		if v.Auth != "oauth" {
			workspaceError(w, 400, "Choose an OAuth connector.")
			return
		}
		result, err := st.signIn(ctx, c, v, publicBaseURL(r))
		if err != nil {
			workspaceError(w, 400, "OAuth discovery or registration failed. Check the server and public client ID.")
			return
		}
		writeJSONStatus(w, 200, result)
		return
	case "connect", "exchange":
		switch {
		case in.Action == "exchange" && v.Auth == "oauth":
			g, err = st.exchange(ctx, c, v, in)
			if err != nil {
				workspaceError(w, 400, "Sign-in failed or expired. Start again.")
				return
			}
		case in.Action == "connect" && v.Auth == "bearer" && strings.TrimSpace(in.Token) != "" && !strings.ContainsAny(in.Token, "\r\n"):
			g = connectorGrant{Token: &oauth2.Token{AccessToken: in.Token}}
		case in.Action == "connect" && v.Auth == "none":
			g = connectorGrant{}
		default:
			workspaceError(w, 400, "Check your connector credentials.")
			return
		}
		client, tools, err := openConnector(ctx, c, v, g)
		if err != nil {
			workspaceError(w, 400, "Could not list MCP tools. Check the endpoint and credentials.")
			return
		}
		client.Close()
		if len(tools) == 0 {
			workspaceError(w, 400, "The server offered no supported tools for this access mode.")
			return
		}
		g.Catalog = tools
		g.Instance = taskRandomHex()
		if v.CredentialScope == "installation" {
			if p, ok, err := s.workspacePrincipal(ctx); err == nil && ok {
				g.Contact = p.key
			} else if s.workspaceDirectory == nil && s.accounts != nil {
				if local, ok := ctx.Value(localAccountKey{}).(string); ok {
					if person, err := s.accounts.current(ctx, local); err == nil && person != nil && person.InstanceID == localAccountInstance(ctx) {
						g.Contact = s.localPrincipal(person).key
					}
				}
			}
		} else if v.CredentialScope == "account" {
			g.Contact, _ = artifactUserID(ctx)
		}
	case "select":
		if v.Revision == "" || len(in.Tools) > 8 {
			workspaceError(w, 400, "Connect first and choose up to eight tools.")
			return
		}
		for i, name := range in.Tools {
			if !v.permitsTool(name) || !slices.Contains(v.Available, name) || slices.Contains(in.Tools[:i], name) {
				workspaceError(w, 400, "Choose available tools.")
				return
			}
		}
		g.Tools = in.Tools
	case "disconnect":
		if st.disconnect(ctx, v) != nil {
			workspaceError(w, 409, "Connection changed.")
			return
		}
		s.extensionsChanged(ctx, v.CredentialScope)
		w.WriteHeader(204)
		return
	default:
		workspaceError(w, 400, "Unknown connector action.")
		return
	}
	if !core.SourceAccessStillCurrent(ctx) || st.save(ctx, &v, g) != nil {
		workspaceError(w, 409, "Could not save access. Refresh and try again.")
		return
	}
	s.extensionsChanged(ctx, v.CredentialScope)
	w.WriteHeader(204)
}

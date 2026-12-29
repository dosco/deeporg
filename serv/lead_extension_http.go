package serv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"golang.org/x/oauth2"
)

type extensionCommand struct {
	LabelIDs       []string `json:"label_ids,omitempty"`
	AccessRevision string   `json:"access_revision,omitempty"`
	extensionDefinition
	Action       string   `json:"action" jsonschema:"enum=create,enum=retarget,enum=recommend,enum=withdraw,enum=publish,enum=decline,enum=delete,enum=connect,enum=authorize,enum=exchange,enum=select,enum=disconnect"`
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
	LabelOptions *skillTargetAccount `json:"label_options,omitempty"`
	Editable     []string            `json:"editable"`
	Extensions   []extensionView     `json:"extensions"`
	Reviews      []extensionView     `json:"reviews,omitempty"`
}

func (s *graphjinService) extensionScopes(ctx context.Context) []string {
	out := []string{"personal"}
	admin := s.installationAdmin(ctx)
	if m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok && (admin || m.Role == "admin") {
		out = append(out, "account")
	}
	if admin {
		out = append(out, "installation")
	}
	return out
}

// Managed skills must obey the same installation lock as library skills.
// Resolve the kind from storage for changes to an existing definition.
func (s *graphjinService) extensionWritable(kind string) bool {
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
		workspaceError(w, 403, "Extensions are unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	defs, err := st.definitions(ctx)
	if err != nil {
		workspaceError(w, 503, "Could not load extensions.")
		return
	}
	editable := s.extensionScopes(ctx)
	if st.setup {
		editable = []string{"installation"}
	}
	dir := extensionDirectory{Editable: editable, Extensions: defs}
	if r.Method == "GET" && slices.Contains(editable, "account") && s.workspaceDirectory != nil {
		m := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		targets, e := st.directory.skillTargets(ctx, m.ID, false)
		if e != nil || len(targets) != 1 {
			workspaceError(w, 503, "Could not load access labels.")
			return
		}
		dir.LabelOptions = &targets[0]
		dir.Reviews, err = st.reviews(ctx, s.workspaceDirectory)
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
			if v.Restricted && !manager {
				continue
			}
			if v.Kind == "mcp" {
				v.ConnectionLocked = !v.canConnect(ctx, st, editable)
				if !v.ConnectionLocked || !st.setup && !v.Restricted {
					if _, err := st.grant(ctx, &v); err != nil {
						workspaceError(w, 503, "Could not load connector access.")
						return
					}
					v.Connected = v.Revision != "" && len(v.Tools) > 0
					if v.ConnectionLocked {
						v.Revision = ""
						v.Available = nil
						v.Tools = nil
					}
				}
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
	action := systemActionUpdate
	switch in.Action {
	case "create", "authorize", "connect", "exchange":
		action = systemActionInsert
	case "delete", "disconnect":
		action = systemActionDelete
	}
	if !s.nativeSystemRootAccess(ctx, artifactsRootTable, action) {
		workspaceError(w, 403, "Extension changes are unavailable.")
		return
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
		if !slices.Contains(editable, in.Scope) || !s.extensionWritable(in.Kind) {
			workspaceError(w, 403, "Cannot add an extension in this scope.")
			return
		}
		in.Name = strings.Join(strings.Fields(in.Name), " ")
		if !slices.Contains(extensionTargets, in.Target) {
			workspaceError(w, 409, "Choose where this extension is available.")
			return
		}
		switch in.Kind {
		case "skill":
			in.Description = strings.TrimSpace(in.Description)
			in.Content = strings.TrimSpace(in.Content)
			if validateSkillText(in.Name, in.Description, in.Content) != nil || in.URL+in.Auth+in.ClientID+in.Scopes != "" {
				workspaceError(w, 400, "Enter a skill name, description and instructions.")
				return
			}
		case "mcp":
			u, e := url.Parse(in.URL)
			if st.key == "" || in.Name == "" || len(in.Name) > 80 || in.Content+in.Description != "" || e != nil || !connectorURL(in.URL) || u.RawQuery != "" || len(in.ClientID) > 512 || len(in.Scopes) > 512 || !slices.Contains([]string{"none", "bearer", "oauth"}, in.Auth) || in.Auth != "oauth" && (in.ClientID != "" || in.Scopes != "") {
				workspaceError(w, 400, "Use a name, a public HTTPS endpoint without credentials or query parameters, a supported sign-in method and a configured store key.")
				return
			}
		default:
			workspaceError(w, 400, "Unknown extension kind.")
			return
		}
		id, err := st.create(ctx, in)
		if err == errSkillAudience {
			workspaceError(w, 400, "Check the credential owner and access labels.")
			return
		}
		if err == errSkillChanged {
			workspaceError(w, 409, "Check your access and choose a unique name and endpoint. Each level can have up to 64 extensions.")
			return
		}
		if err != nil {
			workspaceError(w, 503, "Could not save the extension.")
			return
		}
		s.extensionsChanged(ctx, in.Scope)
		writeJSONStatus(w, 201, map[string]string{"id": id})
		return
	}
	i := slices.IndexFunc(defs, func(v extensionView) bool { return v.ID == in.ID })
	if i < 0 || !defs[i].allows(workspaceScope(ctx).label) && !slices.Contains(editable, defs[i].Scope) {
		workspaceError(w, 404, "Extension unavailable.")
		return
	}
	v := defs[i]
	if !s.extensionWritable(v.Kind) {
		workspaceError(w, 403, "This extension type is locked.")
		return
	}
	if in.Action == "retarget" {
		if !slices.Contains(editable, v.Scope) {
			workspaceError(w, 403, "Cannot change this scope.")
			return
		}
		if v.Version != in.Version || v.Status == skillRecommended || v.Inactive != "" || !slices.Contains(extensionTargets, in.Target) || st.retarget(ctx, v, in) != nil {
			workspaceError(w, 409, "Refresh and check the latest extension settings.")
			return
		}
		s.extensionsChanged(ctx, v.Scope)
		w.WriteHeader(204)
		return
	}
	if in.Action == "delete" {
		if !slices.Contains(editable, v.Scope) || in.Version != v.Version {
			workspaceError(w, 403, "Cannot remove this extension.")
			return
		}
		if err := st.remove(ctx, v); err != nil {
			workspaceError(w, 409, "Could not remove extension.")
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
	if v.Kind != "mcp" || st.key == "" || (v.Inactive != "" && in.Action != "disconnect") {
		workspaceError(w, 403, "Connector unavailable.")
		return
	}
	g, err := st.grant(ctx, &v)
	if err != nil || v.Revision != in.Revision || v.Version != in.Version {
		workspaceError(w, 409, "Connection changed. Refresh and try again.")
		return
	}
	switch in.Action {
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
			workspaceError(w, 400, "The server offered no supported tools marked read-only.")
			return
		}
		g.Catalog = tools
	case "select":
		if v.Revision == "" || len(in.Tools) > 8 {
			workspaceError(w, 400, "Connect first and choose up to eight tools.")
			return
		}
		for i, name := range in.Tools {
			if !slices.Contains(v.Available, name) || slices.Contains(in.Tools[:i], name) {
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

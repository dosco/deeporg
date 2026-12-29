package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	compatserver "github.com/dosco/graphjin/serv/v4/internal/mcpcompat/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

type extensionTransportFunc func(*http.Request) (*http.Response, error)

func (f extensionTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func extensionResponse(r *http.Request, body string) *http.Response {
	return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestLeadExtensionScopes(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) { c.storeSealKey = "local-tests" })
	s.workspaceDirectory = nil
	admin := contextWithUserRole(approvalUserCtx("admin"), "admin")
	member := func(account, mid int64) context.Context {
		return context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: mid, Role: "admin"})
	}
	a, b, other := member(1, 2), member(1, 3), member(2, 4)
	cmd := func(ctx context.Context, scope, target, content string, want int) string {
		t.Helper()
		path := routeAgentProfiles + "/extensions"
		if scope == "installation" {
			path = setupExtensions
		}
		r := httptest.NewRequest("POST", path, strings.NewReader(fmt.Sprintf(`{"action":"create","kind":"skill","scope":%q,"target":%q,"name":"Triage","description":"Prioritize requests","content":%q}`, scope, target, content)))
		w := httptest.NewRecorder()
		s.serveExtensions(ctx, w, r, connectorHTTP)
		if w.Code != want {
			t.Fatalf("got %d want %d %s", w.Code, want, w.Body)
		}
		var out map[string]string
		json.Unmarshal(w.Body.Bytes(), &out)
		return out["id"]
	}
	id := cmd(a, "personal", "selected", "mine", 201)
	check := func(ctx context.Context, p *gjagent.ProfileInstructions, want string) {
		t.Helper()
		l := &gjagent.Lead{Store: s.leadStore()}
		req := gjagent.Request{Profile: p}
		if err := (leadRunner{service: s}).attachExtensions(ctx, l, &req); err != nil {
			t.Fatal(err)
		}
		docs, err := l.Store.Skills(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, d := range docs {
			got += d.Content
		}
		if got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	pinned := &gjagent.ProfileInstructions{ExtensionIDs: []string{id}}
	check(a, nil, "")
	check(a, pinned, "mine")
	check(b, pinned, "")
	cmd(b, "account", "custom", "account", 201)
	check(a, nil, "")
	check(a, pinned, "account")
	check(other, pinned, "")
	cmd(a, "installation", "all", "forged", 403)
	cmd(admin, "installation", "default", "setup", 201)
	check(a, pinned, "")
	check(other, nil, "setup")
	changeSkill := func(action string) {
		t.Helper()
		st, err := s.extensionStore(b)
		if err != nil {
			t.Fatal(err)
		}
		defs, err := st.definitions(b)
		if err != nil {
			t.Fatal(err)
		}
		v := defs[0]
		body, _ := json.Marshal(extensionCommand{Action: action, ID: v.ID, Version: v.Version, RuleVersion: v.Rule.Version})
		w := httptest.NewRecorder()
		s.serveExtensions(b, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(string(body))), connectorHTTP)
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body)
		}
	}
	changeSkill("suspend")
	check(a, nil, "")
	check(a, pinned, "")
	check(other, nil, "setup")
	changeSkill("resume")
	check(a, nil, "setup")
	cmd(b, "personal", "custom", "mine", 409)
	cmd(withAgentCaller(a), "personal", "custom", "agent", 403)
	s.conf().Core.Artifacts.Locked = []string{artifactKindSkill}
	cmd(admin, "installation", "default", "locked", 403)
	check(other, nil, "setup")
}

func TestLeadConnectorGrantAndAx(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) { c.storeSealKey = "local-tests" })
	s.workspaceDirectory = nil
	ctx = context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 3, MembershipID: 4, Role: "admin"})
	st, err := s.extensionStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	readOnly := true
	c := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://docs.example/mcp" || r.Header.Get("Authorization") != "Bearer my-test-token" {
			t.Fatal("wrong destination or credentials")
		}
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Fatal(err)
		}
		var result string
		switch m["method"] {
		case "server/discover":
			return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"error":{"code":-32601,"message":"unknown"}}`, m["id"])), nil
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"local","version":"1"}}`
		case "notifications/initialized":
			return extensionResponse(r, ""), nil
		case "tools/list":
			result = fmt.Sprintf(`{"tools":[{"name":"lookup","description":"Find a page","inputSchema":{"type":"object","properties":{"term":{"type":"string"}}},"annotations":{"readOnlyHint":%t}},{"name":"remove","inputSchema":{"type":"object"}}]}`, readOnly)
		case "tools/call":
			calls++
			if m["params"].(map[string]any)["name"] != "lookup" {
				t.Fatal(m)
			}
			result = `{"content":[{"type":"text","text":"A real connector result"}]}`
		default:
			t.Fatal(m)
		}
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":%s}`, m["id"], result)
		if m["method"] == "tools/call" {
			res := extensionResponse(r, "data: {\"method\":\"ping\"}\n\ndata: "+body+"\n\n")
			res.Header.Set("Content-Type", "text/event-stream")
			return res, nil
		}
		return extensionResponse(r, body), nil
	})}
	command := func(cmd extensionCommand, want int) string {
		t.Helper()
		raw, _ := json.Marshal(cmd)
		w := httptest.NewRecorder()
		s.serveExtensions(ctx, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(string(raw))), c)
		if w.Code != want {
			t.Fatalf("action %s: %d %s", cmd.Action, w.Code, w.Body)
		}
		return w.Body.String()
	}
	command(extensionCommand{Action: "create", Scope: "account", extensionDefinition: extensionDefinition{Name: "Docs", Kind: "mcp", Auth: "bearer", URL: "https://docs.example/mcp", Target: "all"}}, 201)
	defs, err := st.definitions(ctx)
	if err != nil || len(defs) != 1 {
		t.Fatal(err, defs)
	}
	v := defs[0]
	command(extensionCommand{Action: "create", Scope: "personal", extensionDefinition: extensionDefinition{
		Name: "Different name", Kind: "mcp", Auth: "none", URL: "https://DOCS.example:443/mcp/", Target: "default",
	}}, 409)
	command(extensionCommand{Action: "connect", ID: v.ID, Version: v.Version, Token: "my-test-token"}, 204)
	if _, err := st.grant(ctx, &v); err != nil || len(v.Available) != 1 || v.Available[0] != "lookup" {
		t.Fatal(err, v)
	}
	command(extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"remove"}}, 400)
	command(extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"lookup"}}, 204)
	g, err := st.grant(ctx, &v)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(v)
	if strings.Contains(string(encoded), "my-test-token") {
		t.Fatal("token exposed")
	}
	other := context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 3, MembershipID: 5})
	st2, _ := s.extensionStore(other)
	otherView := defs[0]
	if g2, err := st2.grant(other, &otherView); err != nil || g2.Token != nil || otherView.Revision != "" {
		t.Fatal("inherited old connection")
	}
	testCtx := botTestContext(ctx, map[string]any{"owner_id": "4"})
	attached := func(run context.Context, profile *gjagent.ProfileInstructions, want int) {
		t.Helper()
		lead := &gjagent.Lead{Store: s.leadStore()}
		if err := (leadRunner{service: s}).attachExtensions(run, lead, &gjagent.Request{Profile: profile}); err != nil || len(lead.Connectors) != want {
			t.Fatalf("attached %d want %d: %v", len(lead.Connectors), want, err)
		}
	}
	chat := func(owner context.Context, spec threadSpec) context.Context {
		t.Helper()
		thread, err := s.createThread(owner, spec)
		if err != nil {
			t.Fatal(err)
		}
		run := withAgentCaller(withRunThread(ctx, stringMapValue(thread, "id"), "run_1"))
		attached(run, nil, 0) // e.g. incoming MCP using an existing web thread
		return context.WithValue(run, connectorAccessKey{}, connectorWebChat)
	}
	attached(chat(ctx, threadSpec{}), nil, 1)
	attached(chat(other, threadSpec{}), nil, 0)
	attached(chat(ctx, threadSpec{Channel: "routine"}), nil, 0)
	attached(testCtx, nil, 1)
	attached(testCtx, &gjagent.ProfileInstructions{}, 1)
	attached(withRunOrigin(testCtx, runOrigin{Origin: approvalOriginRoutine}), nil, 0)
	attached(ctx, nil, 0)
	attached(botTestContext(other, map[string]any{"owner_id": "5"}), nil, 0)
	attached(botTestContext(ctx, map[string]any{"owner_id": "5", "tier": annotationTierObserved, "status": skillRecommended}), &gjagent.ProfileInstructions{}, 0)
	attached(botTestContext(ctx, map[string]any{"owner_id": "5", "tier": annotationTierApproved}), &gjagent.ProfileInstructions{}, 1)
	tools := st.tools(c, v, g)
	if len(tools) != 1 {
		t.Fatal(len(tools))
	}
	call := func() (any, error) { return tools[0].Call(ctx, map[string]any{"term": "April"}) }
	if val, err := call(); err != nil || val != "A real connector result" || calls != 1 {
		t.Fatal(val, err, calls)
	}
	readOnly = false
	if _, err := call(); err == nil || calls != 1 {
		t.Fatal("changed tool ran")
	}
	command(extensionCommand{Action: "disconnect", ID: v.ID, Version: v.Version, Revision: v.Revision}, 204)
	if _, err := call(); err == nil || calls != 1 {
		t.Fatal("retired grant ran")
	}
	readOnly = true
	command(extensionCommand{Action: "connect", ID: v.ID, Version: v.Version, Token: "my-test-token"}, 204)
	retarget := extensionCommand{Action: "retarget", ID: v.ID, Version: v.Version, extensionDefinition: extensionDefinition{Target: "selected"}}
	command(retarget, 204)
	command(retarget, 409)
	defs, err = st.definitions(ctx)
	if err != nil || defs[0].Target != "selected" {
		t.Fatal(defs, err)
	}
	v = defs[0]
	if _, err := st.grant(ctx, &v); err != nil || v.Revision != "" {
		t.Fatal("retarget preserved old consent")
	}
	command(extensionCommand{Action: "connect", ID: v.ID, Version: v.Version, Token: "my-test-token"}, 204)
	if _, err := st.grant(ctx, &v); err != nil {
		t.Fatal(err)
	}
	command(extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"lookup"}}, 204)
	attached(testCtx, nil, 0)
	attached(testCtx, &gjagent.ProfileInstructions{}, 0)
	attached(testCtx, &gjagent.ProfileInstructions{ExtensionIDs: []string{v.ID}}, 1)
	cp := newArtifactControlPlane(s)
	row, err := cp.upsertAgentProfile(ctx, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Research", "extension_ids": []string{v.ID}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := s.resolveThreadBot(ctx, map[string]any{"profile": row["id"]})
	if err != nil || resolved == nil || len(resolved.ExtensionIDs) != 1 || resolved.ExtensionIDs[0] != v.ID {
		t.Fatalf("profile: %+v, %v", resolved, err)
	}
	botChat := chat(ctx, threadSpec{Profile: stringMapValue(row, "id")})
	attached(botChat, resolved, 1)
	attached(botChat, nil, 0)
	command(extensionCommand{Action: "delete", ID: v.ID, Version: v.Version}, 204)
	t.Run("shared credential ownership", func(t *testing.T) {
		setup := contextWithUserRole(approvalUserCtx("installer"), "admin")
		member := context.WithValue(contextWithUserRole(ctx, "user"), workspaceContextKey{}, workspaceMembership{ID: 3, MembershipID: 5, Role: "user"})
		foreign := context.WithValue(member, workspaceContextKey{}, workspaceMembership{ID: 8, MembershipID: 6, Role: "user"})
		run := func(actor context.Context, in *extensionCommand, want int) extensionView {
			t.Helper()
			path := routeAgentProfiles + "/extensions"
			if actor == setup {
				path = setupExtensions
			}
			method := "GET"
			if in != nil {
				method = "POST"
			}
			raw, _ := json.Marshal(in)
			w := httptest.NewRecorder()
			s.serveExtensions(actor, w, httptest.NewRequest(method, path, strings.NewReader(string(raw))), c)
			if w.Code != want || strings.Contains(w.Body.String(), "my-test-token") {
				t.Fatalf("action %v: %d %s", in, w.Code, w.Body)
			}
			if in != nil {
				return extensionView{}
			}
			var dir extensionDirectory
			if json.Unmarshal(w.Body.Bytes(), &dir) != nil {
				t.Fatal(w.Body)
			}
			dir.Extensions = slices.DeleteFunc(dir.Extensions, func(v extensionView) bool { return v.Kind != "mcp" })
			if len(dir.Extensions) != 1 {
				t.Fatal(w.Body)
			}
			return dir.Extensions[0]
		}
		def := extensionDefinition{Name: "Docs", Kind: "mcp", Auth: "bearer", URL: "https://docs.example/mcp", Target: "all", CredentialScope: "installation"}
		run(ctx, &extensionCommand{Action: "create", Scope: "account", extensionDefinition: def}, 400)
		run(setup, &extensionCommand{Action: "create", Scope: "installation", extensionDefinition: def}, 201)
		for _, mode := range []string{"installation", "account", "personal"} {
			owner := setup
			if mode == "account" {
				owner = ctx
			}
			if mode == "personal" {
				owner = member
			}
			v := run(owner, nil, 200)
			if v.Connected || v.ConnectionLocked || v.Revision != "" {
				t.Fatal("expected fresh connection", v)
			}
			run(owner, &extensionCommand{Action: "connect", ID: v.ID, Version: v.Version, Token: "my-test-token"}, 204)
			v = run(owner, nil, 200)
			run(owner, &extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"lookup"}}, 204)
			v = run(owner, nil, 200)
			if !v.Connected || v.Revision == "" {
				t.Fatal(v)
			}
			peer := run(member, nil, 200)
			if !peer.Connected || run(foreign, nil, 200).Connected != (mode == "installation") {
				t.Fatal("wrong credential boundary", mode)
			}
			if mode == "personal" {
				if run(ctx, nil, 200).Connected {
					t.Fatal("private grant exposed")
				}
				break
			}
			if !peer.ConnectionLocked || peer.Revision != "" || len(peer.Tools)+len(peer.Available) > 0 {
				t.Fatal("shared management data leaked", peer)
			}
			for _, action := range []string{"authorize", "exchange", "connect", "select", "disconnect"} {
				run(member, &extensionCommand{Action: action, ID: v.ID, Version: v.Version, Revision: v.Revision}, 403)
			}
			if mode == "installation" {
				run(ctx, &extensionCommand{Action: "disconnect", ID: v.ID, Version: v.Version, Revision: v.Revision}, 403)
			}
			ms, _ := s.extensionStore(member)
			g, err := ms.grant(member, &peer)
			if err != nil || len(g.Tools) != 1 {
				t.Fatal(err)
			}
			tool := ms.tools(c, peer, g)[0]
			if _, err := tool.Call(member, map[string]any{"term": "April"}); err != nil {
				t.Fatal(err)
			}
			next := "account"
			if mode == "account" {
				next = "personal"
			}
			run(setup, &extensionCommand{Action: "retarget", ID: v.ID, Version: v.Version, extensionDefinition: extensionDefinition{Target: "all", CredentialScope: next}}, 204)
			if _, err := tool.Call(member, nil); err == nil {
				t.Fatal("old tool survived owner change")
			}
		}
	})
}

func TestConnectorOAuth(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) { c.storeSealKey = "local-tests" })
	s.workspaceDirectory = nil
	ctx = context.WithValue(ctx, workspaceContextKey{}, workspaceMembership{ID: 6, MembershipID: 7})
	st, err := s.extensionStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.serveExtensions(ctx, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(
		`{"action":"create","kind":"mcp","auth":"oauth","url":"https://docs.example/mcp","name":"Docs","scope":"personal","target":"all"}`)), connectorHTTP)
	defs, err := st.definitions(ctx)
	if w.Code != 201 || err != nil || len(defs) != 1 {
		t.Fatal(w.Code, err)
	}
	v := defs[0]
	var challenge string
	c := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/mcp":
			body = "{}"
		case "/.well-known/oauth-protected-resource/mcp":
			body = `{"resource":"https://docs.example/mcp","authorization_servers":["https://auth.example"]}`
		case "/.well-known/oauth-authorization-server":
			body = `{"issuer":"https://auth.example","authorization_endpoint":"https://auth.example/signin","token_endpoint":"https://auth.example/token","registration_endpoint":"https://auth.example/register","response_types_supported":["code"],"code_challenge_methods_supported":["S256"],"authorization_response_iss_parameter_supported":true}`
		case "/register":
			body = `{"client_id":"public","redirect_uris":["https://console.example/user/bots"],"token_endpoint_auth_method":"none"}`
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("grant_type") == "authorization_code" {
				if oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier")) != challenge || r.Form.Get("resource") != v.URL {
					t.Fatal("missing binding")
				}
				body = `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`
			} else if r.Form.Get("grant_type") == "refresh_token" && r.Form.Get("refresh_token") == "refresh" {
				body = `{"access_token":"renewed","token_type":"Bearer","expires_in":3600}`
			} else {
				t.Fatal("unexpected grant")
			}
		default:
			t.Fatal(r.URL)
		}
		res := extensionResponse(r, body)
		if r.URL.Path == "/register" {
			res.StatusCode = 201
		}
		return res, nil
	})}
	setup := st
	setup.setup = true
	global := v
	global.ClientID = "setup-client"
	global.Scope, global.CredentialScope = "installation", "installation"
	start, err := setup.signIn(ctx, c, global, "https://console.example")
	redirect, _ := url.Parse(start.Authorize)
	if err != nil || redirect.Query().Get("redirect_uri") != "https://console.example/admin/setup" {
		t.Fatal("setup redirect", err)
	}
	reply, err := st.signIn(ctx, c, v, "https://console.example")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(reply.Authorize)
	challenge = u.Query().Get("code_challenge")
	if challenge == "" || u.Query().Get("resource") != v.URL || u.Query().Get("state") != reply.State {
		t.Fatal(u)
	}
	in := extensionCommand{State: reply.State, Continuation: reply.Continuation, Issuer: "https://auth.example", Code: "code"}
	other := st
	other.owner = "other"
	if _, err := other.exchange(ctx, c, v, in); err == nil {
		t.Fatal("foreign state")
	}
	changed := v
	changed.Version = "retargeted"
	if _, err := st.exchange(ctx, c, changed, in); err == nil {
		t.Fatal("accepted callback after definition changed")
	}
	changed = v
	changed.policyVersion = "revoked"
	if _, err := st.exchange(ctx, c, changed, in); err == nil {
		t.Fatal("accepted callback after policy change or bulk revocation")
	}
	changed = v
	changed.Revision = "different-grant"
	if _, err := st.exchange(ctx, c, changed, in); err == nil {
		t.Fatal("accepted callback after credentials changed")
	}
	bad := in
	bad.Issuer = ""
	if _, err := st.exchange(ctx, c, v, bad); err == nil {
		t.Fatal("missing issuer")
	}
	g, err := st.exchange(ctx, c, v, in)
	if err != nil || g.Token.AccessToken != "access" || g.Token.Expiry.Before(time.Now()) {
		t.Fatal(err)
	}
	g.Token.Expiry = time.Now().Add(-time.Minute)
	if err := st.save(ctx, &v, g); err != nil {
		t.Fatal(err)
	}
	stale := v
	stored, err := st.grant(ctx, &v)
	if err != nil {
		t.Fatal(err)
	}
	for status, want := range map[int]string{0: "unavailable", 401: "sign_in", 429: "unavailable", 503: "unavailable", 504: "timeout"} {
		offline := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
			if status == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			res := extensionResponse(r, `{"error":"provider_error"}`)
			res.StatusCode = status
			return res, nil
		})}
		if got := healthOutcome(st.refresh(ctx, offline, &v, &stored)); got != want {
			t.Fatalf("refresh status %d reported as %s, want %s", status, got, want)
		}
	}
	if err := st.refresh(ctx, c, &v, &stored); err != nil {
		t.Fatal(err)
	}
	fresh, err := st.grant(ctx, &v)
	if err != nil || fresh.Token.AccessToken != "renewed" || fresh.Token.RefreshToken != "refresh" || v.Revision == stale.Revision {
		t.Fatal("refresh did not rotate the saved access token", err)
	}
	if err := st.save(ctx, &stale, g); err == nil {
		t.Fatal("stale refresh overwrote a newer grant")
	}
	for _, raw := range []string{"http://example.org", "https://user:pass@docs.example", "https://127.0.0.1", "https://10.0.0.1/mcp", "https://[::1]"} {
		if connectorURL(raw) {
			t.Errorf("allowed %s", raw)
		}
	}
}

// Exercise complete MCP sessions with the SDK and DeepORG handlers, using
// a loopback TLS server only as the injected test transport's destination.
func TestConnectorResponseTimeout(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		c := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
			res := extensionResponse(r, "")
			res.Header.Set("Content-Type", contentType)
			res.Body = io.NopCloser(iotest.ErrReader(context.DeadlineExceeded))
			return res, nil
		})}
		v := extensionView{extensionDefinition: extensionDefinition{Auth: "none", URL: "https://docs.example/mcp"}}
		if _, _, err := openConnector(t.Context(), c, v, connectorGrant{}); healthOutcome(err) != "timeout" {
			t.Fatalf("%s timeout after headers: %v", contentType, err)
		}
	}
}

func TestLeadConnectorProtocol(t *testing.T) {
	for _, modern := range []bool{false, true} {
		t.Run(map[bool]string{false: "SDK", true: "DeepORG"}[modern], func(t *testing.T) {
			srv := compatserver.NewMCPServer("documentation", "test")
			type args struct {
				Term string `json:"term"`
			}
			mcp.AddTool(srv.SDK(), &mcp.Tool{Name: "lookup", Description: "Find a page", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
				func(_ context.Context, _ *mcp.CallToolRequest, in args) (*mcp.CallToolResult, any, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Found " + in.Term}}}, nil, nil
				})
			var handler http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv.SDK() }, nil)
			if modern {
				handler = compatserver.NewDualStreamableHTTPServer(srv)
			}
			server := httptest.NewTLSServer(handler)
			defer server.Close()
			tr := server.Client().Transport
			released := map[string]bool{}
			c := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
				req := r.Clone(r.Context())
				req.URL.Host = server.Listener.Addr().String()
				req.Host = req.URL.Host
				resp, err := tr.RoundTrip(req)
				if err == nil && r.Method == http.MethodDelete {
					id := r.Header.Get("Mcp-Session-Id")
					if id == "" || released[id] || resp.StatusCode >= 300 {
						t.Errorf("unexpected session cleanup: %d", resp.StatusCode)
					}
					released[id] = true
				}
				return resp, err
			})}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			v := extensionView{extensionDefinition: extensionDefinition{Auth: "none", URL: "https://docs.example/mcp"}}
			client, tools, err := openConnector(ctx, c, v, connectorGrant{})
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			if (client.GetEra() == "modern") != modern {
				t.Fatalf("negotiated %s", client.GetEra())
			}
			if len(tools) != 1 || tools[0].Name != "lookup" {
				t.Fatal(tools)
			}
			g := connectorGrant{Catalog: tools, Tools: []string{"lookup"}}
			raw, err := json.Marshal(g)
			if err != nil || json.Unmarshal(raw, &g) != nil {
				t.Fatal("catalog roundtrip")
			}
			got, err := callConnector(ctx, c, v, g, g.Catalog[0], map[string]any{"term": "April"}, func() bool { return true })
			if err != nil || got != "Found April" {
				t.Fatal(got, err)
			}
			if modern && len(released) != 0 || !modern && len(released) != 2 {
				t.Fatalf("released %d server sessions", len(released))
			}
		})
	}
}

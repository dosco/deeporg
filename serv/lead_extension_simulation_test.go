package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// Only the model and external provider are simulated. Authorization, discovery,
// storage, the account routes, thread execution and the Ax MCP client are real.
func simulateLeadConnector(t *testing.T, s *graphjinService, ctx context.Context, account, other, revision string,
	post func(string, string, string, string, any, int) *httptest.ResponseRecorder) {
	const endpoint = "https://tickets.example/mcp"
	const providerToken = "test-provider-token-private"
	const result = "Ticket service reports 137 pending cases."
	const instruction = "Consult the incident queue before preparing the handoff."
	var requests, calls atomic.Int32
	var unauthorized atomic.Bool
	sdk := mcp.NewServer(&mcp.Implementation{Name: "tickets", Version: "1"}, nil)
	type lookup struct {
		Queue string `json:"queue"`
	}
	mcp.AddTool(sdk, &mcp.Tool{Name: "count_cases", Description: "Count pending tickets", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *mcp.CallToolRequest, in lookup) (*mcp.CallToolResult, any, error) {
			if in.Queue != "incident" {
				t.Errorf("unexpected queue %q", in.Queue)
			}
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: result}}}, nil, nil
		})
	var writes atomic.Int32
	mcp.AddTool(sdk, &mcp.Tool{Name: "update_case", Description: "Update the queue for a ticket"},
		func(_ context.Context, _ *mcp.CallToolRequest, in lookup) (*mcp.CallToolResult, any, error) {
			if in.Queue != "incident" {
				t.Errorf("unexpected write %q", in.Queue)
			}
			writes.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Ticket updated."}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return sdk }, nil)
	var challenge atomic.Value
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		requests.Add(1)
		switch r.URL.Path {
		case "/mcp":
			if unauthorized.Load() || r.Header.Get("Authorization") != "Bearer "+providerToken {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://tickets.example/.well-known/oauth-protected-resource/mcp"`)
				w.WriteHeader(401)
				return
			}
			handler.ServeHTTP(w, r)
		case "/.well-known/oauth-protected-resource/mcp":
			fmt.Fprint(w, `{"resource":"https://tickets.example/mcp","authorization_servers":["https://auth.example"]}`)
		case "/.well-known/oauth-authorization-server":
			fmt.Fprint(w, `{"issuer":"https://auth.example","authorization_endpoint":"https://auth.example/login","token_endpoint":"https://auth.example/token","response_types_supported":["code"],"code_challenge_methods_supported":["S256"],"authorization_response_iss_parameter_supported":true}`)
		case "/login":
			q := r.URL.Query()
			if q.Get("resource") != endpoint || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
				t.Error("invalid authorization request")
				w.WriteHeader(400)
				return
			}
			challenge.Store(q.Get("code_challenge"))
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {"sim-code"}, "state": {q.Get("state")}, "iss": {"https://auth.example"}}.Encode(), 302)
		case "/token":
			if r.FormValue("code") != "sim-code" || r.FormValue("resource") != endpoint || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge.Load() {
				t.Error("invalid code exchange")
				w.WriteHeader(400)
				return
			}
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, providerToken)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	prior, modelFactory := connectorHTTP, s.agentClientFactory
	defer func() { connectorHTTP = prior; s.agentClientFactory = modelFactory }()
	// Remap only the two test hostnames. Keep the production dial policy intact.
	connectorHTTP = &http.Client{CheckRedirect: prior.CheckRedirect, Timeout: prior.Timeout, Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "auth.example" && r.URL.Host != "tickets.example" {
			return nil, errConnector
		}
		req := r.Clone(r.Context())
		req.URL.Host = server.Listener.Addr().String()
		req.Host = req.URL.Host
		return server.Client().Transport.RoundTrip(req)
	})}
	const path = "agent/profiles/extensions"
	const admin = "account-admin"
	const installer = "installer"
	route := func(user string) string {
		if user == installer {
			return setupExtensions
		}
		return path
	}
	const member = "labeled-member"
	send := func(user string, in extensionCommand, status int) *httptest.ResponseRecorder {
		t.Helper()
		return post(user, account, route(user), "POST", in, status)
	}
	list := func(user string) extensionDirectory {
		t.Helper()
		w := post(user, account, route(user), "GET", nil, 200)
		var d extensionDirectory
		if json.Unmarshal(w.Body.Bytes(), &d) != nil || strings.Contains(w.Body.String(), providerToken) {
			t.Fatal("invalid directory")
		}
		return d
	}
	send(member, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: extensionDefinition{Kind: "mcp", Name: "Incident queue", Target: "selected", Auth: "oauth", URL: endpoint, ClientID: "public"}}, 201)
	v := list(member).Extensions[0]
	send(member, extensionCommand{Action: "recommend", ID: v.ID, Version: v.Version}, 204)
	proposal := list(admin).Reviews[0]
	send(admin, extensionCommand{Action: "publish", ID: proposal.ID, Version: proposal.Version, Limited: true, Tools: []string{"count_cases", "update_case"}, LabelIDs: []string{"ops"}, AccessRevision: revision, extensionDefinition: extensionDefinition{Audience: "labels", CredentialScope: "account", WriteMode: "approval"}}, 204)
	v = list(admin).Extensions[0]
	if v.Rule == nil || !v.Rule.Limited || !slices.Equal(v.Rule.Allowed, []string{"count_cases", "update_case"}) {
		t.Fatal("approval lost the tool limit")
	}
	if !v.Restricted || v.ConnectionLocked || len(list("member").Extensions) != 0 {
		t.Fatal("wrong management or label boundary")
	}
	connect := func(user string, v extensionView) extensionView {
		t.Helper()
		auth := extensionCommand{Action: "authorize", ID: v.ID, Version: v.Version}
		var start connectorSignIn
		if err := json.Unmarshal(send(user, auth, 200).Body.Bytes(), &start); err != nil {
			t.Fatal(err)
		}
		redirect, err := connectorHTTP.Get(start.Authorize)
		if err != nil {
			t.Fatal(err)
		}
		redirect.Body.Close()
		callback, err := redirect.Location()
		if err != nil {
			t.Fatal(err)
		}
		expected := "https://example.com/user/bots"
		if user == installer {
			expected = "https://example.com/admin/setup"
		}
		if callback.Scheme+"://"+callback.Host+callback.Path != expected {
			t.Fatal("wrong OAuth callback")
		}
		q := callback.Query()
		auth.Action, auth.State, auth.Continuation, auth.Issuer, auth.Code = "exchange", q.Get("state"), start.Continuation, q.Get("iss"), q.Get("code")
		send(user, auth, 204)
		get := func() extensionView {
			for _, x := range list(user).Extensions {
				if x.ID == v.ID {
					return x
				}
			}
			t.Fatal("connector disappeared")
			return extensionView{}
		}
		v = get()
		send(user, extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"count_cases"}}, 204)
		return get()
	}
	send(member, extensionCommand{Action: "authorize", ID: v.ID, Version: v.Version}, 403)
	v = connect(admin, v)
	var probe map[string]string
	if json.Unmarshal(send(admin, extensionCommand{Action: "check", ID: v.ID, Version: v.Version, Revision: v.Revision}, 200).Body.Bytes(), &probe) != nil || probe["status"] != "healthy" {
		t.Fatal("manage-only admin could not check the connection", probe)
	}
	send(admin, extensionCommand{Action: "create", Scope: "account", LabelIDs: []string{"ops"}, AccessRevision: revision, extensionDefinition: extensionDefinition{Kind: "skill", Name: "Incident handoff", Description: "For the support shift", Content: instruction, Target: "selected", Audience: "labels"}}, 201)
	defs := list(member).Extensions
	i := slices.IndexFunc(defs, func(x extensionView) bool { return x.Kind == "skill" })
	if i < 0 {
		t.Fatal("missing skill")
	}
	skill := defs[i]
	raw, msg := skillGraphQL(t, s, ctx, `mutation ($input: json!) { gj_artifacts(insert: $input) { id } }`, map[string]any{"input": map[string]any{"kind": artifactKindAgentProfile, "name": "Shift handoff", "extension_ids": []string{skill.ID, v.ID}}})
	var bot struct{ ID string }
	if msg != "" || json.Unmarshal(raw, &bot) != nil || bot.ID == "" {
		t.Fatalf("bot creation: %s %s", msg, raw)
	}
	access := func(accountID, id string, connector extensionView, reason string) {
		t.Helper()
		w := post(member, accountID, "agent/profiles/"+id+"/access", "GET", nil, 200)
		var preview effectiveAccess
		if json.Unmarshal(w.Body.Bytes(), &preview) != nil || strings.Contains(w.Body.String(), providerToken) || strings.Contains(w.Body.String(), instruction) || strings.Contains(w.Body.String(), "count_cases") {
			t.Fatal("preview leaked private details")
		}
		if !slices.ContainsFunc(preview.Items, func(a accessItem) bool {
			return a.Name == connector.Name && a.CredentialScope == connector.CredentialScope &&
				a.Audience == connector.Audience && a.Reason == reason && (a.ToolCount == 1) == (reason == "")
		}) {
			t.Fatalf("unexpected preview: %+v", preview)
		}
	}
	beforePreview := requests.Load()
	if w := post(admin, account, "agent/profiles/default/access?chat=1", "GET", nil, 200); strings.Contains(w.Body.String(), v.Name) || strings.Contains(w.Body.String(), v.ID) {
		t.Fatal("chat exposed restricted connector to its administrator")
	}
	if w := post(member, account, "agent/profiles/"+bot.ID+"/access?chat=1", "GET", nil, 200); !strings.Contains(w.Body.String(), v.ID) || strings.Contains(w.Body.String(), providerToken) || strings.Contains(w.Body.String(), "count_cases") {
		t.Fatal("invalid chat preview")
	}
	access(account, "default", v, "custom_only")
	access(account, bot.ID, v, "")
	post(member, other, "agent/profiles/"+bot.ID+"/access", "GET", nil, 404)
	if w := post("member", account, "agent/profiles/default/access", "GET", nil, 200); strings.Contains(w.Body.String(), "Incident") {
		t.Fatal("restricted name exposed")
	}
	if requests.Load() != beforePreview || calls.Load() != 0 {
		t.Fatal("preview contacted the provider")
	}
	thread, err := s.createThread(ctx, threadSpec{Profile: bot.ID, Channel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	turn := func(connector extensionView, connected bool) {
		t.Helper()
		tool := "mcp_" + hashString(connector.ID)[:12] + "_0"
		expectedCalls := calls.Load()
		if connected {
			expectedCalls++
		}
		answer := "No live lookup."
		model := &leadModelClient{}
		if connected {
			answer = result
			model.responses = append(model.responses, leadCode("console.log(await "+tool+`({queue:"incident"}))`))
		}
		model.responses = append(model.responses, leadCode(`final("Prepared handoff")`), leadAnswers(answer))
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		w := post(member, account, "agent", "POST", map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": "How many incident cases are pending for my shift?"}, 200)
		var resp gjagent.Response
		prompts := strings.Join(model.requests, "\n")
		if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Answer != answer || !strings.Contains(prompts, instruction) || strings.Contains(prompts, tool) != connected || strings.Contains(prompts, providerToken) || (connected && !strings.Contains(prompts, result)) || calls.Load() != expectedCalls {
			t.Fatalf("connected=%v status=%s answer=%q skill=%v tool=%v evidence=%v calls=%d", connected, resp.Status, resp.Answer, strings.Contains(prompts, instruction), strings.Contains(prompts, tool), strings.Contains(prompts, result), calls.Load())
		}
		if connected && !slices.ContainsFunc(resp.CapabilityUsage, func(u gjagent.CapabilityUse) bool {
			return u.Kind == "mcp" && u.Name == connector.Name && u.Tool == "count_cases" && u.CredentialScope == connector.CredentialScope && u.Status == gjagent.StatusAnswered
		}) {
			t.Fatalf("missing connector usage %+v", resp.CapabilityUsage)
		}
	}
	turn(v, true)
	unauthorized.Store(true)
	model := &leadModelClient{responses: []ax.Value{leadCode("console.log(await mcp_" + hashString(v.ID)[:12] + "_0({queue:'incident'}))"), leadCode(`final("Unavailable")`), leadAnswers("Connection unavailable.")}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	fail := post(member, account, "agent", "POST", map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": "Check my incident queue."}, 200)
	var failed gjagent.Response
	if json.Unmarshal(fail.Body.Bytes(), &failed) != nil || failed.ConnectionRequest == nil || failed.ConnectionRequest.ID != v.ID || failed.ConnectionRequest.Bot != bot.ID {
		t.Errorf("missing recovery request %v", failed.ConnectionRequest)
	}
	unauthorized.Store(false)
	for _, who := range []string{admin, member} {
		body := post(who, account, "notifications", "GET", nil, 200).Body.String()
		if strings.Contains(body, "connector_issue") != (who == admin) || strings.Contains(body, providerToken) || strings.Contains(body, "Check my incident queue") || strings.Contains(body, "count_cases") {
			t.Errorf("invalid issue routing to %s: %s", who, body)
		}
	}
	// The account admin approved the definition. Only the eligible chat owner
	// can approve an actual call under that shared provider identity.
	index := slices.Index(v.Available, "update_case")
	if index < 0 {
		t.Fatal("write tool missing", v.Available)
	}
	send(admin, extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: v.Revision, Tools: []string{"count_cases", "update_case"}}, 204)
	for _, candidate := range list(admin).Extensions {
		if candidate.ID == v.ID {
			v = candidate
		}
	}
	if v.WriteCount != 1 {
		t.Fatal("write unavailable to connection owner")
	}
	tool := fmt.Sprintf("mcp_%s_%d", hashString(v.ID)[:12], index)
	model = &leadModelClient{responses: []ax.Value{
		leadCode("console.log(await " + tool + `({queue:"incident"}))`), leadCode(`final("Prepared update")`), leadAnswers("The update is awaiting approval."),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	wWrite := post(member, account, "agent", "POST", map[string]string{"thread_id": stringMapValue(thread, "id"), "instruction": "Update the ticket queue to incident."}, 200)
	var held gjagent.Response
	if json.Unmarshal(wWrite.Body.Bytes(), &held) != nil || held.Approval == nil || held.Status != gjagent.StatusNeedsApproval || held.Approval.Preview["connection"] != "account" || writes.Load() != 0 || strings.Contains(wWrite.Body.String(), providerToken) {
		t.Fatalf("expected a pending shared write, got %s %q, calls=%d", held.Status, held.Answer, writes.Load())
	}
	approvalPath := "agent/approvals/" + held.Approval.ID
	choice := map[string]string{"decision": "approve", "hash": held.Approval.Hash}
	post(admin, account, approvalPath, "POST", choice, 404)
	post(member, other, approvalPath, "POST", choice, 404)
	if writes.Load() != 0 {
		t.Fatal("unauthorized shared write")
	}
	decided := post(member, account, approvalPath, "POST", choice, 200)
	var receipt map[string]any
	if json.Unmarshal(decided.Body.Bytes(), &receipt) != nil || receipt["status"] != "executed" || writes.Load() != 1 {
		t.Fatal("shared write failed", decided.Body, writes.Load())
	}
	// A one-turn @mention can use this connector even though the thread's
	// primary bot cannot. Both identities must stay bound through approval.
	mentionThread, err := s.createThread(ctx, threadSpec{Channel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(mentionThread, "id")
	proposeMention := func() *gjagent.Approval {
		t.Helper()
		model = &leadModelClient{responses: []ax.Value{
			leadCode("console.log(await " + tool + `({queue:"incident"}))`), leadCode(`final("Prepared update")`), leadAnswers("The update is awaiting approval."),
		}}
		w := post(member, account, "agent", "POST", map[string]string{"thread_id": tid, "bot_id": bot.ID, "instruction": "Update the ticket queue to incident."}, 200)
		var reply gjagent.Response
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Approval == nil || reply.Status != gjagent.StatusNeedsApproval {
			t.Fatalf("mention proposal missing: %s", reply.Status)
		}
		return reply.Approval
	}
	mentioned := proposeMention()
	decision, err := s.decideApproval(ctx, mentioned.ID, "approve", mentioned.Hash)
	if err != nil || decision["status"] != "executed" || writes.Load() != 2 {
		t.Fatalf("mention approval failed: %v %v", decision, err)
	}
	stale := proposeMention()
	if _, err := s.updateThread(ctx, tid, map[string]any{"profile": bot.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(ctx, stale.ID, "approve", stale.Hash); err != errApprovalStale || writes.Load() != 2 {
		t.Fatalf("expected stale mention after switching thread bot, got %v", err)
	}
	if err := s.deleteThread(ctx, tid); err != nil {
		t.Fatal(err)
	}
	disconnect := extensionCommand{Action: "disconnect", ID: v.ID, Version: v.Version, Revision: v.Revision}
	send(member, disconnect, 403)
	send(admin, disconnect, 204)
	access(account, bot.ID, v, "waiting_admin")
	turn(v, false)

	// A setup definition for the same endpoint wins even with a new name.
	// Both memberships can use its shared grant. Switching to individual
	// sign-in must discard that grant, including for the same user in Finance.
	global := extensionDefinition{Name: "Company queue", Kind: "mcp", Auth: "oauth", URL: endpoint, ClientID: "public", Target: "all", CredentialScope: "installation"}
	send(installer, extensionCommand{Action: "create", Scope: "installation", extensionDefinition: global}, 201)
	org := connect(installer, list(installer).Extensions[0])
	access(account, bot.ID, v, "shadowed_installation")
	access(account, bot.ID, org, "")
	access(other, "default", org, "")
	turn(org, true)
	send(installer, extensionCommand{Action: "retarget", ID: org.ID, Version: org.Version, extensionDefinition: extensionDefinition{Target: "all", CredentialScope: "personal"}}, 204)
	org = list(member).Extensions[0]
	access(account, bot.ID, org, "connect")
	turn(org, false)
	org = connect(member, org)
	access(account, bot.ID, org, "")
	access(other, "default", org, "connect")
	turn(org, true)
	// An upgraded installation has existing grants without account metadata.
	// The account admin can still identify and revoke this membership's grant.
	st, err := s.extensionStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rev, sealed string
	if err := st.stmt(readConnectorGrant).Row(ctx, st.db, org.ID, st.owner).Scan(&rev, &sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := st.stmt(updateConnectorGrant).Exec(ctx, st.db, org.ID, st.owner, rev, rev, sealed, "", ""); err != nil {
		t.Fatal(err)
	}
	var page capabilityConnections
	resp := post(admin, account, path+"?view=connections&id="+org.ID, "GET", nil, 200)
	if json.Unmarshal(resp.Body.Bytes(), &page) != nil || len(page.Connections) != 1 || page.Connections[0].Account != account || page.Connections[0].Member == "" {
		t.Fatal("missing older grant", page)
	}
	send(admin, extensionCommand{Action: "revoke_all", ID: org.ID, Version: org.Version}, 204)
	access(account, bot.ID, org, "connect")
	send(installer, extensionCommand{Action: "delete", ID: org.ID, Version: org.Version}, 204)
	access(account, bot.ID, v, "waiting_admin")
	for _, item := range []extensionView{v, skill} {
		send(admin, extensionCommand{Action: "delete", ID: item.ID, Version: item.Version}, 204)
	}
	accessPath := "agent/profiles/" + bot.ID + "/access"
	w := post(member, account, accessPath, "GET", nil, 200)
	var missing effectiveAccess
	if json.Unmarshal(w.Body.Bytes(), &missing) != nil || !slices.Equal(missing.Items, []accessItem{{Reason: "missing_pin"}, {Reason: "missing_pin"}}) {
		t.Fatal("missing selections should only report the reason")
	}
	if err := s.deleteThread(ctx, stringMapValue(thread, "id")); err != nil {
		t.Fatal(err)
	}
	if _, msg := skillGraphQL(t, s, ctx, `mutation ($id: String!) { gj_artifacts(where: {id: {eq: $id}}, delete: true) { id } }`, map[string]any{"id": bot.ID}); msg != "" {
		t.Fatal(msg)
	}
}

package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCapabilityGovernance(t *testing.T) {
	s, _, ctx := newMetricServiceWithConfig(t, func(c *Config) { c.storeSealKey = "tests" })
	s.workspaceDirectory = nil
	setup := contextWithUserRole(approvalUserCtx("installer"), "admin")
	member := func(account, id int64, role string) context.Context {
		return context.WithValue(contextWithUserRole(ctx, "user"), workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: id, Role: role})
	}
	admin, user, peer, foreign := member(3, 4, "admin"), member(3, 5, "member"), member(3, 6, "member"), member(8, 7, "admin")
	calls := 0
	healthy, changed := true, false
	client := &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		if !healthy {
			res := extensionResponse(r, "")
			res.StatusCode = 401
			return res, nil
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
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"docs","version":"1"}}`
		case "notifications/initialized":
			return extensionResponse(r, ""), nil
		case "tools/list":
			result = fmt.Sprintf(`{"tools":[{"name":"lookup","description":"Find a page","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":%t}},{"name":"other","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}`, !changed)
		case "tools/call":
			calls++
			result = `{"content":[{"type":"text","text":"private-response"}]}`
		default:
			t.Fatal(m["method"])
		}
		return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":%s}`, m["id"], result)), nil
	})}
	request := func(c context.Context, query string, in *extensionCommand, want int, out any) {
		t.Helper()
		path := routeAgentProfiles + "/extensions"
		if c == setup {
			path = setupExtensions
		}
		method := "GET"
		if in != nil {
			method = "POST"
		}
		body, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		s.serveExtensions(c, w, httptest.NewRequest(method, path+query, strings.NewReader(string(body))), client)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d %s", method, query, w.Code, want, w.Body)
		}
		for _, hidden := range []string{"private-token", "private-input", "private-response"} {
			if strings.Contains(w.Body.String(), hidden) {
				t.Fatal("sensitive data in response")
			}
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	send := func(c context.Context, in extensionCommand, want int) { t.Helper(); request(c, "", &in, want, nil) }
	directory := func(c context.Context) extensionDirectory {
		t.Helper()
		var d extensionDirectory
		request(c, "", nil, 200, &d)
		return d
	}
	first := func(c context.Context) extensionView { t.Helper(); return directory(c).Extensions[0] }
	def := extensionDefinition{Kind: "mcp", Name: "Docs", URL: "https://docs.example/mcp", Auth: "bearer", Target: "all"}
	send(setup, extensionCommand{Action: "create", Scope: "installation", extensionDefinition: def, Limited: true, Tools: []string{"lookup", "other"}}, 201)
	v := first(setup)
	if v.Rule == nil || !v.Rule.Limited || !slices.Equal(v.Rule.Allowed, []string{"lookup", "other"}) {
		t.Fatal("creation lost the tool limit")
	}
	action := func(actor context.Context, name string) extensionCommand {
		t.Helper()
		item := first(actor)
		cmd := extensionCommand{Action: name, ID: item.ID, Version: item.Version, Revision: item.Revision}
		if item.Rule != nil {
			cmd.RuleVersion = item.Rule.Version
		}
		return cmd
	}
	connect := func(actor context.Context) {
		t.Helper()
		cmd := action(actor, "connect")
		cmd.Token = "private-token"
		send(actor, cmd, 204)
		cmd = action(actor, "select")
		cmd.Tools = []string{"lookup"}
		send(actor, cmd, 204)
	}
	connect(user)
	connect(peer)
	connect(foreign)
	if !first(user).Connected || first(user).CanGovern || !first(admin).CanGovern {
		t.Fatal("authority or connection state")
	}
	st, _ := s.extensionStore(user)
	st.botID = "bot-id"
	tools := func() int {
		t.Helper()
		defs, err := st.definitions(user)
		if err != nil {
			t.Fatal(err)
		}
		current := defs[0]
		g, err := st.grant(user, &current)
		if err != nil {
			t.Fatal(err)
		}
		return len(st.tools(client, current, g))
	}
	defs, _ := st.definitions(user)
	saved := defs[0]
	g, _ := st.grant(user, &saved)
	stale := st.tools(client, saved, g)[0]
	if _, err := stale.Call(user, map[string]any{"query": "private-input"}); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	if h := first(user).Health; h == nil || h.Status != "healthy" || h.LastSuccess == "" {
		t.Fatal("health after call", h)
	}
	check := action(user, "check")
	changed = true
	send(user, check, 200)
	if first(user).Health.Status != "tools_changed" {
		t.Fatal("expected changed tool")
	}
	changed = false
	healthy = false
	send(user, check, 200)
	if first(user).Health.Status != "sign_in" {
		t.Fatal("expected sign-in")
	}
	healthy = true
	send(user, check, 200)
	if calls != 1 || first(user).Health.Status != "healthy" {
		t.Fatal("health check invoked tool or did not recover")
	}
	policy := action(setup, "tool_policy")
	policy.Limited = true
	policy.Tools = []string{"lookup"}
	send(user, policy, 403)
	send(setup, policy, 204)
	send(setup, policy, 409)
	if !slices.Equal(first(user).BlockedTools, []string{"other"}) {
		t.Fatal("setup limit missing")
	}
	policy = action(admin, "tool_policy")
	policy.Limited = true
	policy.Tools = []string{"other"}
	send(admin, policy, 409)
	policy.Tools = nil
	send(admin, policy, 204)
	if tools() != 0 || first(user).Connected || !first(user).ToolsBlocked || !first(foreign).Connected {
		t.Fatal("account narrowing")
	}
	sel := action(user, "select")
	sel.Tools = []string{"lookup"}
	send(user, sel, 400)
	if _, err := stale.Call(user, nil); err == nil || calls != 1 {
		t.Fatal("stale grant ran")
	}
	send(admin, action(admin, "tool_policy"), 204)
	if tools() != 1 {
		t.Fatal("restoring inherited policy lost selected tools")
	}
	send(admin, action(admin, "suspend"), 204)
	if first(user).Blocked != "suspended_account" || !first(foreign).Connected || tools() != 0 {
		t.Fatal("account suspension")
	}
	send(user, check, 403)
	send(admin, action(admin, "resume"), 204)
	send(setup, action(setup, "suspend"), 204)
	send(admin, action(admin, "resume"), 204)
	if first(user).Blocked != "suspended_installation" || tools() != 0 || first(foreign).Connected {
		t.Fatal("setup suspension bypassed")
	}
	send(setup, action(setup, "resume"), 204)
	if tools() != 1 {
		t.Fatal("resume lost consent")
	}
	query := "?view=connections&id=" + v.ID
	var refs capabilityConnections
	request(user, query, nil, 404, nil)
	request(admin, query, nil, 200, &refs)
	if len(refs.Connections) != 2 {
		t.Fatalf("connections %+v", refs)
	}
	ref := refs.Connections[0]
	cmd := action(admin, "revoke")
	cmd.Owner, cmd.Stamp = ref.Owner, ref.Stamp
	send(foreign, cmd, 409)
	send(admin, cmd, 204)
	send(admin, cmd, 409)
	if first(user).Connected == first(peer).Connected {
		t.Fatal("individual revocation")
	}
	send(admin, action(admin, "revoke_all"), 204)
	if first(user).Connected || first(peer).Connected || !first(foreign).Connected {
		t.Fatal("account revocation escaped")
	}
	send(setup, action(setup, "revoke_all"), 204)
	if first(foreign).Connected {
		t.Fatal("global revocation failed")
	}
	for _, actor := range []context.Context{admin, user, peer, foreign, setup} {
		var activity capabilityActivity
		request(actor, "?view=activity", nil, 200, &activity)
		hasCall := slices.ContainsFunc(activity.Events, func(e capabilityEvent) bool {
			return e.Action == "call" && e.Tool == "lookup" && (actor == setup && e.Bot == "" || actor != setup && e.Bot == "bot-id")
		})
		if hasCall != (actor == user || actor == admin || actor == setup) {
			t.Fatal("activity visibility", activity)
		}
	}
	// Older pages stay with the same membership, including after re-enrollment.
	for i := 0; i < 101; i++ {
		if err := st.recordActivity(user, st.db, capabilityEvent{Scope: "installation", ID: v.ID, Action: "check", Outcome: "healthy"}); err != nil {
			t.Fatal(err)
		}
	}
	var latest, older, rejoined capabilityActivity
	request(user, "?view=activity", nil, 200, &latest)
	if len(latest.Events) != 100 || latest.Next == "" {
		t.Fatal("missing activity cursor")
	}
	request(user, "?view=activity&before="+latest.Next, nil, 200, &older)
	if len(older.Events) == 0 || slices.Contains(latest.Events, older.Events[0]) {
		t.Fatal("activity pages overlap")
	}
	request(member(3, 55, "member"), "?view=activity&before="+latest.Next, nil, 200, &rejoined)
	if len(rejoined.Events) != 0 {
		t.Fatal("new membership inherited history")
	}
	def.URL = "https://personal.example/mcp"
	def.Name = "Personal docs"
	send(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: def, Limited: true}, 403)
	send(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: def}, 201)
	mode := extensionCommand{Action: "personal_policy", PersonalMode: "managed"}
	send(admin, mode, 403)
	send(setup, mode, 204)
	personal := directory(user).Extensions[1]
	if personal.Blocked != "managed_only" {
		t.Fatal("personal server usable")
	}
	send(user, extensionCommand{Action: "connect", ID: personal.ID, Version: personal.Version, Token: "private-token"}, 403)
	mode.RuleVersion = directory(setup).Defaults.Version
	mode.PersonalMode = "shared"
	send(setup, mode, 204)
	if first(user).Blocked != "shared_only" {
		t.Fatal("per-user sign-in still allowed")
	}
	send(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: def}, 403)
}

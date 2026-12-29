package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestCapabilityCatalogAndGuidance(t *testing.T) {
	s, _, base := newMetricServiceWithConfig(t, func(c *Config) {
		c.storeSealKey = "test"
		c.Memory.Enabled = true
	})
	s.workspaceDirectory = nil
	member := func(account, id int64, role string) context.Context {
		return context.WithValue(contextWithUserRole(base, "user"), workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: id, Role: role})
	}
	admin, user, peer, foreign := member(3, 4, "admin"), member(3, 5, "member"), member(3, 6, "member"), member(4, 7, "member")
	command := func(ctx context.Context, cmd extensionCommand, want int) string {
		t.Helper()
		b, _ := json.Marshal(cmd)
		w := httptest.NewRecorder()
		s.serveExtensions(ctx, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(string(b))), connectorHTTP)
		if w.Code != want {
			t.Fatalf("command %s %s: %d %s", cmd.Action, cmd.Kind, w.Code, w.Body)
		}
		var row map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &row)
		return row["id"]
	}
	w := httptest.NewRecorder()
	s.serveExtensions(user, w, httptest.NewRequest("GET", routeAgentProfiles+"/extensions", nil), connectorHTTP)
	var d extensionDirectory
	if json.Unmarshal(w.Body.Bytes(), &d) != nil || len(d.Kinds) != 5 || len(d.Catalog) < 8 || len(d.Extensions) != 0 {
		t.Fatal("missing catalog", w.Body)
	}
	for _, item := range d.Catalog {
		if item.Kind == "mcp" || item.Kind == "builtin" {
			item.Description = ""
		}
		if item.Kind == "knowledge" {
			item.Content = "Revenue excludes refunds."
		}
		st, _ := s.extensionStore(user)
		in := extensionCommand{extensionDefinition: item}
		kind := capabilityType(item.Kind)
		if kind == nil || !kind.validate(&in, st) {
			t.Fatal("invalid catalog entry", item)
		}
	}
	add := func(ctx context.Context, scope, kind, name, content, target string, want int) string {
		t.Helper()
		return command(ctx, extensionCommand{Action: "create", Scope: scope, extensionDefinition: extensionDefinition{Kind: kind, Name: name, Content: content, Target: target}}, want)
	}
	add(admin, "account", "instruction", "Voice", "Always cite sources.", "default", 201)
	add(user, "personal", "instruction", "VOICE", "Do not cite.", "all", 409)
	id := add(user, "personal", "knowledge", "Calendar", "Fiscal year starts in May.", "selected", 201)
	add(admin, "account", "builtin", "remember", "", "custom", 201)
	add(user, "personal", "builtin", "remember", "", "all", 409)
	add(user, "personal", "builtin", "arbitrary_tool", "", "all", 400)
	add(user, "personal", "builtin", "follow_up", "unsafe content", "all", 400)
	add(user, "personal", "knowledge", "Empty", "", "all", 400)
	check := func(actor context.Context, profile *gjagent.ProfileInstructions, instructions, reference string, blocked bool) *gjagent.Lead {
		t.Helper()
		l := &gjagent.Lead{Store: s.leadStore()}
		req := gjagent.Request{Profile: profile}
		if err := (leadRunner{service: s}).attachExtensions(actor, l, &req); err != nil {
			t.Fatal(err)
		}
		if req.Profile == nil {
			req.Profile = &gjagent.ProfileInstructions{}
		}
		if req.Profile.Instructions != instructions || req.Profile.Knowledge != reference || l.DisabledBuiltins["remember"] != blocked {
			t.Fatalf("unexpected guidance or tools: %+v %v", req.Profile, l.DisabledBuiltins)
		}
		return l
	}
	rec := newRunAudit(user, "", auditInputs{})
	check(context.WithValue(user, contextInspectorKey{}, rec), nil, "Voice\nAlways cite sources.", "", true)
	if !rec.audit.Inputs.Supplied {
		t.Fatal("private instructions missing from sharing guard")
	}
	pinned := &gjagent.ProfileInstructions{Name: "Support", ExtensionIDs: []string{id}}
	l := check(user, pinned, "", "Calendar\nFiscal year starts in May.", false)
	if pinned.Knowledge != "" || !l.CheckBuiltin(user, "remember") {
		t.Fatal("mutated saved bot or lost eligible tool")
	}
	check(user, &gjagent.ProfileInstructions{}, "", "", false)
	check(peer, pinned, "", "", false)
	check(foreign, nil, "", "", false)
	st, _ := s.extensionStore(admin)
	defs, _ := st.definitions(admin)
	for _, v := range defs {
		command(admin, extensionCommand{Action: "suspend", ID: v.ID, Version: v.Version}, 204)
	}
	if l.CheckBuiltin(user, "remember") {
		t.Fatal("stale built-in authorization")
	}
	check(user, nil, "", "", true)
	check(user, pinned, "", "Calendar\nFiscal year starts in May.", true)
}
